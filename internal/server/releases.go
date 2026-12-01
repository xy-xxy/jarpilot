package server

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/securefile"
)

const maxStoredReleases = 300

// releaseTarget records one node of a JAR release. Backup is the copy the
// Agent made of the previous JAR, which a rollback restores.
type releaseTarget struct {
	Node     string `json:"node"`
	NodeName string `json:"node_name,omitempty"`
	OK       bool   `json:"ok"`
	Skipped  bool   `json:"skipped,omitempty"`
	Backup   string `json:"backup,omitempty"`
	Error    string `json:"error,omitempty"`
}

type releaseRollback struct {
	Time    time.Time       `json:"time"`
	User    string          `json:"user,omitempty"`
	Results []releaseTarget `json:"results"`
}

type releaseRecord struct {
	ID       string           `json:"id"`
	Time     time.Time        `json:"time"`
	User     string           `json:"user,omitempty"`
	Service  string           `json:"service"`
	File     string           `json:"file,omitempty"`
	Size     int64            `json:"size"`
	SHA256   string           `json:"sha256"`
	Note     string           `json:"note,omitempty"`
	Targets  []releaseTarget  `json:"targets"`
	Rollback *releaseRollback `json:"rollback,omitempty"`
	// Partial marks a record shown without the machines the account cannot
	// see; it cannot be rolled back as a whole by that account.
	Partial bool `json:"partial,omitempty"`
}

type releaseStore struct {
	mu          sync.Mutex
	path        string
	releases    []releaseRecord // oldest first
	rollingBack map[string]bool
}

// beginRollback claims a release for one rollback at a time.
func (s *releaseStore) beginRollback(id string) (releaseRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.releases {
		if r.ID != id {
			continue
		}
		if r.Rollback != nil || s.rollingBack[id] {
			return r, fmt.Errorf("该发布已整批回退或正在回退")
		}
		if s.rollingBack == nil {
			s.rollingBack = map[string]bool{}
		}
		s.rollingBack[id] = true
		return r, nil
	}
	return releaseRecord{}, errReleaseNotFound
}

var errReleaseNotFound = fmt.Errorf("发布记录不存在")

func newReleaseStore(path string) *releaseStore {
	s := &releaseStore{path: path}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &s.releases); err != nil {
			log.Printf("读取发布记录失败，将重新记录: %v", err)
			s.releases = nil
		}
	}
	return s
}

func (s *releaseStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	data, err := json.Marshal(s.releases)
	if err != nil {
		return err
	}
	return securefile.WriteFile(s.path, data)
}

func (s *releaseStore) add(record releaseRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record.ID = newEventID()
	s.releases = append(s.releases, record)
	if len(s.releases) > maxStoredReleases {
		s.releases = append([]releaseRecord(nil), s.releases[len(s.releases)-maxStoredReleases:]...)
	}
	if err := s.saveLocked(); err != nil {
		log.Printf("保存发布记录失败: %v", err)
	}
}

func (s *releaseStore) get(id string) (releaseRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.releases {
		if r.ID == id {
			return r, true
		}
	}
	return releaseRecord{}, false
}

func (s *releaseStore) setRollback(id string, rollback releaseRollback) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rollingBack, id)
	for i := range s.releases {
		if s.releases[i].ID == id {
			s.releases[i].Rollback = &rollback
		}
	}
	if err := s.saveLocked(); err != nil {
		log.Printf("保存发布记录失败: %v", err)
	}
}

func (s *releaseStore) list() []releaseRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]releaseRecord, 0, len(s.releases))
	for i := len(s.releases) - 1; i >= 0; i-- {
		out = append(out, s.releases[i])
	}
	return out
}

// recordRelease stores the outcome of a JAR upload handled by handleJarUpload.
func (a *apiServer) recordRelease(r *http.Request, service, file, sha, note string, size int64, results []map[string]any) {
	if a.releases == nil {
		return
	}
	record := releaseRecord{Time: time.Now(), User: a.principalOf(r).Username, Service: service, File: file, Size: size, SHA256: sha, Note: note}
	for _, result := range results {
		target := releaseTarget{}
		target.Node, _ = result["node"].(string)
		target.NodeName, _ = result["node_name"].(string)
		target.OK, _ = result["ok"].(bool)
		target.Skipped, _ = result["skipped"].(bool)
		target.Backup, _ = result["backup"].(string)
		target.Error, _ = result["error"].(string)
		record.Targets = append(record.Targets, target)
	}
	a.releases.add(record)
}

// visibleRelease keeps only the targets the account may see; nil when none.
func (a *apiServer) visibleRelease(p principal, record releaseRecord) *releaseRecord {
	targets := record.Targets[:0:0]
	for _, target := range record.Targets {
		if a.canViewNode(p, target.Node) {
			targets = append(targets, target)
		}
	}
	if len(targets) == 0 {
		return nil
	}
	record.Partial = len(targets) < len(record.Targets)
	record.Targets = targets
	return &record
}

// GET /api/releases[?service=]  and  POST /api/releases/{id}/rollback
func (a *apiServer) handleReleases(w http.ResponseWriter, r *http.Request) {
	p := a.principalOf(r)
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/releases"), "/")
	if rest == "" {
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 GET"))
			return
		}
		service := r.URL.Query().Get("service")
		limit, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if limit <= 0 || limit > maxStoredReleases {
			limit = 100
		}
		out := []releaseRecord{}
		for _, record := range a.releases.list() {
			if service != "" && record.Service != service {
				continue
			}
			if visible := a.visibleRelease(p, record); visible != nil && len(out) < limit {
				out = append(out, *visible)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"releases": out})
		return
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[1] != "rollback" || r.Method != http.MethodPost {
		writeErr(w, http.StatusNotFound, fmt.Errorf("未知路径或方法"))
		return
	}
	// Rolling back needs the records too: a role without them cannot see what
	// it would undo.
	if a.accounts != nil {
		roleID := p.RoleID
		if roleID == "" {
			roleID = p.Role
		}
		if !a.accounts.menuAllowed(roleID, "releases") {
			writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号没有“发布记录”菜单权限，不能整批回退"))
			return
		}
	}
	record, ok := a.releases.get(parts[0])
	if !ok {
		writeErr(w, http.StatusNotFound, errReleaseNotFound)
		return
	}
	for _, target := range record.Targets {
		if !a.canViewNode(p, target.Node) {
			writeErr(w, http.StatusForbidden, fmt.Errorf("该发布包含当前账号无权操作的机器，请由管理员回退"))
			return
		}
	}
	if _, err := a.releases.beginRollback(record.ID); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	rollback := releaseRollback{Time: time.Now(), User: p.Username}
	for i, target := range record.Targets {
		result := releaseTarget{Node: target.Node, NodeName: a.hub.NodeLabel(target.Node)}
		switch {
		case !target.OK || target.Backup == "":
			result.Skipped, result.Error = true, "本次发布未在该机器生效或没有发布前备份"
		default:
			a.operationPhase(r, "正在回退："+result.NodeName, i, len(record.Targets))
			_, err := a.hub.CallT(target.Node, proto.ActionRollback, record.Service, proto.RollbackPayload{File: target.Backup}, 3*time.Minute)
			if err != nil {
				result.Error = err.Error()
			} else {
				result.OK = true
				a.hub.RefreshServices(target.Node)
			}
		}
		rollback.Results = append(rollback.Results, result)
	}
	a.releases.setRollback(record.ID, rollback)
	writeJSON(w, http.StatusOK, map[string]any{"results": rollback.Results})
}
