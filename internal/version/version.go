// Package version holds the release version shared by the Server and Agent
// binaries. build.sh sets it with -ldflags "-X jarpilot/internal/version.Version=...".
package version

var Version = "dev"
