# JarPilot v0.68.6 Release Notes

This release (since `v0.68.4`, including all `0.68.5` updates):

- adds **Search all records (`查询全量记录`)** to the **Audit log (`操作记录`)** drawer, which searches everything recorded, monthly archives included, by time range and keyword (`0.68.6`, Server upgrade only);
- opens an **All machines (`全部机器基本信息`)** drawer from the home-page **Machine connections (`机器连接`)** card, showing the status, system, CPU, memory and disk of every visible machine in one table, and adds `GET /api/machines/sysinfo` (`0.68.5`, Server upgrade only);
- adds a **Last updated (`最后更新`)** column to the machine-page service list with the last modification times of the backend program and the frontend directories, also returned over MCP as `backend_updated_at` / `frontend_updated_at` (`0.68.5`, requires an Agent upgrade);
- fixes a Crest started by the Agent competing for `log/console.log` with the log rotation built into Crest 1.4.0 and later: its startup output now goes to `log/stdio.log` (`0.68.5`, requires an Agent upgrade, then stopping and starting Crest once).

## Highlights

- **Searching the whole audit log by time range and keyword (`0.68.6`):**
  - The drawer still opens with the latest 100 entries, and the filter box works within them. **Search all records** has the Server search the daily files of the last 30 days and the older monthly archives (`audit-YYYY-MM.zip`), starting with whatever is already in the filter box.
  - Set a start and an end time (the Server's local time; the end includes the chosen minute), or pick **Today**, **Last 7 days**, **Last 30 days** or **All time**. The times and the filter box apply together.
  - A keyword can be a machine's display name, host name or node ID (machines of child Servers included), an operation name, an account, a source IP, `MCP · <token name>`, or an outcome (such as `退出码 2`, `HTTP 502`, `超时`, `已开始`). Super administrators can also search the text of commands, SQL, results and submitted content. Case is ignored.
  - A terminal command or system package installation is one entry with its exit code, duration and end time, even when it ended on a later day.
  - The page shows at most the latest 2000 matches and asks for a narrower search beyond that; the total stays exact.
  - Permissions are unchanged: the **Operations and audit (`操作任务与审计`)** menu is required, and only machines the account may view are searched. Other accounts do not see commands, SQL, results or submitted content, and searching for such text neither finds nor counts anything.
  - API: `GET /api/audit` gains `all`, `from`, `to`, `q` and `limit` (default 2000, at most 5000). Without them it behaves as before.
- **All machines drawer (`0.68.5`):**
  - Lists every machine the account may view, including offline machines and those of child Servers. Each row shows status, IP, operating system, CPU and load, memory, the fullest mount point, uptime, latency, Agent version, running / total services and the number of abnormal services.
  - Machines are listed at once and hardware details follow, usually within 1 to 2 seconds. A machine that does not answer shows the reason in its own row without affecting the others.
  - Search, filter by group, sort by column, or show only machines that are online, offline, on a different version, or under high load / abnormal (CPU, memory or a disk at 85% or more, an abnormal service, a latency probe timeout, or offline). Click a machine's name to open it, or its abnormal count to see those services.
  - **Export CSV (`导出 CSV`)** exports the machines as filtered and sorted. Excel opens the file with Chinese text intact, and cells are protected against being run as formulas.
  - The new `GET /api/machines/sysinfo` returns live information for all online visible machines in one request and requires the **Monitoring (`监控`)** menu. For roles without that menu, the drawer neither collects nor shows CPU, memory, disk and uptime.
- **Last updated column in the service list (`0.68.5`):**
  - Lines up with the **Files (`文件`)** column: the backend time is that of the JAR, the container service definition, or a startup program configured with an absolute path; the frontend time is that of the newest file or subdirectory in any frontend directory. Hover for the time to the second and the path, and click the header to sort by the newer of the two.
  - The phone layout hides the column and shows both times at the top of the service **Edit (`修改`)** drawer instead.
  - Times update at once after files are deployed, uploaded, rolled back, edited or deleted on the page; changes made directly on the machine appear within about a minute. At most 20000 entries are scanned per frontend directory, and symbolic links are not followed.
  - The MCP tool `jarpilot_list_services` returns `backend_updated_at` and `frontend_updated_at` (Unix milliseconds); `GET /api/nodes/{id}/services` also has `web_updated_at` per frontend directory.
- **Crest startup output moved to `log/stdio.log` (`0.68.5`):**
  - Crest 1.4.0 and later writes `<binDir>/log/console.log` itself and renames it at 50 MiB, while the 0.68.4 Agent also attached Crest's `stdout` and `stderr` to that file. On Windows the open handle kept Crest from rotating it; on Linux every line was written twice, and output went on into the renamed backup after rotation.
  - The Agent now writes Crest's `stdout` and `stderr` to `<binDir>/log/stdio.log`, leaving `console.log` to Crest alone. Look in `stdio.log` for output such as a Go panic. nginx is unchanged and still uses `<prefix>/logs/console.log`.
  - **Reverse proxy → Logs** now selects the active `error.log` or `console.log` by default, then `stdio.log`, and a rotated backup only when none of these exists.

See the [CHANGELOG](https://github.com/xy-xxy/jarpilot/blob/v0.68.6/CHANGELOG.md) for the full list.

## Upgrade notes

- **Upgrade the Server first, then Agents**, always keeping the existing `--data-dir`.
- **Server upgrade only**: searching the whole audit log and the **All machines** drawer. Entries and archives recorded before the upgrade can be searched too; hardware details an older Agent cannot collect are shown as `-`.
- **Server and target Agent upgrade**: the **Last updated** column and its MCP fields. With an Agent older than `0.68.5` the column shows `—` with an upgrade hint on hover.
- **Agent upgrade, then stop and start Crest once**: writing to `log/stdio.log`. Upgrading an Agent from `0.68.4` does not interrupt a running Crest, which keeps writing to `log/console.log` until it is started again. nginx does not need a restart.
- When an Agent is upgraded directly from `0.68.3` or earlier, a Crest it started exits once together with the old Agent. Click **Start** on the page after the upgrade; later Agent upgrades and restarts no longer affect it.
- `stdio.log` records what Crest prints at startup, which may include its management URL with a token, and is readable by accounts permitted to view reverse-proxy logs.
- Upgrading from 0.67.3 or earlier, read the upgrade notes of [v0.67.4](https://github.com/xy-xxy/jarpilot/releases/tag/v0.67.4) first.

## Not yet verified

- The features in this release passed the Server and Agent unit tests, the related `-race` tests, `scripts/e2e.sh` and the headless Chrome UI regression scripts. The **All machines** drawer and the audit log search were also tried on macOS with real Server processes, the former with several Agents and a 0.68.4 child Server.
- The features in this release have not been specifically tested on a real Windows host, including clearing or archiving the audit log during a search, frontend directory scans, and Crest log rotation.
- The Crest log separation was verified with a test program standing in for Crest; rotation at 50 MiB has not been tested with a real Crest 1.4.0+ binary.
