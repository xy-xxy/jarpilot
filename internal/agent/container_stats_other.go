//go:build !linux

package agent

import "time"

// Elsewhere containers run in a virtual machine, out of the Agent's sight.
func containerMemory(int) uint64                 { return 0 }
func containerCPUTime(int) (time.Duration, bool) { return 0, false }
func containerHostPID(int) bool                  { return false }
