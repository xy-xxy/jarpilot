#!/usr/bin/env python3
"""Exercise a frontend directory on node B linked from node A's service."""
import json
import pathlib
import sys
import urllib.parse
import urllib.request

from e2e_auth import add_auth


def main():
    base, node_a, node_b, workspace = sys.argv[1:]
    root = pathlib.Path(workspace) / "remote-web-site" / "dist"
    root.mkdir(parents=True)
    (root / "index.html").write_text("<h1>served by B</h1>")

    def request(route, body=None, method=None):
        req = urllib.request.Request(base + route,
                                     data=json.dumps(body).encode() if body is not None else None,
                                     method=method, headers={"Content-Type": "application/json"})
        add_auth(req)
        with urllib.request.urlopen(req, timeout=30) as response:
            return json.load(response)

    link_base = f"/api/nodes/{node_a}/services/app/remote-web"
    link = request(link_base, {"target_node": node_b, "path": str(root)}, method="POST")
    assert link["source_node"] == node_a and link["target_node"] == node_b
    assert link["path"] == str(root) and link["managed"]
    target = f"/api/nodes/{node_b}/services/{link['target_service']}"
    spec = request(target)["spec"]
    assert spec["frontend_only"] and spec["web_dirs"] == [str(root)] and not spec["auto_start"]
    assert request(target + "/files?scope=web:0&tree=1")["files"][0]["name"] == "index.html"
    backup = request(target + "/webdir/backup", {"scope": "web:0"}, method="POST")
    assert backup["backup"]["path"]
    listed = request(target + "/webdir/backups?scope=web:0")
    assert any(item["path"] == backup["backup"]["path"] for item in listed["backups"])
    file_url = target + "/files/download?scope=web:0&path=" + urllib.parse.quote("index.html")
    req = urllib.request.Request(base + file_url)
    add_auth(req)
    with urllib.request.urlopen(req, timeout=30) as response:
        assert response.read() == b"<h1>served by B</h1>"
    assert any(item["id"] == link["id"] for item in request(link_base)["links"])
    request(link_base + "/" + link["id"], method="DELETE")
    assert not request(link_base)["links"]
    assert (root / "index.html").read_text() == "<h1>served by B</h1>"
    print("  remote frontend OK: A service links B files, backup and download; unlink keeps files")


if __name__ == "__main__":
    main()
