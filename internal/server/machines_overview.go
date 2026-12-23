package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/sysinfo"
)

// Reading every machine at once. An Agent samples its CPU for about a second
// per reading, so the readings run side by side; the bound keeps hundreds of
// machines from being asked in the same instant.
const (
	machinesSysInfoParallel = 64
	machinesNodeTimeout     = 4 * time.Second
	machinesChildTimeout    = 6 * time.Second
	// machinesSysInfoBudget is the most a whole request takes. A child is
	// given machinesChildMargin less than this server waits for it, so that a
	// machine hanging there costs its own reading and not the whole child's.
	machinesSysInfoBudget   = 9 * time.Second
	machinesChildMargin     = time.Second
	maxMachinesSysInfoReply = 16 << 20
)

var errMachineSysInfoTimeout = errors.New("采集超时")

// machineOverviewSysInfo is the part of an Agent's system information that the
// list of all machines shows. The per-core and I/O readings are left out: with
// hundreds of machines they would be most of the response.
type machineOverviewSysInfo struct {
	Hostname      string               `json:"hostname,omitempty"`
	OS            string               `json:"os,omitempty"`
	Arch          string               `json:"arch,omitempty"`
	OSName        string               `json:"os_name,omitempty"`
	OSVersion     string               `json:"os_version,omitempty"`
	KernelVersion string               `json:"kernel_version,omitempty"`
	OSBits        int                  `json:"os_bits,omitempty"`
	NumCPU        int                  `json:"num_cpu,omitempty"`
	CPUPercent    float64              `json:"cpu_percent"` // -1 unknown
	Load          []float64            `json:"load,omitempty"`
	MemTotal      uint64               `json:"mem_total,omitempty"`
	MemUsed       uint64               `json:"mem_used,omitempty"`
	SwapTotal     uint64               `json:"swap_total,omitempty"`
	SwapUsed      uint64               `json:"swap_used,omitempty"`
	CommitTotal   uint64               `json:"commit_total,omitempty"`
	CommitUsed    uint64               `json:"commit_used,omitempty"`
	DiskPath      string               `json:"disk_path,omitempty"`
	DiskTotal     uint64               `json:"disk_total,omitempty"`
	DiskUsed      uint64               `json:"disk_used,omitempty"`
	Mounts        []sysinfo.MountUsage `json:"mounts,omitempty"`
	UptimeSec     int64                `json:"uptime_sec"` // -1 unknown
	ClockOffsetMS *int64               `json:"clock_offset_ms,omitempty"`
	Error         string               `json:"error,omitempty"` // why an online machine has no reading
}

func machineOverviewError(err error) machineOverviewSysInfo {
	return machineOverviewSysInfo{CPUPercent: -1, UptimeSec: -1, Error: err.Error()}
}

func machineOverviewFrom(data json.RawMessage) machineOverviewSysInfo {
	info := machineOverviewSysInfo{CPUPercent: -1, UptimeSec: -1}
	if err := json.Unmarshal(data, &info); err != nil {
		return machineOverviewError(errors.New("机器返回的信息格式无效"))
	}
	return info
}

// machinesSysInfo collects the readings of one request.
type machinesSysInfo struct {
	api   *apiServer
	ctx   context.Context
	slots chan struct{}
	via   []string // server IDs the request came through, this server last

	mu       sync.Mutex
	machines map[string]machineOverviewSysInfo
}

// GET /api/machines/sysinfo: the live system information of every online
// machine the caller may view, children's machines included. A machine that
// does not answer carries its own error; the others are not held back.
//
// A parent controller adds wait_ms, how long it will wait, and via, the
// controllers already asked, so that two controllers listing each other do not
// ask in circles.
func (a *apiServer) handleMachinesSysInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 GET"))
		return
	}
	query := r.URL.Query()
	budget := machinesSysInfoBudget
	if ms, err := strconv.Atoi(query.Get("wait_ms")); err == nil && ms > 0 && ms < int(budget/time.Millisecond) {
		budget = time.Duration(ms) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(r.Context(), budget)
	defer cancel()
	c := &machinesSysInfo{api: a, ctx: ctx, slots: make(chan struct{}, machinesSysInfoParallel), machines: map[string]machineOverviewSysInfo{}}
	asked := map[string]bool{}
	for _, id := range strings.Split(query.Get("via"), ",") {
		if serverIDRe.MatchString(id) && !asked[id] && len(asked) < maxChildServers {
			asked[id] = true
			c.via = append(c.via, id)
		}
	}

	p := a.principalOf(r)
	var wg sync.WaitGroup
	start := func(read func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			read()
		}()
	}
	for _, node := range a.visibleNodes(p, a.hub.Nodes()) {
		if node.Online {
			nodeID := node.ID
			start(func() { c.readNode(nodeID) })
		}
	}
	if self := a.children.id(); self == "" || !asked[self] {
		if self != "" {
			c.via = append(c.via, self)
		}
		for childID, nodeIDs := range a.children.onlineNodes(asked) {
			visible := nodeIDs[:0]
			for _, nodeID := range nodeIDs {
				if a.canViewNode(p, childID+childNodeSeparator+nodeID) {
					visible = append(visible, nodeID)
				}
			}
			if len(visible) > 0 {
				childID := childID
				start(func() { c.readChild(childID, visible) })
			}
		}
	}
	wg.Wait()
	if r.Context().Err() != nil {
		return // the caller is gone
	}
	writeJSON(w, http.StatusOK, map[string]any{"machines": c.machines, "sampled_at": time.Now().Format("2006-01-02 15:04:05")})
}

func (c *machinesSysInfo) set(nodeID string, info machineOverviewSysInfo) {
	c.mu.Lock()
	c.machines[nodeID] = info
	c.mu.Unlock()
}

// slot waits for a turn and returns how long the reading may take; 0 when the
// time of the whole request is up.
func (c *machinesSysInfo) slot() time.Duration {
	select {
	case c.slots <- struct{}{}:
	case <-c.ctx.Done():
		return 0
	}
	timeout := machinesNodeTimeout
	if deadline, ok := c.ctx.Deadline(); ok {
		if left := time.Until(deadline); left < timeout {
			timeout = left
		}
	}
	if timeout <= 0 || c.ctx.Err() != nil {
		<-c.slots
		return 0
	}
	return timeout
}

// readNode asks a machine connected to this server.
func (c *machinesSysInfo) readNode(nodeID string) {
	timeout := c.slot()
	if timeout <= 0 {
		c.set(nodeID, machineOverviewError(errMachineSysInfoTimeout))
		return
	}
	defer func() { <-c.slots }()
	asked := time.Now()
	data, err := c.api.hub.CallT(nodeID, proto.ActionSysInfo, "", nil, timeout)
	if err != nil {
		c.set(nodeID, machineOverviewError(err))
		return
	}
	c.set(nodeID, machineOverviewFrom(withClockOffset(data, asked, time.Now())))
}

// readChild asks a child controller for all its machines at once, and one by
// one when it is too old to know how.
func (c *machinesSysInfo) readChild(childID string, nodeIDs []string) {
	fail := func(err error) {
		if childTimedOut(err) {
			err = errors.New("下级控制端响应超时")
		}
		for _, nodeID := range nodeIDs {
			c.set(childID+childNodeSeparator+nodeID, machineOverviewError(err))
		}
	}
	state := c.api.children.get(childID)
	if state == nil || state.client == nil {
		fail(errors.New("下级控制端不可用"))
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, machinesChildTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	wait := time.Until(deadline) - machinesChildMargin
	if wait < machinesChildMargin {
		wait = time.Until(deadline) / 2
	}
	query := url.Values{"wait_ms": {strconv.FormatInt(int64(wait/time.Millisecond), 10)}}
	if len(c.via) > 0 {
		query.Set("via", strings.Join(c.via, ","))
	}
	var reply struct {
		Machines map[string]json.RawMessage `json:"machines"`
	}
	_, err := state.client.getJSON(ctx, "/api/machines/sysinfo?"+query.Encode(), maxMachinesSysInfoReply, &reply)
	var status *childStatusError
	if errors.As(err, &status) && status.status == http.StatusNotFound {
		var wg sync.WaitGroup
		for _, nodeID := range nodeIDs {
			wg.Add(1)
			go func(nodeID string) {
				defer wg.Done()
				c.readChildNode(state, childID, nodeID)
			}(nodeID)
		}
		wg.Wait()
		return
	}
	if err != nil {
		fail(err)
		return
	}
	// Only what was asked for: the child's answer may name machines this
	// caller may not view.
	for _, nodeID := range nodeIDs {
		info := machineOverviewError(errors.New("下级控制端没有返回这台机器的信息"))
		if data, ok := reply.Machines[nodeID]; ok {
			info = machineOverviewFrom(data)
		}
		c.set(childID+childNodeSeparator+nodeID, info)
	}
}

// readChildNode asks a child before 0.68.5 for one of its machines.
func (c *machinesSysInfo) readChildNode(state *childState, childID, nodeID string) {
	fullID := childID + childNodeSeparator + nodeID
	timeout := c.slot()
	if timeout <= 0 {
		c.set(fullID, machineOverviewError(errMachineSysInfoTimeout))
		return
	}
	defer func() { <-c.slots }()
	ctx, cancel := context.WithTimeout(c.ctx, timeout)
	defer cancel()
	var data json.RawMessage
	if _, err := state.client.getJSON(ctx, "/api/nodes/"+nodeID+"/sysinfo", maxMachinesSysInfoReply, &data); err != nil {
		if childTimedOut(err) {
			err = errMachineSysInfoTimeout
		}
		c.set(fullID, machineOverviewError(err))
		return
	}
	c.set(fullID, machineOverviewFrom(data))
}
