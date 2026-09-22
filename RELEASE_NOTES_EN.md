# 🚀 JarPilot 0.21.0 Release Notes

JarPilot 0.21.0 is designed for offline LAN deployments. This release focuses on Agent process handoff, adopting existing JAR services, log management, executable-relative data directories, and stronger security boundaries.

## ✨ Highlights

### 🔄 Agent upgrades that preserve business processes

- Agents that support protocol 1 record PID, process identity, startup state, and restart counters during an upgrade.
- The old Agent pauses supervision while business processes remain running. The new Agent verifies PID and process identity before resuming supervision.
- Existing stdout/stderr handles and manual start/stop state are preserved. A service manually stopped before the upgrade is not started just because `auto_start` is enabled.
- Linux systemd, macOS launchd, and Windows Job Object protections are checked first. The upgrade is refused when child-process survival cannot be verified.
- The first migration from an older Agent to 0.21.0 requires a maintenance window. Ordinary `stop`, `restart`, and uninstall operations still stop managed services.

### 🧩 Adopt existing services

- **Register an existing JAR**: enter an absolute path on the target machine. The service is saved stopped and is not started automatically.
- **Adopt a running JAR**: enter a PID, inspect it, then confirm adoption.
- The Agent verifies a real `java`/`javaw` executable, an explicit `-jar` launcher argument, the JAR file, and the process identity. PID reuse, non-Java processes, mismatched paths, and duplicate adoption are rejected.
- Adoption keeps the existing PID, stdout/stderr, and log location. It does not reconstruct the complete original environment automatically.

### 📝 Log clearing and audit

- Clear service, Agent, Agent-upgrade, nginx/crest, Server, and Server-upgrade logs.
- Clearing truncates the original file in place, preserving the file and open descriptors so running processes can continue writing.
- Current and rotated files are supported. Custom files are limited to `.log`, `.out`, `.err`, and recognized rotated names.
- Symlinks, multiple hard links, special files, JARs, and common configuration files are rejected.
- “Clear audit log” clears both the current and rotated audit files, then records the clear operation itself.
- Clearing is administrator-only, requires confirmation, and is audited.

### 📁 Executable-relative data directories

The default data directory is now beside the real executable:

```text
jarpilot-server.exe  → jarpilot-server/
jarpilot-agent.exe   → jarpilot-agent/
```

On Linux/macOS, keep the distribution filename or use a `.bin` suffix to avoid a collision between an extensionless executable and its same-name data directory. Directory precedence is `--data-dir` → `JARPILOT_SERVER_HOME`/`JARPILOT_HOME` → the executable-relative default. Existing installations keep their registered `--data-dir` and are not migrated automatically.

### 🛡️ Additional improvements

- Online Server and Agent upgrades validate product, platform, version, SHA-256, and upgrade protocol.
- Forward TCP file transfer continues to reuse the control connection and does not require an Agent HTTP callback.
- Sensitive-file permissions, process identity, path boundaries, symlink handling, origin checks, and request-size limits are strengthened.
- Regression coverage now includes Server upgrades, Agent handoff, existing-service adoption, log clearing, and data-directory rules.

## ⚠️ Upgrade guidance

1. Back up Server/Agent configuration, application files, JDKs, TLS files, and database connection settings.
2. Schedule a maintenance window for the first migration of an old Agent to 0.21.0. Process-preserving online upgrades are available afterward.
3. Before adopting an externally managed process, coordinate the original supervisor/systemd/script so two managers do not start the same JAR.
4. A `202 Accepted` response from Server online upgrade means that the task was created, not that the upgrade succeeded. Wait for the UI to confirm the new process is listening and ready.
5. Binary rollback does not roll back data or configuration migrations. Keep an independent backup before upgrading.

## ✅ Validation

```bash
go1.20.14 test ./...
go1.20.14 test -race ./internal/agent ./internal/server
go1.20.14 vet ./...
GO=go1.20.14 ./scripts/e2e.sh
GO=go1.20.14 E2E_TLS=1 ./scripts/e2e.sh
GO=go1.20.14 python3 scripts/test-agent-preserve-upgrade.py
GO=go1.20.14 python3 scripts/test-server-upgrade.py
node scripts/test-existing-service-ui.js
node scripts/test-log-clear-ui.js
node scripts/test-server-update-ui.js
node scripts/test-dial-ui.js
```

## 📦 Build artifacts

```bash
VERSION=0.21.0 ./build.sh
VERSION=0.21.0 ./package.sh
```

The build produces 12 cross-platform binaries and four Agent offline installation packages, all built with Go 1.20.14.
