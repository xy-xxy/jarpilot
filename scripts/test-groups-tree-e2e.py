#!/usr/bin/env python3
"""Grouping, node ordering and lazy trees against the isolated e2e instances."""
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

    def request(path, data=None, failure=False):
        req = urllib.request.Request(base + path, data=json.dumps(data).encode() if data is not None else None,
                                     headers={"Content-Type": "application/json"})
        add_auth(req)
        try:
            with urllib.request.urlopen(req, timeout=30) as response:
                result = json.load(response)
        except urllib.error.HTTPError as error:
            if failure:
                return json.load(error)
            raise AssertionError(error.read().decode()) from error
        assert not failure, "invalid group/tree request succeeded"
        return result

    before = {n["id"]: n for n in request("/api/nodes")}
    assert all(not before[node].get("group_id") for node in [node1, node2])

    def members(group_id):
        return [n["id"] for n in request("/api/nodes") if n.get("group_id", "") == group_id]

    def order(group_id, ids, failure=False):
        return request("/api/node-groups/order", {"group_id": group_id, "node_ids": ids}, failure)

    root_default = members("")
    order("", list(reversed(root_default)))
    assert members("") == list(reversed(root_default)), "root manual order was not applied"
    order("", [])
    assert members("") == root_default, "root default order was not restored"
    group = request("/api/node-groups", {"name": "生产机房"})["group"]
    empty = request("/api/node-groups", {"name": "待分配"})["group"]

    def groups_order():
        return [g["id"] for g in request("/api/node-groups")["groups"]]

    def order_groups(ids, failure=False):
        return request("/api/node-groups/group-order", {"group_ids": ids}, failure)

    manual_groups = list(reversed(groups_order()))
    order_groups(manual_groups)
    assert groups_order() == manual_groups, "manual group order was not applied"
    for invalid in [[group["id"]], [group["id"], group["id"]], [group["id"], "missing-group"]]:
        order_groups(invalid, failure=True)
        assert groups_order() == manual_groups, "invalid group order changed state"
    added = request("/api/node-groups", {"name": "A-new-group"})["group"]
    assert groups_order() == manual_groups + [added["id"]], "new group was not appended"
    request(f'/api/node-groups/{added["id"]}/delete', {})
    assert groups_order() == manual_groups, "deleting another group changed manual order"
    order_groups([])
    default_groups = sorted([group, empty], key=lambda g: (g["name"], g["id"]))
    assert groups_order() == [g["id"] for g in default_groups], "group name order was not restored"
    order_groups(manual_groups)
    request(f"/api/nodes/{node1}/group", {"group_id": group["id"]})
    request(f"/api/nodes/{node2}/group", {"group_id": group["id"]})
    assert all(n.get("group_id") == group["id"] for n in request("/api/nodes") if n["id"] in [node1, node2])
    group_default = members(group["id"])
    manual_order = list(reversed(group_default))
    order(group["id"], manual_order)
    for _ in range(3):
        assert members(group["id"]) == manual_order, "polling lost manual order"
    for invalid in [[node1], [node1, node1], [node1, "missing-node"]]:
        order(group["id"], invalid, failure=True)
        assert members(group["id"]) == manual_order, "invalid order changed existing state"
    request(f'/api/node-groups/{group["id"]}/rename', {"name": "华东生产"})
    assert groups_order() == manual_groups, "renaming group lost its position"
    request("/api/node-groups", {"name": "华东生产"}, failure=True)
    request(f"/api/nodes/{node2}/group", {"group_id": "missing-group"}, failure=True)
    saved = json.loads((work / "sd" / "node_groups.json").read_text())
    assert saved["assignments"][node1] == group["id"] and saved["assignments"][node2] == group["id"]
    assert next(g for g in saved["groups"] if g["id"] == group["id"])["name"] == "华东生产"
    assert saved["orders"][group["id"]] == manual_order, "manual order did not persist through group rename"
    assert saved["group_order"] == manual_groups, "group order was not persisted alongside node order"
    request(f"/api/nodes/{node2}/group", {"group_id": ""})
    order(group["id"], manual_order, failure=True)
    assert members(group["id"]) == [node1] and members("") == [node2], "stale cross-group ordering changed membership"
    request(f"/api/nodes/{node2}/group", {"group_id": group["id"]})
    assert members(group["id"]) == [node1, node2], "moved member was not appended to ordered group"
    order(group["id"], [])
    assert members(group["id"]) == group_default, "group reset did not restore name order"
    order(group["id"], manual_order)
    request(f'/api/node-groups/{group["id"]}/delete', {})
    after = {n["id"]: n for n in request("/api/nodes")}
    assert all(node in after and not after[node].get("group_id") and after[node]["online"] for node in [node1, node2])
    assert request("/api/node-groups")["groups"] == [empty], "empty group was lost"
    order("", list(reversed(root_default)))
    assert members("") == list(reversed(root_default)), "deleted group left invalid ordering metadata"
    order("", [])
    assert isinstance(json.loads((work / "sd" / "nodes.json").read_text()), list), "legacy node state format changed"
    request(f'/api/node-groups/{empty["id"]}/delete', {})
    assert groups_order() == [], "deleted groups remained in ordering metadata"
    order_groups([])

    for index, node in enumerate([node1, node2], 1):
        root = work / ("backup-web-" + str(index))
        (root / "empty-tree-dir").mkdir()
        deep = "tree/a/b/c/d/e/f"
        (root / deep).mkdir(parents=True)
        (root / deep / "deep.txt").write_text("deep content")
        (root / "pages").mkdir()
        for i in range(1003):
            (root / "pages" / (str(i) + ".txt")).write_text(str(i))
        endpoint = f"/api/nodes/{node}/services/app/files?scope=web:0&tree=1"
        tree = request(endpoint)
        assert tree["tree"] and tree["path"] == ""
        entries = {entry["name"]: entry for entry in tree["files"]}
        assert entries["empty-tree-dir"]["is_dir"] and entries["tree"]["is_dir"]
        assert entries["unsafe-link"]["is_link"], "symlink was not marked"
        assert request(endpoint + "&path=empty-tree-dir")["files"] == []
        assert request(endpoint + "&path=" + urllib.parse.quote(deep, safe=""))["files"][0]["name"] == deep + "/deep.txt"
        first = request(endpoint + "&path=pages")
        second = request(endpoint + "&path=pages&offset=" + str(first["next_offset"]))
        assert first["limited"] and not second["limited"]
        names = [entry["name"] for entry in first["files"] + second["files"]]
        assert len(names) == len(set(names)) == 1003, "directory pagination lost/duplicated entries"
        request(endpoint + "&path=..%2Foutside", failure=True)
        request(endpoint + "&path=unsafe-link", failure=True)
        request(endpoint + "&offset=-1", failure=True)
        print("  grouping/tree OK:", "reverse WebSocket" if index == 1 else "forward TCP")


if __name__ == "__main__":
    main()
