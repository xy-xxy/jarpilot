# JarPilot v0.63.0 Release Notes

This release collects the machine file, transfer, deployment, proxy, Agent upgrade, and UI changes since v0.62.0.

## Highlights

- **Faster jump-host transfers:** uploads and downloads through `via://` jump hosts no longer wait a full round trip per 64 KiB. With both the Server and the jump-host Agent upgraded, high-latency throughput improves roughly 20–30× (measured at 600 ms RTT: 48 KB/s → 1.2 MB/s). Reverse-connected Agents resume interrupted HTTP downloads.
- **Alerts and history:** a home-page alert list (service crashes, restart failures, health-check failures, nodes offline, disks filling up) with acknowledgement, and 7 days of CPU, memory, disk and per-service memory charts on each machine page. No Agent upgrade required.
- **Release history with batch rollback, multi-node compare, controller backup/restore:** roll a whole release back to the previous JARs in one step, diff same-named services across machines, and let the super administrator download a backup and restore it on the next restart.
- **Files and transfers:** Browse, upload, download, edit, move, rename, and delete machine files with confirmation; download directories as ZIP files. Upload and Agent pull concurrency adapts to throughput and retries, up to 64 workers. Downloads fetch chunks concurrently and expose progress, cancellation, and recent history.
- **Frontend and JAR deployment:** Folder uploads back up the old frontend tree and replace it with a validated new tree, removing stale hashed assets. Individual file uploads still replace only selected files. JAR updates now return by default after the Agent accepts the restart request; health verification with failure rollback remains an option.
- **Proxies and databases:** Database port forwarding has more tolerant high-latency waits and a two-hour maximum lifetime, while still closing after ten minutes without data. Web proxies reuse short-lived upstream connections. The SQL console supports up to 64 independent read-only queries in parallel; multi-statement scripts remain sequential within one rollback-on-error transaction.
- **Agents and access:** The browser can compress an original Agent executable for upgrade. Mutations on that node pause during upgrade, while jump-host relay traffic no longer falsely blocks jump Agent upgrades. Machine file and web-proxy operations can be granted independently of the machine-list menu; per-account node access still applies.
- **Reverse proxies and UI:** Discover live nginx or Crest processes by PID and fill confirmed executable/configuration paths. Text output has a copy action, Ctrl+F searches the current editor/output or the full page, and sidebar, backup menus, and monitoring layouts have been refined.
- **Reliability:** Account, role, and credential-bearing configuration files are now written atomically, so a power loss or killed process can no longer leave them truncated.

## Upgrade notes

- Upgrade the **Server before Agents**. The new Server works with older Agents and the new Agent with older Servers; the jump-host speed-up needs the **jump host's Agent** upgraded too.
- Source builds now inject the version with `-X jarpilot/internal/version.Version=...` (`build.sh` updated); custom build scripts must follow or binaries report `dev`.
- New data files (`events.json`, `releases.json`, `metrics/`) are ignored by older Servers, so downgrading still starts normally.

Upgrade the Server first, then Agents that need the new features, retaining their original `--data-dir`. Complete frontend folder replacement requires both sides to be updated and removes files absent from the new build; the pre-update ZIP can be rolled back. Older Agents retain their previous JAR health-verification behavior. Crest discovery only reads a live process and fills the form; saving does not restart the PID. The Crest management URL/token must still be configured separately.

Temporary database forwarding still requires a client source IP/CIDR allowlist and database-native authentication. Client-to-Server encryption depends on the database protocol configuration. Temporary proxies close when the Server stops or restarts.

## Assets and validation

Built with Go 1.20.14 and `CGO_ENABLED=0`. Assets include 12 Server/Agent binaries for Windows, Linux, and macOS, four offline Agent installation archives, and `SHA256SUMS`. Validation covers all Go tests, race checks, browser regression tests, and the end-to-end suite. For compatibility, the end-to-end suite passed for every new/old pairing of Server and Agent against v0.62.0 and v0.62.28 (including TLS); data directories upgrade and downgrade cleanly; Agent upgrades keep business process PIDs; Server self-upgrade keeps configuration and nodes. Cross-compilation is not runtime validation on every target OS.
