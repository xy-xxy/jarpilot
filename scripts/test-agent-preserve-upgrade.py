#!/usr/bin/env python3
"""Real TCP-only Agent upgrade and existing-JAR adoption, isolated from OS services.

GO=/path/to/go1.20.14 python3 scripts/test-agent-preserve-upgrade.py
Requires macOS/Linux, Go 1.20.14 and a local JDK (otherwise reports SKIP).
"""
import base64
import ctypes
import errno
import json
import os
from pathlib import Path
import shutil
import signal
import socket
import struct
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
GO = os.environ.get("GO") or shutil.which("go1.20.14") or str(Path.home() / "go/bin/go1.20.14")
HTTP = urllib.request.build_opener(urllib.request.ProxyHandler({}))
TOKEN = "preserve-test-token"
AUTH = "Basic " + base64.b64encode(b"admin:preserve-test-admin").decode()
OLD_VERSION, NEW_VERSION = "0.21.0-test", "0.21.1-test"


def require(ok, message):
    if not ok:
        raise AssertionError(message)


def port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def identity(pid):
    """Match the production identity, including creation time, before signalling."""
    if pid <= 0:
        return None
    if sys.platform.startswith("linux"):
        try:
            stat = Path("/proc/{}/stat".format(pid)).read_text()
        except FileNotFoundError:
            return None
        fields = stat[stat.rfind(")") + 1:].split()
        if fields[0] in ("Z", "X", "x"):
            return None
        boot = Path("/proc/sys/kernel/random/boot_id").read_text().strip()
        return "linux:{}:{}:{}".format(boot, pid, int(fields[19]))
    libc = ctypes.CDLL(None, use_errno=True)
    mib = (ctypes.c_int * 4)(1, 14, 1, pid)  # CTL_KERN, KERN_PROC, KERN_PROC_PID.
    length = ctypes.c_size_t(0)
    if libc.sysctl(mib, 4, None, ctypes.byref(length), None, 0) != 0:
        code = ctypes.get_errno()
        if code == errno.ESRCH:
            return None
        raise OSError(code, os.strerror(code))
    if length.value == 0:
        return None
    buf = ctypes.create_string_buffer(length.value)
    if libc.sysctl(mib, 4, buf, ctypes.byref(length), None, 0) != 0:
        code = ctypes.get_errno()
        if code == errno.ESRCH:
            return None
        raise OSError(code, os.strerror(code))
    if length.value == 0:
        return None
    require(length.value >= 44, "Darwin process record is truncated")
    if buf.raw[36] == 5:  # extern_proc.p_stat == SZOMB.
        return None
    require(struct.unpack_from("=i", buf.raw, 40)[0] == pid, "Darwin process record PID mismatch")
    sec, usec = struct.unpack_from("=qi", buf.raw, 0)
    return "darwin:{}:{}:{}".format(pid, sec, usec)


def request(base, path, body=None, method=None, local=False, raw=None, content_type=None):
    headers = {"X-JarPilot-Token": TOKEN} if local else {"Authorization": AUTH}
    data = raw
    if body is not None:
        data = json.dumps(body).encode()
        headers["Content-Type"] = "application/json"
    if content_type:
        headers["Content-Type"] = content_type
    req = urllib.request.Request(base + path, data=data, headers=headers, method=method)
    try:
        with HTTP.open(req, timeout=30) as response:
            return json.load(response)
    except urllib.error.HTTPError as error:
        detail = error.read().decode(errors="replace")[:500]
        raise urllib.error.HTTPError(error.url, error.code, f"{error.msg}: {method or 'GET'} {path}: {detail}", error.headers, None) from None


def rejected(action, label):
    try:
        action()
    except urllib.error.HTTPError as error:
        require(error.code in (400, 403, 409, 502), "{}: unexpected HTTP {}".format(label, error.code))
        return
    raise AssertionError(label + " was accepted")


def java_tools():
    home = os.environ.get("JAVA_HOME")
    if not home and sys.platform == "darwin":
        result = subprocess.run(["/usr/libexec/java_home"], stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)
        if result.returncode == 0:
            home = result.stdout.strip()
    java = Path(home) / "bin/java" if home else Path(shutil.which("java") or "/missing").resolve()
    home = java.parent.parent
    tools = [home / "bin" / name for name in ("java", "javac", "jar")]
    return (home, tools) if all(path.is_file() for path in tools) else (None, None)


class Scenario:
    def __init__(self, work, java_home, tools):
        self.work, self.java_home, self.tools = work, java_home, tools
        self.children, self.logs, self.owned = [], [], {}
        self.names = ("registered", "external", "manual-running", "manual-stopped")
        self.server_data, self.agent_data = work / "server data", work / "agent data"
        self.server_data.mkdir(); self.agent_data.mkdir()
        self.server_port, self.agent_port, self.control_port = port(), port(), port()
        self.server_base = "http://127.0.0.1:" + str(self.server_port)
        self.agent_base = "http://127.0.0.1:" + str(self.agent_port)
        self.node_base = None

    def wait(self, check, label, timeout=45):
        deadline, last = time.monotonic() + timeout, None
        while time.monotonic() < deadline:
            for child in self.children:
                child.poll()  # In particular reap the original Agent after replacement.
            try:
                value = check()
                if value:
                    return value
            except (OSError, ValueError, urllib.error.URLError) as error:
                last = error
            time.sleep(0.1)
        raise AssertionError("Timed out {}: {}".format(label, last))

    def own(self, pid, expected=None):
        actual = identity(pid)
        require(actual is not None, "cannot identify owned PID " + str(pid))
        require(expected is None or actual == expected, "runtime record identity mismatch for PID " + str(pid))
        self.owned[pid] = actual
        return actual

    def spawn(self, args, log, cwd=None):
        stream = log.open("wb"); self.logs.append(stream)
        child = subprocess.Popen(list(map(str, args)), cwd=str(cwd or self.work), stdout=stream, stderr=stream,
                                 stdin=subprocess.DEVNULL, start_new_session=True)
        self.children.append(child)
        self.own(child.pid)
        return child

    def collect_records(self):
        for name in self.names:
            path = self.agent_data / "run" / (name + ".json")
            if not path.is_file():
                continue
            record = json.loads(path.read_text())
            require(record["name"] == name, "unexpected service runtime record")
            if identity(record["pid"]) is not None:
                self.own(record["pid"], record["identity"])

    def status(self, name):
        return request(self.agent_base, "/api/services/" + name, local=True)["status"]

    def state(self, name, expected, different_pid=None):
        value = self.status(name)
        return value if value["state"] == expected and (different_pid is None or value.get("pid", 0) != different_pid) else None

    def action(self, name, action):
        return request(self.server_base, self.node_base + "/services/" + name + "/" + action, method="POST")

    def heartbeat(self, name):
        path = self.work / (name + ".heartbeat")
        if not path.exists():
            return []
        return [tuple(map(int, line.split())) for line in path.read_text().splitlines() if len(line.split()) == 2]

    def spec(self, name, auto=False):
        return {"name": name, "jar": str(self.work / (name + ".jar")), "workdir": str(self.work),
                "java_home": str(self.java_home), "args": [str(self.work / (name + ".heartbeat"))], "auto_start": auto,
                "restart": {"enabled": True, "max_retries": 10, "backoff_seconds": 1}}

    def build(self):
        global OLD_VERSION, NEW_VERSION
        self.server, self.agent, self.candidate = self.work / "server.bin", self.work / "agent.bin", self.work / "agent-next.bin"
        # PRESERVE_SERVER_BIN / PRESERVE_AGENT_BIN / PRESERVE_CANDIDATE_BIN upgrade
        # between prebuilt releases, e.g. an old Agent to the current one.
        prebuilt = [os.environ.get(key) for key in ("PRESERVE_SERVER_BIN", "PRESERVE_AGENT_BIN", "PRESERVE_CANDIDATE_BIN")]
        if all(prebuilt):
            for source, target in zip(prebuilt, (self.server, self.agent, self.candidate)):
                shutil.copy2(source, target)
            OLD_VERSION = subprocess.check_output([str(self.agent), "--version"], text=True).split()[-1]
            NEW_VERSION = subprocess.check_output([str(self.candidate), "--version"], text=True).split()[-1]
            require(OLD_VERSION != NEW_VERSION, "prebuilt Agent and candidate report the same version")
        else:
            for target, product, version in ((self.server, "server", OLD_VERSION), (self.agent, "agent", OLD_VERSION), (self.candidate, "agent", NEW_VERSION)):
                subprocess.run([GO, "build", "-ldflags", "-X jarpilot/internal/version.Version=" + version,
                                "-o", str(target), "./cmd/jarpilot-" + product], cwd=ROOT, check=True)
        source = self.work / "Heartbeat.java"
        source.write_text('''import java.io.*;
import java.lang.management.ManagementFactory;
public class Heartbeat {
 public static void main(String[] args) throws Exception {
  String pid = ManagementFactory.getRuntimeMXBean().getName().split("@")[0];
  PrintWriter heartbeat = new PrintWriter(new FileOutputStream(args[0], true), true);
  while (true) { long now=System.currentTimeMillis(); heartbeat.println(now+" "+pid); System.out.println("heartbeat "+now+" "+pid); Thread.sleep(100); }
 }
}
''')
        subprocess.run([str(self.tools[1]), "-d", str(self.work), str(source)], check=True)
        jar = self.work / "heartbeat-template.jar"
        subprocess.run([str(self.tools[2]), "cfe", str(jar), "Heartbeat", "-C", str(self.work), "Heartbeat.class"], check=True)
        for name in self.names:
            shutil.copy2(jar, self.work / (name + ".jar"))

    def run(self):
        self.build()
        server_cfg = {"listen_addr": "127.0.0.1:" + str(self.server_port), "token": TOKEN, "ui_password": "preserve-test-admin",
                      "dial_agents": ["127.0.0.1:" + str(self.control_port)]}
        agent_cfg = {"listen_addr": "127.0.0.1:" + str(self.agent_port), "token": TOKEN,
                     "control_listen": "127.0.0.1:" + str(self.control_port), "control_allow": ["127.0.0.1"]}
        (self.server_data / "server.yaml").write_text(json.dumps(server_cfg))
        (self.agent_data / "agent.yaml").write_text(json.dumps(agent_cfg))
        self.original_agent = self.spawn([self.agent, "run", "--data-dir", self.agent_data], self.agent_data / "console.log")
        server = self.spawn([self.server, "run", "--data-dir", self.server_data], self.server_data / "console.log")
        self.wait(lambda: request(self.agent_base, "/api/status", local=True), "for original Agent")
        node = self.wait(lambda: next((n for n in request(self.server_base, "/api/nodes") if n["online"]), None), "for TCP node")
        require(node.get("existing_services") and node.get("preserve_upgrade"), "Agent capabilities missing")
        self.node_base = "/api/nodes/" + node["id"]
        existing = self.node_base + "/existing-service"
        result = request(self.server_base, existing, {"spec": self.spec("registered"), "pid": 0})
        require(result["result"] == "created" and not result["adopted"], "existing file was not registered")
        require(self.status("registered")["state"] == "stopped" and not self.heartbeat("registered"), "registration started the process")

        external = self.spawn([self.tools[0], "-jar", self.work / "external.jar", self.work / "external.heartbeat"], self.work / "original-external.log")
        self.wait(lambda: len(self.heartbeat("external")) >= 3, "for external heartbeat")
        rejected(lambda: request(self.server_base, existing + "/inspect", {"pid": 2147483647}), "nonexistent PID")
        rejected(lambda: request(self.server_base, existing + "/inspect", {"pid": server.pid}), "non-Java PID")
        inspected = request(self.server_base, existing + "/inspect", {"pid": external.pid})
        require(inspected["identity"] == self.owned[external.pid], "inspection identity differs from actual process")
        payload = {"spec": self.spec("external"), "pid": external.pid, "identity": inspected["identity"]}
        stale = dict(payload, identity=inspected["identity"] + "-stale")
        rejected(lambda: request(self.server_base, existing, stale), "stale process identity")
        result = request(self.server_base, existing, payload)
        require(result["adopted"] and self.status("external")["pid"] == external.pid, "adoption changed the external PID")
        duplicate_jar = self.work / "duplicate.jar"
        os.link(self.work / "external.jar", duplicate_jar)
        duplicate = dict(payload, spec=dict(self.spec("external"), name="duplicate", jar=str(duplicate_jar)))
        rejected(lambda: request(self.server_base, existing, duplicate), "duplicate PID adoption")
        self.collect_records()
        print("PASS: existing JAR registration stays stopped; external PID adopted; invalid/non-Java/stale/duplicate PID rejected", flush=True)

        for name, auto in (("manual-running", False), ("manual-stopped", True)):
            request(self.server_base, self.node_base + "/services", self.spec(name, auto=auto))
            self.action(name, "start")
            self.wait(lambda name=name: self.state(name, "running"), "for " + name)
            self.wait(lambda name=name: len(self.heartbeat(name)) >= 3, "for heartbeat " + name)
            self.collect_records()
        self.action("manual-stopped", "stop")
        self.wait(lambda: self.state("manual-stopped", "stopped"), "for manual stop")
        stopped_count = len(self.heartbeat("manual-stopped"))
        before_pids = {name: self.status(name)["pid"] for name in ("external", "manual-running")}
        offsets = {name: len(self.heartbeat(name)) for name in before_pids}
        log_size = (self.work / "original-external.log").stat().st_size
        native_log_size = (self.agent_data / "logs/manual-running.log").stat().st_size
        old_agent_pid = self.original_agent.pid
        boundary = "jarpilot-preserve-upgrade-boundary"
        data = ("--" + boundary + '\r\nContent-Disposition: form-data; name="file"; filename="agent.bin"\r\nContent-Type: application/octet-stream\r\n\r\n').encode()
        data += self.candidate.read_bytes() + ("\r\n--" + boundary + "--\r\n").encode()
        accepted = request(self.server_base, self.node_base + "/agent", raw=data, content_type="multipart/form-data; boundary=" + boundary)
        require(accepted.get("result") == "updating" and accepted.get("services_preserved") is True and accepted.get("new_version") == NEW_VERSION, "upgrade was not accepted as preserving services: " + repr(accepted))

        def new_agent():
            self.original_agent.poll()
            value = request(self.agent_base, "/api/status", local=True)
            if value["version"] != NEW_VERSION:
                return None
            require(value["pid"] != old_agent_pid, "Agent version changed without a new process")
            require(value["data_dir"] == str(self.agent_data), "new Agent changed data directory")
            self.own(value["pid"])
            return value

        self.new_agent_info = self.wait(new_agent, "for new Agent version", timeout=60)
        self.wait(lambda: next((n for n in request(self.server_base, "/api/nodes") if n["id"] == node["id"] and n["online"] and n["version"] == NEW_VERSION), None), "for TCP reconnection")
        self.collect_records()
        self.wait(lambda: all(len(self.heartbeat(name)) >= offsets[name] + 8 for name in before_pids), "for continuous heartbeats")
        for name, pid in before_pids.items():
            require(self.status(name)["pid"] == pid, name + " PID changed during upgrade")
            beats = self.heartbeat(name)[max(0, offsets[name] - 1):]
            require(all(value[1] == pid for value in beats), name + " heartbeat PID changed")
            gaps = [right[0] - left[0] for left, right in zip(beats, beats[1:])]
            require(not gaps or max(gaps) < 2000, name + " heartbeat interrupted for >=2 seconds")
        require((self.work / "original-external.log").stat().st_size > log_size, "external stdout descriptor stopped writing")
        require((self.agent_data / "logs/manual-running.log").stat().st_size > native_log_size, "native log descriptor stopped writing")
        require(self.status("manual-stopped")["state"] == "stopped" and len(self.heartbeat("manual-stopped")) == stopped_count, "hand-stopped autostart service was restarted")
        require(self.status("registered")["state"] == "stopped" and not self.heartbeat("registered"), "registered service was started by upgrade")
        require("server_url" not in json.loads((self.agent_data / "agent.yaml").read_text()), "test Agent unexpectedly has a reverse URL")
        require(self.original_agent.poll() is not None, "original Agent did not exit/reap")
        print("PASS: real TCP-only upgrade; external/native PIDs and heartbeat/log output preserved; manual-start/manual-stop states preserved", flush=True)

        self.action("external", "stop")
        self.wait(lambda: self.state("external", "stopped"), "for adopted process stop")
        self.wait(lambda: external.poll() is not None, "for external process reaping")
        self.action("external", "start")
        restarted = self.wait(lambda: self.state("external", "running", different_pid=external.pid), "for adopted service restart")
        self.collect_records()
        self.action("manual-running", "restart")
        self.wait(lambda: self.state("manual-running", "running", different_pid=before_pids["manual-running"]), "for native restart")
        self.collect_records()
        crash_pid = restarted["pid"]
        require(identity(crash_pid) == self.owned[crash_pid], "refusing to crash an unverified PID")
        os.kill(crash_pid, signal.SIGKILL)
        recovered = self.wait(lambda: self.state("external", "running", different_pid=crash_pid), "for crash recovery", timeout=20)
        require(recovered["restarts"] >= 1, "crash did not increment restart count")
        self.collect_records()
        print("PASS: upgraded Agent can stop/start/restart adopted services and restart them after a crash", flush=True)

    def cleanup(self):
        try:
            self.collect_records()
        except (OSError, ValueError, AssertionError):
            pass
        # A detached helper/new Agent is not a Popen child. Match its unique temporary
        # executable and data-dir arguments before collecting its creation identity.
        listing = subprocess.run(["/bin/ps", "-axo", "pid=,command="], stdout=subprocess.PIPE, text=True).stdout
        for line in listing.splitlines():
            parts = line.strip().split(None, 1)
            if len(parts) != 2:
                continue
            pid, command = int(parts[0]), parts[1]
            if command.startswith(str(self.work / "agent.bin")) and str(self.agent_data) in command:
                try:
                    self.own(pid)
                except (OSError, AssertionError):
                    pass
        for name in self.names:
            try:
                request(self.agent_base, "/api/services/" + name + "/stop", method="POST", local=True)
            except (OSError, ValueError):
                pass
        for sig in (signal.SIGTERM, signal.SIGKILL):
            for pid, expected in list(self.owned.items()):
                try:
                    if identity(pid) == expected:
                        os.kill(pid, sig)
                except (OSError, AssertionError):
                    pass
            for child in self.children:
                try:
                    child.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    pass
            time.sleep(0.1)
        for stream in self.logs:
            stream.close()


def main():
    if sys.platform != "darwin" and not sys.platform.startswith("linux"):
        print("SKIP: this real foreground integration test requires macOS/Linux")
        return
    home, tools = java_tools()
    if not tools:
        print("SKIP: local java, javac and jar tools are required")
        return
    version = subprocess.check_output([GO, "version"], text=True)
    require("go1.20.14 " in version, "Go 1.20.14 is required")
    with tempfile.TemporaryDirectory(prefix="jarpilot-preserve-") as temp:
        scenario = Scenario(Path(temp).resolve(), home, tools)
        try:
            scenario.run()
        except Exception:
            for path in (scenario.agent_data / "logs/agent.log", scenario.agent_data / "logs/agent-upgrade.log", scenario.server_data / "console.log", scenario.server_data / "logs/server.log"):
                if path.is_file():
                    print("Diagnostic " + path.name + ":\n" + path.read_text(errors="replace")[-20000:], file=sys.stderr)
            raise
        finally:
            scenario.cleanup()
    print("PASS: temporary processes cleaned up; no OS service was registered", flush=True)


if __name__ == "__main__":
    main()
