//go:build linux

package sysinfo

import (
	"os"
	"strconv"
	"strings"
	"time"
)

func parseCoreCPUStats(data string) []cpuTicks {
	var cores []cpuTicks
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || !strings.HasPrefix(fields[0], "cpu") || len(fields[0]) == 3 {
			continue
		}
		if _, err := strconv.Atoi(fields[0][3:]); err != nil {
			continue
		}
		var sample cpuTicks
		valid := true
		for i, raw := range fields[1:] {
			value, err := strconv.ParseUint(raw, 10, 64)
			if err != nil {
				valid = false
				break
			}
			sample.total += value
			if i == 3 || i == 4 {
				sample.idle += value
			}
		}
		if valid {
			cores = append(cores, sample)
		}
	}
	return cores
}

func readCoreCPUStats() []cpuTicks {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return nil
	}
	return parseCoreCPUStats(string(data))
}

func perCoreCPUPercent() []float64 {
	first := readCoreCPUStats()
	if len(first) == 0 {
		return nil
	}
	time.Sleep(500 * time.Millisecond)
	second := readCoreCPUStats()
	if len(first) != len(second) {
		return nil
	}
	usage := make([]float64, len(first))
	for i := range first {
		if second[i].total <= first[i].total || second[i].idle < first[i].idle {
			return nil
		}
		total := float64(second[i].total - first[i].total)
		usage[i] = 100 * (1 - float64(second[i].idle-first[i].idle)/total)
		if usage[i] < 0 {
			usage[i] = 0
		}
		if usage[i] > 100 {
			usage[i] = 100
		}
	}
	return usage
}
