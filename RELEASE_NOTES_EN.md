# 🚀 JarPilot v0.22.0 Release Notes

This release improves console workflows, node grouping and ordering, and frontend deployments with whole-directory ZIP backups, backup deletion, and lazy file trees. Offline LAN deployments, forward TCP, and reverse WebSocket connections remain supported.

## ✨ Console and service management

- The node-level **Add service** entry opens a drawer for new JAR services, registering or adopting existing JAR services, and Tomcat. Refresh preserves input and selected files; submitted saves and uploads remain bound to their original node after navigation.
- Press Enter in the PID field to inspect a process. Validation errors provide visible feedback and focus the relevant field. Adoption still requires the actual Java/Javaw PID, not its service wrapper; enter the original working directory manually when Windows cannot report it.
- The console adapts to desktop and narrow viewports and browser zoom, with wrapping toolbars, a collapsible sidebar, single-column forms, local table scrolling, and constrained drawer widths. Alternating white/gray service rows preserve selection and drag indicators.
- Service selection supports select-all within the current filter, hidden-selection counts, and batch start/stop/restart. Operations retain the node and service list confirmed before execution.
- Resize columns or reorder services by dragging or keyboard, with reset controls. Service order is stored per node in the current browser; column widths are shared within that browser. Display settings do not change service startup order.

## 🗂️ Agent groups and two levels of ordering

- Create, rename, delete, and assign custom groups. Ungrouped nodes stay at the root, which is **fixed at the top**. Deleting a group moves its members to the root without removing nodes.
- Reorder custom groups and nodes within each group independently by dragging or `Alt + ↑ / ↓`, or restore name order. Online and offline nodes are supported. Sorting is paused during search, and stale membership requests are rejected.
- With manual ordering enabled, new groups and new or moved-in nodes append to the end; renaming preserves position. Groups, membership, and both ordering levels are stored in the Server's `node_groups.json`, shared across browsers, and preserved through refresh, reconnection, and restart.

## 🗜️ Frontend backups and backup deletion

- Before an upload update, the entire previous contents of the selected frontend directory are saved as a ZIP. Compressed transfers and individual-file uploads share one backup per update. A missing or empty directory is explicitly skipped; backup failure prevents overwriting.
- ZIPs are stored under the Agent data directory at `backups/<service>/web/<directory-id>/`, retaining the latest **five** per service and actual directory. The UI displays path, time, and size and retains the backup notice after an upload failure.
- Administrators can confirm deletion of individual historical JAR backups or frontend ZIPs. Deletion is limited to one file in the corresponding backup directory, rejecting path escapes, links, directories, and files configured as a current service JAR. Deletion is coordinated with updates and rollbacks.
- Deleting a ZIP immediately invalidates its upload receipts. Expired receipts, missing backups, or changed target directories also prevent further overwrites.
- ZIPs support manual extraction and recovery. Frontend deployment still overwrites files individually, does not remove files absent from the new version, and is not an atomic batch deployment. Recovery from backup may be necessary after failure.

## 🌳 Frontend and reverse-proxy file trees

- Frontend files and nginx/crest configuration files support lazy expansion, empty and deeply nested directories, pages of up to 1,000 entries, and **Load more**. Refresh preserves expanded directories.
- File operations use complete relative paths and retain their original node. Proxy trees use the effective configuration directory and preserve the 1 MiB online-read limit and configuration-test-before-reload workflow. Directories and links are not deleted as ordinary files.
- Older Agents can display a compatibility tree built from existing flat-list data. Legacy listing APIs remain compatible; full lazy expansion and pagination require an Agent update.
- Failed proxy configuration saves no longer switch the active configuration directory in memory.

## 🛡️ Security and upgrade guidance

1. **Update both Server and Agent for the complete feature set.** Node grouping and both group and node ordering require only a Server update. An older Agent without frontend backup support prompts for an upgrade and blocks unprotected frontend overwrites.
2. Back up configuration, applications, and required backup history, especially the Server's `node_groups.json` and the Agent's `backups/`. Keep the original startup arguments and **`--data-dir`**; do not inadvertently select a new empty data directory.
3. Existing group metadata is readable, but saving writes the **v2** format containing ordering. When downgrading to a Server that cannot read this format, also restore the pre-upgrade `node_groups.json`. Binary rollback does not restore configuration or backup data.
4. Agents with process-handoff support continue to preserve managed JAR PIDs during upgrades when protection checks pass. The first migration from an Agent without the handoff protocol still requires a maintenance window. Ordinary Agent stop, restart, or uninstall operations still stop managed services.
5. Token authentication, administrator permissions, browser-origin checks, and auditing remain enforced. Failed ordering saves do not publish unpersisted state. Backups and deletion validate paths, file types, and current JAR references. Administrator access still permits configuration-file operations and is not an application-directory sandbox.

## 📦 v0.22.0 build and assets

```bash
GO=go1.20.14 VERSION=0.22.0 ./package.sh
```

`package.sh` builds all binaries first. This release uses **Go 1.20.14 with CGO_ENABLED=0**, retaining the Windows 7 compatibility target. Release assets include:

| Asset | Contents |
|---|---|
| 12 binaries | Six targets each for Server and Agent: Windows amd64/386, Linux amd64/arm64, and macOS amd64/arm64 |
| Four Agent offline packages | Windows amd64/386 ZIPs; Linux amd64/arm64 tar.gz archives |
| `SHA256SUMS` | SHA-256 checksums for release assets; verify before installation or replacement |

## ✅ Validation scope

Build and regression entry points for this release:

```bash
go1.20.14 test ./...
go1.20.14 test -race ./internal/agent ./internal/server
go1.20.14 vet ./...
GO=go1.20.14 ./scripts/e2e.sh
for test_file in scripts/test-*-ui.js; do node "$test_file" || exit 1; done
```

The end-to-end script starts isolated instances and invokes the frontend-backup, group-ordering, and proxy-file-tree integration scripts. Additional checks include Server-upgrade, Agent-handoff, and data-directory scripts. Coverage includes permissions, paths, concurrency, persistence failures, operations across node changes, file trees, backups and deletion, and layout interactions. Browser scripts require Node.js and Chrome/Chromium.

Cross-compilation does not establish runtime validation on every target operating system. Verify the release in your own Windows/Linux/macOS deployment environment before upgrading production services.
