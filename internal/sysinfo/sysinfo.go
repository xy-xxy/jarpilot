package sysinfo

import (
	"jarpilot/internal/version"
	"os"
	"runtime"
	"sync"
	"time"
)

// Info 机器实时信息；数值 -1 / 0 表示该平台暂未采集
type Info struct {
	Hostname      string         `json:"hostname"`
	OS            string         `json:"os"`
	Arch          string         `json:"arch"`
	OSName        string         `json:"os_name,omitempty"`
	OSVersion     string         `json:"os_version,omitempty"`
	KernelVersion string         `json:"kernel_version,omitempty"`
	OSBits        int            `json:"os_bits,omitempty"`
	NumCPU        int            `json:"num_cpu"`
	CPUPercent    float64        `json:"cpu_percent"` // -1 未知
	CPUCores      []float64      `json:"cpu_cores,omitempty"`
	Load          []float64      `json:"load,omitempty"` // 1, 5 and 15 minutes; absent on Windows
	MemTotal      uint64         `json:"mem_total"`
	MemUsed       uint64         `json:"mem_used"`
	SwapTotal     uint64         `json:"swap_total,omitempty"`
	SwapUsed      uint64         `json:"swap_used,omitempty"`
	CommitTotal   uint64         `json:"commit_total,omitempty"` // Windows: physical memory plus page files
	CommitUsed    uint64         `json:"commit_used,omitempty"`
	DiskPath      string         `json:"disk_path"`
	DiskTotal     uint64         `json:"disk_total"`
	DiskUsed      uint64         `json:"disk_used"`
	PhysicalDisks []PhysicalDisk `json:"physical_disks,omitempty"`
	Mounts        []MountUsage   `json:"mounts,omitempty"` // fullest first
	DiskIO        *DiskIO        `json:"disk_io,omitempty"`
	NetworkIO     *NetworkIO     `json:"network_io,omitempty"`
	TCP           *TCPStats      `json:"tcp,omitempty"`
	UptimeSec     int64          `json:"uptime_sec"` // 系统开机时长，-1 未知
	AgentVer      string         `json:"agent_ver"`
	TimeMS        int64          `json:"time_ms,omitempty"` // wall clock when collection finished
}

// PhysicalDisk represents a whole block device. Used contains the sum of
// identifiable mounted filesystems on this disk; nil means it is unavailable.
type PhysicalDisk struct {
	Name string  `json:"name"`
	Size uint64  `json:"size"`
	Used *uint64 `json:"used,omitempty"`
}

type cpuTicks struct{ idle, total uint64 }

var physicalDiskCache struct {
	sync.Mutex
	at    time.Time
	disks []PhysicalDisk
}

var systemIdentityCache struct {
	sync.Once
	name, version, kernel string
	bits                  int
}

// SystemIdentity describes the static OS/kernel identity of this machine.
type SystemIdentity struct {
	OS            string
	Arch          string
	OSName        string
	OSVersion     string
	KernelVersion string
	OSBits        int
}

// Identity returns the cached OS distribution, version, kernel and bitness
// without collecting dynamic CPU/disk/network metrics.
func Identity() SystemIdentity {
	systemIdentityCache.Do(func() {
		systemIdentityCache.name, systemIdentityCache.version, systemIdentityCache.kernel, systemIdentityCache.bits = systemIdentity()
	})
	return SystemIdentity{
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
		OSName:        systemIdentityCache.name,
		OSVersion:     systemIdentityCache.version,
		KernelVersion: systemIdentityCache.kernel,
		OSBits:        systemIdentityCache.bits,
	}
}

func physicalDisks() []PhysicalDisk {
	physicalDiskCache.Lock()
	defer physicalDiskCache.Unlock()
	if time.Since(physicalDiskCache.at) > time.Minute {
		physicalDiskCache.disks = readPhysicalDisks()
		physicalDiskCache.at = time.Now()
	}
	return append([]PhysicalDisk(nil), physicalDiskCache.disks...)
}

func Collect(dataDir string) Info {
	host, _ := os.Hostname()
	id := Identity()
	si := Info{
		Hostname:      host,
		OS:            id.OS,
		Arch:          id.Arch,
		OSName:        id.OSName,
		OSVersion:     id.OSVersion,
		KernelVersion: id.KernelVersion,
		OSBits:        id.OSBits,
		NumCPU:        runtime.NumCPU(),
		CPUPercent:    -1,
		UptimeSec:     -1,
		DiskPath:      dataDir,
		AgentVer:      version.Version,
	}
	si.CPUPercent = cpuPercent()
	si.CPUCores = perCoreCPUPercent()
	si.MemTotal, si.MemUsed = memInfo()
	si.DiskTotal, si.DiskUsed = diskInfo(dataDir)
	si.PhysicalDisks = physicalDisks()
	populatePhysicalDiskUsage(si.PhysicalDisks)
	si.UptimeSec = uptimeSec()
	si.Load = loadAverage()
	si.SwapTotal, si.SwapUsed = swapInfo()
	si.CommitTotal, si.CommitUsed = commitInfo()
	si.Mounts = mounts()
	si.TCP = tcpStats()
	si.DiskIO, si.NetworkIO = collectMachineMetrics(dataDir)
	si.TimeMS = time.Now().UnixMilli()
	return si
}
