# JarPilot v0.62.0 Release Notes

This release includes multi-JAR deployment, configurable roles, machine monitoring improvements, and temporary database port forwarding developed since v0.60.1.

## Highlights

- **Multi-JAR deployment:** Select several JARs, match files to services automatically or manually, and select same-name services on other machines for each file. Deployments run in file and machine order with the existing preflight, backup, restart validation, and rollback behavior. Later steps stop after a failure. Transfer timeouts scale with each file's size.
- **Roles and accounts:** The super administrator retains fixed full access. The built-in developer and operator roles can be edited, and custom roles can bind menus and operations to accounts. Machine-list and monitoring permissions are separate. The UI and Server both enforce grants. Account creation and personal password changes use dialogs; per-account reset, node access, and deletion appear under More.
- **Temporary database TCP forwarding:** Manually expose a saved MySQL, Oracle, DM, or Redis connection through a random Server port. Multiple connections can be active at once; reopening the same connection allocates a new port. A client source IP/CIDR allowlist is required. A proxy closes after 10 minutes without transferred data, after 30 minutes total, or when the Server stops. The database-proxy permission is independently assignable and remains subject to node visibility.
- **Monitoring and UI:** Physical-disk bars now show used space relative to total capacity. Usage that cannot be reliably attributed to one disk is shown as unavailable. Machine local time uses a consistent display format. Proxy action buttons share the current button style, and native console buttons use the shorter Page label.
- **Documentation:** New illustrated system operations and Windows/Linux Agent installation guides.

## Upgrade notes

Upgrade the Server first, then Agents that need the new features, preserving their existing `--data-dir`. Back up `users.json` and the new `roles.json` before upgrading. Accounts bound to an edited role must sign in again. Multi-JAR transfer improvements and physical-disk usage require both sides to be updated; database forwarding requires an encrypted Server–Agent control channel.

The forwarding listener carries native database TCP. Database authentication is still required, and encryption between the client and Server depends on the database protocol and client configuration. Limit client source addresses and open only the assigned temporary Server port. Usage for multi-disk or unidentifiable filesystems is not estimated.

## Assets and validation

Built with Go 1.20.14 and `CGO_ENABLED=0`. Assets include 12 Server/Agent binaries for Windows, Linux, and macOS, four offline Agent installation archives, and `SHA256SUMS`. Validation includes all Go tests, `go vet`, browser regression scripts, a database-proxy race test, a real Redis forwarding integration test, and the end-to-end suite. Cross-compilation does not establish runtime validation on every target OS.
