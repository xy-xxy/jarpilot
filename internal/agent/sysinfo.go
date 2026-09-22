package agent

import (
	"os"
	"runtime"
)

// SysInfo 机器实时信息；数值 -1 / 0 表示该平台暂未采集
type SysInfo struct {
	Hostname   string  `json:"hostname"`
	OS         string  `json:"os"`
	Arch       string  `json:"arch"`
	NumCPU     int     `json:"num_cpu"`
	CPUPercent float64 `json:"cpu_percent"` // -1 未知
	MemTotal   uint64  `json:"mem_total"`
	MemUsed    uint64  `json:"mem_used"`
	DiskPath   string  `json:"disk_path"`
	DiskTotal  uint64  `json:"disk_total"`
	DiskUsed   uint64  `json:"disk_used"`
	UptimeSec  int64   `json:"uptime_sec"` // 系统开机时长，-1 未知
	AgentVer   string  `json:"agent_ver"`
}

func CollectSysInfo(dataDir string) SysInfo {
	host, _ := os.Hostname()
	si := SysInfo{
		Hostname:   host,
		OS:         runtime.GOOS,
		Arch:       runtime.GOARCH,
		NumCPU:     runtime.NumCPU(),
		CPUPercent: -1,
		UptimeSec:  -1,
		DiskPath:   dataDir,
		AgentVer:   Version,
	}
	si.CPUPercent = cpuPercent()
	si.MemTotal, si.MemUsed = memInfo()
	si.DiskTotal, si.DiskUsed = diskInfo(dataDir)
	si.UptimeSec = uptimeSec()
	return si
}
