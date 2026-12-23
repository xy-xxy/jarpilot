# JarPilot HTTP API reference (for `jarpilot_api`, `jarpilot_upload` and `jarpilot_large_upload`)

Items marked `(unverified)` were not confirmed in code; check the response before relying on them.

## Conventions

- **Base path**: every path below starts with `/api/`. When the server runs with a `base_path`, it prefixes all paths. Send only the path, like `/api/nodes`.
- **Auth**: requests run as the account the MCP token is bound to, with that account's role, operation permissions and visible machines; a read-only token may only GET (and the POST endpoints that only read). Outside MCP, the same `jpmcp_…` token—or a 30-minute, single-path `jpupl_…` ticket minted by `jarpilot_large_upload`—works as `Authorization: Bearer <token>` on upload endpoints (up to 2 GiB, including staged chunked uploads), e.g. `curl -H "Authorization: Bearer <token>" -F "note=..." -F "file=@app.jar" "http://<server>/api/nodes/<id>/services/<name>/jar?restart=1"`.
- **Bodies**: JSON (`Content-Type: application/json`) unless the entry says **multipart**. Ordinary bodies are limited to 4 MiB. Upload endpoints (marked `upload`) stream up to 2 GiB. Many handlers decode with `DisallowUnknownFields`, so send only the listed fields. A body must be one JSON object with nothing after it.
- **Multipart uploads**: send the form fields **before** the `file` part. The server reads fields until it reaches the part named `file`, and ignores everything after it. Each text field is limited to 4096 bytes (`request`: 64 KiB, `license`: 64 KiB). If no `filename` field is sent, the server takes the file part's filename. Several handlers pick the format from the filename extension (`.zip`, `.tar.gz`, `.tgz`, `.gz`, `.rpm`, `.jar`), so pass a correct filename. Chunked ("staged") upload is an alternative; see the appendix.
- **Responses**: JSON. Agent replies are passed through unchanged. Success bodies are often `{"result":"ok"}` (or `created`, `updated`, `installed`, `changed`, `deleted`, `saved`).
- **Errors**: JSON `{"error":"<message>"}`, with messages mostly in Chinese. Status codes:
  - 400: invalid input, or the Agent does not support the feature.
  - 401: not signed in.
  - 403: no permission. Also returned when a child refuses.
  - 404: unknown path or method, or a node, service, or record the caller cannot see. A machine outside the account's scope reports `节点不存在`.
  - 405: wrong method.
  - 409: conflict, busy, outdated Agent, or a cancelled operation (`操作已终止`).
  - 413: body too large.
  - 429: too many logins.
  - 502: the Agent call failed, the node is offline (`节点 "x" 当前离线`), the Agent returned an error, or a child server is unreachable.
  - Some Agent errors come back as 400 instead (existing-service, JDK delete).
- **Node IDs**: local machines have 12 lowercase hex characters (Agent `node_id`). Child-server machines appear in `GET /api/nodes` as `<childID>~<childNodeID>`, where childID is 8 hex characters, and can nest (`a~b~node`). They use exactly the same `/api/nodes/{id}/...` endpoints, and the parent forwards them to the child, which applies its stored account's permissions. Exceptions: `POST /api/nodes/{child~id}/group` → 409, and only endpoints this server itself knows are forwarded.
- **Names in paths**: service names match `^[A-Za-z0-9][A-Za-z0-9_.-]*$`. Escape every path segment with `encodeURIComponent` (the UI does). The server splits the decoded path on `/`, so names containing `/` cannot be addressed. JDK, DB-connection, and role names are path segments too.
- **Service scope** (file APIs): `""` = the service base directory (the JAR's directory or `workdir`). `web` / `web:N` = the Nth entry of `web_dirs`, where `web` means the first. Paths inside a scope are relative. Machine files use absolute paths.
- **Capability flags**: `GET /api/nodes` returns per-machine booleans such as `safe_deploy`, `terminal_stream`, `machine_files`, `containers`, `disk_mount`, `system_packages`, `nacos_install`, `binary_service_install`, `web_backups`, `backup_notes`, `db_data`, `db_data_v2`, `file_download`, and `service_update_times` (services report backend/frontend last-update times). If the needed flag is false, the endpoint answers 400 or 409 with a message to upgrade the Agent.
- **Permissions**: each entry lists `act:` (the operation permission that non-GET requests need; `a|b` means either one), `menu:` (needed for GET), and these flags:
  - `admin-only`: only the super admin may mutate.
  - `upload`: the body may be up to 2 GiB.
  - `mgr`: the handler additionally requires effective role admin or manager.
  - `ops`: admin, manager, or operator.
  - `ops/dev`: ops plus developer.

  Built-in role IDs are `admin` (super admin), `manager`, `operator`, `developer`, and `viewer`. Custom roles have a `base` role. Viewers cannot mutate.
- **Async work**: almost every endpoint is synchronous. The HTTP response is the final result, even for long deployments (some calls wait up to tens of minutes). Progress, and cancellation where it is allowed, go through the operation tracker (see [Operations](#operations)). Only a few flows have their own status endpoint:
  - Server upgrade and child-server upgrade.
  - Agent upgrade: the `agent_upgrading` flag in `/api/nodes`.
  - Machine reboot: `GET reboot`.
  - Terminal commands: `terminal/output`.
  - System package installation: `system-packages/output`.
- **Not available through MCP** (browser plumbing and HTML proxies):
  - Sign-in and crypto: `/login`, `/api/login`, `/api/logout`, `/api/crypto/key`.
  - Static and agent channels: `/assets/*`, `/ws/agent`, `/api/files/{id}` (Agent token only).
  - Proxies and consoles: `/api/db-proxy`, `/api/nodes/{id}/web-proxy[/close]`, `/api/nodes/{id}/services/{name}/console[/**]` (middleware console), `/api/nodes/{id}/nginx/console` (Crest console).
  - Refused for every MCP token even when the account may (browser only): MCP's own settings `/api/mcp*`; account, password and role changes (non-GET `/api/users*`, `/api/roles*`); `/api/server/backup` and `/api/server/restore`.
  - Refused for read-only tokens in addition: everything under `/api/nodes/{id}/machine-files` (list, read, download). Their only POSTs are `services/{name}/files/read` and `nginx/read` with a local path.

---

## Identity

`GET /api/me`: the current account.
- Response `{role, role_id, username, csrf, all_nodes:"true"|"false", role_name?, menus:"a,b", actions:"x,y"}`. All values are strings, and `menus`/`actions` are comma-joined.

## Machines (nodes)

`GET /api/nodes`: the visible machines, local and child.
- Response: an array of NodeView: `{id, name, label?, group_id, os, arch, version, data_dir, ip?, online, last_seen, services:[ServiceStatus], latency_ms?, reboot_allowed?, agent_upgrading?, …capability flags…}`.
- Child machines also carry `child:{id, name, path:[names], group?, server_online, owner_version?}` and `group_id:""`.

`DELETE /api/nodes/{id}`: remove a machine record. Fails if the machine is online.
- Response `{result:"ok"}`. act machine.remove.

`POST /api/nodes/{id}/label`: set the display label.
- Body `{label:string}` (empty clears it). Response `{result:"ok"}`. act machine.add.

`POST /api/nodes/{id}/group`: move the machine to a group. See [Groups](#machine-groups-and-order).

`GET /api/nodes/{id}/sysinfo`: live machine information.
- Response `{hostname, os, arch, os_name?, os_version?, kernel_version?, num_cpu, cpu_percent, load?, mem_total, mem_used, swap_*?, disk_path, disk_total, disk_used, physical_disks?, mounts?, disk_io?, network_io?, tcp?, uptime_sec, agent_ver, time_ms?, clock_offset_ms?}`. menu monitoring.

`GET /api/machines/sysinfo`: live information of every online machine the account may view, child machines included, in one request (0.68.5+). Use it instead of one `sysinfo` request per machine. Takes 1 to 2 seconds, at most about 9. menu monitoring.
- Response `{machines:{"<nodeID>":{hostname?, os?, arch?, os_name?, os_version?, kernel_version?, os_bits?, num_cpu?, cpu_percent, load?:[1m,5m,15m], mem_total?, mem_used?, swap_*?, commit_*?, disk_path?, disk_total?, disk_used?, mounts?, uptime_sec, clock_offset_ms?, error?}}, sampled_at:"YYYY-MM-DD HH:MM:SS"}`. `cpu_percent` and `uptime_sec` are −1 when unknown.
- Offline machines are left out. A machine that did not answer has `error` (Chinese text) and no readings; the response is still 200.
- Per-core CPU, physical disks, disk I/O, network and TCP are only in `GET /api/nodes/{id}/sysinfo`.
- The query parameters `wait_ms` and `via` are for controllers asking each other; leave them out.

`GET /api/nodes/{id}/export`: all service definitions on the machine.
- Response `{specs:[ServiceSpec], node}`, sent with `Content-Disposition: attachment; filename=jarpilot-services.json`. The UI imports by sending `PUT services/{name}` for each spec.

## Services

`GET /api/nodes/{id}/services`: live service list from the Agent.
- Response: an array of ServiceStatus `{name, kind?, nacos_major?, label?, state:"stopped|starting|running|backoff|failed", pid?, started_at?, uptime_sec, restarts, healthy?, last_error?, auto_start, jar, web_dirs?, frontend_only?, web_dir_notes?, health_target?, mem_rss?, cpu_percent?, backend_updated_at?, frontend_updated_at?, web_updated_at?:{"<web_dir>":ms}, container?:{runtime, image, id?, ports?, network?}}`.
- `backend_updated_at` is the last modification time (Unix milliseconds) of the JAR, of a container service's saved definition, or of an executable/start script given by an absolute path (or a path relative to an absolute `workdir`; commands found on `PATH` have none). `frontend_updated_at` is the newest modification time found in any `web_dirs` entry (files and subdirectories, links not followed, at most 20000 entries per directory, cached up to 60 s unless the files are changed through JarPilot); `web_updated_at` gives it per existing directory, keyed by the path as configured. Missing or unknown times are left out. Present when the machine's `service_update_times` flag is true.

`GET /api/nodes/{id}/services/{name}`: definition and status.
- Response `{spec:ServiceSpec, status:ServiceStatus}`.

`POST /api/nodes/{id}/services`: create a service definition. Strict: rejects a duplicate name or JAR path.
- Body: ServiceSpec (see appendix). `depends_on` needs the Agent's `start_dependencies` capability; `web_dir_notes` needs `web_dir_notes`.
- Response `{result:"created"}`. act service.add.

`PUT /api/nodes/{id}/services/{name}`: create or replace the definition (upsert). The name comes from the URL.
- Body: ServiceSpec. Response `{result:"created"|"updated"}`. act service.edit.
- A running process keeps its old settings until it restarts.

`GET /api/nodes/{id}/services/{name}/remove-plan`: the files that could be deleted along with the service.
- Response `{items:[{id, label, path, files?, bytes?, partial?, data?, blocked?}], revision}`.

`DELETE /api/nodes/{id}/services/{name}`: remove the service. Without a query only the definition is removed. Waits up to 12 minutes.
- Query: `items=id1,id2` (ids from remove-plan) and `revision=<plan revision>`, to delete those files too. Needs the `remove_files` capability.
- Response `{result:"ok"}` or `{result:"ok", removed:[…], failed:[…]}`.
- 409 if another machine has a remote-frontend link to this service's web directory. act service.edit.

`POST /api/nodes/{id}/services/{name}/start` | `/stop` | `/restart`: control the service. No body.
- Start and restart also start the service's `depends_on` services first.
- Response `{result:"ok"}`. Timeout 10 minutes, 12 for stop. act service.control.

`POST /api/nodes/{id}/jar-preflight`: check JAR/Java compatibility for a spec whose `jar` already exists on the machine.
- Body: ServiceSpec.
- Response `{checked, compatible, required_java?, selected_java?, class?, java_path?, warning?}`. act service.jar.

## Deployment by service kind

### JAR service

The UI creates a JAR service in steps:
1. `POST /api/nodes/{id}/services` with a spec (`jar` = absolute target path).
2. Optional: config files through `POST …/file`.
3. `POST …/services/{name}/jar?restart=0|1` with the JAR.
4. Or, without an upload, `POST …/start`.

`POST /api/nodes/{id}/services/{name}/jar`: upload a new JAR. **multipart**, upload. Needs `safe_deploy`.
- Query: `restart=1` restarts after replacing; `verify=1` waits for the health check and rolls back automatically on failure (otherwise the call returns once the restart is requested).
- Fields:
  - `note?`: backup note, at most 500 characters.
  - `targets?`: comma-separated extra **local** node IDs that have a service of the same name. They are deployed in order and stop at the first failure. Every target must be in the same node group as `{id}` (`group_id` in `/api/nodes`); an ungrouped (`group_id:""`) machine cannot take `targets`. Otherwise 400 and nothing is deployed. Child machines are refused (not local, so not `safe_deploy` here).
  - `file` (the .jar).
- Response `{results:[{node, node_name, ok, error?, skipped?, backup?, restarted?, restart_requested?, verified?}], cancelled}`. Always records a release (see [Releases](#releases)).
- act service.jar. Cancellable between machines and while the file transfers.

### Tomcat

`POST /api/nodes/{id}/tomcat`: register an existing Tomcat as a managed service.
- Body `{name*, home*:CATALINA_HOME, java_home?, port?:int (health TCP port, default 8080), jvm_opts?:string (→ CATALINA_OPTS), auto_start?:bool}`.
- Creates a spec with exec `catalina.sh|bat run` and web_dirs `[home/webapps]`. Start it afterwards with `…/start`.
- Response `{result:"created"}`. act service.add.tomcat.

`POST /api/nodes/{id}/tomcat/install`: deploy the official Apache Tomcat binary package. **multipart**, upload. Needs `tomcat_install`.
- Fields: `name*`, `port*` (HTTP connector, 1–65535), `java_home?`, `jvm_opts?` (→ CATALINA_OPTS), `remove_samples?` ("1": remove docs, examples, manager, host-manager), `auto_start?` ("1"), `start?` ("1"), `file*` (`.zip`, `.tar.gz` or `.tgz`, at most 512 MB).
- Installs to `apps/<name>/tomcat` on the Agent, sets the first HTTP/1.1 connector's port and the shutdown port to -1 in `conf/server.xml`, and registers `catalina run` with web_dirs `[home/webapps]` and a TCP health check on the port.
- Response `{result:"installed", path, name, port, removed_samples:[…], started, start_error?}`. act service.add.tomcat.

### Nacos

`POST /api/nodes/{id}/nacos`: install the official Nacos package. **multipart**, upload. Needs `nacos_install`.
- Fields:
  - Required: `name*`, `major*` (2|3), `port*` (1–65535), `memory_mb*` (512–32768).
  - Install options: `java_home?`; `auto_start?` and `start?` ("1"/"0").
  - Auth (`auth_configured` = "1" means the auth fields below apply): `auth_configured?`, `auth_enabled?`, `token_secret?`, `identity_key?`, `identity_value?`.
  - Mode (needs `nacos_mode`): `mode?` (standalone|cluster); `members?` (whitespace-separated IP:port list).
  - External DB (needs `nacos_database`): `db_type?` (mysql|postgresql|oracle|sqlserver|dm), `db_host`, `db_port`, `db_name`, `db_user`, `db_password`, `db_url?` (full JDBC URL replaces host, port, and name).
  - `file` (zip or tar.gz, at most 1 GB).
- Response `{result:"installed", path, name, started, start_error?}`. act service.add.nacos.

`POST /api/nodes/{id}/nacos/database`: test a datasource before deploying (only `op:"test"`). Body: as below. act service.add.nacos.

`POST /api/nodes/{id}/services/{name}/nacos/database`: read or change a Nacos service's datasource. Needs `nacos_database`. Timeout 3 minutes.
- Body `{op:"get"|"test"|"set"|"init", db:{type, host?, port?, name?, user?, password?, keep_password?, url?}, revision?, force?}`.
- `set` and `init` need `revision` from `get`. `force` saves even if a driver or plugin is missing.
- `get`/`set` response `{db, password_set, mode?, revision, read_only?, missing?}`.
- `test`/`init` response `{ok, error?, version?, latency_ms?, tables?:"ready|none|partial", script?, created?, missing?}`.
- act service.file, menu files.

`POST /api/nodes/{id}/services/{name}/nacos`: Nacos admin operations (namespaces and configs). Needs `nacos_manage`. Timeout 60 s.
- Body `{op, major, port, username, password, new_password?, namespace_id?, namespace_name?, namespace_desc?, group?, data_id?, content?, config_type?, expected_md5?, page_no?, page_size?}`.
- `op`: `admin_init` (sets the first admin password: `new_password`, 12–128 characters; no username or password needed), `namespaces`, `namespace_create`, `namespace_update`, `namespace_delete`, `configs`, `config_get`, `config_publish`, `config_delete`.
- Every op except `admin_init` needs the Nacos `username` and `password`. `expected_md5` guards publish and delete.
- Responses: `namespaces` → `{namespaces:[…]}`; `configs` and `config_get` → Nacos data; others → `{result:"ok"}`.
- act service.edit.
- After uploading driver or plugin JARs to `plugins/` with `…/file`, start the service.

### Redis / DM CDM (cache) and MinIO / RustFS (storage)

`POST /api/nodes/{id}/binary-service`: install one executable or package as a managed service. **multipart**, upload. Needs `binary_service_install`.
- Fields:
  - Required: `name*`, `kind*` (redis|cdm|minio|rustfs), `port*`.
  - `console_port`: required for minio/rustfs and must differ from `port`.
  - `bind?`, `data_dir?`.
  - `username?`, `password?`: an empty value generates credentials.
  - `license?`: base64 of `cdm_server.key`, at most 32 KB, cdm only.
  - `auto_start?` and `start?` ("1"/"0").
  - `file` (at most 1 GB).
- Packages (`.rpm`, `.zip`, `.tar.gz`, `.tgz`) and cdm need `binary_packages`. cdm is Linux only.
- Response `{result:"installed", name, kind, path, data_dir, started, password, username?, start_error?}`.
- act service.add.cache (redis/cdm) or service.add.storage (minio/rustfs).

### Containers (Docker/Podman)

`GET /api/nodes/{id}/containers[?image=ref]`: runtime information. Needs `containers`. The handler requires a container-deploy right.
- Response `{available, reason?, runtime?, version?, os?, arch?, images:[{image?, image_id, size?}], networks:[], containers:[{name, orphan?}], detail?:{image, image_id, size?, arch?, ports:[], volumes:[]}}`.

`POST /api/nodes/{id}/containers`: deploy a container service. Image import or pull can take up to 70 minutes.
- JSON body `{source:{type:"local"|"pull"|"path", path?, username?, password?}, fields:{spec:ServiceSpec (needs name and container.image; kind is forced to "container"), start:bool, replace?:bool}}`.
  - `local` uses an image already on the machine.
  - `pull` pulls from a registry; the credentials are used once and not kept.
  - `path` uses an image archive at an absolute path on the machine.
  - `replace` reuses a container left behind by a removed service.
- Or **multipart** with an archive: field `request` = `{"fields":{…}}`, then `file` (docker save .tar or .tar.gz, at most 2 GB).
- Response `{result:"installed", name, image, image_id, path, started, warnings:[], start_error?}`. act service.add.container, upload.

`POST /api/nodes/{id}/services/{name}/container`: change the image, or go back to an earlier one.
- JSON `{source:{type:"local"|"pull"|"path"|"history", …}, fields:{image?, history_id?}}`. `history` needs `history_id` = an `image_id` from `spec.container.history`.
- Or **multipart** `request={"fields":{"image":…}}` + `file`.
- Response `{result:"ok", image, image_id, started}`. act service.jar, upload.

### Existing services (adopt or register)

`GET /api/nodes/{id}/existing-service/processes`: Java, Nacos, Redis, Tomcat, and similar processes on the machine. Needs `existing_services`.
- Response `[{pid, name, jar?, kind?}]`. ops/dev.

`POST /api/nodes/{id}/existing-service/inspect`: inspect a process before adopting it.
- Body `{pid}`. Response `{pid, identity, kind, executable?, workdir, exec?, args, jvm_opts, jar, …}`.
- act service.add.existing.

`POST /api/nodes/{id}/existing-service`: register a service; with `pid`, adopt the running process without restarting it.
- Body `{spec:ServiceSpec, pid?:int, identity?:string (from inspect), redis_no_config?:bool}`.
- Response `{result:"created", adopted:bool}`. act service.add.existing.

## Files of a service

`GET /api/nodes/{id}/services/{name}/files`: list files.
- Query `scope?`, `tree=1`, `path?` (relative directory), `offset?`.
- With `tree=1`: one level, up to 1000 entries → `{files:[FileInfo], tree:true, path, limited, limit, offset, next_offset}`.
- Without it → `{files:[FileInfo]}`.
- FileInfo `{name, size, mod_time, is_dir?, is_link?, is_regular?, editable}`. menu files.

`POST …/services/{name}/files/read`: read a text file of at most 1 MB.
- Body `{path, scope?}`. Response `{path, content}`. act service.file.

`POST …/files/write`: overwrite a text file. The old file is kept as a backup.
- Body `{path, content, scope?}`. Response `{result:"ok", backed_up}`. act service.file.

`POST …/files/rename`: rename a file. Body `{path, new_name, scope?}`. Response `{result:"ok"}`.

`POST …/files/mkdir`: create a folder in the service base directory only. Body `{path}` (relative; the parent must exist). Response `{result:"ok", path}`.

`POST …/files/move`: move a regular file within the base directory.
- Body `{path, destination}` (an existing folder, relative; `""` = root). Will not overwrite, and will not move the running JAR.
- Response `{result:"ok", path}`.

`POST …/files/delete`: delete one file. Body `{path, scope?}`. Will not delete the JAR in use. Response `{result:"ok"}`.

`GET …/files/download?path=&scope=`: download a file. See [Downloads](#downloads). ops/dev, menu files.

`POST /api/nodes/{id}/services/{name}/file`: push any file. **multipart**, upload. act service.file.
- Fields:
  - `path?`: target path; relative paths go under the scope; defaults to the filename.
  - `scope?`: `""`, `web`, or `web:N`.
  - `extract?="1"`: the file is a zip; extract it into `path` (a sub-folder, may be empty).
  - `web_backup_id?`: from `webdir/backup`; web scope only.
  - `sync_directory?="1"`: replace the whole web root with the zip tree. Needs a web scope, `extract=1`, an empty `path`, and `web_backup_id`.
  - `note?`: web uploads only.
  - `file`.
- Response `{result:"ok", path, backed_up}`; with extract `{result:"ok", extracted, path}`.

**Frontend (web_dirs) release flow used by the UI:**
1. `POST webdir/backup {scope}` returns `backup_id`.
2. Upload each file through `POST …/file` with `path=<rel>`, `scope=web:N`, and `web_backup_id`. Or upload one zip with `extract=1`, `sync_directory=1`, `path=""`.

`POST …/services/{name}/webdir/backup`: snapshot a web root as a zip before a release. Needs `web_backups`.
- Body `{scope:"web"|"web:N", note?}`.
- Response `{backup_id, backup:{path,…}|null, skipped, reason?, path}`. act service.backup.

`GET …/services/{name}/webdir/backups?scope=web:N`: list web-root backups.
- Response `{path:<web root>, backups:[{file, size, mod_time, note?}]}`. menu files.

`POST …/webdir/rollback`: restore a web-root backup. Needs `web_rollback`. Timeout 15 minutes.
- Body `{scope, file:"YYYYMMDD-HHMMSS.NNNNNNNNN-<16hex>.zip", expected_path:<web root from list>, note?}`. act service.backup.

`POST …/webdir/backups/delete`: delete a web-root backup. Body `{scope, file, expected_path?}`. Needs `backup_delete`. act service.backup.

`POST …/webdir/backups/note`: set a backup note. Body `{scope, file, expected_path*, note}`. act service.backup.

`POST …/webdir/rename`: rename a whole web root. The spec and old backups follow the new name.
- Body `{scope, new_name}`. Response `{result:"ok", from, to}`. act service.file.

`GET …/services/{name}/remote-web`: frontend directories on other machines linked to this service.
- Response `{links:[{id, source_node, source_service, target_node, target_service, scope, path, managed?}]}`.

`POST …/services/{name}/remote-web`: link a frontend directory on another machine.
- Body `{target_node, target_service?, scope?, path?}`.
  - With `target_service`: link that service's `scope` (web or web:N).
  - Without it: `path` = an absolute directory; a frontend-only service `jp-web-<hash>` is registered there (needs `frontend_only` on the target).
  - For a child machine, the target must be in the same child.
- Response: the link object. act service.file.

`DELETE …/services/{name}/remote-web/{linkId}`: unlink. A managed definition is removed with it; files are never deleted. Response `{result:"ok"}`.

## Releases and backups (JAR)

`GET /api/nodes/{id}/services/{name}/backups`: JAR backups.
- Response `{backups:[{file:"YYYYMMDD-HHMMSS.jar", size, mod_time, note?}]}`. menu files.

`POST …/services/{name}/rollback`: roll back to a JAR backup. Timeout 3 minutes.
- Body `{file?:string (empty = newest), note?}`. Response `{result:"ok", restored}`. act service.backup.

`POST …/services/{name}/backups/delete`: delete a JAR backup. Body `{file}`. Needs `backup_delete`. Response `{result:"ok", file, scope}`. act service.backup.

`POST …/services/{name}/backups/note`: set a backup note. Body `{file, note}` (at most 500 characters). Needs `backup_notes`. Response `{result:"ok", file, note}`.

### Releases

`GET /api/releases`: JAR release history.
- Query `service?`, `n?` (default 100).
- Response `{releases:[{id, time, user?, service, file?, size, sha256, note?, targets:[{node, node_name?, ok, skipped?, backup?, error?}], rollback?:{time, user?, results:[…]}}]}`. menu releases.

`POST /api/releases/{id}/rollback`: roll back one release on every target that has a backup. At most once per release (409 if it was already rolled back).
- Response `{results:[{node, node_name, ok, skipped?, error?}]}`. act release.rollback, and the account also needs menu releases.

## Machine files

These operations act on absolute, clean paths anywhere on the machine. Symlinks in the path are refused. Needs `machine_files`; the handler checks the act machine.files permission even for downloads.

`POST /api/nodes/{id}/machine-files`: all machine-file operations. Body `{op, path, new_name?, destination?, confirm_path?, content?, offset?}`. Timeout 2 minutes.
- `list`: `path` is a directory, paged 200 at a time. `{op:"list", path, offset}` → `{path, files:[FileInfo], next_offset, more}`.
- `read`: UTF-8 text of at most 1 MB → `{path, content}`.
- `write`: an existing regular file, at most 1 MB UTF-8. Body `{content}`. Response `{result:"ok", backup:"<path>.bak"}`.
- `rename`: a file. `{new_name}` → `{result:"ok", path}`.
- `move`: a file. `{destination:<absolute existing directory>}` → `{result:"ok", path}`.
- `mkdir`: `path` is the parent directory. `{new_name}` → `{result:"ok", path}`.
- `rename-dir`: `{new_name}` → `{result:"ok", path}`. Not allowed on a root or top-level directory.
- `delete-dir`: needs `confirm_path` equal to `path`. Recursive.
- `delete`: a file; needs `confirm_path` equal to `path`.

`GET /api/nodes/{id}/machine-files/download?path=<abs file>`: download a file. See [Downloads](#downloads).

`GET /api/nodes/{id}/machine-files/download-folder?path=<abs dir>`: the folder as a zip, `<folder>.zip`. Zipping can take up to 30 minutes.

`POST /api/nodes/{id}/machine-files/upload`: upload a file. **multipart**, upload.
- Fields `path*` (absolute target **file** path, including the filename), `replace?="1"`, `file`.
- act machine.files.

## Terminal

Commands run through the Agent's service account in the Agent data directory. On Linux and macOS they run with `/bin/sh -c` (line-buffered with `stdbuf` when it is available). On Windows they run with `cmd.exe /D /C`. Each command is independent.
- Handler gate: effective role admin or manager **and** act machine.terminal, even for reads.
- Body `{command, timeout_seconds?}` only; unknown fields → 400. `command` must be non-empty valid UTF-8, at most 4096 bytes, with no NUL.

`POST /api/nodes/{id}/terminal/start`: start a streamed command. Needs `terminal_stream`.
- `timeout_seconds`: 1–3600, default 600. The Agent ends the command at the timeout.
- Response `{id:<32 hex>}`.
- At most 16 commands can run per machine.

`GET /api/nodes/{id}/terminal/output/{cmdId}?offset=<int>&wait=<0–20>`: read output from `offset`, waiting up to `wait` seconds for new output. **Both query parameters are required**; a missing value → 400.
- Response `{output, offset, skipped?, done?, exit_code, timed_out?, stopped?, lost?, duration_ms}`.
- Only the account that started the command can read it. A different user, or an id older than timeout + 15 minutes, → 404.

`POST /api/nodes/{id}/terminal/stop/{cmdId}`: interrupt the command. No body. Owner only.
- The first call sends Ctrl+C or SIGINT and kills the command after 2 s. A second call kills it at once.
- Response `{result:"ok"}`.

`POST /api/nodes/{id}/terminal`: run a command and wait for it to end. Needs `terminal_exec` (for Agents without streaming).
- `timeout_seconds`: 1–120, default 30.
- Response `{output, exit_code, timed_out?, truncated? (output cut at 256 KiB), duration_ms}`.

The streamed protocol in detail:
- `offset` is a byte offset into the command's raw output. Start at 0 and always send back the `offset` from the previous reply.
- A reply carries at most 64 KiB. Partial multibyte characters are held back until they are complete (Windows GBK output is decoded to UTF-8).
- The Agent keeps the last 1 MiB of output. If the caller falls behind, `skipped:true` means older output was dropped and `offset` jumped forward.
- The command is finished when `done:true`. That reply carries the last output plus `exit_code` (−1 on timeout or kill), `timed_out`, `stopped`, and `duration_ms`. Before that, `exit_code` is not meaningful.
- `done` is only set on the reply that drains the buffer, so keep reading while `done` is false.
- `lost:true` (with `done:true`) means the Agent no longer knows the command: it restarted, or the command finished more than 5 minutes ago. Treat it as finished with unknown output.
- When output is pending, the Agent waits about 60 ms to collect a burst of lines, then returns. With no new output it waits up to `wait` seconds and then returns `output:""` (not done). Use `wait=0` for an immediate answer.
- Network or 5xx errors can be retried with the same offset (the UI retries 60 times, 2 s apart). 404 or 403 means stop.

## Disks (Linux)

All disk endpoints require `mgr` (even GET), act machine.terminal, and the `disk_mount` capability.

`GET /api/nodes/{id}/disks`: block devices.
- Response `{supported, reason?, volumes:[{name, device, parent?, type, size, model?, fstype?, label?, uuid?, mount_point?, mount_read_only?, used?, available?, persistent?, configured_point?, action?:"mount"|"format"|"persist", actions?:["remount"|"unmount"|"reformat"|"persist"], blocked?}], filesystems?, suggested?}`.
  - `action` retains legacy semantics (`"mount"` or `"format"` for unmounted volumes; `"persist"` for mounted volumes without `/etc/fstab`).
  - `actions` is populated by newer Agents on safely manageable mounted data volumes (never on `/`, `/boot`, `/var`, system mounts, multi-mounted devices, or swap; volumes hosting the running Agent or containing child submounts only offer `"remount"` and optional `"persist"`).
  - `mount_read_only` is `true` when `mountinfo` reports `ro` on the active mount or superblock.

`POST /api/nodes/{id}/disks/dirs`: browse candidate mount points.
- Body `{path}`. Response `{path, usable?, reason?, dirs:[{name, path, usable?, mounted?, reason?}], truncated?}`.

`POST /api/nodes/{id}/disks/mount`: mount, format, persist, remount, unmount, or reformat a volume. Timeout 35 minutes.
- Body `{device, size, uuid?, action, mount_point?, fstype?, confirm?, persistent?}`.
  - `size` and `uuid` must repeat the values from the list.
  - `action` is one of `"mount"`, `"format"`, `"persist"`, `"remount"`, `"unmount"`, `"reformat"` (as advertised by `action` or `actions`).
  - `format` (blank disk) and `reformat` (mounted data disk; unmounts first, wipes all data) need `mount_point`, `fstype` (`"xfs"` or `"ext4"`), and `confirm` = the device name (`volume.name`).
  - `remount` takes `mount_point` (same as current `mount_point` for in-place `mount -o remount,rw`, or a new empty/non-existent directory to unmount and move with automatic rollback on failure) and `persistent` (adds/updates or removes `/etc/fstab`).
  - `unmount` unmounts the volume (`persistent: false` also removes its `/etc/fstab` entry; `persistent: true` keeps it).
  - `persist` takes no `mount_point`.
- Response `{device, mount_point, previous_point?, fstype, uuid, formatted?, unmounted?, persistent?, warning?}`.

## System packages (Linux)

All system-package endpoints require `mgr` (even GET), act machine.terminal, and the `system_packages` capability. Installing packages requires a Linux Agent running as root; installation is irreversible.

`GET /api/nodes/{id}/system-packages`: target Linux environment, package managers, and current/last batch state.
- Response `{supported, reason?, os, arch, machine_arch?, os_name?, os_version?, kernel_version?, package_family?:"rpm"|"deb", managers?:[…], batch?:SystemPkgBatchView}`.
- SystemPkgBatchView: `{batch_id, state:"preflight_ready|installing|succeeded|failed", archive_name, format:"rpm|deb", tool, total_packages, new_packages?:[SystemPkgItem], upgrade_packages?:[SystemPkgItem], core_warnings?:[…], preflight_output?, expires_at?, started_at?, finished_at?, error?, changed_packages?:[SystemPkgItem], executables?:[…], output_offset?}`.

`POST /api/nodes/{id}/system-packages/preflight`: upload an offline package bundle and run an offline dry-run preflight. **multipart**, upload.
- Fields: `filename` (`.tar.gz`, `.tgz`, or `.zip`, before `file`), `file` (archive of `.rpm` or `.deb` packages, at most 2 GiB, no mixed formats). Packages already installed on the host at the same or newer version are skipped automatically; nothing is installed during preflight.
- Response: SystemPkgBatchView (`state:"preflight_ready"`, staged for 30 minutes).

`POST /api/nodes/{id}/system-packages/install`: start asynchronous offline batch installation of a preflighted batch.
- Body `{batch_id*}`. Holds the node's mutation lock until installation finishes.
- Response: SystemPkgBatchView (`state:"installing"`).

`GET /api/nodes/{id}/system-packages/output?batch_id=<id>&offset=<int>&wait=<0–20>`: read streamed installation output from `offset` (default 0), waiting up to `wait` seconds (default 0).
- Response `{batch_id, state, data?, offset, truncated?, done, exit_code, error?, batch?:SystemPkgBatchView}`. `batch` (including `changed_packages` and `executables`) is attached when `done:true`.

`POST /api/nodes/{id}/system-packages/cancel`: discard a staged `preflight_ready` batch and remove its temporary files on the Agent.
- Body `{batch_id?}` (or empty). Fails with 502 if a batch is already `installing`. Response `{result:"ok"}`.

## Machine settings, time, reboot

`GET /api/nodes/{id}/machine-env`: Agent-wide environment variables for managed services. Needs `machine_env`; ops.
- Response `{values:{K:V}, revision}`.

`PUT /api/nodes/{id}/machine-env`: replace them.
- Body `{values:{K:V}, expected:<revision>}`. At most 128 items; names match `[A-Za-z_][A-Za-z0-9_]*`.
- act machine.env.

`GET /api/nodes/{id}/system-time`: the machine's clock. `mgr`; needs `system_time`.
- Response `{utc_ms, local_time, time_zone, offset_minutes}`.

`POST /api/nodes/{id}/system-time`: set the machine's clock and time zone.
- Body `{client_utc_ms:int64, time_zone:IANA, estimated_one_way_ms?}`. The caller must supply the UTC time; the server never substitutes its own clock.
- Response: as GET. act machine.time.

`GET /api/nodes/{id}/reboot`: the reboot plan. Response `{scheduled, reboot_at?, seconds_remaining}`.

`POST /api/nodes/{id}/reboot`: reboot the whole machine in about 1 minute. Body `{}`. `mgr`.
- Needs `reboot_control` and `reboot_allowed` (the switch for that dial endpoint).
- Response **202** with the reboot plan. act machine.reboot.

`POST /api/nodes/{id}/reboot/cancel`: cancel a scheduled reboot. `mgr`.

## JDKs

`GET /api/nodes/{id}/jdks`: installed and registered JDKs.
- Response `{jdks:[{name, path, has_java, external?, mod_time, imported_certs?:[{alias, subject, issuer, sha256, not_before, not_after, imported_at}], cert_error?}]}`. menu jdk.

`POST /api/nodes/{id}/jdks`: install a JDK into `jdk/<name>/`, replacing one with the same name. **multipart**, upload.
- Fields `name*`, `file` (.zip, .tar.gz, or .tgz). act jdk.manage.

`POST /api/nodes/{id}/jdks/register`: register an existing JDK directory. Body `{name, path}`.

`DELETE /api/nodes/{id}/jdks/{name}`: delete an installed JDK.

`DELETE /api/nodes/{id}/jdks/{name}/registration`: unregister an external JDK.

`POST /api/nodes/{id}/jdks/{name}/certs`: import a CA certificate into that JDK's truststore. **multipart**, upload. `mgr`; needs `jdk_cert_import`.
- Fields `alias`, `store_password`, `file` (CRT, at most 1 MiB).

## Reverse proxy (nginx / Crest)

All proxy endpoints: act proxy.manage, menu proxy (developers allowed).

`GET /api/nodes/{id}/nginx`: proxy status and settings.
- Response `{configured, console_configured, config:{type, bin, prefix, conf_dir, conf_file, auto_restart?}, raw:{…stored values…}, bin_ok, conf_ok, file_ok, running, pid, listen, watch_armed, watch_manual_stop, watch_restarts, watch_failures, watch_last_error, watch_retry_in_sec}`.
- `config.auto_restart`: the Agent starts the proxy again when it ended without being stopped here, and after the machine restarted. It acts only while `watch_armed` is true: set by a successful `start`, or when the proxy already runs. `stop` sets `watch_manual_stop` and pauses it until the next `start`.
- `watch_restarts`: automatic starts since the Agent started. `watch_failures` / `watch_last_error`: automatic starts that failed in a row, and why; the next try is in `watch_retry_in_sec` seconds (0 = not waiting).
- The `watch_*` fields need an Agent with `proxy_auto_restart` (0.68.4) in `GET /api/nodes`.

`PUT /api/nodes/{id}/nginx`: save the proxy settings.
- Body `{type:"nginx"|"crest", bin, prefix, conf_dir, conf_file, console_url?, clear_console_url?, auto_restart?}`. `console_url` is Crest only.
- All settings are replaced: leaving out `auto_restart` switches it off. Switching it off does not stop the proxy. Older Agents ignore it; check `config.auto_restart` in the response.

`GET /api/nodes/{id}/nginx/discover`: find running proxy processes. Response `{processes:[…]}`. Timeout 20 s.

`GET /api/nodes/{id}/nginx/files?path=&tree=1&offset=`: list the configuration directory. Paths are relative to `conf_dir`.

`POST …/nginx/read`: read a configuration file. Body `{path}`. Response `{path, content}`.

`POST …/nginx/write`: write a configuration file. Body `{path, content}`. Response `{result:"ok", backed_up}`.

`POST …/nginx/delete`: delete a file. Body `{path}`.

`POST …/nginx/rename-file` and `…/nginx/rename-dir`: rename. Body `{path, new_name}`.

`POST …/nginx/delete-dir`: delete a directory. Body `{path}`.

`GET …/nginx/download?path=`: download a file. See [Downloads](#downloads).

`POST …/nginx/upload`: upload into the proxy directories. **multipart**, upload.
- Fields `path?` (default: the filename), `dest?` (`""` = config directory, `"bin"` = program directory, `"install"` = install a package), `extract?="1"` (zip), `file`.
- With `dest="install"` (needs `nginx_install`): `path` is the absolute install directory, plus `proxy_type="nginx"|"crest"`, `overwrite?="1"`, `auto_restart?="1"`. Response `{result:"installed", …settings…}`, or `{result:"not_empty", path, entries}` when the directory has files and `overwrite` is not set.

`POST …/nginx/exec`: run a proxy command. Body `{op:"test"|"reload"|"start"|"stop"|"status"|"version"}`. Response includes `ok`. Timeout 60 s.
- The proxy runs on when the Agent stops or is upgraded. What it prints goes to a file in its log directory: `console.log` for nginx, `stdio.log` for Crest (Agent 0.68.5+; 0.68.4 used `console.log`, which Crest 1.4.0+ writes and rotates itself).

`GET …/nginx/logs`: list proxy log files. Response `{files:[FileInfo], dir}`.

`GET …/nginx/logs?file=<name>&lines=&encoding=`: tail a log. Response `{lines:[]}`.

`POST …/nginx/logs/clear`: empty a log. Body `{file}`.

## Databases

Connections are stored on the Agent. Types come from the node's `db_types` (`0.68.2+`: `redis`, `mysql`, `mariadb`, `postgresql`, `oracle`, `sqlserver`, `dm`, `sqlite`, `mongodb`, `cache`; older Agents without `db_types` fall back to `redis`, `mysql`, `oracle`, and `dm`).
- `expected` = the connection's `revision` from the list. It guards against concurrent edits; developers must send it on queries.
- Developers may run SQL on SQL connections (`mysql`, `mariadb`, `postgresql`, `oracle`, `sqlserver`, `dm`, `sqlite`), and add, edit, or rename non-`sqlite` connections with a matching `revision`, never Redis or MongoDB commands and never adding, editing, or renaming `sqlite` connections (`403`). Other mutations need `mgr`.
- `cache` (InterSystems Caché, default port 1972) supports connection config, TCP `ping` (`version:"TCP 连通"`), and browser `/api/db-proxy` only, not `/query` or `/data`.
- `sqlite` (`mgr` only to create/update/rename) has no network port (`host:""`, `port:0`, `db_name` = existing local absolute file path on the Agent machine outside the Agent data directory; no UNC paths, `?`/`#`, or `.`/`..` segments; `ATTACH`, `DETACH`, `VACUUM INTO`, and extension loading are blocked; will not auto-create missing files; cannot open `/api/db-proxy`; 32-bit `386` Agents support header-only `ping` without `/query` or `/data`).

`GET /api/nodes/{id}/db`: list connections.
- Response `{conns:[{name, type, host, port, user?, db_name?, revision}]}`. Passwords are blanked. menu database.

`POST /api/nodes/{id}/db`: create or update a connection.
- Body `{name, type, host, port, user?, password?, password_set?:bool, db_name?, revision?, create_only?}`.
  - On update, `password_set:true` replaces the password (empty clears it). Otherwise the stored password is kept.
  - `db_name` means: `redis` database number; `mysql`/`mariadb`/`postgresql`/`sqlserver` database; `oracle` service name or SID; `dm` default schema; `sqlite` existing absolute file path (required); `mongodb` database (defaults to `admin`); `cache` Namespace.
- act database.manage.

`POST /api/nodes/{id}/db/{name}/rename`: rename a connection.
- Body: the full connection with the new `name` and the old `revision`. 409 while a port proxy is open on it.

`DELETE /api/nodes/{id}/db/{name}?expected=`: delete a connection.

`GET /api/nodes/{id}/db/{name}/ping?expected=` (or POST `{expected}`): test the connection. Timeout 30 s.

`POST /api/nodes/{id}/db/{name}/query`: run SQL, a Redis command, or a MongoDB command. act database.query.
- Body `{query* (at most 1 MiB (1048576 bytes); SQL, a Redis command line, or a MongoDB command), expected?, batch?:bool}`. Timeout 60 s; 210 s for batch.
- SQL SELECT → `{columns, rows, truncated}` (at most 500 rows). Other SQL → `{affected, text}`. `batch` (2–200 SQL statements in one transaction; SQL types only, needs `sql_batch`) → `{results:[…]}` (at most 500 rows across the batch). Redis → `{text}`. MongoDB (JSON `runCommand`, `show dbs|databases|collections|tables`, `db.getCollectionNames()`, or `db.<coll>.find/findOne/count/countDocuments(...)` with `.sort/.limit/.skip`; `batch` must be false) → `{columns, rows, truncated}`.

`GET /api/nodes/{id}/db/{name}/data`: structured reads. Needs `db_data` (`dm` visual tables, `op=count`, and `filters` also need `db_data_v2`; `mongodb`, `cache`, and 32-bit `sqlite` do not support `/data`).
- Query: `op` = `tables`, `schema`, `rows`, `count` (`db_data_v2`), `get`, or `scan`, plus `expected` and the parameters for the op:
  - `table`; `limit` (1–200); `offset` (≤100000).
  - Single legacy filter: `filter_column`, `filter_op` (`eq|contains|is_null|not_null`), `filter_value`.
  - V2 multi-condition / range filter (`db_data_v2`, mutually exclusive with `filter_column`/`filter_op`/`filter_value`): `filters` = JSON array `[{column, op, value?}]` (1–8 `AND` conditions), where `op` is `eq|ne|gt|gte|lt|lte|contains|starts_with|ends_with|is_null|not_null` (boolean/JSON columns reject range ops; non-text/non-JSON columns reject `contains`/`starts_with`/`ends_with`; `is_null`/`not_null` omit `value`).
  - `sort_column`, `sort_desc`.
  - Redis: `key`, `pattern`, `cursor`.
  - Each parameter at most once.
- `rows` → `{…, rows, offset, limit, has_more, next_offset}`. `count` → `{table, total, expected}`. `schema` → `{table, table_type, columns, primary_key, read_only_reason}`. `scan` → `{keys, cursor, expected, skipped_binary_or_large_keys}`. Every response adds `elapsed_ms`.

`POST /api/nodes/{id}/db/{name}/data`: structured writes. act database.manage.
- Body `{op:"insert"|"update"|"delete"|"set"|"expire", expected*, table?, values?:{col:string|null}, row_token?, key?, value?, key_type?, entries?:[{field, value, score?}], ttl?:int}`.
- `update`, `delete`, and `expire` need the `row_token` from a read. `ttl` is −1 (persistent) or 1–315360000.

## Logs

`GET /api/nodes/{id}/services/{name}/logs`: service output. menu logs.
- Query `lines?` (≤10000), `prev=1` (the rotated `<name>.log.1`), `file?` (a log file relative to the service base directory, like logback files), `encoding?` (`utf-8`|`gbk`|`auto`).
- A container service without `file`/`prev` returns the container runtime's logs.
- Response `{lines:[]}`.

`POST /api/nodes/{id}/services/{name}/logs/clear`: truncate a log; the file is kept. Body `{file?, prev?:bool}` (only those fields). act service.logs.

`GET /api/nodes/{id}/agentlog?file=agent.log|agent-upgrade.log&prev=1&lines=&encoding=`: the Agent's own log. Response `{lines}`. menu logs.

`POST /api/nodes/{id}/agentlog/clear`: truncate an Agent log. Body `{file?, prev?}`. act service.logs.

Proxy logs: see the [reverse proxy](#reverse-proxy-nginx--crest) section. Server logs: see [Server](#server-info-upgrade-backup-logs).

## Monitoring

`GET /api/events?n=` (default 200, at most 2000): alert events, newest first.
- Response `{events:[{id, time, level:"critical|warning|info", kind, node?, node_name?, service?, message, acked_by?, acked_at?}], pending:int}`. menu monitoring.

`POST /api/events/ack`: acknowledge alerts. Body `{ids:[…]}` or `{all:true}`. Response `{acked:int}`. act monitoring.ack.

`GET /api/nodes/{id}/metrics?range=1h|6h|24h|7d`: metrics history, sampled each minute (default range 24h).
- Response `{points:[{t:unixSec, cpu:% (−1 if unknown), mem:%, disk:%, svc?:{name:{mem?, cpu?}}}], step, interval}`. menu monitoring.

Live readings: `GET /api/nodes/{id}/sysinfo`, `GET /api/machines/sysinfo` for all machines at once (see [Machines](#machines-nodes)), and `/api/server/info`.

## Operations

Every non-GET `/api/*` request, except `/api/operations/*`, is an operation while its HTTP request is in flight. It is removed when the response is sent, and an audit entry with `duration_ms` is written.
- No separate job ID is returned. The response of the original request is the result.
- To follow one request, send the header `X-JarPilot-Client-Operation: <id>` (`[A-Za-z0-9-]`, at most 64 characters; anything else is ignored) on that request, and poll concurrently.

OperationView: `{id:"<n>", client_id?, username, role, ip, method, path, started_at, phase, upload_bytes?, upload_total?, transfer_bytes?, transfer_total?, transfer_node?, transfer_workers?, transfer_workers_estimated?, current?, total?, cancellable, cancel_requested?, pausable?, paused?}`.
- `phase` is a Chinese text, such as `接收上传文件`, `执行中`, `正在部署 JAR：<node>`, or `正在分发到 <node>`.
- `current`/`total` count machines in a batch.
- `transfer_*` describes the file being copied to an Agent or forwarded to a child controller.
- `pausable`: the distribution can be paused now. `paused`: it is paused, until it is continued or cancelled (0.68.2+).

`GET /api/operations/mine[?client_id=<id>]`: the caller's in-flight operations (same username and role), optionally filtered by client id.
- Response `{active:[OperationView], send_limit}`. An empty list means the request finished, or has not reached the server yet. `send_limit` is the server's send limit in bytes per second (0: none). Any signed-in account.

`POST /api/operations/mine/cancel`: cancel one of the caller's own **upload** operations.
- Body `{operation_id, client_id}` (both required). Only operations on upload routes qualify.
- Response **202** `{message}`. 404 if not found; 409 if not cancellable or already requested. Any signed-in account.

`POST /api/operations/mine/pause`: pause or continue the distribution of one of the caller's own **upload** operations (0.68.2+).
- Body `{operation_id, client_id, paused:bool}` (all required; `true` pauses, `false` continues). Only operations on upload routes qualify.
- Response `{ok:true, paused}`; asking for the state it is already in succeeds. 400 if a field is missing; 404 if not found; 409 if it cannot be paused now or is being cancelled. Any signed-in account.

`GET /api/operations`: everything in flight. Menu operations (machines the account cannot see are left out).
- Response `{active:[OperationView], recent:[AuditEntry ×20], upgrade:{id, state, message, username, updated_at}}`.

`POST /api/operations/{id}/cancel`: cancel any visible operation. `mgr`, act operations.cancel.
- Response **202** `{message}`; 409 `当前步骤已下发，无法安全终止` when not cancellable.

`POST /api/operations/{id}/pause`: pause or continue the distribution of any visible operation (0.68.2+). `mgr`, act operations.cancel.
- Body `{paused:bool}` (required). Response `{ok:true, paused}`; 409 when it cannot be paused now or is being cancelled.

When an operation can be cancelled:
- While its upload is being received.
- Between machines of a batch (JAR `targets`, `/api/agents/upgrade`).
- While a file is being transferred to an Agent.

It cannot be cancelled once a single step has been sent to the Agent, nor at all for `/api/server/upgrade` after the upload. A cancelled request ends with 409 `操作已终止`, or a batch returns its `results` with `skipped:true` entries and `cancelled:true`.

When an operation can be paused (`pausable`):
- While a file is being transferred to an Agent or forwarded to a child controller. What has arrived is kept.
- Between machines of a batch: the next machine waits until the operation is continued.

A paused operation can be cancelled directly. The original request stays open until it is continued or cancelled. Meanwhile neither the server nor that machine's Agent can be upgraded, other JAR updates and rollbacks on that machine wait for a paused JAR update, and a paused Agent upgrade keeps every other change away from that machine.
- Time spent paused does not count against transfer time limits with an Agent whose node has `transfer_pause:true` (0.68.2+). Older Agents give up by themselves after about 9 minutes of continuous pause.
- Child controllers before 0.68.2 drop the upload after a pause of more than 30 minutes.

## Audit

`GET /api/audit?n=` (default 200, at most 1000): the latest change history, newest first, from the daily files of the last 30 days. Only non-GET requests are recorded. Menu operations.
- Response `{entries:[{time, role, username?, ip, method, path, status, duration_ms?, via?, tool?, command?, result?, command_id?, query?, request?, exit?}]}`. `via` = `"MCP · <token name>"` for MCP calls.
- `command` (full terminal command, or the SQL / Redis command of `db/{name}/query` up to 64 KiB), `result` (for a database query: `返回 N 行`, `影响 N 行`, `批量 …` or `失败：<error>`; never the data), `query` and `request` (the JSON body, secrets shown as `（已隐藏）`, file contents as their size) are returned to the super admin only.
- When a streamed terminal command ends, an entry with `method:"END"`, `path:"/api/nodes/{id}/terminal/{cmdId}"`, the `command` again and `exit:{code, timed_out?, stopped?, unknown?}` is written; it and the start entry carry the same `command_id`. A command run to the end in one request (`POST …/terminal`) is one entry with `exit`. Output is never recorded.

`GET /api/audit?all=1&from=&to=&q=&limit=` (0.68.6+): search everything recorded, the monthly archives included. Any one of `all=1`, `from`, `to` or `q` selects the search; `n` is then ignored. Menu operations.
- `from`, `to`: the server's local time, as `YYYY-MM-DD`, `YYYY-MM-DDTHH:MM` or `YYYY-MM-DDTHH:MM:SS` (a space works in place of `T`). `to` includes the whole day or minute it names. A malformed time, or `from` after `to`, is 400.
- `q`: one case-insensitive substring, spaces included. It is looked for in what the web page shows: the time, account, role, IP, machine (label, host name or node ID), the operation's Chinese name (such as `重启服务 app`, `执行终端命令`), `via`, `tool`, and the outcome (`退出码 2`, `HTTP 502`, `超时`, `已中断`, `已开始`); for the super admin also `command`, `result`, `query` and `request`.
- `limit`: entries returned, default 2000, at most 5000. Use a small one (such as 50) unless all are needed: commands and bodies can be long.
- Response `{entries, full:true, total, truncated, limit, scanned_days}`. `total` counts every match, also past `limit`; `truncated` says that not all are in `entries`: there are more than `limit`, or long commands and bodies reached 32 MiB.
- A streamed terminal command or a system package installation is one entry, its start, with `exit`, `duration_ms` and `end_time` once it has ended; there are no `END` entries. The times apply to its start.

`POST /api/audit/clear`: clear the audit log. Body `{}`. admin-only.

## Accounts and roles

`GET /api/users`: list accounts. `mgr`, menu accounts.
- Response `{users:[{username, role, all_nodes, node_ids?}]}`.

`POST /api/users`: create an account. Body `{username, role, password}`. Only admin may create admin accounts. Response 201 `{result:"created"}`. act accounts.manage.

`POST /api/users/{username}/role`: change an account's role. Body `{role}`. Ends that account's sessions.

`POST /api/users/{username}/reset`: set an account's password. Body `{password}`. Ends that account's sessions.

`PUT /api/users/{username}/nodes`: set which machines an account sees. admin only.
- Body `{all_nodes:bool, node_ids:[…]}` (local and child machine IDs, such as `<childID>~<nodeID>`; empty when `all_nodes` is true).

`DELETE /api/users/{username}`: delete an account (not the caller's own).

`POST /api/users/password`: change the caller's own password. Body `{old_password, new_password}`. Ends all the caller's browser sessions.

`GET /api/roles`: custom roles and the permission catalog. `mgr`, menu accounts.
- Response `{roles:[{id, name, base, menu_version?, menus:[], actions:[], builtin}], menus:[{id, label}], actions:[{id, label, group}]}`.
- Menus: dashboard, machines, monitoring, services, files, releases, database, proxy, jdk, logs, accounts, operations.
- Actions: machine.add/remove/group/reboot/env/time/terminal/files/web; agent.upgrade; service.add, service.add.nacos/cache/storage/container/tomcat/existing; service.edit/control/jar/file/backup/logs/console; release.rollback; monitoring.ack; database.manage/query/proxy; proxy.manage; jdk.manage; accounts.manage; operations.cancel.

`POST /api/roles`: create a custom role. Body `{id, name, base, menus, actions}` (no unknown fields). admin only.

`PUT /api/roles/{id}`: replace a custom role. Same body; the id in the body must match the path. admin only.

`DELETE /api/roles/{id}`: delete a custom role. admin only.

## Machine groups and order

All group changes need `mgr`, an account that sees all machines, and act machine.group.

`GET /api/node-groups`: groups. Response `{groups:[{id, name}]}`.

`POST /api/node-groups`: create a group. Body `{name}`. Response `{group:{id, name}}`.

`POST /api/node-groups/{gid}/rename`: rename a group. Body `{name}`.

`POST /api/node-groups/{gid}/delete`: delete a group. Body `{}`.

`POST /api/nodes/{id}/group`: assign a machine to a group. Body `{group_id}` (`""` = root). Not allowed for child machines (409).

`POST /api/node-groups/order`: order machines within a group.
- Body `{group_id, node_ids:[…]}`. An empty array resets the order. 409 if the members changed.

`POST /api/node-groups/group-order`: order the groups. Body `{group_ids:[…]}`. An empty array resets the order.

## Dial (server dials out to Agents)

Endpoint formats:
- `IP:port`: raw TCP to the Agent's `control_listen`.
- `IP:port/path`: WebSocket to `control_ws_listen`.
- Optional prefixes: `tls://`, `ws://` or `wss://`, `via://<jumpNodeID>/<target>` (relay through another Agent), and `legacy://…` (old handshake; admin only).
- Machines appear in `/api/nodes` once connected.

`GET /api/dial`: dial endpoints. menu machines.
- Response `{endpoints:[…], reboot_allowed:{ep:bool}, tls_certificates:{ep:bool}, default_tls}`.

`POST /api/dial`: add an endpoint. Body `{endpoint}`. Response `{result:"ok"}`. act machine.add.

`POST /api/dial/cert`: add an endpoint with a pinned certificate, or update its certificate. **multipart**, fields `endpoint`, `file` (CRT). Response `{result:"ok", endpoint}`.

`POST /api/dial/remove`: remove an endpoint. Body `{endpoint}`. act machine.remove.

`POST /api/dial/edit`: change a saved endpoint in place (address, port, path, `via://` jump node, TLS on or off). act machine.remove.
- Body `{old_endpoint, endpoint, clear_cert?:bool}`, or **multipart** with fields `old_endpoint`, `endpoint`, optional `clear_cert` (`1`), optional `file` (new Agent CRT, at most 256 KiB).
- The old connection is dropped and the new address is dialed at once. `reboot_allowed` moves with the endpoint. Sending the same address reconnects it.
- Pinned CRT: a new `file` replaces it (the endpoint must use TLS). Without one it is kept when it still matches the new target host, and dropped when `clear_cert` is set or the new endpoint does not use TLS. A different target host with neither `file` nor `clear_cert` is refused (400) and nothing changes.
- 404 unknown `old_endpoint` (also one of a machine the account cannot see); 409 `endpoint` already saved; 403 when either address is `legacy://` and the account is not the super admin.
- Response `{result:"ok", endpoint}`.

`POST /api/dial/reconnect`: reconnect now. Body `{endpoint}`. Response `{result:"reconnecting"}`. act machine.add.

`POST /api/dial/reboot`: allow or forbid machine reboots for this endpoint. Body `{endpoint, allowed:bool}`. `mgr`. Response `{allowed}`.

`POST /api/dial/legacy`: switch between the new and old handshake. Body `{endpoint}`. admin-only. Response `{endpoint:<new>}`.

## Child servers (下级控制端)

Reading needs `mgr` and an account that sees all machines. Changes are super admin only.

`GET /api/children`: child servers.
- Response `{children:[{id, name, url, username, has_ca, key_fingerprint?, online, error?, key_changed?, last_ok?, nodes, online_nodes, version?, server_id?, latency_ms?, account_role?, account_role_name?}], server_id}`.

`POST /api/children`: add or update a child.
- Body `{id? (to update), name, url, username, password? (required when adding), ca_pem?}`. The server logs in once to check the details before saving.
- Response: the child view.

`POST /api/children/remove` | `/reconnect` | `/retrust`: manage a child. Body `{id}`. `retrust` forgets the pinned key. Response `{result:"ok"}`.

`GET /api/children/upgrade-info?id=`: what the child runs.
- Response `{version, os, arch, supported, busy, reason}`. 409 if the child is offline or the stored account is not the child's admin.

`POST /api/children/upgrade?id=`: upgrade the child server. **multipart** `file` (the jarpilot-server binary for the child's OS and architecture), upload.
- The server checks the file, forwards it, and returns the child's reply, normally **202** `{result:"updating", upgrade_id, new_version, sha256}`.

`GET /api/children/upgrade-status?id=`: the child's `/api/server/upgrade/status`. Returns 502 while the child restarts; keep polling.

## Agent upgrade

`POST /api/nodes/{id}/agent`: upgrade one machine's Agent. Managed processes keep running. **multipart** `file`, upload, act agent.upgrade.
- `file` is the jarpilot-agent binary, or a .zip, .tar.gz/.tgz, or .gz archive (needs `agent_compressed_upgrade`). Needs `preserve_upgrade`.
- Response `{result:"updating", new_version, services_preserved:true}`.
- The Agent restarts. `/api/nodes` shows `agent_upgrading:true` until it reconnects with the new `version`. Uploads to that machine return 409 meanwhile.
- Child machines are forwarded to their own server.

`POST /api/agents/upgrade`: upgrade many machines from one upload. **multipart**, fields `targets` (comma-separated node IDs; child IDs allowed) and `file`.
- Order: jump-host relays after the machines behind them; child servers' machines last. A failed downstream machine skips its relay.
- Response `{results:[{node, node_name, ok, new_version?, skipped?, error?}], cancelled}`. act agent.upgrade.

## Server info, upgrade, backup, logs

`GET /api/server/info`: controller information.
- Response `{sysinfo, version, listen_addr, data_dir, nodes, online, started_at, upgrade:{supported, reason?, mode, busy}, process_mem, transfer_limit:{upload_bytes_per_second, send_bytes_per_second}, tls_expires_at?, online_users?, online_sessions?}`.

`GET /api/server/transfer-limit`: the transfer limits. Response `{upload_bytes_per_second, send_bytes_per_second}`; 0 means no limit. Any signed-in account.

`PUT /api/server/transfer-limit`: set them. Body as the response (no other fields). Each is 0 or 102400–10737418240 bytes per second. admin.
- `upload_bytes_per_second` caps file uploads arriving at this server (browsers, MCP clients, a parent server), all together.
- `send_bytes_per_second` caps files this server sends (to Agents, directly or through jump hosts, and to child servers), all together.
- Takes effect at once, also for transfers in progress. Pages, commands, logs and downloads are not limited.

`POST /api/server/upgrade`: upgrade the controller. **multipart** `file` (the jarpilot-server binary), upload, admin.
- 409 while other operations are running.
- Response **202** `{result:"updating", upgrade_id, new_version, sha256}`, after which the server restarts.

`GET /api/server/upgrade/status`: upgrade progress. admin.
- Response `{id, state, message, previous_version, new_version, updated_at}`.
- States: `idle`, `preparing`, `restarting`, `rolling_back` (in progress); `succeeded`, `failed`, `rolled_back` (final); `unknown`. Requests fail while the server restarts; keep polling.

`GET /api/server/backup`: download the controller's data. admin.
- A zip (`Content-Disposition` attachment) with accounts, roles, machines, groups, dial endpoints, releases, and server.yaml, **including the Agent token**.

`POST /api/server/restore`: stage a restore. **multipart** `file` (the backup zip, at most 4 MiB), or a staged upload (Appendix B, 0.68.2+; `init` refuses a size over 4 MiB). admin.
- Response `{staged:[file names], restart_required:true}`. Applied at the next restart.

`GET /api/server/restore`: whether a restore is staged. Response `{pending:bool}`. admin.

`DELETE /api/server/restore`: cancel a staged restore. Response `{result:"cancelled"}`. admin.

`GET /api/server/logs?file=server.log|server-upgrade.log&prev=1&lines=(≤10000)&encoding=`: controller logs. Response `{lines}`. menu logs; the account must see all machines.

`POST /api/server/logs/clear`: truncate a controller log. Body `{file?, prev?}`. admin-only.

---

## Downloads

File download endpoints answer **GET** with the raw bytes and these headers:
- `Content-Type: application/octet-stream`
- `Content-Disposition: attachment; filename="…"`
- `Content-Length` and `X-JarPilot-Download-Length`
- `Cache-Control: no-store`

Errors before streaming starts come back as the usual JSON error. A download that breaks midway is cut short; compare the bytes received with `Content-Length`. If the file changes during the download, the Agent aborts it.

The endpoints:
- `/api/nodes/{id}/services/{name}/files/download?path=&scope=`
- `/api/nodes/{id}/machine-files/download?path=`
- `/api/nodes/{id}/machine-files/download-folder?path=` (zip)
- `/api/nodes/{id}/nginx/download?path=`

Each needs the `file_download` capability. JSON-with-attachment endpoints: `/api/nodes/{id}/export`; `/api/server/backup` (zip).

## Appendix A: ServiceSpec (JSON)

`{name*, kind?, nacos_major?, label?, jar, exec?, java_home?, jvm_opts?, args?, workdir?, web_dirs?, frontend_only?, web_dir_notes?, env?, auto_start, depends_on?, start_order?, start_delay_seconds?, daily_restart?, restart, health_check?, container?, deploy_timeout_seconds?}`

- `kind`: `""` (JAR or exec), nacos, tomcat, redis, minio, rustfs, or container.
- `jar`: absolute path of the JAR (the upload target).
- `exec`: a full command line instead of `java -jar`.
- `jvm_opts`, `args`: string arrays.
- `web_dirs`: absolute frontend directories.
- `web_dir_notes`: map keyed by `web_dirs` path.
- `env`: map of environment variables.
- `depends_on`: names of services on the same machine that must be running first.
- `start_order`: lower numbers start first.
- `daily_restart`: `"HH:MM"`.
- `restart`: `{enabled, max_retries?, backoff_seconds?}`.
- `health_check`: `{type:"tcp"|"http", target ("8080", host:port, or a URL), timeout_seconds?, startup_grace_seconds?, restart_after_fails?}`.
- `container`: `{runtime?, image, image_id?, ports?:["8080:80"], mounts?:["src:dst[:ro]"], network?, entrypoint?, command?, memory?, cpus?, options?:["--k=v"], stop_seconds?, history?:[{image, image_id, at?}]}`.

## Appendix B: Staged (chunked) upload

This alternative works for any `upload` endpoint. All steps go to the **same path and query** as the final request, by the same account.

1. `POST <url>?upload_stage=init` with JSON `{size, filename, fields:{…form fields except file…}}` (no unknown fields).
   - Response 201 `{upload_id:"<16hex>.jar|.bin", chunk_size, chunks}`. `chunk_size` is 524288 (512 KiB); 0.67.1 and earlier return 2097152. Use the value returned.
   - `rate_limit` (0.67.3+) is the server's upload limit in bytes per second, 0 for none. The server reads uploads no faster than this whatever the client does; pacing the chunks to it only spares a proxy in front of the server.
2. For each chunk, `POST <url>?upload_stage=chunk` with the raw bytes and headers `X-JarPilot-Upload-ID: <upload_id>` and `X-JarPilot-Chunk-Index: <i>`.
   - Every chunk is exactly `chunk_size` bytes except the last. Response `{index, sha256}`.
   - Chunks may be sent in parallel and retried.
3. Final: `POST <url>` (same query) with header `X-JarPilot-Staged-Upload: <upload_id>` and an empty body. Add `X-JarPilot-Client-Operation` here to track it. It returns the endpoint's normal response.

To abandon an upload: `POST <url>?upload_stage=cancel` with `X-JarPilot-Upload-ID`. Staged uploads expire after 30 minutes idle; at most 16 at a time.

To keep an upload that is sending no chunks for a while (a paused upload): `POST <url>?upload_stage=keepalive` with `X-JarPilot-Upload-ID` and an empty body (0.68.2+).
- Response `{ok:true, rate_limit}` and another 30 minutes before the upload expires; `rate_limit` is the upload limit as it is now.
- 404 when the upload does not exist, has expired or was cancelled, or belongs to another account or another path and query.
