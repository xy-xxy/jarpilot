# JarPilot v0.63.1 Release Notes

A fix release for v0.63.0: drawers that would not close, a memory bound for file downloads, and refinements to the home page and the machine file tree. See [v0.63.0](https://github.com/xy-xxy/jarpilot/releases/tag/v0.63.0) for the feature overview.

## Highlights

- **Drawers close again:** the release-history and multi-node compare drawers ignored their close button (introduced in v0.63.0).
- **Download memory bound:** one file download keeps at most 64 MiB of not-yet-sent content in Server memory. Previously, while one chunk was late, later chunks kept accumulating up to the size of the file. Typical links keep their speed; links above about 60 MB/s with chunks stalling for seconds can be slower than v0.63.0 (simulated, 1 in 100 chunks stalled: 1 s 54 → 50 MB/s, 3 s 41 → 22 MB/s).
- **Machine file tree:** folders expand with ▸/▾ left of the icon; clicking a text file name opens it; "copy path" appears on files only; the path box follows expand/collapse and is what "upload" and "up" act on; long names are shortened and buttons stay on one line.
- **Home page:** sampling interval, backup download and restore moved to the right of the controller information title row.

## Upgrade notes

- All changes are in the Server: **only the Server needs upgrading.** The Agent is unchanged apart from its version number; v0.63.0 Agents can stay.
- From v0.62.x or older, follow the v0.63.0 upgrade notes: Server before Agents, keep the original `--data-dir`, and upgrade the jump host's Agent to 0.63.0 or newer for the jump-host speed-up.
- Data file formats are unchanged and interchangeable with v0.63.0.

## Assets and validation

Built with Go 1.20.14 and `CGO_ENABLED=0`. Assets include 12 Server/Agent binaries for Windows, Linux, and macOS, four offline Agent installation archives, and `SHA256SUMS`. Validation: all Go tests, race checks, 39 browser regression tests and 92 end-to-end checks passed; Agent code is identical to v0.63.0. Cross-compilation is not runtime validation on every target OS.
