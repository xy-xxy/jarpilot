# JarPilot v0.64.0 Release Notes

Adds Dameng CDM deployment, Nacos run modes and database settings, PostgreSQL / SQL Server connections, deletion of service files, disk mounting and pre-install trial runs, extends machine and controller metrics, and rearranges the main pages.

## Highlights

- **Dameng CDM cache (Linux only):** deploy from the official RPM or an archive of an installation directory, optionally with a license file. RPM scripts are not executed and root is not required.
- **Packages accepted directly:** Redis, MinIO and RustFS accept `.rpm`, `.zip` and `.tar.gz` besides the program file. Source archives and programs for another OS or CPU are rejected before installation, with the reason.
- **Trial run before install:** the program is run once with `--version` on the target machine. If it cannot run, deployment is cancelled, nothing is left behind, and the cause is reported (page size, missing shared libraries, outdated OS, noexec mount and others).
- **Redis / CDM pages:** shows connection, memory and persistence state; edits bind address, port, password, memory, AOF, RDB and related settings.
- **Nacos run modes:** choose standalone, standalone with an external database, or cluster at deployment; switch an existing Nacos under "Edit → Overview". Fixes startups that followed the package's default cluster mode and failed with `db.num is null`.
- **Nacos database:** MySQL, PostgreSQL, Oracle, SQL Server and DM; set at deployment and changed at any time later. Test the connection, create the tables, upload datasource plugins and JDBC drivers, or return to the embedded database. Existing data is not migrated. **DM only needs its JDBC driver**: the Agent generates the plugin to match the Nacos version, and translates Nacos' MySQL schema.
- **Database connections:** PostgreSQL and SQL Server join the machine's connections, with status checks, SQL console, transactional batches and table editing.
- **Delete files together with a service:** everything is kept by default and directories holding data are never preselected; items are selected one by one and confirmed by typing the service name. Files used by other services, system directories, custom data directories and adopted installations are never deleted.
- **Disk mounting (Linux only):** click the physical disk card to mount an existing file system, or format an empty disk and mount it, optionally via `/etc/fstab` at boot. Root disks, LVM, software RAID, encrypted volumes, swap and partitioned disks are shown but not modified.
- **More metrics:** machine cards add load, swap, the fullest mount point (including inodes), IOPS, TCP connections and clock offset. The controller adds disk I/O, network and machine connection cards, plus process memory, free space of the data directory, online accounts and days until the TLS certificate expires.
- **Rearranged pages:** the machine page has Services, Reverse proxy, Databases and Resource history tabs; service state, health, PID and port have their own columns, sortable and filterable; the add-service, edit, log, JDK and reverse proxy drawers are reorganized. The home page remains a single page, with batch Agent upgrade moved below the controller information.
- **Fixes:** initializing the Nacos 3 administrator reported an invalid response although it succeeded; read-only SQL did not actually run in parallel; strings ending with a backslash were reported as unterminated outside MySQL.
- **Service logs:** start failures and exit reasons are written to the service log. `.bak` files created by online editing are never more permissive than the original.

Full list: [CHANGELOG](https://github.com/xy-xxy/jarpilot/blob/v0.64.0/CHANGELOG.md) (Chinese).

## Upgrade notes

- **Upgrade the Server first, then the Agents**, and keep the original `--data-dir`.
- Available after upgrading only the Server: page changes, controller metrics, Redis/CDM configuration pages, mode switching of an existing Nacos, and available memory, IOPS, unhealthy and restart counts on the machine page.
- Requires Agent 0.64.0: direct packages, CDM, trial runs, Nacos mode at deployment, Nacos database settings, PostgreSQL / SQL Server connections, deleting service files, disk mounting, start failure reasons in service logs, and load, swap, mount points, TCP and clock offset. These are unavailable on older Agents; everything else keeps working.
- Disk mounting requires an Agent running as root and is limited to super administrators and administrators with the terminal permission. **Formatting cannot be undone; check device name and size first.**
- CDM services keep the `redis` kind, so older Agents still recognize them after a downgrade.
- From v0.62.x or older, read the [v0.63.0](https://github.com/xy-xxy/jarpilot/releases/tag/v0.63.0) upgrade notes first.

## Not verified

- Nacos 3.2.4 was tested on MySQL 8.4, PostgreSQL 16, Oracle 26ai and DM 8 (tables, start, administrator, publishing); on DM also Nacos 2.5.1, covering tags, search, gray release, history, namespaces and permissions. DM's Oracle compatibility mode, clusters and other releases were not tested. On SQL Server only connection, table creation and the written settings were tested: the official plugin has no release and its current development version does not match Nacos 3.2.4, so starting Nacos was not verified.
- Database connections were tested with MySQL 8.4, PostgreSQL 10 / 16, Oracle 26ai, Azure SQL Edge (SQL Server 15 engine) and DM 8; older SQL Server and Oracle releases were not.
- CDM follows the vendor's installation manual and has not been tested with a real CDM package.
- TCP connections, commit memory, mount points and trial runs were not tested on a real Windows machine.
- Disk features were tested on a Debian 12 VM (ext4 format, mount, mount at boot); xfs formatting, CentOS 7 and Kylin were not tested.
- Trial-run detection of 64K pages on ARM64 was not tested on real hardware.

## Assets and validation

Built with Go 1.20.14 and `CGO_ENABLED=0`. Assets include 12 Server/Agent binaries for Windows, Linux, and macOS, four offline Agent installation archives, and `SHA256SUMS`. Validation: all Go tests, race checks, 41 browser regression tests and 102 end-to-end checks, 92 checks in each direction mixed with the v0.63.1 Server or Agent, and upgrades of Server and Agent from v0.63.1 (services kept running, failed start rolled back), all passed. Cross-compilation is not runtime validation on every target OS.
