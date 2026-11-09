#!/usr/bin/env python3
"""Database CRUD through real Agents, using disposable local MySQL and Redis."""
import json
import os
import pathlib
import pwd
import shutil
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

from e2e_auth import add_auth


def free_port():
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


def main():
    base, node1, node2, workspace = sys.argv[1:]
    root = pathlib.Path(workspace) / "database-fixtures"
    root.mkdir()
    mysql_home = root / "mysql"
    mysql_home.mkdir()
    mysql_socket = root / "mysql.sock"
    mysql_port, redis_port = free_port(), free_port()
    mysqld, mysql, redis_server, redis_cli = [shutil.which(name) for name in ("mysqld", "mysql", "redis-server", "redis-cli")]
    if not all((mysqld, mysql, redis_server, redis_cli)):
        raise SystemExit("MySQL and Redis tools are required for this optional integration test")
    processes, log_handles = [], []

    def request(path, data=None, method=None, failure=False):
        req = urllib.request.Request(base + path, data=json.dumps(data).encode() if data is not None else None,
                                     method=method, headers={"Content-Type": "application/json"})
        add_auth(req)
        try:
            with urllib.request.urlopen(req, timeout=70) as response:
                result = json.load(response)
        except urllib.error.HTTPError as error:
            result = json.loads(error.read())
            if failure:
                assert "error" in result, result
                return result
            raise AssertionError(f"{req.get_method()} {path}: {result}") from error
        assert not failure, f"request unexpectedly succeeded: {req.get_method()} {path}"
        return result

    def sql(statement):
        result = subprocess.run([mysql, "--no-defaults", "--socket=" + str(mysql_socket), "-uroot", "--batch", "--skip-column-names", "--execute", statement],
                                text=True, capture_output=True, timeout=20)
        assert result.returncode == 0, result.stderr
        return result.stdout.strip()

    def redis(database, *args, data=None):
        command = [redis_cli, "--no-auth-warning", "--user", "jarpilot", "--pass", "e2e-db", "-h", "127.0.0.1", "-p", str(redis_port), "-n", str(database), "--raw"]
        if data is not None:
            command.append("-x")
        result = subprocess.run(command + list(args), input=data, capture_output=True, timeout=15)
        assert result.returncode == 0, result.stderr.decode(errors="replace")
        return result.stdout.decode(errors="replace").strip()

    try:
        init = subprocess.run([mysqld, "--no-defaults", "--initialize-insecure", "--datadir=" + str(mysql_home),
                               "--user=" + pwd.getpwuid(os.geteuid()).pw_name, "--log-error=" + str(root / "mysql-init.log")],
                              capture_output=True, timeout=90)
        if init.returncode:
            raise AssertionError("MySQL fixture initialization failed: " + (root / "mysql-init.log").read_text()[-3000:])
        mysql_log = open(root / "mysql-output.log", "wb")
        log_handles.append(mysql_log)
        processes.append(subprocess.Popen([mysqld, "--no-defaults", "--datadir=" + str(mysql_home),
                                           "--user=" + pwd.getpwuid(os.geteuid()).pw_name,
                                           "--socket=" + str(mysql_socket), "--port=" + str(mysql_port), "--bind-address=127.0.0.1",
                                           "--mysqlx=0", "--skip-name-resolve", "--max-connections=20", "--innodb-buffer-pool-size=32M",
                                           "--pid-file=" + str(root / "mysql.pid"), "--log-error=" + str(root / "mysql.log")],
                                          stdout=mysql_log, stderr=subprocess.STDOUT))
        redis_config = root / "redis.conf"
        redis_config.write_text(f'bind 127.0.0.1\nport {redis_port}\nsave ""\nappendonly no\ndir {root}\nuser default off\nuser jarpilot on >e2e-db ~* +@all\n')
        redis_config.chmod(0o600)
        redis_log = open(root / "redis.log", "wb")
        log_handles.append(redis_log)
        processes.append(subprocess.Popen([redis_server, str(redis_config)], stdout=redis_log, stderr=subprocess.STDOUT))
        for _ in range(100):
            try:
                if mysql_socket.exists() and sql("SELECT 1") == "1" and redis(0, "PING") == "PONG":
                    break
            except (AssertionError, subprocess.TimeoutExpired):
                pass
            if any(process.poll() is not None for process in processes):
                raise AssertionError("Disposable database exited: " + (root / "mysql.log").read_text()[-2000:])
            time.sleep(0.2)
        else:
            raise AssertionError("Disposable databases did not become ready")
        sql("""
CREATE DATABASE jp_crud_e2e CHARACTER SET utf8mb4;
CREATE USER 'jarpilot'@'127.0.0.1' IDENTIFIED BY 'e2e-db';
GRANT SELECT, INSERT, UPDATE, DELETE, SHOW VIEW ON jp_crud_e2e.* TO 'jarpilot'@'127.0.0.1';
USE jp_crud_e2e;
CREATE TABLE items (id BIGINT UNSIGNED PRIMARY KEY, code VARCHAR(80) NOT NULL DEFAULT 'default', note VARCHAR(255) NULL,
  amount DECIMAL(30,8) NOT NULL DEFAULT 0, happened DATETIME(6) NULL,
  computed_len INT GENERATED ALWAYS AS (CHAR_LENGTH(code)) STORED) ENGINE=InnoDB;
CREATE TABLE compound (tenant VARCHAR(30), id BIGINT, note VARCHAR(50), PRIMARY KEY(tenant,id)) ENGINE=InnoDB;
CREATE TABLE no_pk (label VARCHAR(30)) ENGINE=InnoDB;
INSERT INTO no_pk VALUES ('read only');
CREATE TABLE legacy (id INT PRIMARY KEY, note VARCHAR(30)) ENGINE=MyISAM;
CREATE TABLE binary_rows (id INT PRIMARY KEY, payload BLOB) ENGINE=InnoDB;
INSERT INTO binary_rows VALUES (1, X'00FF');
CREATE VIEW item_view AS SELECT id,code FROM items;
CREATE TABLE `odd``table` (id INT PRIMARY KEY, note VARCHAR(80)) ENGINE=InnoDB;
""")
        assert all(node.get("db_data") and node.get("sql_batch") for node in request("/api/nodes") if node["id"] in (node1, node2)), "missing Agent database capability"
        for index, node in enumerate((node1, node2), 1):
            endpoint = "/api/nodes/" + node + "/db"
            configs = {
                "sql": {"name": "sql", "type": "mysql", "host": "127.0.0.1", "port": mysql_port,
                        "user": "jarpilot", "password": "e2e-db", "password_set": True, "db_name": "jp_crud_e2e", "create_only": True},
                "cache": {"name": "cache", "type": "redis", "host": "127.0.0.1", "port": redis_port,
                          "user": "jarpilot", "password": "e2e-db", "password_set": True, "db_name": str(index), "create_only": True},
            }
            for config in configs.values():
                request(endpoint, config)
            connections = {conn["name"]: conn for conn in request(endpoint)["conns"]}
            assert all(conn["revision"] and not conn.get("password") for conn in connections.values())

            # Temporary TCP proxies use the saved target and independent random
            # ports; stopping one must leave the other usable.
            proxy_path = "/api/db-proxy"
            cache_proxy = request(proxy_path, {"node_id": node, "connection": "cache", "allowed": ["127.0.0.1"]})
            sql_proxy = request(proxy_path, {"node_id": node, "connection": "sql", "allowed": ["127.0.0.1"]})
            assert cache_proxy["port"] != sql_proxy["port"]
            assert len(request(proxy_path)["proxies"]) == 2
            proxied_redis = subprocess.run([redis_cli, "--no-auth-warning", "--user", "jarpilot", "--pass", "e2e-db",
                                           "-h", "127.0.0.1", "-p", str(cache_proxy["port"]), "PING"],
                                          text=True, capture_output=True, timeout=20)
            assert proxied_redis.returncode == 0 and "PONG" in proxied_redis.stdout, proxied_redis.stderr
            request(proxy_path + "?id=" + cache_proxy["id"], method="DELETE")
            assert len(request(proxy_path)["proxies"]) == 1
            reopened = request(proxy_path, {"node_id": node, "connection": "cache", "allowed": ["127.0.0.1"]})
            assert reopened["port"] != cache_proxy["port"]
            request(proxy_path + "?id=" + reopened["id"], method="DELETE")
            request(proxy_path + "?id=" + sql_proxy["id"], method="DELETE")

            def read(name, op, failure=False, **fields):
                params = {"op": op, "expected": connections[name]["revision"], **fields}
                return request(endpoint + "/" + name + "/data?" + urllib.parse.urlencode(params), failure=failure)

            def write(name, op, failure=False, **fields):
                return request(endpoint + "/" + name + "/data", {"op": op, "expected": connections[name]["revision"], **fields}, failure=failure)

            def row(table, column, value):
                rows = read("sql", "rows", table=table, filter_column=column, filter_op="eq", filter_value=value)["rows"]
                assert len(rows) == 1, rows
                return rows[0]

            batch_id = 100000 + index
            batch_base = {"expected": connections["sql"]["revision"], "batch": True}
            failed_batch = request(endpoint + "/sql/query", {**batch_base, "query":
                f"INSERT INTO items(id,code) VALUES({batch_id},'first'); INSERT INTO items(id,code) VALUES({batch_id},'duplicate')"}, failure=True)
            assert "第 2 条" in failed_batch["error"] and "前 1 条已回滚" in failed_batch["error"] and not read("sql", "rows", table="items", filter_column="id", filter_value=str(batch_id))["rows"], "failed batch changed InnoDB data"
            rejected_ddl = request(endpoint + "/sql/query", {**batch_base, "query":
                f"INSERT INTO items(id,code) VALUES({batch_id},'first'); CREATE TABLE forbidden(id INT)"}, failure=True)
            assert "不支持批量事务" in rejected_ddl["error"] and not read("sql", "rows", table="items", filter_column="id", filter_value=str(batch_id))["rows"], "batch DDL was not rejected before execution"
            committed_batch = request(endpoint + "/sql/query", {**batch_base, "query":
                f"INSERT INTO items(id,code) VALUES({batch_id},'committed'); SELECT code FROM items WHERE id={batch_id}"})
            assert len(committed_batch["results"]) == 2 and committed_batch["results"][1]["rows"] == [["committed"]], "batch results or commit missing"
            request(endpoint + "/sql/query", {"query": f"DELETE FROM items WHERE id={batch_id}", "expected": connections["sql"]["revision"]})

            assert request(endpoint + "/cache/ping", {"expected": connections["cache"]["revision"]})["ok"], "Redis ACL authentication failed"
            tables = read("sql", "tables")["tables"]
            assert {"items", "compound", "item_view", "odd`table"}.issubset({table["name"] for table in tables})
            schema = read("sql", "schema", table="items")
            assert schema["primary_key"] == ["id"]
            assert next(col for col in schema["columns"] if col["name"] == "computed_len")["generated"]
            for table in ("no_pk", "item_view", "legacy"):
                assert read("sql", "schema", table=table)["read_only_reason"], table
                write("sql", "insert", table=table, values={"id": "1"}, failure=True)
            assert not read("sql", "rows", table="binary_rows")["rows"][0].get("row_token"), "binary row was editable"
            large_id = str(9007199254740993 + index * 10)
            label = f"node-{index} 'quoted' 世界"
            write("sql", "insert", table="items", values={"id": large_id, "code": label, "note": None, "amount": "12345678901234567890.12345678", "happened": "2026-10-12 12:34:56.123456"})
            original = row("items", "id", large_id)
            assert original["values"]["id"] == large_id and original["values"]["note"] is None
            assert original["values"]["amount"] == "12345678901234567890.12345678", "decimal precision was lost"
            write("sql", "update", table="items", values={"note": ""}, row_token=original["row_token"])
            assert row("items", "id", large_id)["values"]["note"] == "", "empty string became NULL"
            write("sql", "delete", table="items", row_token=original["row_token"], failure=True)
            stale = row("items", "id", large_id)
            sql(f"UPDATE jp_crud_e2e.items SET note='external' WHERE id={large_id}")
            write("sql", "update", table="items", values={"note": "wrong"}, row_token=stale["row_token"], failure=True)
            assert row("items", "id", large_id)["values"]["note"] == "external", "concurrent change was overwritten"
            fresh = row("items", "id", large_id)
            write("sql", "update", table="items", values={"note": "x" * 300}, row_token=fresh["row_token"], failure=True)
            assert row("items", "id", large_id)["values"]["note"] == "external", "failed strict write changed row"
            fresh = row("items", "id", large_id)
            write("sql", "update", table="items", values={"id": "1"}, row_token=fresh["row_token"], failure=True)
            for offset in (1, 2):
                write("sql", "insert", table="items", values={"id": str(int(large_id) + offset), "code": label})
            assert read("sql", "rows", table="items", filter_column="", filter_op="eq", filter_value="")["rows"], "default unfiltered paging failed"
            page = read("sql", "rows", table="items", filter_column="code", filter_value=label, filter_op="eq", limit=1, sort_column="id")
            assert page["has_more"] and len(page["rows"]) == 1
            next_page = read("sql", "rows", table="items", filter_column="code", filter_value=label, filter_op="eq", limit=1,
                             sort_column="id", offset=page.get("next_offset", 1))
            assert next_page["rows"][0]["values"]["id"] != page["rows"][0]["values"]["id"], "pagination repeated first row"
            assert len(read("sql", "rows", table="items", filter_column="code", filter_value="'quoted'", filter_op="contains")["rows"]) >= 3
            read("sql", "rows", table="items; DROP TABLE items", failure=True)
            read("sql", "rows", table="items", sort_column="id;DELETE", failure=True)
            assert read("sql", "rows", table="items", filter_column="code", filter_op="eq", filter_value="' OR 1=1 --")["rows"] == []
            write("sql", "insert", table="compound", values={"tenant": str(index), "id": "1", "note": "before"})
            compound = row("compound", "tenant", str(index))
            write("sql", "update", table="compound", values={"note": "after"}, row_token=compound["row_token"])
            assert row("compound", "tenant", str(index))["values"]["note"] == "after"
            write("sql", "insert", table="odd`table", values={"id": str(index), "note": "quoted table"})
            odd = row("odd`table", "id", str(index))
            write("sql", "delete", table="odd`table", row_token=odd["row_token"])
            fresh = row("items", "id", large_id)
            write("sql", "delete", table="items", row_token=fresh["row_token"])
            assert read("sql", "rows", table="items", filter_column="id", filter_value=large_id, filter_op="eq")["rows"] == []

            key = f"node-{index} 'quoted' 世界"
            write("cache", "set", key=key, key_type="string", value="hello\n世界", ttl=60)
            snapshot = read("cache", "get", key=key)
            assert snapshot["value"] == "hello\n世界" and snapshot["key_type"] == "string" and 0 < snapshot["ttl"] <= 60
            write("cache", "set", key=key, key_type="string", value="overwrite", failure=True)
            write("cache", "set", key=key, key_type="string", value="", row_token=snapshot["row_token"])
            snapshot = read("cache", "get", key=key)
            assert snapshot["value"] == "" and 0 < snapshot["ttl"] <= 60, "replacement lost value/TTL"
            write("cache", "expire", key=key, ttl=-1, row_token=snapshot["row_token"])
            assert read("cache", "get", key=key)["ttl"] == -1
            snapshot = read("cache", "get", key=key)
            assert redis(index, "SET", key, "external") == "OK"
            write("cache", "set", key=key, key_type="string", value="bad", row_token=snapshot["row_token"], failure=True)
            assert read("cache", "get", key=key)["value"] == "external", "stale Redis key was overwritten"
            for key_type, entries in {
                "hash": [{"field": "", "value": ""}, {"field": "quoted' field", "value": "中文"}],
                "list": [{"value": "a"}, {"value": "a"}, {"value": ""}],
                "set": [{"value": "a"}, {"value": ""}],
                "zset": [{"value": "a", "score": "1.5"}, {"value": "", "score": "-2"}],
            }.items():
                collection = "collection:" + key_type
                write("cache", "set", key=collection, key_type=key_type, entries=entries)
                snapshot = read("cache", "get", key=collection)
                assert snapshot["key_type"] == key_type and not snapshot["truncated"] and len(snapshot["entries"]) == len(entries)
                if key_type == "hash":
                    assert any(entry.get("field") == "" and entry["value"] == "" for entry in snapshot["entries"]), "empty hash field was lost on the wire"
                write("cache", "set", key=collection, key_type=key_type, entries=snapshot["entries"], row_token=snapshot["row_token"])
                snapshot = read("cache", "get", key=collection)
                write("cache", "delete", key=collection, row_token=snapshot["row_token"])
                assert not read("cache", "get", key=collection)["exists"]
            write("cache", "set", key="", key_type="string", value="empty-key")
            empty_key = read("cache", "get", key="")
            assert empty_key["value"] == "empty-key"
            write("cache", "delete", key="", row_token=empty_key["row_token"])
            cursor, found = "0", set()
            for _ in range(100):
                scanned = read("cache", "scan", cursor=cursor, pattern="node-*", limit=20)
                found.update(item["key"] for item in scanned["keys"])
                cursor = scanned["cursor"]
                if cursor == "0":
                    break
            assert key in found and cursor == "0", "SCAN did not find key"
            redis(index, "SET", "binary", data=b"\xff\x00")
            assert not read("cache", "get", key="binary").get("row_token"), "binary Redis value was editable"
            redis(index, "RPUSH", "large-list", *[str(i) for i in range(201)])
            too_large = read("cache", "get", key="large-list")
            assert too_large["truncated"] and not too_large.get("row_token"), "truncated collection was editable"
            snapshot = read("cache", "get", key=key)
            write("cache", "expire", key=key, ttl=0, row_token=snapshot["row_token"], failure=True)
            write("cache", "delete", key=key, row_token=snapshot["row_token"])
            assert not read("cache", "get", key=key)["exists"]

            old_revision = connections["cache"]["revision"]
            request(endpoint, configs["cache"], failure=True)  # create_only prevents replacement.
            edited = {**configs["cache"], "revision": old_revision, "create_only": False, "password": "", "password_set": False}
            request(endpoint, edited)
            read("cache", "scan", failure=True)
            request(endpoint + "/cache/query", {"query": "PING", "expected": old_revision}, failure=True)
            request(endpoint + "/cache?expected=" + old_revision, method="DELETE", failure=True)
            connections = {conn["name"]: conn for conn in request(endpoint)["conns"]}
            assert connections["cache"]["revision"] != old_revision
            assert request(endpoint + "/cache/ping", {"expected": connections["cache"]["revision"]})["ok"]
            for name in configs:
                request(endpoint + "/" + name + "?expected=" + connections[name]["revision"], method="DELETE")
            print("  database CRUD OK:", "reverse WebSocket" if index == 1 else "forward TCP")
        assert all(node["online"] for node in request("/api/nodes") if node["id"] in (node1, node2))
    finally:
        for process in reversed(processes):
            if process.poll() is None:
                process.terminate()
        for process in reversed(processes):
            try:
                process.wait(timeout=15)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait(timeout=5)
        for handle in log_handles:
            handle.close()


if __name__ == "__main__":
    main()
