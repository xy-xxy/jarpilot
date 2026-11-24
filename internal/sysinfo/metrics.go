package sysinfo

import (
	"sync"
	"time"
)

// DiskIO and NetworkIO are sampled rates. Sampled is false until two usable
// counter readings are available; unavailable counters are omitted entirely.
type DiskIO struct {
	Device       string  `json:"device"`
	ReadBPS      float64 `json:"read_bps"`
	WriteBPS     float64 `json:"write_bps"`
	LatencyMS    float64 `json:"latency_ms"`
	OperationsPS float64 `json:"operations_ps"`
	PressureSome float64 `json:"pressure_some"` // -1 when the OS has no PSI
	PressureFull float64 `json:"pressure_full"`
	Sampled      bool    `json:"sampled"`
}

type NetworkIO struct {
	ReceiveBPS     float64 `json:"receive_bps"`
	SendBPS        float64 `json:"send_bps"`
	ReceiveErrors  uint64  `json:"receive_errors"`
	SendErrors     uint64  `json:"send_errors"`
	ReceiveDrops   uint64  `json:"receive_drops"`
	SendDrops      uint64  `json:"send_drops"`
	DropsAvailable bool    `json:"drops_available"`
	Sampled        bool    `json:"sampled"`
}

type diskCounters struct {
	device                               string
	readBytes, writeBytes, reads, writes uint64
	readTimeMS, writeTimeMS              uint64
}

type networkCounters struct {
	receiveBytes, sendBytes   uint64
	receiveErrors, sendErrors uint64
	receiveDrops, sendDrops   uint64
	dropsAvailable            bool
}

const minMetricsInterval = 200 * time.Millisecond

var machineMetrics struct {
	sync.Mutex
	path                string
	at                  time.Time
	disk                diskCounters
	lastDisk            *DiskIO
	lastNet             *NetworkIO
	net                 networkCounters
	diskValid, netValid bool
}

func counterDelta(current, previous uint64) (uint64, bool) {
	if current < previous {
		return 0, false
	}
	return current - previous, true
}

func collectMachineMetrics(path string) (*DiskIO, *NetworkIO) {
	machineMetrics.Lock()
	defer machineMetrics.Unlock()
	// Several viewers may ask at once; a rate over a few milliseconds is useless
	// and would restart the sampling window, so they share the latest result.
	if machineMetrics.path == path && !machineMetrics.at.IsZero() && time.Since(machineMetrics.at) < minMetricsInterval {
		return copyMetrics(machineMetrics.lastDisk, machineMetrics.lastNet)
	}
	disk, diskOK := readDiskCounters(path)
	net, netOK := readNetworkCounters()
	some, full, pressureOK := readIOPressure()
	now := time.Now()
	if machineMetrics.path != path {
		machineMetrics.path, machineMetrics.at = path, time.Time{}
		machineMetrics.diskValid, machineMetrics.netValid = false, false
	}
	seconds := now.Sub(machineMetrics.at).Seconds()
	var diskResult *DiskIO
	if diskOK {
		diskResult = &DiskIO{Device: disk.device, PressureSome: -1, PressureFull: -1}
		if pressureOK {
			diskResult.PressureSome, diskResult.PressureFull = some, full
		}
		if machineMetrics.diskValid && machineMetrics.disk.device == disk.device && seconds >= .2 {
			readBytes, a := counterDelta(disk.readBytes, machineMetrics.disk.readBytes)
			writeBytes, b := counterDelta(disk.writeBytes, machineMetrics.disk.writeBytes)
			reads, c := counterDelta(disk.reads, machineMetrics.disk.reads)
			writes, d := counterDelta(disk.writes, machineMetrics.disk.writes)
			readMS, e := counterDelta(disk.readTimeMS, machineMetrics.disk.readTimeMS)
			writeMS, f := counterDelta(disk.writeTimeMS, machineMetrics.disk.writeTimeMS)
			if a && b && c && d && e && f {
				diskResult.ReadBPS, diskResult.WriteBPS = float64(readBytes)/seconds, float64(writeBytes)/seconds
				diskResult.OperationsPS = float64(reads+writes) / seconds
				if reads+writes > 0 {
					diskResult.LatencyMS = float64(readMS+writeMS) / float64(reads+writes)
				}
				diskResult.Sampled = true
			}
		}
		machineMetrics.disk = disk
	} else if pressureOK {
		diskResult = &DiskIO{PressureSome: some, PressureFull: full}
	}
	var netResult *NetworkIO
	if netOK {
		netResult = &NetworkIO{ReceiveErrors: net.receiveErrors, SendErrors: net.sendErrors, ReceiveDrops: net.receiveDrops, SendDrops: net.sendDrops}
		netResult.DropsAvailable = net.dropsAvailable
		if machineMetrics.netValid && seconds >= .2 {
			received, a := counterDelta(net.receiveBytes, machineMetrics.net.receiveBytes)
			sent, b := counterDelta(net.sendBytes, machineMetrics.net.sendBytes)
			if a && b {
				netResult.ReceiveBPS, netResult.SendBPS, netResult.Sampled = float64(received)/seconds, float64(sent)/seconds, true
			}
		}
		machineMetrics.net = net
	}
	machineMetrics.diskValid, machineMetrics.netValid, machineMetrics.at = diskOK, netOK, now
	machineMetrics.lastDisk, machineMetrics.lastNet = diskResult, netResult
	return copyMetrics(diskResult, netResult)
}

func copyMetrics(disk *DiskIO, net *NetworkIO) (*DiskIO, *NetworkIO) {
	if disk != nil {
		value := *disk
		disk = &value
	}
	if net != nil {
		value := *net
		net = &value
	}
	return disk, net
}
