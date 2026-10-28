#!/usr/bin/env python3
"""Run inside scripts/e2e.sh's isolated server/agent workspace."""
import io
import json
import pathlib
import sys
import urllib.error
import urllib.request
import uuid
import zipfile

from e2e_auth import add_auth


def main():
    base, node1, node2, workspace = sys.argv[1:]
    work = pathlib.Path(workspace)

    def request(path, data=None, content_type="application/json", method=None, failure=False):
        if isinstance(data, dict):
            data = json.dumps(data).encode()
        req = urllib.request.Request(base + path, data=data, method=method)
        add_auth(req)
        req.add_header("Content-Type", content_type)
        try:
            with urllib.request.urlopen(req, timeout=90) as response:
                result = json.load(response)
        except urllib.error.HTTPError as error:
            if not failure:
                raise AssertionError(error.read().decode()) from error
            return json.load(error)
        assert not failure, "operation unexpectedly succeeded"
        return result

    def upload(endpoint, content, fields, failure=False):
        boundary = "jarpilot-" + uuid.uuid4().hex
        body = bytearray()
        for key, value in fields.items():
            body.extend((f'--{boundary}\r\nContent-Disposition: form-data; name="{key}"\r\n\r\n{value}\r\n').encode())
        body.extend((f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="web.bin"\r\nContent-Type: application/octet-stream\r\n\r\n').encode())
        body.extend(content)
        body.extend((f'\r\n--{boundary}--\r\n').encode())
        return request(endpoint + "/file", bytes(body), "multipart/form-data; boundary=" + boundary, failure=failure)

    nodes = request("/api/nodes")
    assert all(next(n for n in nodes if n["id"] == node)["web_backups"] and next(n for n in nodes if n["id"] == node)["web_rollback"] and next(n for n in nodes if n["id"] == node)["backup_delete"] for node in [node1, node2])
    for index, node in enumerate([node1, node2], 1):
        endpoint = f"/api/nodes/{node}/services/app"
        root = work / ("backup-web-" + str(index))
        (root / "assets").mkdir(parents=True)
        (root / "index.html").write_text("original homepage")
        (root / "assets" / "old.js").write_text("original script")
        spec = request(endpoint)["spec"]
        spec["web_dirs"] = [str(root)]
        request(endpoint, spec, method="PUT")
        prepared = request(endpoint + "/webdir/backup", {"scope": "web:0"})
        receipt, archive = prepared["backup_id"], prepared["backup"]["path"]
        with zipfile.ZipFile(archive) as old:
            assert old.read("index.html") == b"original homepage"
            assert old.read("assets/old.js") == b"original script"
        data = io.BytesIO()
        with zipfile.ZipFile(data, "w") as new:
            new.writestr("index.html", "new homepage")
            new.writestr("assets/new.js", "new script")
        upload(endpoint, data.getvalue(), {"scope": "web:0", "path": "", "extract": "1", "web_backup_id": receipt})
        upload(endpoint, b"settings", {"scope": "web:0", "path": "settings.json", "web_backup_id": receipt})
        backups = request(endpoint + "/webdir/backups?scope=web:0")["backups"]
        assert len(backups) == 1, "one update must reuse one full snapshot"
        assert (root / "index.html").read_text() == "new homepage"
        assert (root / "settings.json").read_text() == "settings"
        with zipfile.ZipFile(archive) as old:
            assert old.read("index.html") == b"original homepage", "snapshot changed after upload"
            assert "settings.json" not in old.namelist()
        direct = upload(endpoint, b"direct update", {"scope": "web:0", "path": "index.html"})
        with zipfile.ZipFile(direct["web_backup"]["backup"]["path"]) as old:
            assert old.read("index.html") == b"new homepage"
        upload(endpoint, b"must not write", {"scope": "web:0", "path": "index.html", "web_backup_id": "not-a-receipt"}, failure=True)
        assert (root / "index.html").read_text() == "direct update"
        request(endpoint + "/webdir/rollback", {"scope": "web:0", "file": prepared["backup"]["file"], "expected_path": str(work / "wrong.zip")}, failure=True)
        assert (root / "index.html").read_text() == "direct update", "stale rollback path changed current files"
        pid_before = request(endpoint)["status"].get("pid")
        rolled = request(endpoint + "/webdir/rollback", {"scope": "web:0", "file": prepared["backup"]["file"], "expected_path": archive})
        assert rolled["restored"] == prepared["backup"]["file"] and rolled["files"] == 2
        assert (root / "index.html").read_text() == "original homepage"
        assert (root / "assets" / "old.js").read_text() == "original script"
        assert not (root / "assets" / "new.js").exists() and not (root / "settings.json").exists(), "rollback kept files added after backup"
        with zipfile.ZipFile(rolled["before_backup"]["path"]) as current:
            assert current.read("index.html") == b"direct update"
            assert current.read("settings.json") == b"settings"
        markers = {backup["file"]: backup.get("rollback_role") for backup in request(endpoint + "/webdir/backups?scope=web:0")["backups"]}
        assert markers[prepared["backup"]["file"]] == "target" and markers[rolled["before_backup"]["file"]] == "before", markers
        assert request(endpoint)["status"].get("pid") == pid_before, "web rollback restarted the JAR service"
        upload(endpoint, b"direct update", {"scope": "web:0", "path": "index.html"})
        for _ in range(6):
            request(endpoint + "/webdir/backup", {"scope": "web:0"})
        backups = request(endpoint + "/webdir/backups?scope=web:0")["backups"]
        assert len(backups) == 5 and len({b["file"] for b in backups}) == 5
        assert not pathlib.Path(archive).exists(), "old snapshot was not pruned"
        upload(endpoint, b"must not write", {"scope": "web:0", "path": "index.html", "web_backup_id": receipt}, failure=True)
        deletable = request(endpoint + "/webdir/backup", {"scope": "web:0"})
        delete_body = {"scope": "web:0", "file": deletable["backup"]["file"], "expected_path": deletable["backup"]["path"]}
        request(endpoint + "/webdir/backups/delete", {**delete_body, "expected_path": str(work / "wrong.zip")}, failure=True)
        assert pathlib.Path(delete_body["expected_path"]).exists(), "stale path deleted an archive"
        request(endpoint + "/webdir/backups/delete", delete_body)
        assert not pathlib.Path(delete_body["expected_path"]).exists()
        assert all(b["file"] != delete_body["file"] for b in request(endpoint + "/webdir/backups?scope=web:0")["backups"])
        assert (root / "index.html").read_text() == "direct update"
        request(endpoint + "/webdir/backups/delete", delete_body, failure=True)
        upload(endpoint, b"must not write", {"scope": "web:0", "path": "index.html", "web_backup_id": deletable["backup_id"]}, failure=True)
        assert (root / "index.html").read_text() == "direct update", "deleted backup receipt allowed a write"
        jar_backups = request(endpoint + "/backups")["backups"]
        assert jar_backups, "JAR history fixture is missing"
        jar_file = jar_backups[0]["file"]
        jar_path = work / ("a" + str(index)) / "backups" / "app" / jar_file
        current_jar = work / ("apps" + str(index)) / "app.jar"
        jar_content, status = current_jar.read_bytes(), request(endpoint)["status"]
        request(endpoint + "/backups/delete", {"file": "../" + jar_file}, failure=True)
        request(endpoint + "/backups/delete", {"file": jar_file})
        assert not jar_path.exists() and current_jar.read_bytes() == jar_content
        assert all(b["file"] != jar_file for b in request(endpoint + "/backups")["backups"])
        assert request(endpoint)["status"].get("pid") == status.get("pid"), "deleting history restarted the service"
        outside = work / ("outside-" + str(index))
        outside.write_text("outside secret")
        (root / "unsafe-link").symlink_to(outside)
        request(endpoint + "/webdir/backup", {"scope": "web:0"}, failure=True)
        upload(endpoint, b"must not write", {"scope": "web:0", "path": "index.html"}, failure=True)
        assert (root / "index.html").read_text() == "direct update", "failed backup allowed overwrite"
        assert outside.read_text() == "outside secret"
        print("  backup/rollback/deletion OK:", "reverse WebSocket" if index == 1 else "forward TCP")


if __name__ == "__main__":
    main()
