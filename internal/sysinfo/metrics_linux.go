//go:build linux

package sysinfo

import (
	"os"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func readDiskCounters(path string) (diskCounters, bool) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return diskCounters{}, false
	}
	data, err := os.ReadFile("/proc/diskstats")
	if err != nil {
		return diskCounters{}, false
	}
	return parseLinuxDiskstats(string(data), unix.Major(uint64(st.Dev)), unix.Minor(uint64(st.Dev)))
}

func parseLinuxDiskstats(data string, major, minor uint32) (diskCounters, bool) {
	for _, line := range strings.Split(data, "\n") {
		f := strings.Fields(line)
		if len(f) < 11 {
			continue
		}
		ma, err1 := strconv.ParseUint(f[0], 10, 32)
		mi, err2 := strconv.ParseUint(f[1], 10, 32)
		if err1 != nil || err2 != nil || uint32(ma) != major || uint32(mi) != minor {
			continue
		}
		parse := func(index int) (uint64, bool) {
			value, err := strconv.ParseUint(f[index], 10, 64)
			return value, err == nil
		}
		reads, a := parse(3)
		readSectors, b := parse(5)
		readMS, c := parse(6)
		writes, d := parse(7)
		writeSectors, e := parse(9)
		writeMS, g := parse(10)
		if !a || !b || !c || !d || !e || !g {
			return diskCounters{}, false
		}
		return diskCounters{device: f[2], readBytes: readSectors * 512, writeBytes: writeSectors * 512, reads: reads, writes: writes, readTimeMS: readMS, writeTimeMS: writeMS}, true
	}
	return diskCounters{}, false
}

func readNetworkCounters() (networkCounters, bool) {
	data, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return networkCounters{}, false
	}
	return parseLinuxNetdev(string(data))
}

func parseLinuxNetdev(data string) (networkCounters, bool) {
	var result networkCounters
	result.dropsAvailable = true
	count := 0
	for _, line := range strings.Split(data, "\n") {
		name, raw, found := strings.Cut(line, ":")
		if !found || strings.TrimSpace(name) == "lo" {
			continue
		}
		f := strings.Fields(raw)
		if len(f) < 16 {
			continue
		}
		values := [6]uint64{}
		valid := true
		for i, index := range []int{0, 2, 3, 8, 10, 11} {
			v, err := strconv.ParseUint(f[index], 10, 64)
			if err != nil {
				valid = false
				break
			}
			values[i] = v
		}
		if !valid {
			continue
		}
		result.receiveBytes += values[0]
		result.receiveErrors += values[1]
		result.receiveDrops += values[2]
		result.sendBytes += values[3]
		result.sendErrors += values[4]
		result.sendDrops += values[5]
		count++
	}
	return result, count > 0
}

func readIOPressure() (float64, float64, bool) {
	data, err := os.ReadFile("/proc/pressure/io")
	if err != nil {
		return 0, 0, false
	}
	return parseLinuxPressure(string(data))
}

func parseLinuxPressure(data string) (float64, float64, bool) {
	some, full := -1.0, -1.0
	for _, line := range strings.Split(data, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		for _, field := range f[1:] {
			if !strings.HasPrefix(field, "avg10=") {
				continue
			}
			value, err := strconv.ParseFloat(strings.TrimPrefix(field, "avg10="), 64)
			if err != nil {
				continue
			}
			if f[0] == "some" {
				some = value
			} else if f[0] == "full" {
				full = value
			}
		}
	}
	return some, full, some >= 0 || full >= 0
}
