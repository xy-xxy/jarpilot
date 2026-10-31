# JarPilot v0.60.1 Release Notes

This release includes the console, transport security, monitoring, and upgrade changes developed since v0.56.0.

## Highlights

- JarPilot-owned API request and response bodies, Agent control data, and file streams use application-layer encryption. Native Nacos, MinIO, and Crest pages are outside this scope. Use HTTPS on untrusted networks to protect browser code from active modification.
- The forward control listener temporarily bans a source IP for 10 minutes after repeated authentication failures. Direct-dial nodes gain an immediate reconnect action and a compact More menu.
- A compact island layout and consistent buttons and inputs improve node permissions, batch upgrades, service ordering, and drawers. Platform-specific Agent upgrade lists retain their scroll position across refreshes.
- Machine cards show CPU, memory, physical disks, disk I/O, network, and managed-service metrics. Per-core CPU bars, a memory ring, physical-disk bars, and service trends are available. The system card shows the Windows version or Linux distribution, OS bitness, kernel, and uptime.
- Slow-link Agent upgrades allow longer waits and retry selected file blocks. Server and Agent upgrades retain at most 10 recent old-binary backups.
- Middleware edit forms show relevant fields. Native console pages open through a one-use authorization ticket, resolving cross-port browser restrictions. Deleting a file preserves expansion of other file-tree branches.
- The MySQL, Oracle, and DM SQL console accepts up to 20 semicolon-separated statements in one transaction and rolls back when a statement fails. Batch mode rejects DDL, explicit transaction commands, and stored procedures. Nontransactional tables such as MyISAM cannot guarantee rollback.

## Upgrade notes

Upgrade the Server first, then Agents that need new capabilities. Older Agents can still connect using their existing protocol, but the new monitoring, encrypted control-channel capability, and SQL batching require a corresponding Agent. Preserve the existing `--data-dir` and back up Server data and Agent configuration, service files, and backups before replacing binaries. Application-layer encryption does not replace HTTPS protection of browser code.

## Assets and validation

Built with Go 1.20.14 and `CGO_ENABLED=0`. Assets include 12 Server/Agent binaries for Windows, Linux, and macOS, four offline Agent installation archives, and `SHA256SUMS`. Validation includes `go1.20.14 test ./...`, `go1.20.14 vet ./...`, frontend scripts, and end-to-end tests. Cross-compilation does not establish runtime validation on every target OS.
