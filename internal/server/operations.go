package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"jarpilot/internal/proto"
)

type operationContextKey struct{}

// OperationView contains metadata only: request bodies, passwords, and tokens
// are never retained in the task list.
type OperationView struct {
	ID                       string    `json:"id"`
	ClientID                 string    `json:"client_id,omitempty"`
	Username                 string    `json:"username"`
	Role                     string    `json:"role"`
	IP                       string    `json:"ip"`
	Method                   string    `json:"method"`
	Path                     string    `json:"path"`
	Via                      string    `json:"via,omitempty"`
	StartedAt                time.Time `json:"started_at"`
	Phase                    string    `json:"phase"`
	UploadBytes              int64     `json:"upload_bytes,omitempty"`
	UploadTotal              int64     `json:"upload_total,omitempty"`
	TransferBytes            int64     `json:"transfer_bytes,omitempty"`
	TransferTotal            int64     `json:"transfer_total,omitempty"`
	TransferNode             string    `json:"transfer_node,omitempty"`
	TransferWorkers          int       `json:"transfer_workers,omitempty"`
	TransferWorkersEstimated bool      `json:"transfer_workers_estimated,omitempty"`
	Current                  int       `json:"current,omitempty"`
	Total                    int       `json:"total,omitempty"`
	Cancellable              bool      `json:"cancellable"`
	CancelRequested          bool      `json:"cancel_requested,omitempty"`
	// Pausable: the distribution to the machines below can be held now.
	// Paused: it is held, until it is continued or ended.
	Pausable       bool `json:"pausable,omitempty"`
	Paused         bool `json:"paused,omitempty"`
	body           io.Closer
	cancelTransfer func()
	pauseCh        chan struct{} // open while paused, closed when that ends
	pausedAt       time.Time
	pausedTotal    time.Duration // of the pauses that have ended
	onPauseChange  func(bool)    // called without the tracker's lock
}

// unpause ends a pause and wakes everything that waits for it. The caller
// holds the tracker's lock.
func (o *OperationView) unpause() {
	if o.Paused {
		o.Paused = false
		o.pausedTotal += time.Since(o.pausedAt)
	}
	if o.pauseCh != nil {
		close(o.pauseCh)
		o.pauseCh = nil
	}
}

// pausedFor is how long the operation has been paused in all, a pause still
// going on included. The caller holds the tracker's lock.
func (o *OperationView) pausedFor() time.Duration {
	if o.Paused {
		return o.pausedTotal + time.Since(o.pausedAt)
	}
	return o.pausedTotal
}

// transferDone closes the window in which the current target's file can be
// held back or revoked. A batch with targets still to come stays open: ending
// or pausing it now takes effect before the next one. The caller holds the
// tracker's lock.
func (o *OperationView) transferDone() {
	o.cancelTransfer, o.onPauseChange = nil, nil
	more := o.Total > 1 && o.Current+1 < o.Total && !o.CancelRequested
	o.Cancellable, o.Pausable = more, more
	if !more {
		o.unpause()
	}
}

// public is the copy handed out: what only the tracker uses stays behind.
func (o *OperationView) public() OperationView {
	out := *o
	out.body, out.cancelTransfer = nil, nil
	out.pauseCh, out.onPauseChange = nil, nil
	out.pausedAt, out.pausedTotal = time.Time{}, 0
	return out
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
	if p.MCPName != "" {
		t.active[id].Via = mcpVia(p)
	}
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
	// Whatever waits for a paused distribution to continue ends now instead.
	task.Pausable = false
	task.unpause()
	body := task.body
	cancelTransfer := task.cancelTransfer
	t.mu.Unlock()
	if body != nil {
		_ = body.Close()
	}
	if cancelTransfer != nil {
		cancelTransfer()
	}
	return nil
}

func (t *OperationTracker) cancelled(r *http.Request) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	task := t.active[operationID(r)]
	return task != nil && task.CancelRequested
}

// setPaused holds the distribution of an operation's file, or lets it go on.
// Asking for the state it is already in changes nothing.
func (t *OperationTracker) setPaused(id string, paused bool) error {
	t.mu.Lock()
	task := t.active[id]
	if task == nil {
		t.mu.Unlock()
		return fmt.Errorf("操作不存在或已结束")
	}
	if task.CancelRequested {
		t.mu.Unlock()
		return fmt.Errorf("已请求终止该操作")
	}
	if task.Paused == paused {
		t.mu.Unlock()
		return nil
	}
	if !task.Pausable {
		t.mu.Unlock()
		return fmt.Errorf("当前步骤不能暂停：只有正在向目标机器分发文件时可以暂停")
	}
	if paused {
		task.Paused, task.pausedAt, task.pauseCh = true, time.Now(), make(chan struct{})
	} else {
		task.unpause()
	}
	changed := task.onPauseChange
	t.mu.Unlock()
	if changed != nil {
		changed(paused)
	}
	return nil
}

// startBatchStep says whether the batch goes on to its next target, waiting
// first while it is paused. The wait does not end with the browser's request:
// a forwarder may have given up on it while the batch is still to continue.
func (t *OperationTracker) startBatchStep(r *http.Request, last bool) bool {
	for {
		t.mu.Lock()
		task := t.active[operationID(r)]
		if task == nil {
			t.mu.Unlock()
			return true
		}
		if task.CancelRequested {
			t.mu.Unlock()
			return false
		}
		if !task.Paused {
			if last {
				// Open again while this target's file is on its way (setFileCancel).
				task.Cancellable, task.Pausable = false, false
			}
			t.mu.Unlock()
			return true
		}
		resumed := task.pauseCh
		t.mu.Unlock()
		<-resumed
	}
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
	task.Cancellable = task.Path != "/api/server/upgrade"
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
			task.TransferBytes, task.TransferTotal, task.TransferNode, task.TransferWorkers, task.TransferWorkersEstimated = 0, 0, "", 0, false
			if current < total && !task.CancelRequested {
				task.Cancellable, task.Pausable = true, true
			}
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
		task.TransferBytes, task.TransferTotal, task.TransferNode, task.TransferWorkers, task.TransferWorkersEstimated = 0, size, node, 0, false
		if task.Total == 0 {
			task.Current, task.Total = 0, 1
		}
		task.Phase = "正在分发到 " + node
	}
}

func (t *OperationTracker) fileWorkers(fileID string, count int) {
	if count < 1 || count > 16 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if task := t.active[t.files[fileID]]; task != nil {
		task.TransferWorkers, task.TransferWorkersEstimated = count, false
	}
}

// Older agents do not report their current worker limit. Show the limit used by
// their release and replace it as soon as a newer agent reports its live value.
func (t *OperationTracker) estimateFileWorkers(fileID, version string, size int64) {
	parts := strings.SplitN(version, ".", 4)
	workers := 1
	if len(parts) >= 3 {
		major, e1 := strconv.Atoi(parts[0])
		minor, e2 := strconv.Atoi(parts[1])
		patch, e3 := strconv.Atoi(parts[2])
		if e1 == nil && e2 == nil && e3 == nil && major == 0 && minor == 62 {
			if patch >= 9 {
				workers = 5
			} else if patch >= 4 {
				workers = 3
			}
		}
	}
	chunks := int((size + proto.FileChunkSize - 1) / proto.FileChunkSize)
	if chunks < workers {
		workers = chunks
	}
	if workers < 1 {
		workers = 1
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if task := t.active[t.files[fileID]]; task != nil && task.TransferWorkers == 0 {
		task.TransferWorkers, task.TransferWorkersEstimated = workers, true
	}
}

func (t *OperationTracker) setFileCancel(fileID string, cancel func()) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	task := t.active[t.files[fileID]]
	if task == nil || task.CancelRequested {
		return false
	}
	task.cancelTransfer = cancel
	task.Cancellable, task.Pausable = true, true
	return true
}

// setFilePause registers what to call when the file's distribution is paused
// or continued, for a transfer that cannot wait between two pieces of data.
func (t *OperationTracker) setFilePause(fileID string, changed func(paused bool)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if task := t.active[t.files[fileID]]; task != nil {
		task.onPauseChange = changed
	}
}

// filePause returns a channel that closes when the pause of the file's
// distribution ends, nil when it is not paused, and how long the operation
// has been paused in all.
func (t *OperationTracker) filePause(fileID string) (<-chan struct{}, time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	task := t.active[t.files[fileID]]
	if task == nil {
		return nil, 0
	}
	if !task.Paused {
		return nil, task.pausedFor()
	}
	return task.pauseCh, task.pausedFor()
}

// waitFileUnpaused waits while the file's distribution is paused. It returns
// false when nothing more may be sent: the operation was ended, or ctx ended
// during the wait.
func (t *OperationTracker) waitFileUnpaused(ctx context.Context, fileID string) bool {
	for {
		t.mu.Lock()
		task := t.active[t.files[fileID]]
		if task == nil {
			t.mu.Unlock()
			return true
		}
		if task.CancelRequested {
			t.mu.Unlock()
			return false
		}
		if !task.Paused {
			t.mu.Unlock()
			return true
		}
		resumed := task.pauseCh
		t.mu.Unlock()
		select {
		case <-resumed:
		case <-ctx.Done():
			return false
		}
	}
}

func (t *OperationTracker) finishFileTransfer(fileID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if task := t.active[t.files[fileID]]; task != nil {
		task.transferDone()
	}
}

func (t *OperationTracker) fileProgress(fileID string, bytes int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if task := t.active[t.files[fileID]]; task != nil && task.TransferTotal > 0 {
		if task.CancelRequested {
			return false
		}
		if bytes > task.TransferTotal {
			bytes = task.TransferTotal
		}
		if bytes > task.TransferBytes {
			task.TransferBytes = bytes
		}
		if task.TransferBytes >= task.TransferTotal {
			task.transferDone()
		}
	}
	return true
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
	task.unpause()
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
		out = append(out, task.public())
	}
	return out
}

func (t *OperationTracker) snapshot() []OperationView {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]OperationView, 0, len(t.active))
	for _, task := range t.active {
		out = append(out, task.public())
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

// handleOperation serves /api/operations/{id}/cancel and /{id}/pause.
func (a *apiServer) handleOperation(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/pause") {
		a.handleOperationPause(w, r)
		return
	}
	a.handleOperationCancel(w, r)
}

// visibleOperation returns the operation ID in /api/operations/{id}/<step>,
// or "" when there is no such running operation for this account to see.
func (a *apiServer) visibleOperation(r *http.Request, step string) string {
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/operations/"), "/"+step)
	if id == "" || strings.Trim(id, "0123456789") != "" || r.URL.Path != "/api/operations/"+id+"/"+step {
		return ""
	}
	p := a.principalOf(r)
	for _, item := range a.getOperations().snapshot() {
		if item.ID == id && a.canViewOperationPath(p, item.Path) {
			return id
		}
	}
	return ""
}

func (a *apiServer) handleOperationPause(w http.ResponseWriter, r *http.Request) {
	if !canManage(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅管理账号可暂停或继续操作"))
		return
	}
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	id := a.visibleOperation(r, "pause")
	if id == "" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("操作不存在"))
		return
	}
	var input struct {
		Paused *bool `json:"paused"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&input); err != nil || input.Paused == nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("缺少参数 paused（true 暂停，false 继续）"))
		return
	}
	a.pauseOperation(w, id, *input.Paused)
}

func (a *apiServer) pauseOperation(w http.ResponseWriter, id string, paused bool) {
	if err := a.getOperations().setPaused(id, paused); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "paused": paused})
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
	id := a.visibleOperation(r, "cancel")
	if id == "" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("操作不存在"))
		return
	}
	if err := a.getOperations().cancel(id); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"message": "已请求终止；文件传输阶段会立即撤销授权，已进入部署验收的步骤会先完成"})
}

// mayReadOperations: the operation list and record follow the "操作任务与审计"
// menu, which the route already checked for this request; what each account
// sees is still limited to its machines. Without accounts, managers only.
func (a *apiServer) mayReadOperations(r *http.Request) bool {
	if a.accounts == nil {
		return canManage(a.roleOf(r))
	}
	p := a.principalOf(r)
	roleID := p.RoleID
	if roleID == "" {
		roleID = p.Role
	}
	return p.Role == "admin" || a.accounts.menuAllowed(roleID, "operations")
}

func (a *apiServer) handleOperations(w http.ResponseWriter, r *http.Request) {
	if !a.mayReadOperations(r) {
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
			if p.Role != "admin" {
				item = item.withoutDetail()
			}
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
	writeJSON(w, http.StatusOK, map[string]any{"active": active, "send_limit": a.transfer.sendLimiter().limit()})
}

func (a *apiServer) handleOwnOperationCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	var input struct {
		OperationID string `json:"operation_id"`
		ClientID    string `json:"client_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&input); err != nil || input.OperationID == "" || input.ClientID == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("缺少操作标识"))
		return
	}
	if !a.ownsUploadOperation(r, input.OperationID, input.ClientID) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("上传任务不存在"))
		return
	}
	if err := a.getOperations().cancel(input.OperationID); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"message": "已请求终止传输"})
}

// ownsUploadOperation: the running upload was started by this account, in the
// same role, from the page that names clientID.
func (a *apiServer) ownsUploadOperation(r *http.Request, id, clientID string) bool {
	p := a.principalOf(r)
	for _, item := range a.getOperations().ownSnapshot(p, clientID) {
		if item.ID == id && item.ClientID == clientID && uploadOperationPath(item.Path) && a.canViewOperationPath(p, item.Path) {
			return true
		}
	}
	return false
}

func (a *apiServer) handleOwnOperationPause(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	var input struct {
		OperationID string `json:"operation_id"`
		ClientID    string `json:"client_id"`
		Paused      *bool  `json:"paused"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&input); err != nil || input.OperationID == "" || input.ClientID == "" || input.Paused == nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("缺少操作标识或参数 paused（true 暂停，false 继续）"))
		return
	}
	if !a.ownsUploadOperation(r, input.OperationID, input.ClientID) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("上传任务不存在"))
		return
	}
	a.pauseOperation(w, input.OperationID, *input.Paused)
}

func uploadOperationPath(path string) bool {
	r := &http.Request{Method: http.MethodPost, URL: &url.URL{Path: path}}
	return uploadRequest(r)
}
