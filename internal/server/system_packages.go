package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jarpilot/internal/proto"
)

const (
	systemPkgEndOffset  = int64(1) << 62
	systemPkgEndWait    = 15 * time.Second
	systemPkgEndTimeout = 35 * time.Minute
)

// Overridable in tests.
var (
	sysPkgWatchTimeout    = systemPkgEndTimeout
	sysPkgWatchWait       = systemPkgEndWait
	sysPkgWatchRetrySleep = 5 * time.Second
	sysPkgWatchMinGap     = 2 * time.Second
)

func systemPackagesSupported(info proto.NodeInfo) bool {
	return info.SystemPackages
}

func validSystemPkgArchiveName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.HasSuffix(lower, ".zip") || strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz")
}

// GET /api/nodes/{id}/system-packages
func (a *apiServer) handleSystemPkgInfo(w http.ResponseWriter, r *http.Request, nodeID string) {
	if !a.terminalAllowed(w, r, nodeID, systemPackagesSupported) {
		return
	}
	data, err := a.hub.CallT(nodeID, proto.ActionSystemPkgInfo, "", nil, 30*time.Second)
	a.writeAgentReply(w, nodeID, data, err, false)
}

// POST /api/nodes/{id}/system-packages/preflight
func (a *apiServer) handleSystemPkgPreflight(w http.ResponseWriter, r *http.Request, nodeID string) {
	if !a.terminalAllowed(w, r, nodeID, systemPackagesSupported) {
		return
	}
	id, sha, size, fields, err := a.receiveUpload(w, r, ".bin")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer os.Remove(filepath.Join(a.paths.UploadsDir(), id))

	origName := strings.TrimSpace(fields["filename"])
	if !validSystemPkgArchiveName(origName) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("仅支持 .tar.gz、.tgz 或 .zip 格式的系统包归档文件"))
		return
	}

	payload := proto.SystemPkgPreflightPayload{
		Filename: origName,
		Size:     size,
		FileID:   id,
		SHA256:   sha,
	}
	data, err := a.callFile(nodeID, proto.ActionSystemPkgPreflight, "", payload, proto.FileTransferTimeout(size)+15*time.Minute)
	if err != nil {
		if record := auditResultOf(r); record != nil {
			record.Result = cutAuditText("预检失败："+err.Error(), auditTextLimit)
		}
		writeErr(w, http.StatusBadGateway, err)
		return
	}

	var batch proto.SystemPkgBatchView
	if json.Unmarshal(data, &batch) == nil {
		if record := auditResultOf(r); record != nil {
			record.CommandID = batch.BatchID
			record.Result = cutAuditText(formatSystemPkgPreflightAudit(batch), auditTextLimit)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// POST /api/nodes/{id}/system-packages/install
func (a *apiServer) handleSystemPkgInstall(w http.ResponseWriter, r *http.Request, nodeID string) {
	if !a.terminalAllowed(w, r, nodeID, systemPackagesSupported) {
		return
	}
	var payload proto.SystemPkgInstallPayload
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		writeErr(w, requestErrorStatus(http.StatusBadRequest, err), fmt.Errorf("安装参数无效: %w", err))
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("安装请求只能包含一个 JSON 对象"))
		return
	}
	payload.BatchID = strings.TrimSpace(payload.BatchID)
	if payload.BatchID == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("缺少预检批次标识 batch_id"))
		return
	}

	release, err := a.hub.beginNodeMutation(nodeID)
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}

	data, err := a.hub.CallT(nodeID, proto.ActionSystemPkgInstall, "", payload, 30*time.Second)
	if err != nil {
		release()
		if record := auditResultOf(r); record != nil {
			record.Result = cutAuditText("启动安装失败："+err.Error(), auditTextLimit)
		}
		writeErr(w, http.StatusBadGateway, err)
		return
	}

	var batch proto.SystemPkgBatchView
	if err := json.Unmarshal(data, &batch); err != nil || batch.BatchID == "" {
		release()
		writeErr(w, http.StatusBadGateway, fmt.Errorf("Agent 返回了无效的系统包安装结果"))
		return
	}

	if record := auditResultOf(r); record != nil {
		record.CommandID = batch.BatchID
		record.Result = cutAuditText(formatSystemPkgInstallStartAudit(batch), auditTextLimit)
	}

	a.watchSystemPkgInstall(a.systemPkgEndEntry(r, nodeID, batch.BatchID), nodeID, batch.BatchID, release)

	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// GET /api/nodes/{id}/system-packages/output
func (a *apiServer) handleSystemPkgOutput(w http.ResponseWriter, r *http.Request, nodeID string) {
	if !a.terminalAllowed(w, r, nodeID, systemPackagesSupported) {
		return
	}
	query := r.URL.Query()
	batchID := strings.TrimSpace(query.Get("batch_id"))
	if batchID == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("缺少批次标识 batch_id"))
		return
	}
	var offset int64
	if rawOffset := query.Get("offset"); rawOffset != "" {
		var err error
		offset, err = strconv.ParseInt(rawOffset, 10, 64)
		if err != nil || offset < 0 {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("输出偏移量无效"))
			return
		}
	}
	wait := 0
	if rawWait := query.Get("wait"); rawWait != "" {
		var err error
		wait, err = strconv.Atoi(rawWait)
		if err != nil || wait < 0 || wait > 20 {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("等待时间无效，须在 0–20 秒之间"))
			return
		}
	}

	data, err := a.hub.CallT(
		nodeID,
		proto.ActionSystemPkgOutput,
		"",
		proto.SystemPkgOutputPayload{
			BatchID: batchID,
			Offset:  offset,
			WaitMS:  wait * 1000,
		},
		time.Duration(wait+20)*time.Second,
	)
	a.writeAgentReply(w, nodeID, data, err, false)
}

// POST /api/nodes/{id}/system-packages/cancel
func (a *apiServer) handleSystemPkgCancel(w http.ResponseWriter, r *http.Request, nodeID string) {
	if !a.terminalAllowed(w, r, nodeID, systemPackagesSupported) {
		return
	}
	var payload proto.SystemPkgCancelPayload
	if r.Body != nil && r.Body != http.NoBody {
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&payload); err != nil && err != io.EOF {
			writeErr(w, requestErrorStatus(http.StatusBadRequest, err), fmt.Errorf("取消参数无效: %w", err))
			return
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("取消请求只能包含一个 JSON 对象"))
			return
		}
	}
	payload.BatchID = strings.TrimSpace(payload.BatchID)
	data, err := a.hub.CallT(nodeID, proto.ActionSystemPkgCancel, "", payload, 20*time.Second)
	if err == nil {
		if record := auditResultOf(r); record != nil && payload.BatchID != "" {
			record.CommandID = payload.BatchID
		}
	}
	a.writeAgentReply(w, nodeID, data, err, false)
}

func formatSystemPkgItems(items []proto.SystemPkgItem) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		label := item.Name
		if item.Version != "" {
			label += "-" + item.Version
		}
		if item.CurrentVersion != "" {
			label += " (原 " + item.CurrentVersion + ")"
		}
		out = append(out, label)
	}
	return out
}

func formatSystemPkgPreflightAudit(batch proto.SystemPkgBatchView) string {
	all := make([]string, 0, len(batch.NewPackages)+len(batch.UpgradePackages))
	all = append(all, formatSystemPkgItems(batch.NewPackages)...)
	all = append(all, formatSystemPkgItems(batch.UpgradePackages)...)
	head := fmt.Sprintf("预检共 %d 个包（新装 %d 个、升级 %d 个）", batch.TotalPackages, len(batch.NewPackages), len(batch.UpgradePackages))
	if len(all) == 0 {
		return head
	}
	return head + "：" + strings.Join(all, ", ")
}

func formatSystemPkgInstallStartAudit(batch proto.SystemPkgBatchView) string {
	all := make([]string, 0, len(batch.NewPackages)+len(batch.UpgradePackages))
	all = append(all, formatSystemPkgItems(batch.NewPackages)...)
	all = append(all, formatSystemPkgItems(batch.UpgradePackages)...)
	head := fmt.Sprintf("新装 %d 个、升级 %d 个", len(batch.NewPackages), len(batch.UpgradePackages))
	if len(all) == 0 {
		return fmt.Sprintf("%s（共 %d 个包均已安装同版本）", head, batch.TotalPackages)
	}
	return head + "：" + strings.Join(all, ", ")
}

func formatSystemPkgEndAudit(reply proto.SystemPkgOutputResult) string {
	var changed []string
	errMsg := strings.TrimSpace(reply.Error)
	if reply.Batch != nil {
		changed = formatSystemPkgItems(reply.Batch.ChangedPackages)
		if errMsg == "" {
			errMsg = strings.TrimSpace(reply.Batch.Error)
		}
	}
	failed := reply.ExitCode != 0 || errMsg != "" || reply.State == "failed" || (reply.Batch != nil && reply.Batch.State == "failed")
	if !failed {
		if len(changed) == 0 {
			return "安装成功，实际变更 0 个包"
		}
		return fmt.Sprintf("安装成功，实际变更 %d 个包：%s", len(changed), strings.Join(changed, ", "))
	}
	summary := fmt.Sprintf("安装失败（退出码 %d）", reply.ExitCode)
	if errMsg != "" {
		summary += "：" + errMsg
	}
	if len(changed) == 0 {
		return summary + "；实际变更 0 个包"
	}
	return fmt.Sprintf("%s；实际变更 %d 个包：%s", summary, len(changed), strings.Join(changed, ", "))
}

func (a *apiServer) systemPkgEndEntry(r *http.Request, nodeID, batchID string) AuditEntry {
	p := a.principalOf(r)
	entry := AuditEntry{
		Role:      p.Role,
		Username:  p.Username,
		IP:        auditIP(r),
		Method:    "END",
		Path:      "/api/nodes/" + nodeID + "/system-packages/install",
		Status:    http.StatusOK,
		CommandID: batchID,
	}
	if p.MCPName != "" {
		entry.Via = mcpVia(p)
	}
	return entry
}

func (a *apiServer) writeSystemPkgEnd(entry AuditEntry) {
	if a.audit == nil {
		return
	}
	entry.Time = time.Now().Format("2006-01-02 15:04:05")
	a.audit.write(entry)
}

func (a *apiServer) watchSystemPkgInstall(entry AuditEntry, nodeID, batchID string, release func()) {
	if a.hub == nil {
		release()
		return
	}
	startedAt := time.Now()
	go func() {
		defer release()
		deadline := startedAt.Add(sysPkgWatchTimeout)
		for time.Now().Before(deadline) {
			wait := sysPkgWatchWait
			asked := time.Now()
			data, err := a.hub.CallT(
				nodeID,
				proto.ActionSystemPkgOutput,
				"",
				proto.SystemPkgOutputPayload{
					BatchID: batchID,
					Offset:  systemPkgEndOffset,
					WaitMS:  int(wait / time.Millisecond),
				},
				wait+20*time.Second,
			)
			var reply proto.SystemPkgOutputResult
			if err == nil && json.Unmarshal(data, &reply) == nil && reply.Done {
				entry.DurationMs = time.Since(startedAt).Milliseconds()
				entry.Exit = &auditExit{Code: reply.ExitCode}
				entry.Result = cutAuditText(formatSystemPkgEndAudit(reply), auditTextLimit)
				a.writeSystemPkgEnd(entry)
				return
			}
			if err != nil && strings.Contains(err.Error(), "批次不存在") {
				entry.DurationMs = time.Since(startedAt).Milliseconds()
				entry.Exit = &auditExit{Code: -1, Unknown: "Agent 上已不存在该系统包安装批次，结束状态未知"}
				entry.Result = "Agent 上已不存在该系统包安装批次，结束状态未知"
				a.writeSystemPkgEnd(entry)
				return
			}
			if err != nil {
				time.Sleep(sysPkgWatchRetrySleep)
			} else if took := time.Since(asked); took < sysPkgWatchMinGap {
				time.Sleep(sysPkgWatchMinGap - took)
			}
		}
		entry.DurationMs = time.Since(startedAt).Milliseconds()
		entry.Exit = &auditExit{Code: -1, Unknown: "等待系统包安装结束超时，目标机器一直未返回完成状态"}
		entry.Result = "等待系统包安装结束超时，目标机器一直未返回完成状态"
		a.writeSystemPkgEnd(entry)
	}()
}
