"""Run against scripts/e2e.sh's isolated server and first Agent."""

import base64
import json
import os
import sys
import time
import urllib.request

base, node = sys.argv[1:]
root = f"{base}/api/nodes/{node}/services"
auth = "Basic " + base64.b64encode(os.environ["JARPILOT_E2E_USERPASS"].encode()).decode()


def request(method, path, value=None):
    body = None if value is None else json.dumps(value).encode()
    req = urllib.request.Request(path, data=body, method=method, headers={"Authorization": auth})
    with urllib.request.urlopen(req, timeout=40) as response:
        return json.load(response)


created = []
try:
    for name, depends in [("dependency-b", []), ("dependency-a", ["dependency-b"])]:
        request("POST", root, {"name": name, "exec": ["/bin/sh", "-c", "sleep 300"],
                               "depends_on": depends, "auto_start": False})
        created.append(name)
    request("POST", root + "/dependency-a/start")
    for _ in range(50):
        services = {service["name"]: service for service in request("GET", root)}
        if all(services[name]["state"] == "running" for name in created):
            break
        time.sleep(.1)
    else:
        raise RuntimeError("A or B did not become running")
    before = services["dependency-b"]["pid"]
    if before <= 0:
        raise RuntimeError("B has no PID")
    request("POST", root + "/dependency-a/start")
    services = {service["name"]: service for service in request("GET", root)}
    if services["dependency-b"]["pid"] != before:
        raise RuntimeError("already running B was restarted")
    print("dependency startup OK: B started before A and kept its PID")
finally:
    for name in reversed(created):
        try:
            request("DELETE", root + "/" + name)
        except Exception:
            pass
