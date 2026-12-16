package proto

import (
	"fmt"
	"strings"
)

// Limits of the resource usage targets an administrator may set.
const (
	ResourceTuneMaxPercent = 85
	ResourceTuneMaxMinutes = 43200 // 30 days
)

// ResourceTuneRange is a target for the whole machine's usage: the Agent adds
// only what the machine's own work leaves below it, drifting between the two.
type ResourceTuneRange struct {
	Enabled    bool    `json:"enabled"`
	MinPercent float64 `json:"min_percent"`
	MaxPercent float64 `json:"max_percent"`
}

type ResourceTuneDisk struct {
	Enabled       bool    `json:"enabled"`
	Path          string  `json:"path,omitempty"`
	TargetPercent float64 `json:"target_percent"`
}

// ResourceTunePayload replaces the whole setting. It is never restored after a
// restart; DurationMinutes 0 keeps it until then or until it is turned off.
type ResourceTunePayload struct {
	CPU             ResourceTuneRange `json:"cpu"`
	Memory          ResourceTuneRange `json:"memory"`
	Disk            ResourceTuneDisk  `json:"disk"`
	DurationMinutes int               `json:"duration_minutes"`
}

// ResourceTuneMount is one local disk partition. Used and Available follow df:
// together they are what the percentages refer to.
type ResourceTuneMount struct {
	Path      string `json:"path"`
	Total     uint64 `json:"total"`
	Used      uint64 `json:"used"`
	Available uint64 `json:"available"`
}

type ResourceTuneStatus struct {
	ResourceTunePayload
	Active       bool  `json:"active"`
	RemainingSec int64 `json:"remaining_sec"` // 0 without an end time

	NumCPU           int                 `json:"num_cpu"`
	CPUPercent       float64             `json:"cpu_percent"` // -1 unknown
	SelfCPUPercent   float64             `json:"self_cpu_percent"`
	CurrentCPUTarget float64             `json:"current_cpu_target"`
	MemTotal         uint64              `json:"mem_total"`
	MemUsed          uint64              `json:"mem_used"`
	SelfMemBytes     uint64              `json:"self_mem_bytes"`
	CurrentMemTarget float64             `json:"current_mem_target"`
	Mounts           []ResourceTuneMount `json:"mounts"`
	SelfDiskBytes    uint64              `json:"self_disk_bytes"`
	DiskBusy         bool                `json:"disk_busy,omitempty"`
	DiskError        string              `json:"disk_error,omitempty"`
}

func (r *ResourceTuneRange) normalize(name string) error {
	// Written so that NaN fails too.
	inside := func(v float64) bool { return v >= 0 && v <= ResourceTuneMaxPercent }
	if !inside(r.MinPercent) || !inside(r.MaxPercent) {
		return fmt.Errorf("%s目标使用率必须在 0～%d%% 之间", name, ResourceTuneMaxPercent)
	}
	if !r.Enabled {
		*r = ResourceTuneRange{}
		return nil
	}
	if r.MinPercent < 1 {
		return fmt.Errorf("%s最低目标使用率不能小于 1%%", name)
	}
	if r.MinPercent > r.MaxPercent {
		return fmt.Errorf("%s最低目标使用率不能大于最高目标使用率", name)
	}
	return nil
}

// NormalizeResourceTune validates a setting and clears the parts turned off.
// Whether Disk.Path is usable is for the Agent to decide.
func NormalizeResourceTune(p ResourceTunePayload) (ResourceTunePayload, error) {
	fail := func(err error) (ResourceTunePayload, error) { return ResourceTunePayload{}, err }
	if err := p.CPU.normalize("CPU "); err != nil {
		return fail(err)
	}
	if err := p.Memory.normalize("内存"); err != nil {
		return fail(err)
	}
	if !(p.Disk.TargetPercent >= 0 && p.Disk.TargetPercent <= ResourceTuneMaxPercent) {
		return fail(fmt.Errorf("硬盘目标使用率必须在 0～%d%% 之间", ResourceTuneMaxPercent))
	}
	p.Disk.Path = strings.TrimSpace(p.Disk.Path)
	if !p.Disk.Enabled {
		p.Disk = ResourceTuneDisk{}
	} else {
		if p.Disk.TargetPercent < 1 {
			return fail(fmt.Errorf("硬盘目标使用率不能小于 1%%"))
		}
		if p.Disk.Path == "" {
			return fail(fmt.Errorf("请选择硬盘挂载点"))
		}
	}
	if p.DurationMinutes < 0 || p.DurationMinutes > ResourceTuneMaxMinutes {
		return fail(fmt.Errorf("持续时长必须在 1～%d 分钟之间，或为 0 表示持续到重启或手动关闭", ResourceTuneMaxMinutes))
	}
	if !p.CPU.Enabled && !p.Memory.Enabled && !p.Disk.Enabled {
		p.DurationMinutes = 0
	}
	return p, nil
}
