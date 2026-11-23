//go:build darwin

package sysinfo

// macOS's per-processor Mach API needs cgo; this project builds pure Go
// binaries. Do not fabricate per-core values from the aggregate load.
func perCoreCPUPercent() []float64 { return nil }
