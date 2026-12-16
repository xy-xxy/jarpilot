//go:build !darwin

package agent

// machineCPUPercent is only needed where sysinfo.CPUTimes has no counters.
func machineCPUPercent() (float64, bool) { return 0, false }
