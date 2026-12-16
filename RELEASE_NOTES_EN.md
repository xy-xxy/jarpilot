# JarPilot v0.68.3 Release Notes

This release (including all `0.68.2` updates since `v0.68.1`):

- lets the super administrator set target CPU, memory and disk usage for a single machine: the Agent adds only what the machine's own work leaves unused and gives way when that work grows, returning everything to zero on expiry, reset or restart;
- expands **Database connections** to 10 engine types (adding **MariaDB**, local-file **SQLite**, **MongoDB** command console, and **InterSystems Caché** TCP probe & port proxy), unlocks visual table browsing and row CRUD for **Dameng DM8**, adds up to 8-clause `AND` range/prefix/suffix filtering and on-demand table row counting (`op=count`) across SQL visual data views, and upgrades the query drawer with an in-drawer connection switcher, table filter & send-to-console, **Execute selection**, `Tab`/`Shift+Tab` indentation, saved favorite queries, all-engine command history management, and per-card/bulk result clearing;
- extends Linux **Machine actions → Disks & mounts** to manage already-mounted non-system data disks, supporting in-place remounting, changing mount directories, unmounting only, and double-confirmed reformatting & remounting (with system/Agent disk safeguards, zero-data-loss rollback, and atomic `/etc/fstab` backup & validation);
- displays the Redis **Visual data** key list as a collapsible file tree by default, with configurable namespace delimiters, instant tree/flat-list switching, glob-escaped prefix scanning and key creation, append-scan pagination merging, and lossless rendering of binary and edge-case keys;
- adds inline **Edit address (`修改地址`)** under each row's **More (`更多`)** menu in home-page **Dialed nodes**, supporting in-place editing of host/port/path/`via://` relay, TLS Agent CRT retention/replacement/clearing, and `allow_reboot` migration, while fixing Agent CRT uploads for explicit `wss://` endpoints;
- adds inline **Rename (`改名`)** and **Reset secret (`重置密钥`)** actions to the **MCP access** token list so super administrators can rename tokens or rotate secrets in place (immediately invalidating the old secret, associated `jpupl_…` upload tickets, and in-flight requests using the old secret);
- adds **Pause upload / Continue upload** for every browser file upload (including chunked **Restore from backup**) and **Pause distribution / Continue distribution** while the Server distributes files to Agents or forwards them to child Servers;
- fixes the machine-page **Service list** rendering at half card width (`1098px`) until periodic refresh when built inside a hidden tab or unlaid-out container, and fixes both the `38px` right-hand gap in default-width manual sorting and checkbox column collapse after resizing columns during manual sorting.

## Highlights

- **Resource usage targets (super administrator only):**
  - A target is the usage of the whole machine, its own work included. CPU and memory take a minimum and a maximum (1%–85%) and usage drifts slowly between them. Disk takes a local mount point and one target (1%–85%), filled with a placeholder file that really occupies the space.
  - CPU is measured every second, and the added load stops within a second once real work reaches the target. Memory is checked every 2 seconds and given back when other programs need it. Disk is checked every 10 seconds, and the placeholder shrinks as real data grows.
  - A safety reserve is always kept: 10% of memory (at least 512 MiB) and 10% of the partition (at least 2 GiB). High targets may therefore not be reached, and small or nearly full partitions may get no placeholder. A 32-bit Agent holds at most 768 MiB of memory.
  - A setting lasts until restart, for 30 minutes, for 1/4/12/24 hours, or for 1–43200 minutes of your choice. Everything is turned off and the placeholder deleted on expiry, on **Reset all (`全部归零`)**, and when the Agent stops or is upgraded.
  - Settings are not saved: after a restart of the Agent or the machine everything is back to zero. A placeholder left by a crashed Agent is deleted at the next start.
  - Non-super-admin accounts and MCP tokens are refused with 403; other accounts do not see the entry or these operations in **Running operations (`操作任务`)** or the audit log, while the super administrator's own operations are recorded as usual.
- **Managing mounted Linux data disks (`Machine actions → Disks & mounts`):**
  - Adds **Remount… (`重新挂载…`)** for mounted non-system Linux data disks with three modes: **Remount / Change directory (keep data)**, **Unmount only (keep data)**, and **Reformat and mount (wipe data)** after typing the device name to confirm, backed by system/Agent disk protections, zero-data-loss rollback, and atomic `/etc/fstab` backup & `findmnt --fstab` validation.
- **10 database connection types, Dameng DM8 visual table management, `DBDataV2` filtering/counting, and query drawer enhancements:**
  - Adds **MariaDB**, local-file **SQLite** (manager-only write configuration, existing files only, blocked from Agent data dir / UNC / `ATTACH` / extensions), **MongoDB** command console, and **InterSystems Caché** TCP probe & port proxy; unlocks visual table CRUD for **Dameng DM8**, up to 8 `AND` filter clauses across 11 operators, and `op=count` total row counting; adds in-drawer connection switching, table search, send-to-console, execute selection, `Tab`/`Shift+Tab` indentation, saved favorite queries, Redis/MongoDB history management, and result card clearing.
- **Default file-tree view for Redis visual data keys:**
  - Folds scanned Redis keys into a namespace tree by default with selectable delimiters, tree/list toggle, preserved expanded folders, binary-safe edge-case rendering, glob-escaped folder prefix scan/create, and **Append scan** up to 5,000 keys.
- **In-place editing of saved dial endpoints & MCP token rename/secret reset:**
  - **Dialed nodes** supports inline editing via `POST /api/dial/edit` (retaining/replacing/clearing Agent CRTs, migrating `allow_reboot`, surviving 5-second background refreshes, and fixing explicit `wss://` CRT uploads).
  - **MCP access** supports inline token renaming (`PUT /api/mcp/tokens/{id}`) and secret rotation (`POST /api/mcp/tokens/{id}/reset`) with immediate revocation of old secrets and `jpupl_…` tickets.
- **Pause and continue for browser uploads and downstream distribution:**
  - Every staged browser upload (including **Restore from backup**) can be paused and continued with 5-minute `upload_stage=keepalive` renewal; Server-to-Agent and Server-to-child-Server distribution can also be paused and continued from both `#prog` and **Running operations (`操作任务`)** without counting paused time against transfer deadlines.
- **Service list initial width & manual-sort column layout fix:**
  - Uses `ResizeObserver` and percentage fallback while hidden so `#serviceTable` expands immediately when shown, and fixes manual-sort checkbox width calculations.

See the [CHANGELOG](https://github.com/xy-xxy/jarpilot/blob/v0.68.3/CHANGELOG.md) for the full list.

## Upgrade notes

- **Upgrade the Server first, then Agents**, always keeping the existing `--data-dir`.
- Redis key file tree, inline dial editing, MCP token rename/reset, browser upload pause/continue, chunked backup restore, service table width fixes, and front-end query drawer UX improvements work as soon as the Server is upgraded.
- MariaDB / SQLite / MongoDB / InterSystems Caché connections, Dameng DM8 visual table CRUD, `DBDataV2` multi-clause filtering & row counting, Linux mounted data disk management (Linux Agent running as root), and unlimited-duration Agent distribution pause require upgrading both the Server and target Agents (`0.68.2+`); **resource usage targets** require both the Server and target Agent on **`0.68.3`** or later.
- While a resource usage target is in force, the usage shown on the machine page, the resource trends and the disk usage alerts include what the Agent added. Reset it before diagnosing performance or planning capacity.
- Upgrading from 0.67.3 or earlier, read the upgrade notes of [v0.67.4](https://github.com/xy-xxy/jarpilot/releases/tag/v0.67.4) first.

## Not yet verified

- Resource usage targets were verified with Server and Agent unit tests, the race detector and headless Chrome, and on one Ubuntu 24.04 virtual machine (arm64, 2 cores, 2 GB): topping up, giving way, cleaning up after a crash, expiry and stopping. They were not yet tried on real Windows, other Linux distributions, 32-bit systems or production load; the disk placeholder was tried on ext4 only on that machine, not yet on xfs, btrfs or large data disks.
- Linux mounted data disk remounting/reformatting and the new database engines were verified through unit, race and headless Chrome suites, not yet across every Linux distribution and live production database version.
