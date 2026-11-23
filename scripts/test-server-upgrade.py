#!/usr/bin/env python3
"""Real foreground server replacement; all processes and data are isolated.

Run: GO=go1.20.14 python3 scripts/test-server-upgrade.py
Requires Go 1.20.14 and Python 3 on macOS/Linux; never touches an installed service.
"""
import base64
import hashlib
import json
import os
from pathlib import Path
import shutil
import signal
import socket
import ssl
import subprocess
import tempfile
import time
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parent.parent
GO = os.environ.get("GO") or shutil.which("go1.20.14") or str(Path.home() / "go/bin/go1.20.14")
HTTP = urllib.request.build_opener()


def port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def wait_for(check, timeout=45):
    end = time.monotonic() + timeout
    last = None
    while time.monotonic() < end:
        try:
            value = check()
            if value:
                return value
        except (OSError, ValueError, urllib.error.URLError) as error:
            last = error
        time.sleep(0.2)
    raise AssertionError("Timed out waiting for upgrade: " + str(last))


def request(base, path, body=None, content_type=None, local=False):
    headers = {"X-JarPilot-Token": "e2e-token"} if local else {
        "Authorization": "Basic " + base64.b64encode(b"admin:e2e-admin").decode()
    }
    if content_type:
        headers["Content-Type"] = content_type
    req = urllib.request.Request(base + path, data=body, headers=headers)
    with HTTP.open(req, timeout=20) as response:
        return json.load(response)


def upload(base, data):
    boundary = "jarpilot-upgrade-e2e-boundary"
    body = ("--" + boundary + '\r\nContent-Disposition: form-data; name="file"; filename="server"\r\n'
            "Content-Type: application/octet-stream\r\n\r\n").encode() + data + ("\r\n--" + boundary + "--\r\n").encode()
    return request(base, "/api/server/upgrade", body, "multipart/form-data; boundary=" + boundary)


NEW_VERSION = "0.20.1-e2e"


def main():
    global HTTP
    with tempfile.TemporaryDirectory(prefix='jarpilot-upgrade test-') as work:
        work = Path(work)
        # The conventional Unix name intentionally collides with the new default
        # data-folder name: an existing explicit --data-dir must keep upgrading.
        target = work / 'jarpilot-server'
        candidate, agent = work / "next-server", work / "agent"
        # UPGRADE_SERVER_BIN / UPGRADE_CANDIDATE_BIN / UPGRADE_AGENT_BIN upgrade
        # between prebuilt releases, e.g. an old Server to the current one.
        global NEW_VERSION
        prebuilt = [os.environ.get(key) for key in ("UPGRADE_SERVER_BIN", "UPGRADE_CANDIDATE_BIN", "UPGRADE_AGENT_BIN")]
        if all(prebuilt):
            for source, path in zip(prebuilt, (target, candidate, agent)):
                shutil.copy2(source, path)
            NEW_VERSION = subprocess.check_output([str(candidate), "--version"], text=True).split()[-1]
        else:
            for path, product, version in [(target, "server", "0.20.0-e2e"), (candidate, "server", NEW_VERSION), (agent, "agent", "0.20.0-e2e")]:
                subprocess.run([GO, "build", "-ldflags", "-X jarpilot/internal/version.Version=" + version,
                                "-o", str(path), "./cmd/jarpilot-" + product], cwd=ROOT, check=True)
        old_bytes, new_bytes = target.read_bytes(), candidate.read_bytes()
        # A candidate that passes the protocol probes but cannot start exercises
        # rollback using real processes, without adding a production fault flag.
        broken_dir = work / "broken candidate"
        broken_dir.mkdir()
        (broken_dir / "go.mod").write_text("module jarpilot/cmd/jarpilot-server\n\ngo 1.20\n")
        (broken_dir / "main.go").write_text('''package main
import("encoding/json"; "fmt"; "os"; "runtime")
func main() {
 if len(os.Args)>1 && os.Args[1]=="--version" { fmt.Println("jarpilot-server version 0.20.2-broken"); return }
 if len(os.Args)>1 && os.Args[1]=="_upgrade-probe" {
  json.NewEncoder(os.Stdout).Encode(map[string]interface{}{"product":"jarpilot-server", "version":"0.20.2-broken", "os":runtime.GOOS, "arch":runtime.GOARCH, "protocol":1}); return
 }
 os.Exit(42)
}
''')
        broken = broken_dir / "broken-server"
        subprocess.run([GO, "build", "-o", str(broken), "."], cwd=broken_dir, check=True)
        server_data, agent_data = work / "server data", work / "agent data"
        launch_dir = work / "launch directory"
        launch_dir.mkdir()
        server_data.mkdir()
        (agent_data / "services").mkdir(parents=True)
        server_port, agent_port = port(), port()
        base, agent_base = "http://127.0.0.1:" + str(server_port), "http://127.0.0.1:" + str(agent_port)
        server_cfg = {"listen_addr": "127.0.0.1:" + str(server_port), "token": "e2e-token", "ui_password": "e2e-admin"}
        agent_cfg = {"listen_addr": "127.0.0.1:" + str(agent_port), "server_url": base, "token": "e2e-token"}
        if os.environ.get("E2E_TLS") == "1":
            cert, key = launch_dir / "server.crt", launch_dir / "server.key"
            subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", str(key),
                            "-out", str(cert), "-days", "1", "-subj", "/CN=127.0.0.1", "-addext", "subjectAltName=IP:127.0.0.1"],
                           check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            server_cfg.update(tls_cert_file=cert.name, tls_key_file=key.name)
            base = base.replace("http://", "https://")
            agent_cfg.update(server_url=base, tls_ca_file=str(cert))
            HTTP = urllib.request.build_opener(urllib.request.HTTPSHandler(context=ssl.create_default_context(cafile=str(cert))))
        config = json.dumps(server_cfg)
        (server_data / "server.yaml").write_text(config)
        (agent_data / "agent.yaml").write_text(json.dumps(agent_cfg))
        (agent_data / "services/app.yaml").write_text(json.dumps({"name": "app", "exec": ["/bin/sh", "-c", "sleep 300"], "auto_start": True}))
        (server_data / "nodes.json").write_text(json.dumps([{"info": {"id": "history", "name": "history"}, "label": "preserve-me"}]))
        logs, children = [], []
        business_pid = None
        try:
            for exe, data in [(target, server_data), (agent, agent_data)]:
                log = open(data / "console.log", "wb")
                logs.append(log)
                children.append(subprocess.Popen([str(exe), "run", "--data-dir", str(data)], stdout=log, stderr=log, start_new_session=True, cwd=launch_dir))
            info = wait_for(lambda: request(base, "/api/server/info"))
            assert info["upgrade"]["supported"] and info["upgrade"]["mode"] == "foreground", info
            # First start migrates ui_password into the account store and rewrites
            # server.yaml; the upgrade itself must leave that file untouched.
            config = (server_data / "server.yaml").read_text()
            app = wait_for(lambda: request(agent_base, "/api/services/app", local=True))
            business_pid = app["status"]["pid"]
            assert business_pid > 0
            try:
                upload(base, agent.read_bytes())
                raise AssertionError("Agent binary accepted for server replacement")
            except urllib.error.HTTPError as error:
                assert error.code == 400
            assert target.read_bytes() == old_bytes
            print("PASS: wrong product rejected; running executable preserved", flush=True)
            previous_id = ""
            for number in range(2):
                accepted = upload(base, new_bytes)
                assert accepted["result"] == "updating" and accepted["upgrade_id"] != previous_id
                assert accepted["sha256"] == hashlib.sha256(new_bytes).hexdigest()
                try:
                    upload(base, b"another upload")
                    raise AssertionError("Concurrent server upgrade accepted")
                except urllib.error.HTTPError as error:
                    assert error.code == 409

                def done():
                    # Reap our original child so the helper can observe its exit.
                    # A zombie still answers kill(pid, 0) until its parent reaps it.
                    children[0].poll()
                    status = request(base, "/api/server/upgrade/status")
                    if status["id"] != accepted["upgrade_id"]:
                        return None
                    assert status["state"] not in ("failed", "rolled_back"), status
                    return status if status["state"] == "succeeded" else None

                result = wait_for(done)
                assert result["new_version"] == NEW_VERSION
                info = request(base, "/api/server/info")
                assert info["version"] == NEW_VERSION and info["upgrade"]["mode"] == "foreground" and not info["upgrade"]["busy"]
                assert target.read_bytes() == new_bytes
                assert (server_data / "server.yaml").read_text() == config
                nodes = request(base, "/api/nodes")
                assert any(n.get("label") == "preserve-me" for n in nodes)
                assert request(agent_base, "/api/services/app", local=True)["status"]["pid"] == business_pid
                previous_id = accepted["upgrade_id"]
                print("PASS: real replacement #" + str(number + 1) + "; foreground mode, configuration, nodes and business PID preserved", flush=True)
            backups = list(work.glob(target.name + ".old-*"))
            assert any(p.read_bytes() == old_bytes for p in backups)
            print("PASS: previous server backup retained", flush=True)
            rejected_start = upload(base, broken.read_bytes())

            def recovered():
                status = request(base, "/api/server/upgrade/status")
                if status["id"] != rejected_start["upgrade_id"]:
                    return None
                assert status["state"] != "failed", status
                return status if status["state"] == "rolled_back" else None

            result = wait_for(recovered)
            assert result["previous_version"] == NEW_VERSION
            assert target.read_bytes() == new_bytes
            assert request(base, "/api/server/info")["version"] == NEW_VERSION
            assert request(agent_base, "/api/services/app", local=True)["status"]["pid"] == business_pid
            print("PASS: failed startup automatically restored and restarted previous binary; business PID unchanged", flush=True)
        except Exception:
            for log in server_data.glob("logs/*"):
                print(log.name + ": " + log.read_text(errors="replace")[-5000:])
            raise
        finally:
            ready = server_data / "server-upgrade.json.ready"
            if ready.exists():
                pid = json.loads(ready.read_text())["pid"]
                if pid > 1 and pid != os.getpid():
                    try:
                        os.kill(pid, signal.SIGTERM)
                    except ProcessLookupError:
                        pass
            for child in children:
                if child.poll() is None:
                    child.terminate()
                try:
                    child.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    child.kill()
                    child.wait()
            # The isolated Agent owns its mock business process and stops it on exit.
            if business_pid:
                try:
                    os.kill(business_pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
            for log in logs:
                log.close()
            time.sleep(0.5)


if __name__ == "__main__":
    main()
