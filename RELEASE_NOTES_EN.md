# JarPilot v0.68.1 Release Notes

This release:

- adds offline Linux system package installation (**Machine actions → Install system packages**), letting administrators upload `.tar.gz` / `.tgz` / `.zip` dependency bundles up to 2 GiB, run an offline dry-run preflight with core library warnings, confirm and stream batch installation logs, and copy installed executable paths;
- fixes middleware consoles, relayed child Server pages, and machine web proxies getting stuck on "正在打开控制台…" or rejecting same-site POST/WebSocket requests when HTTPS is enabled on the Server;
- fixes **JDK management → Import certificate into JDK** failing with "该路径不支持分片上传" (staged upload unsupported), with automatic fallback when forwarding to `<= 0.67.4` child Servers;
- fixes **Account management → Machine access** failing with HTTP 400 when granting machines managed by child Servers, preserves existing child machine grants while a child Server is temporarily offline, and adds readable labels for account and role management entries in the operation log;
- raises the database SQL command size limit from `64 KiB` to `1 MiB` and the multi-statement batch transaction limit from `20` to `200` statements (keeping the `500`-row result cap), with matching query and MySQL/Dameng socket timeout increases;
- adds the `jarpilot_large_upload` MCP tool (and automatic fallback in `jarpilot_upload`) to generate ready-to-run `curl` streaming upload commands with 30-minute, single-path `jpupl_…` upload tickets without echoing permanent MCP tokens;
- adds a **Select mismatched (`选不一致`)** button to each platform card header in home-page **Batch upgrade Agent**, selecting only upgradeable machines whose Agent version differs from their owning Server.

## Highlights

- **Offline Linux system package installation (`Machine actions → Install system packages`):**
  - Shown on Linux machines only (disabled when the Agent is offline or older than 0.68.1; hidden on Windows and macOS). The drawer displays the target machine's distribution and version, kernel version, architecture (such as `x86_64 (amd64)` or `aarch64 (arm64)`), package family (RPM or DEB), and detected package managers (`dnf`, `yum`, `rpm`, `apt-get`, `dpkg`). If the Agent is not running as root or lacks required package tools, the environment header stays visible and explains why uploads are unavailable.
  - Built-in preparation guide explaining how to collect full dependency sets from a matching minimal networked environment of the same distro, minor version, and architecture (`dnf download --resolve --alldeps` or `repotrack` for RPM; `apt-get update && apt-get install --download-only -y` in a minimal container for DEB), while noting internal mirrors or container deployments as alternatives.
  - Accepts `.tar.gz`, `.tgz`, and `.zip` archives up to 2 GiB via chunked resumable upload (including PAX extended headers). The Agent parses RPM headers and DEB `control` metadata in pure Go (with `dpkg-deb -f` fallback for `xz`/`zst` control archives), rejects mixed RPM/DEB archives, source packages, duplicate package names, and incompatible architectures, compares versions using standard RPM EVR and Debian version rules to skip packages already installed at the same or newer version on the host, and runs a fully offline dry-run preflight on pending packages. Failed preflights clean up temporary files immediately without touching the system.
  - Displays separate tables of packages to be newly installed and existing packages to be upgraded, and raises a prominent red warning whenever core system libraries (`glibc`/`libc6`, `openssl`/`libssl`, `systemd`, `kernel`, `pam`, `rpm`/`dpkg`/`apt`/`dnf`/`yum`, etc.) would be upgraded.
  - Requires explicit risk confirmation (irreversible installation and root package scripts) before running the batch install in the background. Live logs stream by byte offset; closing the drawer does not interrupt installation and reopening resumes progress. Afterwards, the drawer lists packages that actually changed and executable paths from those packages (with one-click copy), reminding operators to restart affected JAR services after updating machine environment variables.
  - Reuses the `machine.terminal` permission (including child Server forwarding), writes full audit records (`preflight`, `install`, `cancel`, and completion `END`), and enforces mutual exclusion with Agent self-upgrades in both directions.
- **Middleware consoles and machine web proxies under HTTPS:**
  - Rewrites absolute `Location` redirects pointing to the browser's proxy port or the forwarded upstream address (including HTTPS child Servers on default port 443) back to the browser's scheme and host, preventing browsers from blocking HTTPS-to-HTTP form redirects on "正在打开控制台…".
  - Keeps TLS state visible to the HTTP server on connection-counted machine web proxy ports so same-site POST submissions and WebSockets succeed under HTTPS.
- **JDK certificate import staged upload fix:**
  - Marks `POST /api/nodes/{id}/jdks/{name}/certs` as staged-upload capable (missed when browser uploads switched to chunked staging in 0.67.2), fixing the "该路径不支持分片上传" error in **JDK management → Import certificate into JDK**. When a 0.68.1 parent Server imports a JDK certificate onto a machine managed by a 0.67.4 or earlier child Server, it automatically falls back to `multipart/form-data` without requiring the child Server or Agent to be upgraded first.
- **Child Server machine access grant fix:**
  - Includes machines from direct and nested child Servers when validating `PUT /api/users/{username}/nodes`, fixing the HTTP 400 (`机器 "…" 不存在`) error in **Account management → Machine access**. Existing child machine grants are preserved and listed in the editor even before an offline child Server syncs its machine list, and account/role management operations now show localized names in the operation log.
- **Higher SQL size and batch transaction limits:**
  - Raises the maximum SQL / command size in the web SQL console and `POST /api/nodes/{id}/db/{name}/query` (including MCP `jarpilot_api` calls) from `64 KiB` to `1 MiB`, and increases multi-statement batch transactions from `2–20` to `2–200` statements (the `500`-row returned-row limit is unchanged). Execution timeouts (`55 s` single query, `180 s` batch on the Agent; `60 s` / `210 s` on the Server) and underlying MySQL / Dameng driver I/O timeouts are raised accordingly, while audit entries continue to cap recorded SQL text at `64 KiB` with total byte length noted.
- **MCP large-file upload helper (`jarpilot_large_upload`):**
  - Adds `jarpilot_large_upload` to `tools/list` (and returns the same command automatically when `jarpilot_upload` is called with > `16 MiB` or empty content), minting a 30-minute, single-path `jpupl_…` credential after verifying the account's upload permission and outputting a ready-to-run `curl` streaming upload command (up to `2 GiB`) without exposing the permanent `jpmcp_…` token in model context (the permanent token remains valid as well).
- **Batch Agent upgrade `选不一致` (select mismatched) button:**
  - Adds a **选不一致** button in the top-right corner of every platform card under **Batch upgrade Agent** on the home page to select all upgradeable machines on that platform whose Agent version differs from their owning Server (excluding matching, currently upgrading, or legacy non-preserving Agents, and automatically disabling the button on platforms with no mismatched machines).

See the [CHANGELOG](https://github.com/xy-xxy/jarpilot/blob/v0.68.1/CHANGELOG.md) for the full list.

## Upgrade notes

- **Upgrade the Server first, then Agents**, always keeping the existing `--data-dir`.
- The HTTPS console/web proxy fixes, JDK certificate import fix, child Server machine access fix, `jarpilot_large_upload` MCP tool, and batch Agent upgrade `选不一致` button require upgrading the Server only; single SQL statements above 64 KiB work after upgrading the Server, while batch transactions above 20 statements or 64 KiB (and extended query timeouts) also require upgrading the target Agent; offline system package installation requires upgrading both the Server and target Linux Agents (running as root).
- System package installations cannot be rolled back automatically. Always build dependency bundles in a minimal environment matching the target machine's exact distribution, minor release, and architecture, and review any core library upgrade warnings carefully before confirming installation.
- Upgrading from 0.67.3 or earlier, read the upgrade notes of [v0.67.4](https://github.com/xy-xxy/jarpilot/releases/tag/v0.67.4) first.

## Not yet verified

- Offline system package preflight and installation flows were verified via unit tests, race detector tests, mocked package managers, and headless Chrome UI tests, not yet across live air-gapped Linux VMs of every distribution with full browser dependency bundles.
- HTTPS continues to be verified locally and with headless Chrome rather than production multi-intermediate public certificate chains across all browsers.
