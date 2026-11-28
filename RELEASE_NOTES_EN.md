# JarPilot v0.67.0 Release Notes

This release:

- lets AI assistants on the LAN operate the Server over MCP;
- keeps terminal commands and SQL in full, with how they ended, in the operation record, written one file a day and archived by month after 30 days;
- gives release records and alert acknowledgement permissions of their own.

## Highlights

- **MCP access for AI assistants:**
  - A new MCP endpoint, `/mcp`. AI assistants that speak MCP (Claude Code, Cursor, Cherry Studio, VS Code and others) connect with a token over the LAN and can look after machines in plain language: check status, start and stop services, read logs, run commands, release JARs, edit configuration files, manage databases. Everything the web page does is reachable.
  - The super administrator turns MCP on in the "MCP 接入（AI 助手）" card on the home page (it is off by default), issues tokens for accounts (optionally read-only and expiring) and revokes them; the page shows the Claude Code command and a generic JSON configuration. A token is shown once; the Server keeps only its SHA-256.
  - A token acts as its account, with that account's role, permissions and visible machines, checked again on every request. Even when the account may, a token cannot change accounts, passwords or roles, download or restore Server backups, manage MCP tokens, or open web proxies and middleware consoles. Only LAN addresses are accepted by default.
  - What an assistant does is tagged "MCP · token name" in purple in the operation record and the operation list; refused attempts are recorded too.
  - "调用说明" (guide) in the card's title shows, in the page, each tool's parameters and results, the endpoints it can call, curl examples, errors and limits, with this Server's address filled into the examples. It needs neither MCP turned on nor a token.
  - Supports MCP 2026-07-28 as well as clients from 2024-11-05 to 2025-11-25 that start with `initialize`.
- **Terminal commands and SQL in the operation record:**
  - Terminal commands run from the web terminal or over MCP are recorded in full, and how each ended is recorded when it ends: exit code, timed out or interrupted, and duration. The page shows the two as one row with the exit code in the result column, or "已开始" (started) while it runs. The Server learns the end itself in the background, so it is recorded even when the browser closed or the assistant stopped reading; Agents need no upgrade for this.
  - SQL and Redis commands run in the database console are recorded in full (up to 64 KiB), with how they went on the same row: rows returned or affected, or the error.
  - What each change request carried is kept as well. Passwords, tokens and keys show as "（已隐藏）" (hidden), file contents only by size, and uploaded files are not kept. Command output and query results are never recorded.
  - Only the super administrator sees these: the record shows commands and SQL under the operation, adds a "详情" (detail) column, and its filter searches commands and SQL. Other roles see the record as before.
- **The operation record, one file a day, archived by month after 30 days:**
  - The record moves from `audit.log` (rotated at 10 MB) to an `audit` folder in the data directory, one file a day, such as `audit-2026-11-28.log`.
  - The last 30 days stay as daily files; older ones are packed into a zip a month in the same folder, such as `audit-2026-10.zip`, kept on the Server and never removed by it. A daily file goes only once its zip is written; on failure it is retried the next day.
- **Release records and alerts get their own permissions:**
  - A new menu permission, "发布记录" (release records). Before, anyone who could see managed services could see release records.
  - New operation permissions "整批回退发布" (roll back a release; before, "管理备份", manage backups) and "确认告警" (acknowledge alerts; before, "启动、停止、重启服务", start, stop and restart services).
  - The role editor groups operation permissions: machines, adding services, service operations, releases and alerts, databases, reverse proxy and JDK, accounts and operations.
- **Also:**
  - The machine header's "部署容器" (deploy container) button reads "部署容器（Docker）" and has its own blue.
  - Fixed: on a Server reached over plain HTTP, "复制" (copy) failed with "浏览器不允许读写剪贴板" (the browser does not allow clipboard access).

The full list is in the [CHANGELOG](https://github.com/xy-xxy/jarpilot/blob/v0.67.0/CHANGELOG.md).

## Upgrade notes

- **Upgrade the Server first, then the Agents**, always with the same `--data-dir`. The Agent has no code changes in this release and may stay as it is; recording how terminal commands end works with Agents from 0.65.0 on.
- **Operation record files:** on first use after the upgrade, the existing `audit.log` and `audit.log.1` are split by date into the `audit` folder and removed; entries older than 30 days are archived by month right away. After going back to an older version, it starts a new, empty `audit.log` and does not read the `audit` folder.
- **Commands and SQL are recorded in full.** A password typed into a command or SQL (`mysql -p…`, `IDENTIFIED BY '…'`) is not hidden. The `audit` folder is readable by the Server's account only (0600), and only the super administrator sees these on the page.
- **Roles:** existing roles gain the new permissions they need, so they can do what they could before, and `roles.json` is not rewritten. **After saving roles on 0.67.0, restore the `roles.json` from before the upgrade before going back to an older Server**: older versions do not know the new permissions and will not start.
- **MCP** is off until turned on. Over plain HTTP, tokens cross the LAN in clear text; use HTTPS where you can. With a reverse proxy in front of the Server, add its address to `trusted_proxies` in `server.yaml`, or "LAN addresses only" refuses connections.
- **Backups:** a 0.67.0 Server backup also holds `mcp.json` (token hashes only). Older Servers refuse it with "备份包含未知文件" (the backup holds an unknown file), so it cannot be restored on an older version.
- Upgrading from 0.66.0 or earlier, read the upgrade notes of [v0.66.1](https://github.com/xy-xxy/jarpilot/releases/tag/v0.66.1) first.

## Not verified

- On real Windows machines: the daily record files and monthly zips, and recording how terminal commands end. These were cross-compiled and verified on macOS only.
- MCP was verified with the official TypeScript SDK 1.32.2 and 1.15.1 and with curl; Cursor, Cherry Studio and VS Code were not each connected. Protocol 2026-07-28 was tested with curl only.
- The summary of a SQL run was tested with simulated Agent replies, not against a real database in this release.
- Copying on a plain-HTTP page was verified in Chrome only.

## Assets and validation

Built with Go 1.20.14 and `CGO_ENABLED=0`. The assets are the 12 Server/Agent binaries for Windows, Linux and macOS, 4 offline Agent packages and `SHA256SUMS`.

All of the following passed:

- Go tests, race tests, and Windows and Linux build checks
- 45 browser regressions and 108 end-to-end checks
- 16 child-server end-to-end checks, with the child on this version and on v0.66.2
- Mixing with v0.66.2 Servers and Agents, 96 checks each way
- Self-upgrade of Server and Agent from v0.66.2, with services kept running and automatic rollback when the new program cannot start
- MCP: the official TypeScript SDK 1.32.2 and 1.15.1 against a real Server and Agent, and a read-only test on a real Server with 36 machines
- Terminal command records on a real Agent: a normal end, a non-zero exit code, a timeout, an interruption, 3 MB of output, and a command run over MCP
- Operation record: a real older `audit.log` split into daily files, daily files older than 30 days packed into monthly zips, and a database connection saved without its password reaching the record

All of the above ran on macOS. Cross-compiling does not replace acceptance testing on each target system.
