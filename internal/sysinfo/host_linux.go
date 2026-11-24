//go:build linux

package sysinfo

import (
	"os"
	"syscall"
)

func loadAverage() []float64 {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return nil
	}
	return parseLoadavg(string(data))
}

func swapInfo() (total, used uint64) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	return parseMeminfoSwap(string(data))
}

func commitInfo() (total, used uint64) { return 0, 0 }

func tcpStats() *TCPStats {
	snmp, err := os.ReadFile("/proc/net/snmp")
	if err != nil {
		return nil
	}
	sockstat, _ := os.ReadFile("/proc/net/sockstat")
	return parseLinuxTCP(string(snmp), string(sockstat))
}

func readMounts() []MountUsage {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil
	}
	var list []MountUsage
	for _, fs := range parseLinuxFilesystems(string(data)) {
		var stat syscall.Statfs_t
		if syscall.Statfs(fs.path, &stat) != nil || stat.Blocks == 0 || stat.Blocks < stat.Bfree {
			continue
		}
		size := uint64(stat.Frsize)
		if size == 0 {
			size = uint64(stat.Bsize)
		}
		usage := MountUsage{Path: fs.path, Total: stat.Blocks * size, Used: (stat.Blocks - stat.Bfree) * size, Available: stat.Bavail * size}
		if stat.Files > 0 && stat.Files >= stat.Ffree {
			usage.InodePercent = float64(stat.Files-stat.Ffree) / float64(stat.Files) * 100
		}
		list = append(list, usage)
	}
	return list
}
