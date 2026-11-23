#!/usr/bin/env python3
"""Verify executable-relative data directories using isolated real CLI binaries.

Run: python3 scripts/test-data-dirs.py [--go /path/to/go1.20.14]
Only foreground processes are started; this never installs or controls OS services.
"""

import base64
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request


REPO = Path(__file__).resolve().parents[1]
PROGRAMS = {
    "server": ("JARPILOT_SERVER_HOME", "jarpilot-server", "server.yaml"),
    "agent": ("JARPILOT_HOME", "jarpilot-agent", "agent.yaml"),
}


def check(condition, message):
    if not condition:
        raise AssertionError(message)


def clean_env():
    env = os.environ.copy()
    for key in ("JARPILOT_SERVER_HOME", "JARPILOT_HOME"):
        env.pop(key, None)
    return env


def run(command, cwd, env, success=True, timeout=30):
    result = subprocess.run(
        [str(arg) for arg in command], cwd=str(cwd), env=env,
        stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
        encoding="utf-8", errors="replace", timeout=timeout,
    )
    if success:
        check(result.returncode == 0, "Command failed: {}\n{}".format(" ".join(map(str, command)), result.stderr))
    else:
        check(result.returncode != 0, "Command unexpectedly succeeded: " + " ".join(map(str, command)))
    return result


def config_command(role, mode="join"):
    if role == "server":
        return ["token"]
    if mode == "listen":
        return ["listen", "127.0.0.1:7720", "--token", "data-dir-test", "--allow", "127.0.0.1"]
    return ["join", "ws://127.0.0.1:1", "--token", "data-dir-test"]


def digest(path):
    value = hashlib.sha256()
    with path.open("rb") as stream:
        for data in iter(lambda: stream.read(1024 * 1024), b""):
            value.update(data)
    return value.hexdigest()


def legacy_snapshot():
    """Read metadata only, so existing system configs/tokens never enter test output."""
    if os.name == "nt":
        parent = Path(os.environ.get("ProgramData", r"C:\ProgramData"))
    else:
        parent = Path("/usr/local" if sys.platform == "darwin" else "/opt")
    result = {}
    for dirname, filename in (("jarpilot", "agent.yaml"), ("jarpilot-server", "server.yaml")):
        for path in (parent / dirname, parent / dirname / filename):
            try:
                st = path.lstat()
                result[str(path)] = (st.st_mode, st.st_ino, st.st_size, st.st_mtime_ns)
            except FileNotFoundError:
                result[str(path)] = None
            except PermissionError:
                result[str(path)] = "unreadable"
    return result


def reserve_port():
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def verify_runtime(role, binary, cwd, data_dir, env, flags=()):
    """The HTTP value distinguishes normalized absolute paths from relative paths."""
    port = reserve_port()
    config = data_dir / PROGRAMS[role][2]
    text = "listen_addr: 127.0.0.1:{}\ntoken: data-dir-test\n".format(port)
    headers = {"X-JarPilot-Token": "data-dir-test"}
    if role == "server":
        # Console APIs require an account; the Agent token only authorizes Agents.
        text += "ui_password: data-dir-test-password\n"
        headers = {"Authorization": "Basic " + base64.b64encode(b"admin:data-dir-test-password").decode()}
    config.write_text(text, encoding="utf-8")
    endpoint = "/api/server/info" if role == "server" else "/api/status"
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    log_path = cwd / (role + "-foreground.log")
    with log_path.open("wb") as log:
        process = subprocess.Popen(
            [str(binary), "run", *map(str, flags)], cwd=str(cwd), env=env,
            stdin=subprocess.DEVNULL, stdout=log, stderr=subprocess.STDOUT,
        )
        try:
            deadline = time.monotonic() + 12
            info = None
            while time.monotonic() < deadline:
                check(process.poll() is None, "{} foreground exited before becoming ready; log: {}".format(role, log_path.read_text(errors="replace")))
                try:
                    request = urllib.request.Request("http://127.0.0.1:{}{}".format(port, endpoint), headers=headers)
                    with opener.open(request, timeout=0.5) as response:
                        info = json.load(response)
                    break
                except urllib.error.HTTPError as error:
                    raise AssertionError("{} API returned HTTP {}".format(role, error.code)) from error
                except (OSError, urllib.error.URLError):
                    time.sleep(0.05)
            check(info is not None, role + " foreground API never became ready")
            reported = info.get("data_dir", "")
            check(os.path.isabs(reported), "{} API reported a relative data_dir: {!r}".format(role, reported))
            check(os.path.normcase(os.path.normpath(reported)) == os.path.normcase(str(data_dir)),
                  "{} API data_dir={!r}, expected {!r}".format(role, reported, str(data_dir)))
        finally:
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=8)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=3)
                    raise AssertionError(role + " foreground process did not stop after termination")


class DirectoryTests:
    def __init__(self, root, binaries):
        self.root = root
        self.binaries = binaries
        self.env = clean_env()

    def layout(self, role, name):
        root = self.root / (role + "-" + name)
        bindir = root / "binary directory"
        first, second = root / "cwd first", root / "cwd second"
        for directory in (bindir, first, second):
            directory.mkdir(parents=True)
        binary = bindir / ("jarpilot-" + role + ".bin")
        shutil.copy2(self.binaries[role], binary)
        return root, binary, first, second

    def check_default_help(self, role, binary, cwd, expected):
        # A regressed binary is rejected before any command can write to a legacy system directory.
        help_text = run([binary, "--help"], cwd, self.env).stdout
        check(str(expected) in help_text, "{} --help does not report expected executable-relative default {!r}".format(role, str(expected)))

    def configured(self, role, binary, cwd, expected, env=None, flags=(), mode="join"):
        result = run([binary, *config_command(role, mode), *flags], cwd, env or self.env)
        config = expected / PROGRAMS[role][2]
        check(config.is_file(), "{} configuration was not created at {}".format(role, config))
        check(expected.is_dir(), "expected data directory is missing: " + str(expected))
        return result

    def default(self, role):
        _, binary, first, second = self.layout(role, "default")
        data = binary.parent / PROGRAMS[role][1]
        self.check_default_help(role, binary, first, data)
        self.configured(role, binary, first, data)
        config = data / PROGRAMS[role][2]
        original = config.read_bytes()
        self.configured(role, binary, second, data, mode="listen")
        if role == "server":
            check(config.read_bytes() == original, "server token changed when invoked from a different cwd")
        else:
            text = config.read_text(encoding="utf-8")
            check("server_url: ws://127.0.0.1:1" in text and "control_listen: 127.0.0.1:7720" in text,
                  "agent join/listen did not update the same executable-relative config")
        for cwd in (first, second):
            check(not (cwd / PROGRAMS[role][1]).exists(), "default data leaked into the working directory")
        verify_runtime(role, binary, second, data, self.env)

    def environment(self, role):
        root, binary, first, second = self.layout(role, "environment")
        data = root / "environment data"
        env = dict(self.env, **{PROGRAMS[role][0]: str(data)})
        self.configured(role, binary, first, data, env=env)
        self.configured(role, binary, second, data, env=env, mode="listen")
        check(not (binary.parent / PROGRAMS[role][1]).exists(), "environment override also created the default directory")

    def explicit(self, role):
        root, binary, first, _ = self.layout(role, "explicit")
        ignored = root / "env must not be used"
        ignored.write_text("do not change", encoding="utf-8")
        data = root / "explicit data"
        env = dict(self.env, **{PROGRAMS[role][0]: str(ignored)})
        self.configured(role, binary, first, data, env=env, flags=["--data-dir", data])
        check(ignored.read_text(encoding="utf-8") == "do not change", "explicit flag did not override the environment")
        check(not (binary.parent / PROGRAMS[role][1]).exists(), "explicit override also created the default directory")

    def relative(self, role, from_env):
        name = "relative-env" if from_env else "relative-flag"
        _, binary, cwd, _ = self.layout(role, name)
        relative = os.path.join("nested", "..", "relative data")
        expected = cwd / "relative data"
        env = dict(self.env)
        flags = []
        if from_env:
            env[PROGRAMS[role][0]] = relative
        else:
            flags = ["--data-dir", relative]
        self.configured(role, binary, cwd, expected, env=env, flags=flags)
        verify_runtime(role, binary, cwd, expected, env, flags)
        check(not (binary.parent / PROGRAMS[role][1]).exists(), "relative override also created the default directory")

    def symlink(self, role):
        root, binary, cwd, _ = self.layout(role, "symlink")
        entry_dir = root / "symlink entry"
        entry_dir.mkdir()
        entry = entry_dir / ("renamed-" + role + ".bin")
        entry.symlink_to(os.path.relpath(binary, entry_dir))
        data = binary.parent / PROGRAMS[role][1]
        self.check_default_help(role, entry, cwd, data)
        self.configured(role, entry, cwd, data)
        check(not (entry_dir / PROGRAMS[role][1]).exists(), "symlink entry directory was used instead of real executable directory")

    def conflict(self, role):
        root, original, cwd, _ = self.layout(role, "conflict")
        binary = original.with_name(PROGRAMS[role][1])
        original.rename(binary)
        before = digest(binary)
        result = run([binary, *config_command(role)], cwd, self.env, success=False)
        check(binary.is_file() and digest(binary) == before, "data-directory collision modified the executable")
        check(str(binary) in result.stderr and ("目录" in result.stderr or "directory" in result.stderr.lower()),
              "collision error did not identify the conflicting data directory")
        check(not (cwd / PROGRAMS[role][1]).exists(), "collision silently fell back to cwd")
        # An explicit data directory still permits intentionally extensionless executables.
        self.configured(role, binary, cwd, root / "override", flags=["--data-dir", root / "override"])
        check(digest(binary) == before, "explicit override modified the executable")
        if role == "server":
            probe = run([binary, "_upgrade-probe"], cwd, self.env)
            check(isinstance(json.loads(probe.stdout), dict), "upgrade probe failed with an executable-name collision")

    def run(self):
        for role in PROGRAMS:
            for name in ("default", "environment", "explicit", "symlink", "conflict"):
                getattr(self, name)(role)
            self.relative(role, from_env=False)
            self.relative(role, from_env=True)
            print("PASS {}: default/cwd, env/flag priority, absolute runtime paths, symlinks, collision safety".format(role))


def find_go():
    candidates = (os.environ.get("GO"), shutil.which("go1.20.14"), str(Path.home() / "go/bin/go1.20.14"))
    return next((candidate for candidate in candidates if candidate and Path(candidate).is_file()), "go1.20.14")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default=find_go(), help="Go 1.20.14 executable (or set GO)")
    args = parser.parse_args()
    env = clean_env()
    version = run([args.go, "version"], REPO, env).stdout
    check("go1.20.14 " in version, "This regression test must build with Go 1.20.14")
    # Always build runnable host binaries, even when invoked from a cross-build shell.
    for key in ("GOOS", "GOARCH", "GOARM", "GOAMD64"):
        env.pop(key, None)
    before = legacy_snapshot()
    with tempfile.TemporaryDirectory(prefix="jarpilot-data-dirs-") as temp:
        root = Path(temp).resolve()
        build = root / "build"
        build.mkdir()
        binaries = {}
        for role in PROGRAMS:
            binary = build / ("jarpilot-" + role + ".bin")
            run([args.go, "build", "-o", binary, "./cmd/jarpilot-" + role], REPO, env, timeout=180)
            binaries[role] = binary
        try:
            DirectoryTests(root, binaries).run()
        finally:
            check(legacy_snapshot() == before, "legacy system data-directory metadata changed during the test")
    print("PASS: legacy system data directories unchanged; no OS services registered")


if __name__ == "__main__":
    try:
        main()
    except (AssertionError, OSError, subprocess.SubprocessError, ValueError) as error:
        print("FAIL: " + str(error), file=sys.stderr)
        sys.exit(1)
