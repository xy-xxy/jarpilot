# Repository Guidelines

## Project Structure & Module Organization
JarPilot manages Java services across offline machines using a Go server and per-machine agents.
- `cmd/jarpilot-agent/` and `cmd/jarpilot-server/`: binary entry points.
- `internal/agent/`: supervision, deployment, configuration, databases, and platform integration; `cli/` contains Cobra commands.
- `internal/server/`: HTTP API, node connections, and audit logging. The embedded UI lives in `web/index.html`.
- `internal/proto/`: shared communication types.
- Tests live beside implementation files as `*_test.go`. `deploy/` contains installers; `scripts/e2e.sh` exercises integration flows. Generated binaries and packages go into ignored `dist/`.

## Build, Test, and Development Commands
Use **Go 1.20.x**, preferably `go1.20.14`, to preserve Windows 7 support. Keep dependencies and language features compatible with this toolchain.
- `./build.sh`: cross-compile both binaries for Windows, Linux, and macOS; set `VERSION` to override the release version.
- `./package.sh`: assemble offline installation archives under `dist/packages/`.
- `go1.20.14 test ./...`: run all Go tests.
- `go1.20.14 test -race ./internal/agent ./internal/server`: check concurrency on a supported host.
- `./scripts/e2e.sh`: build and launch one server plus two agents on macOS/Linux; requires Bash, curl, and Python 3.
- `go1.20.14 run ./cmd/jarpilot-server run --data-dir /tmp/jarpilot-dev-server`: run a foreground development server on port 7700.

After completing each requested change, verify it and run `./package.sh` with Go 1.20.14 to rebuild all 12 platform binaries and all offline installation archives before handing off. The user manages Git; do not create branches, commits, or pull requests unless explicitly requested.

## Coding Style & Naming Conventions
Format Go changes with `gofmt` (tab indentation). Use exported `PascalCase` identifiers, unexported `camelCase`, and lowercase package names. Follow existing descriptive filenames and platform suffixes such as `_windows.go`, `_linux.go`, and `_darwin.go`. Keep platform-specific code isolated. No dedicated formatter or linter configuration is checked in beyond standard Go conventions.

## Testing Guidelines
Use Go's `testing` package, `TestXxx` names, `t.TempDir()` for filesystem isolation, and `httptest` for HTTP handlers. Add regression tests for changed behavior, especially deployment, authentication, path validation, and supervision. Run the end-to-end script for cross-component changes. No coverage threshold is configured.

## Commit & Pull Request Guidelines
The repository has no commits yet, so no established commit convention exists. Use concise imperative subjects, such as `Fix agent reconnect handling`. Keep changes focused. PRs should explain behavior changes, link relevant issues, report validation commands and results, and include screenshots for UI changes. Update `README.md` or `CHANGELOG.md` when user-facing behavior changes.

## Security & Configuration
Keep access tokens, passwords, and runtime data out of commits. Use isolated development data directories. Preserve token authentication, viewer permissions, and file-path validation when extending APIs.
