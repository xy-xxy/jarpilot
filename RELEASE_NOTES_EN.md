# JarPilot v0.65.1 Release Notes

Server and Agent clean up the files left behind by past upgrades.

## Highlights

- **Automatic cleanup of upgrade leftovers:** every upgrade leaves a `.upgrade-helper-*` program next to the executable (about 36 MB for the Agent, 15 MB for the Server), and failed or interrupted upgrades leave `.new-*` and `.failed-*` files. They were never removed. Each start now keeps the files of the latest 15 upgrades and deletes older ones; the first start of 0.65.1 clears what has accumulated.
- Files from the last hour are left alone so that a running upgrade is not affected, and only regular files named after this program with a fixed-format ID are considered.
- `.old-*` backups of replaced programs are unchanged: the latest 10 are kept after a successful upgrade.

For containers, live terminal output and the Linux upgrade fixes see [v0.65.0](https://github.com/xy-xxy/jarpilot/releases/tag/v0.65.0). Full list: [CHANGELOG](https://github.com/xy-xxy/jarpilot/blob/v0.65.1/CHANGELOG.md) (Chinese).

## Upgrade notes

- **Upgrade the Server first, then the Agents**, and keep the original `--data-dir`. Neither depends on the other for the cleanup.
- **From 0.64.0 or older:** Agents on Linux still take about 2 minutes to come back this one time; do not restart them manually meanwhile. CentOS 7, Ubuntu 16.04 and similar systems need the program replaced by hand. See the [v0.65.0](https://github.com/xy-xxy/jarpilot/releases/tag/v0.65.0) upgrade notes.
- From v0.62.x or older, read the [v0.63.0](https://github.com/xy-xxy/jarpilot/releases/tag/v0.63.0) upgrade notes first.

## Not verified

- The cleanup was tested on macOS, not on real Windows or Linux machines.
- The unverified items of v0.65.0 still apply.

## Assets and validation

Built with Go 1.20.14 and `CGO_ENABLED=0`. Assets include 12 Server/Agent binaries for Windows, Linux, and macOS, four offline Agent installation archives, and `SHA256SUMS`. Validation: all Go tests, race checks, 43 browser regression tests and 108 end-to-end checks, 96 checks in each direction mixed with the v0.65.0 Server or Agent, and upgrades of Server and Agent from v0.65.0 (services kept running, failed start rolled back), all passed. Cross-compilation is not runtime validation on every target OS.
