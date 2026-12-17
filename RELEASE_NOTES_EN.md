# JarPilot v0.68.4 Release Notes

This release (since `v0.68.3`):

- fixes Crest exiting with `SIGPIPE` after `jarpilot-agent` upgrades or restarts by binding reverse-proxy `stdout`/`stderr` directly to a `console.log` file descriptor on disk (and running in a detached `setsid` session on Unix) instead of piping through the Agent process;
- adds an optional **Auto-restart on unexpected exit (`异常退出自动拉起`)** watchdog toggle (off by default) for reverse proxies, restarting crashed or rebooted proxies automatically with exponential backoff while pausing supervision across manual stops and Agent upgrades.

## Highlights

- **Detached `console.log` file-descriptor startup for reverse proxies (fixes Crest `SIGPIPE` on Agent upgrade/restart):**
  - Previously, `nginxStart` captured reverse-proxy output through an in-memory `io.Writer` pipe held by the Agent. When the old Agent exited during an upgrade or restart, closing the pipe read end caused Go-based proxies such as Crest to terminate with `SIGPIPE` on their next write to `stdout`/`stderr` (for example, `net/http.Server` logging a TLS handshake error to `os.Stderr`).
  - `nginxStart` now attaches `cmd.Stdout` and `cmd.Stderr` directly to an `*os.File` for `console.log` (closing the parent handle immediately after `cmd.Start()`), and runs the child in its own session (`Setsid: true` on Linux/macOS; `DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP` on Windows). Reverse proxies now keep their original PID and continue logging across Agent upgrades, restarts, and crashes.
  - Log location: `<binDir>/log/console.log` for Crest and `<prefix>/logs/console.log` for nginx, viewable and clearable under **Reverse proxy → Logs** (falling back to `<agent-data-dir>/logs/nginx-console.log` for prefixless system nginx or unwritable directories). Logs rotate to `.1` above 50 MiB on start, refuse symlinks and special files, and still report startup failure output (including GBK/GB18030 decoding) when a process exits within the 3-second startup window.
- **Optional reverse-proxy auto-restart watchdog (`异常退出自动拉起`, off by default):**
  - Can be enabled in **Reverse proxy → Manage → Settings** or during **Deploy from uploaded package** (`PUT /api/nodes/{id}/nginx` and `/nginx/upload` `auto_restart`), supported on both reverse-WebSocket and forward-dialed Agents.
  - Checks every 5 seconds and automatically restarts the reverse proxy after an unexpected exit or machine reboot. Clicking **Stop** on the page pauses supervision (`nginx_watch.json` in the Agent data directory) until **Start** is clicked again; turning the option on adopts an already-running proxy immediately, or waits for the first **Start** when stopped or switched to another binary.
  - Skips restarts while an Agent upgrade is in progress and seamlessly adopts the running proxy afterward without restarting it; disabling the toggle or stopping `jarpilot-agent` never stops a running reverse proxy.
  - Retries failed starts with 5s → 10s → 20s → 40s → 60s backoff, avoids duplicate launches when a foreground child started by the current Agent is still alive with an unreadable status/PID file, refreshes proxy card status immediately after quick start/stop, and displays live watchdog status, restart count, failure count, and token-redacted last failure reason in both the **Reverse proxy** tab and management drawer.

See the [CHANGELOG](https://github.com/xy-xxy/jarpilot/blob/v0.68.4/CHANGELOG.md) for the full list.

## Upgrade notes

- **Upgrade the Server first, then Agents**, always keeping the existing `--data-dir`.
- **Restart existing Crest instances once after upgrading from `0.68.3` or earlier**: a Crest process started by a `0.68.3` or older Agent is still attached to that old Agent's anonymous pipe and will exit one final time when the old Agent exits during upgrade. Start it once on `0.68.4` (and optionally enable **Auto-restart on unexpected exit**); subsequent Agent upgrades and restarts will leave it running uninterrupted.
- `console.log` records whatever the reverse proxy writes to `stdout`/`stderr` (for example, if Crest prints its management URL with a token at startup), and is readable by accounts permitted to view reverse-proxy logs.
- **Auto-restart on unexpected exit** requires both the Server and target Agent on **`0.68.4`** or later; older Agents keep the checkbox disabled in the UI.
- Upgrading from 0.67.3 or earlier, read the upgrade notes of [v0.67.4](https://github.com/xy-xxy/jarpilot/releases/tag/v0.67.4) first.

## Not yet verified

- Verified via Server and Agent unit tests, `-race` concurrency suites, `scripts/e2e.sh`, headless Chrome UI regression scripts, and a Linux VM (systemd-managed Agent, simulated Crest Go binary, and real nginx) covering Agent upgrade/restart survival, crash and VM reboot auto-restart, and manual-stop pause; not yet tested on a real Windows host or against the production Crest binary.
