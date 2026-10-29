package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

type operationContextKey struct{}

// OperationView contains metadata only: request bodies, passwords, and tokens
// are never retained in the task list.
type OperationView struct {
	ID              string    `json:"id"`
	ClientID        string    `json:"client_id,omitempty"`
	Username        string    `json:"username"`
	Role            string    `json:"role"`
	IP              string    `json:"ip"`
	Method          string    `json:"method"`
	Path            string    `json:"path"`
	StartedAt       time.Time `json:"started_at"`
	Phase           string    `json:"phase"`
	UploadBytes     int64     `json:"upload_bytes,omitempty"`
	UploadTotal     int64     `json:"upload_total,omitempty"`
	TransferBytes   int64     `json:"transfer_bytes,omitempty"`
	TransferTotal   int64     `json:"transfer_total,omitempty"`
	TransferNode    string    `json:"transfer_node,omitempty"`
	Current         int       `json:"current,omitempty"`
	Total           int       `json:"total,omitempty"`
	Cancellable     bool      `json:"cancellable"`
	CancelRequested bool      `json:"cancel_requested,omitempty"`
	body            io.Closer
}

var errOperationCancelled = errors.New("操作已终止")

type OperationTracker struct {
	mu     sync.Mutex
	next   uint64
	active map[string]*OperationView
	files  map[string]string // upload file ID -> operation ID
}

func newOperationTracker() *OperationTracker {
	return &OperationTracker{active: make(map[string]*OperationView), files: make(map[string]string)}
}

func (a *apiServer) getOperations() *OperationTracker {
	a.loginMu.Lock()
	defer a.loginMu.Unlock()
	if a.operations == nil {
		a.operations = newOperationTracker()
	}
	return a.operations
}

func (t *OperationTracker) begin(r *http.Request, p principal, ip string) (*http.Request, string) {
	t.mu.Lock()
	t.next++
	id := fmt.Sprintf("%d", t.next)
	phase := "执行中"
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		phase = "接收上传文件"
	}
	total := int64(0)
	if phase == "接收上传文件" && r.ContentLength > 0 {
		total = r.ContentLength
	}
	clientID := r.Header.Get("X-JarPilot-Client-Operation")
	if len(clientID) > 64 || strings.IndexFunc(clientID, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-')
	}) >= 0 {
		clientID = ""
	}
	t.active[id] = &OperationView{ID: id, ClientID: clientID, Username: p.Username, Role: p.Role, IP: ip,
		Method: r.Method, Path: r.URL.Path, StartedAt: time.Now(), Phase: phase, UploadTotal: total, Cancellable: phase == "接收上传文件"}
	t.mu.Unlock()
	return r.WithContext(context.WithValue(r.Context(), operationContextKey{}, id)), id
}

func (t *OperationTracker) setUploadBody(id string, body io.Closer) {
	t.mu.Lock()
	if task := t.active[id]; task != nil {
		task.body = body
	}
	t.mu.Unlock()
}

func (t *OperationTracker) cancel(id string) error {
	t.mu.Lock()
	task := t.active[id]
	if task == nil {
		t.mu.Unlock()
		return fmt.Errorf("操作不存在或已结束")
	}
	if !task.Cancellable {
		t.mu.Unlock()
		return fmt.Errorf("当前步骤已下发，无法安全终止")
	}
	if task.CancelRequested {
		t.mu.Unlock()
		return fmt.Errorf("已请求终止该操作")
	}
	task.CancelRequested = true
	body := task.body
	t.mu.Unlock()
	if body != nil {
		_ = body.Close()
	}
	return nil
}

func (t *OperationTracker) cancelled(r *http.Request) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	task := t.active[operationID(r)]
	return task != nil && task.CancelRequested
}

func (t *OperationTracker) startBatchStep(r *http.Request, last bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	task := t.active[operationID(r)]
	if task == nil {
		return true
	}
	if task.CancelRequested {
		return false
	}
	if last {
		task.Cancellable = false
	}
	return true
}

// completeUpload closes the upload cancellation window atomically. Batch jobs
// remain cancellable between nodes; a dispatched single-node step does not.
func (t *OperationTracker) completeUpload(r *http.Request, phase string) bool {
	if operationID(r) == "" {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	task := t.active[operationID(r)]
	if task == nil {
		return false
	}
	task.body = nil
	if task.CancelRequested {
		return false
	}
	task.Phase = phase
	task.Cancellable = task.Path == "/api/agents/upgrade" || strings.HasSuffix(task.Path, "/jar")
	return true
}

func operationID(r *http.Request) string {
	id, _ := r.Context().Value(operationContextKey{}).(string)
	return id
}

func (t *OperationTracker) update(r *http.Request, phase string, current, total int) {
	id := operationID(r)
	if id == "" {
		return
	}
	t.mu.Lock()
	if task := t.active[id]; task != nil {
		task.Phase, task.Current, task.Total = phase, current, total
		if strings.HasPrefix(phase, "已处理") || strings.HasPrefix(phase, "已跳过") {
			task.TransferBytes, task.TransferTotal, task.TransferNode = 0, 0, ""
		}
	}
	t.mu.Unlock()
}

func (t *OperationTracker) registerFile(r *http.Request, fileID string) {
	if id := operationID(r); id != "" {
		t.mu.Lock()
		if t.active[id] != nil {
			t.files[fileID] = id
		}
		t.mu.Unlock()
	}
}

func (t *OperationTracker) startFileTransfer(fileID, node string, size int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if task := t.active[t.files[fileID]]; task != nil {
		task.TransferBytes, task.TransferTotal, task.TransferNode = 0, size, node
		if task.Total == 0 {
			task.Current, task.Total = 0, 1
		}
		task.Phase = "正在分发到 " + node
	}
}

func (t *OperationTracker) fileProgress(fileID string, bytes int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if task := t.active[t.files[fileID]]; task != nil && task.TransferTotal > 0 {
		if bytes > task.TransferTotal {
			bytes = task.TransferTotal
		}
		if bytes > task.TransferBytes {
			task.TransferBytes = bytes
		}
	}
}

func (a *apiServer) operationPhase(r *http.Request, phase string, current, total int) {
	if a.operations != nil {
		a.operations.update(r, phase, current, total)
	}
}

func (a *apiServer) operationCancelled(r *http.Request) bool {
	return a.operations != nil && a.operations.cancelled(r)
}

func (t *OperationTracker) addUploadBytes(id string, n int64) {
	if n <= 0 {
		return
	}
	t.mu.Lock()
	if task := t.active[id]; task != nil {
		task.UploadBytes += n
	}
	t.mu.Unlock()
}

func (t *OperationTracker) finish(id string) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	task := t.active[id]
	delete(t.active, id)
	for fileID, operation := range t.files {
		if operation == id {
			delete(t.files, fileID)
		}
	}
	if task == nil {
		return 0
	}
	task.body = nil
	return time.Since(task.StartedAt).Milliseconds()
}

func (t *OperationTracker) ownSnapshot(p principal, clientID string) []OperationView {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := []OperationView{}
	for _, task := range t.active {
		if task.Username != p.Username || task.Role != p.Role || clientID != "" && task.ClientID != clientID {
			continue
		}
		copy := *task
		copy.body = nil
		out = append(out, copy)
	}
	return out
}

func (t *OperationTracker) snapshot() []OperationView {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]OperationView, 0, len(t.active))
	for _, task := range t.active {
		copy := *task
		copy.body = nil
		out = append(out, copy)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}

func (t *OperationTracker) others(r *http.Request) []OperationView {
	id := operationID(r)
	out := t.snapshot()
	filtered := out[:0]
	for _, task := range out {
		if task.ID != id && task.Path != "/api/server/upgrade" {
			filtered = append(filtered, task)
		}
	}
	return filtered
}

type operationReadCloser struct {
	io.ReadCloser
	tracker *OperationTracker
	id      string
}

func (r *operationReadCloser) Read(p []byte) (int, error) {
	if r.tracker.cancelledID(r.id) {
		return 0, errOperationCancelled
	}
	n, err := r.ReadCloser.Read(p)
	r.tracker.addUploadBytes(r.id, int64(n))
	if r.tracker.cancelledID(r.id) {
		return n, errOperationCancelled
	}
	return n, err
}

func (t *OperationTracker) cancelledID(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	task := t.active[id]
	return task != nil && task.CancelRequested
}

func (a *apiServer) handleOperationCancel(w http.ResponseWriter, r *http.Request) {
	if !canManage(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅管理账号可终止操作"))
		return
	}
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/operations/"), "/cancel")
	if id == "" || strings.Trim(id, "0123456789") != "" || r.URL.Path != "/api/operations/"+id+"/cancel" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("操作不存在"))
		return
	}
	p := a.principalOf(r)
	visible := false
	for _, item := range a.getOperations().snapshot() {
		if item.ID == id && a.canViewOperationPath(p, item.Path) {
			visible = true
			break
		}
	}
	if !visible {
		writeErr(w, http.StatusNotFound, fmt.Errorf("操作不存在"))
		return
	}
	if err := a.getOperations().cancel(id); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"message": "已请求终止，正在执行的单台操作结束后停止后续步骤"})
}

func (a *apiServer) handleOperations(w http.ResponseWriter, r *http.Request) {
	if !canManage(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅管理账号可查看操作任务"))
		return
	}
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 GET"))
		return
	}
	plan := a.updater.Status()
	p := a.principalOf(r)
	active := make([]OperationView, 0)
	for _, item := range a.operations.snapshot() {
		if a.canViewOperationPath(p, item.Path) {
			active = append(active, item)
		}
	}
	recent := make([]AuditEntry, 0)
	for _, item := range a.audit.ReadLast(20) {
		if a.canViewOperationPath(p, item.Path) {
			recent = append(recent, item)
		}
	}
	if a.accounts != nil && !a.accounts.allNodes(p.Username) {
		plan = UpgradePlan{State: "idle"}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"active": active,
		"recent": recent,
		"upgrade": map[string]any{
			"id": plan.ID, "state": plan.State, "message": plan.Message,
			"username": plan.RequestedBy, "updated_at": plan.UpdatedAt,
		},
	})
}

func (a *apiServer) handleOwnOperations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 GET"))
		return
	}
	p := a.principalOf(r)
	active := make([]OperationView, 0)
	for _, item := range a.getOperations().ownSnapshot(p, r.URL.Query().Get("client_id")) {
		if a.canViewOperationPath(p, item.Path) {
			active = append(active, item)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"active": active})
}
