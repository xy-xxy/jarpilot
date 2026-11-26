package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/securefile"
)

const (
	maxStoredEvents     = 2000
	nodeOfflineDelay    = 30 * time.Second
	restartEventSpacing = 5 * time.Minute
	diskWarnPercent     = 90
	diskCriticalPercent = 95
	diskRecoverPercent  = 85
)

// serverEvent is one alert-worthy change observed by the controller. Events
// derive only from data every Agent version already reports.
type serverEvent struct {
	ID       string     `json:"id"`
	Time     time.Time  `json:"time"`
	Level    string     `json:"level"` // critical | warning | info
	Kind     string     `json:"kind"`
	Node     string     `json:"node,omitempty"`
	NodeName string     `json:"node_name,omitempty"`
	Service  string     `json:"service,omitempty"`
	Message  string     `json:"message"`
	AckedBy  string     `json:"acked_by,omitempty"`
	AckedAt  *time.Time `json:"acked_at,omitempty"`
}

func (e serverEvent) needsAck() bool { return e.AckedAt == nil && e.Level != "info" }

type eventStore struct {
	mu     sync.Mutex
	saveMu sync.Mutex // serializes flushes so an older snapshot never lands last
	path   string
	events []serverEvent // oldest first
	dirty  bool
	saving *time.Timer

	services     map[string]map[string]proto.ServiceStatus
	lastRestart  map[string]time.Time
	offline      map[string]*time.Timer
	offlineSent  map[string]bool
	diskAlerted  map[string]int // node -> alerted level percent
	online       func(nodeID string) bool
	now          func() time.Time
	offlineDelay time.Duration
}

func newEventStore(path string) *eventStore {
	s := &eventStore{path: path, services: map[string]map[string]proto.ServiceStatus{}, lastRestart: map[string]time.Time{},
		offline: map[string]*time.Timer{}, offlineSent: map[string]bool{}, diskAlerted: map[string]int{},
		now: time.Now, offlineDelay: nodeOfflineDelay}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &s.events); err != nil {
			log.Printf("读取告警事件失败，将重新记录: %v", err)
			s.events = nil
		}
	}
	return s
}

func newEventID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *eventStore) addLocked(e serverEvent) {
	e.ID = newEventID()
	e.Time = s.now()
	s.events = append(s.events, e)
	if len(s.events) > maxStoredEvents {
		s.events = append([]serverEvent(nil), s.events[len(s.events)-maxStoredEvents:]...)
	}
	s.scheduleSaveLocked()
}

// scheduleSaveLocked coalesces bursts (a flapping service) into one write.
func (s *eventStore) scheduleSaveLocked() {
	s.dirty = true
	if s.saving != nil || s.path == "" {
		return
	}
	s.saving = time.AfterFunc(time.Second, func() { _ = s.flush() })
}

func (s *eventStore) flush() error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	s.mu.Lock()
	s.saving = nil
	if !s.dirty || s.path == "" {
		s.mu.Unlock()
		return nil
	}
	data, err := json.Marshal(s.events)
	s.dirty = false
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if err := securefile.WriteFile(s.path, data); err != nil {
		log.Printf("保存告警事件失败: %v", err)
		return err
	}
	return nil
}

// servicesChanged compares a node's new service list with the previous one.
// The first snapshot after a restart of the controller only establishes a baseline.
func (s *eventStore) servicesChanged(nodeID, nodeName string, raw json.RawMessage) {
	var list []proto.ServiceStatus
	if len(raw) == 0 || json.Unmarshal(raw, &list) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, known := s.services[nodeID]
	current := make(map[string]proto.ServiceStatus, len(list))
	for _, svc := range list {
		current[svc.Name] = svc
		old, had := prev[svc.Name]
		if !known || !had {
			continue
		}
		key := nodeID + "/" + svc.Name
		base := serverEvent{Node: nodeID, NodeName: nodeName, Service: svc.Name}
		if svc.State == proto.StateFailed && old.State != proto.StateFailed {
			e := base
			e.Level, e.Kind = "critical", "service_failed"
			e.Message = fmt.Sprintf("服务 %s 连续重启失败，已停止自动拉起", svc.Name)
			if svc.LastError != "" {
				e.Message += "：" + svc.LastError
			}
			s.addLocked(e)
		} else if svc.Restarts > old.Restarts && svc.State != proto.StateFailed && s.now().Sub(s.lastRestart[key]) >= restartEventSpacing {
			s.lastRestart[key] = s.now()
			e := base
			e.Level, e.Kind = "warning", "service_restarted"
			e.Message = fmt.Sprintf("服务 %s 异常退出，已自动重启（累计 %d 次）", svc.Name, svc.Restarts)
			s.addLocked(e)
		}
		if old.Healthy != nil && svc.Healthy != nil && *old.Healthy != *svc.Healthy {
			e := base
			if *svc.Healthy {
				e.Level, e.Kind, e.Message = "info", "health_recovered", fmt.Sprintf("服务 %s 健康检查已恢复", svc.Name)
			} else {
				e.Level, e.Kind, e.Message = "warning", "health_failed", fmt.Sprintf("服务 %s 健康检查失败", svc.Name)
				if svc.HealthTarget != "" {
					e.Message += "（" + svc.HealthTarget + "）"
				}
			}
			s.addLocked(e)
		}
	}
	s.services[nodeID] = current
}

func (s *eventStore) nodeConnected(nodeID, nodeName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if timer := s.offline[nodeID]; timer != nil {
		timer.Stop()
		delete(s.offline, nodeID)
	}
	if s.offlineSent[nodeID] {
		delete(s.offlineSent, nodeID)
		s.addLocked(serverEvent{Level: "info", Kind: "node_online", Node: nodeID, NodeName: nodeName, Message: fmt.Sprintf("机器 %s 已恢复连接", nodeName)})
	}
}

// nodeDisconnected reports a node only if it stays offline, so routine
// reconnects do not raise alerts.
func (s *eventStore) nodeDisconnected(nodeID, nodeName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if timer := s.offline[nodeID]; timer != nil {
		timer.Stop()
	}
	delay := s.offlineDelay
	s.offline[nodeID] = time.AfterFunc(delay, func() {
		if s.online != nil && s.online(nodeID) {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.offline, nodeID)
		if s.offlineSent[nodeID] {
			return
		}
		s.offlineSent[nodeID] = true
		s.addLocked(serverEvent{Level: "critical", Kind: "node_offline", Node: nodeID, NodeName: nodeName,
			Message: fmt.Sprintf("机器 %s 已离线超过 %d 秒", nodeName, int(delay/time.Second))})
	})
}

// childServerChanged records a child controller that stayed unreachable, and
// its recovery.
func (s *eventStore) childServerChanged(id, name string, reachable bool, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if reachable {
		s.addLocked(serverEvent{Level: "info", Kind: "child_online", NodeName: name, Message: fmt.Sprintf("下级控制端 %s 已恢复连接", name)})
		return
	}
	if len(message) > 300 {
		message = message[:300]
	}
	s.addLocked(serverEvent{Level: "critical", Kind: "child_offline", NodeName: name, Message: fmt.Sprintf("下级控制端 %s 连接失败：%s", name, message)})
}

// diskSample raises an alert when the data-directory disk crosses a threshold
// and a recovery notice once it falls back below diskRecoverPercent.
func (s *eventStore) diskSample(nodeID, nodeName string, usedPercent float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	alerted := s.diskAlerted[nodeID]
	level := 0
	switch {
	case usedPercent >= diskCriticalPercent:
		level = diskCriticalPercent
	case usedPercent >= diskWarnPercent:
		level = diskWarnPercent
	}
	if level > alerted {
		s.diskAlerted[nodeID] = level
		e := serverEvent{Level: "warning", Kind: "disk_high", Node: nodeID, NodeName: nodeName,
			Message: fmt.Sprintf("机器 %s 的 Agent 数据目录所在磁盘已使用 %.0f%%", nodeName, usedPercent)}
		if level == diskCriticalPercent {
			e.Level = "critical"
		}
		s.addLocked(e)
	} else if alerted > 0 && usedPercent < diskRecoverPercent {
		delete(s.diskAlerted, nodeID)
		s.addLocked(serverEvent{Level: "info", Kind: "disk_recovered", Node: nodeID, NodeName: nodeName,
			Message: fmt.Sprintf("机器 %s 的磁盘使用率已降至 %.0f%%", nodeName, usedPercent)})
	}
}

// list returns newest-first events accepted by visible, plus how many of the
// visible events still need acknowledgement.
func (s *eventStore) list(limit int, visible func(serverEvent) bool) ([]serverEvent, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []serverEvent{}
	pending := 0
	for i := len(s.events) - 1; i >= 0; i-- {
		e := s.events[i]
		if !visible(e) {
			continue
		}
		if e.needsAck() {
			pending++
		}
		if len(out) < limit {
			out = append(out, e)
		}
	}
	return out, pending
}

func (s *eventStore) ack(ids []string, all bool, user string, visible func(serverEvent) bool) int {
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	count := 0
	for i := range s.events {
		e := &s.events[i]
		if !e.needsAck() || !(all || want[e.ID]) || !visible(*e) {
			continue
		}
		e.AckedBy, e.AckedAt = user, &now
		count++
	}
	if count > 0 {
		s.scheduleSaveLocked()
	}
	return count
}

func (a *apiServer) eventVisible(p principal) func(serverEvent) bool {
	return func(e serverEvent) bool {
		if strings.HasPrefix(e.Kind, "child_") {
			return a.seesAllChildren(p) // names and addresses of child controllers
		}
		return e.Node == "" || a.canViewNode(p, e.Node)
	}
}

// GET /api/events?n=  and  POST /api/events/ack {"ids":[...]} | {"all":true}
func (a *apiServer) handleEvents(w http.ResponseWriter, r *http.Request) {
	p := a.principalOf(r)
	if r.URL.Path == "/api/events/ack" {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
			return
		}
		var body struct {
			IDs []string `json:"ids"`
			All bool     `json:"all"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || (!body.All && len(body.IDs) == 0) || len(body.IDs) > maxStoredEvents {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("请指定要确认的告警"))
			return
		}
		count := a.events.ack(body.IDs, body.All, p.Username, a.eventVisible(p))
		writeJSON(w, http.StatusOK, map[string]any{"acked": count})
		return
	}
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 GET"))
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("n"))
	if limit <= 0 || limit > maxStoredEvents {
		limit = 200
	}
	events, pending := a.events.list(limit, a.eventVisible(p))
	sort.SliceStable(events, func(i, j int) bool { return events[i].Time.After(events[j].Time) })
	writeJSON(w, http.StatusOK, map[string]any{"events": events, "pending": pending})
}
