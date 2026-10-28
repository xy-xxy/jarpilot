#!/usr/bin/env python3
"""Exercise proxy configuration trees over the e2e control connections."""
import json
import pathlib
import sys
import urllib.error
import urllib.parse
import urllib.request

from e2e_auth import add_auth


def main():
    base, node1, node2, workspace = sys.argv[1:]
    work = pathlib.Path(workspace)

    def request(path, data=None, method=None, failure=False):
        req = urllib.request.Request(base + path, data=json.dumps(data).encode() if data is not None else None,
                                     method=method, headers={"Content-Type": "application/json"})
        add_auth(req)
        try:
            with urllib.request.urlopen(req, timeout=30) as response:
                result = json.load(response)
        except urllib.error.HTTPError as error:
            if failure:
                return json.load(error)
            raise AssertionError(error.read().decode()) from error
        assert not failure, "unsafe proxy tree request succeeded"
        return result

    def download(path):
        req = urllib.request.Request(base + path, method="GET")
        add_auth(req)
        with urllib.request.urlopen(req, timeout=30) as response:
            return response.read(), response.headers

    for index, node in enumerate([node1, node2], 1):
        endpoint = f"/api/nodes/{node}/nginx"
        root = work / ("proxy-tree-" + str(index))
        deep = "conf.d/sites/production/regions/east/app"
        (root / deep).mkdir(parents=True)
        (root / "empty").mkdir()
        (root / "pages").mkdir()
        (root / "nginx.conf").write_text("events {}\nhttp {}\n")
        (root / "crest.yml").write_text("listen: ':8080'\n")
        (root / deep / "app.conf").write_text("original config")
        binary = bytes(range(256)) * 1200
        (root / deep / "large.bin").write_bytes(binary)
        for i in range(1003):
            (root / "pages" / (str(i) + ".conf")).write_text(str(i))
        outside = work / ("proxy-outside-" + str(index))
        outside.mkdir()
        (outside / "secret.conf").write_text("keep private")
        (root / "linked").symlink_to(outside, target_is_directory=True)

        for kind in ["nginx", "crest"]:
            config = {"type": kind, "bin": "/bin/true", "prefix": str(root), "conf_dir": str(root)}
            if kind == "crest":
                config = {"type": kind, "bin": "/bin/true", "conf_file": str(root / "crest.yml"), "console_url": "http://127.0.0.1:19090/ui?token=test-secret"}
            saved = request(endpoint, config, method="PUT")
            if kind == "crest":
                assert saved["console_configured"] and not saved["config"].get("console_url")
            tree = request(endpoint + "/files?tree=1")
            assert tree["tree"] and pathlib.Path(tree["conf_dir"]).resolve() == root.resolve()
            entries = {item["name"]: item for item in tree["files"]}
            assert entries["conf.d"]["is_dir"] and entries["empty"]["is_dir"]
            assert entries["linked"]["is_link"]
            assert request(endpoint + "/files?tree=1&path=empty")["files"] == []
            leaf = request(endpoint + "/files?tree=1&path=" + urllib.parse.quote(deep, safe=""))["files"]
            assert leaf[0]["name"] == deep + "/app.conf"
            body, headers = download(endpoint + "/download?path=" + urllib.parse.quote(deep + "/large.bin", safe=""))
            assert body == binary and headers.get_content_type() == "application/octet-stream"
            assert "large.bin" in headers["Content-Disposition"]
            first = request(endpoint + "/files?tree=1&path=pages")
            second = request(endpoint + "/files?tree=1&path=pages&offset=" + str(first["next_offset"]))
            names = [item["name"] for item in first["files"] + second["files"]]
            assert first["limited"] and not second["limited"] and len(names) == len(set(names)) == 1003
            legacy = request(endpoint + "/files")
            assert not legacy.get("tree") and "conf_dir" in legacy
            for path in ["../proxy-outside-" + str(index), "linked", "nginx.conf"]:
                request(endpoint + "/files?tree=1&path=" + urllib.parse.quote(path, safe=""), failure=True)
            request(endpoint + "/files?tree=1&offset=-1", failure=True)
            request(endpoint + "/delete", {"path": "empty"}, failure=True)
            request(endpoint + "/delete", {"path": "linked"}, failure=True)
            assert (outside / "secret.conf").read_text() == "keep private"
            original = request(endpoint + "/read", {"path": deep + "/app.conf"})["content"]
            request(endpoint + "/write", {"path": deep + "/app.conf", "content": kind + " changed"})
            assert (root / deep / "app.conf.bak").read_text() == original
            assert request(endpoint + "/read", {"path": deep + "/app.conf"})["content"] == kind + " changed"
            scratch = root / deep / "remove.conf"
            scratch.write_text("remove only this file")
            request(endpoint + "/delete", {"path": deep + "/remove.conf"})
            assert not scratch.exists() and (root / "nginx.conf").exists()
        print("  proxy tree OK:", "reverse WebSocket" if index == 1 else "forward TCP", "(nginx + crest)")


if __name__ == "__main__":
    main()
