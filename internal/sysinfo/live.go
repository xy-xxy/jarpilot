package sysinfo

import "time"

// Uncached readings for the Agent's resource control loops. Collect is meant
// for display: it sleeps between samples and caches what is slow to read.

// MemUsage returns the machine's physical memory as Collect reports it; total
// is 0 when it cannot be read.
func MemUsage() (total, used uint64) { return memInfo() }

// CPUTimes returns the machine's cumulative idle and total time, summed over
// all processors. Only differences between two readings mean anything: on a
// large machine the sums wrap around. ok is false where the platform has no
// such counters (macOS without cgo).
func CPUTimes() (idle, total time.Duration, ok bool) { return cpuTimes() }

// MemHeadroom returns how much more memory this process could be granted where
// something other than physical memory limits it: the commit limit on Windows
// and on Linux with strict overcommit, and the memory limit of the process's
// control group. ok is false where there is no such limit.
func MemHeadroom() (bytes uint64, ok bool) { return memHeadroom() }

// LocalMounts lists every writable local filesystem, in no particular order.
func LocalMounts() []MountUsage { return readMounts() }

// PathUsage returns the space of the filesystem holding path. Used and
// Available follow df; Available is what an unprivileged process can use.
func PathUsage(path string) (MountUsage, bool) { return pathUsage(path) }
