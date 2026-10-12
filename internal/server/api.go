package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"jarpilot/internal/agent"
	"jarpilot/internal/proto"
)

const (
	maxUploadSize    = 2 << 30 // 2GB
	updateJarTimeout = 10 * time.Minute
)

//go:embed web/index.html
var webFS embed.FS

type apiServer struct {
	hub       *Hub
	cfg       *Config
	paths     Paths
	startedAt time.Time
	audit     *Auditor
	dialer    *Dialer
	updater   *ServerUpdater
}

func NewHandler(hub *Hub, cfg *Config, paths Paths, dialer *Dialer, updaters ...*ServerUpdater) http.Handler {
	a := &apiServer{hub: hub, cfg: cfg, paths: paths, startedAt: time.Now(),
		audit: NewAuditor(paths.AuditLog()), dialer: dialer}
	if len(updaters) > 0 {
		a.updater = updaters[0]
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/agent", hub.HandleAgentWS)
	mux.HandleFunc("/api/files/", a.handleFileDownload)
	mux.HandleFunc("/api/me", a.auth(a.handleMe))
	mux.HandleFunc("/api/audit", a.auth(a.handleAudit))
	mux.HandleFunc("/api/audit/clear", a.auth(a.handleAuditClear))
	mux.HandleFunc("/api/agents/upgrade", a.auth(a.handleAgentsUpgrade))
	mux.HandleFunc("/api/dial", a.auth(a.handleDial))
	mux.HandleFunc("/api/dial/remove", a.auth(a.handleDialRemove))
	mux.HandleFunc("/api/server/info", a.auth(a.handleServerInfo))
	mux.HandleFunc("/api/server/logs", a.auth(a.handleServerLogs))
	mux.HandleFunc("/api/server/logs/clear", a.auth(a.handleServerLogsClear))
	mux.HandleFunc("/api/server/upgrade", a.auth(a.handleServerUpgrade))
	mux.HandleFunc("/api/server/upgrade/status", a.auth(a.handleServerUpgradeStatus))
	mux.HandleFunc("/api/nodes", a.auth(a.handleNodes))
	mux.HandleFunc("/api/node-groups", a.auth(a.handleNodeGroups))
	mux.HandleFunc("/api/node-groups/", a.auth(a.handleNodeGroups))
	mux.HandleFunc("/api/nodes/", a.auth(a.handleNode))
	mux.HandleFunc("/", a.auth(a.handleIndex))
	return securityHeaders(mux)
}

var fileIDRe = regexp.MustCompile(`^[a-f0-9]{16}\.(jar|bin)$`)

// agent 用 token 拉取暂存的 jar
func (a *apiServer) handleFileDownload(w http.ResponseWriter, r *http.Request) {
	if !validToken(r.Header.Get("X-JarPilot-Token"), a.cfg.Token) {
		log.Printf("文件拉取 token 无效，来自 %s", r.RemoteAddr)
		http.Error(w, "invalid token", http.StatusUnauthorized)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/files/")
	if !fileIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, filepath.Join(a.paths.UploadsDir(), id))
}

// /api/nodes/{id}/nginx[...]
func (a *apiServer) handleNginx(w http.ResponseWriter, r *http.Request, parts []string) {
	nodeID := parts[0]
	var data json.RawMessage
	var err error
	switch {
	case len(parts) == 4 && parts[2] == "logs" && parts[3] == "clear":
		a.handleRemoteLogClear(w, r, nodeID, proto.ActionNginxLogClear, "")
		return
	case len(parts) == 2 && r.Method == http.MethodGet:
		data, err = a.hub.Call(nodeID, proto.ActionNginxGet, "", nil)
	case len(parts) == 2 && r.Method == http.MethodPut:
		var body json.RawMessage
		if body, err = io.ReadAll(r.Body); err == nil {
			data, err = a.hub.Call(nodeID, proto.ActionNginxSet, "", body)
		}
	case len(parts) == 3 && r.Method == http.MethodGet && parts[2] == "files":
		var payload proto.FilePathPayload
		payload, err = parseFileListQuery(r)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		data, err = a.hub.Call(nodeID, proto.ActionNginxFiles, "", payload)
	case len(parts) == 3 && r.Method == http.MethodPost && parts[2] == "read":
		var body json.RawMessage
		if body, err = io.ReadAll(r.Body); err == nil {
			data, err = a.hub.Call(nodeID, proto.ActionNginxRead, "", body)
		}
	case len(parts) == 3 && r.Method == http.MethodPost && parts[2] == "write":
		var body json.RawMessage
		if body, err = io.ReadAll(r.Body); err == nil {
			data, err = a.hub.Call(nodeID, proto.ActionNginxWrite, "", body)
		}
	case len(parts) == 3 && r.Method == http.MethodPost && parts[2] == "delete":
		var body json.RawMessage
		if body, err = io.ReadAll(r.Body); err == nil {
			data, err = a.hub.Call(nodeID, proto.ActionNginxDeleteFile, "", body)
		}
	case len(parts) == 3 && r.Method == http.MethodGet && parts[2] == "logs":
		f := r.URL.Query().Get("file")
		if f == "" {
			data, err = a.hub.Call(nodeID, proto.ActionNginxLogList, "", nil)
		} else {
			n, _ := strconv.Atoi(r.URL.Query().Get("lines"))
			data, err = a.hub.Call(nodeID, proto.ActionNginxLogTail, "",
				proto.LogsPayload{File: f, Lines: n, Encoding: r.URL.Query().Get("encoding")})
		}
	case len(parts) == 3 && r.Method == http.MethodPost && parts[2] == "upload":
		a.handleNginxUpload(w, r, nodeID)
		return
	case len(parts) == 3 && r.Method == http.MethodPost && parts[2] == "exec":
		var body json.RawMessage
		if body, err = io.ReadAll(r.Body); err == nil {
			data, err = a.hub.CallT(nodeID, proto.ActionNginxExec, "", body, 60*time.Second)
		}
	default:
		writeErr(w, http.StatusNotFound, fmt.Errorf("未知路径或方法"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// POST /api/agents/upgrade：一次上传，批量升级多台机器的 agent（targets=id1,id2）
func (a *apiServer) handleAgentsUpgrade(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	id, sha, size, fields, err := a.receiveUpload(w, r, ".bin")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer os.Remove(filepath.Join(a.paths.UploadsDir(), id))
	var targets []string
	for _, x := range strings.Split(fields["targets"], ",") {
		if x = strings.TrimSpace(x); x != "" {
			targets = append(targets, x)
		}
	}
	if len(targets) == 0 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("缺少目标节点"))
		return
	}
	payload := proto.PutFilePayload{FileID: id, SHA256: sha, Size: size}
	results := make([]map[string]any, 0, len(targets))
	for _, nid := range targets {
		entry := map[string]any{"node": nid, "node_name": a.hub.NodeLabel(nid)}
		if err := a.requirePreservingAgent(nid); err != nil {
			entry["ok"], entry["error"] = false, err.Error()
			results = append(results, entry)
			continue
		}
		data, err := a.callFile(nid, proto.ActionAgentUpdate, "", payload, 5*time.Minute)
		if err != nil {
			entry["ok"] = false
			entry["error"] = err.Error()
		} else {
			entry["ok"] = true
			var d map[string]any
			if json.Unmarshal(data, &d) == nil {
				entry["new_version"] = d["new_version"]
			}
		}
		results = append(results, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// POST /api/nodes/{id}/agent：上传新版 agent 二进制远程升级（agent 换血后自动重启）
func (a *apiServer) handleAgentUpdate(w http.ResponseWriter, r *http.Request, nodeID string) {
	if err := a.requirePreservingAgent(nodeID); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	id, sha, size, _, err := a.receiveUpload(w, r, ".bin")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// agent 会在回复后才重启，此时已完成下载，暂存可删
	defer os.Remove(filepath.Join(a.paths.UploadsDir(), id))
	payload := proto.PutFilePayload{FileID: id, SHA256: sha, Size: size}
	data, err := a.callFile(nodeID, proto.ActionAgentUpdate, "", payload, 5*time.Minute)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func (a *apiServer) requirePreservingAgent(nodeID string) error {
	a.hub.mu.Lock()
	defer a.hub.mu.Unlock()
	e := a.hub.nodes[nodeID]
	if e == nil || e.conn == nil {
		return fmt.Errorf("节点离线或不存在")
	}
	if !e.info.PreserveUpgrade {
		return fmt.Errorf("旧版 Agent 不支持保留 JAR 进程升级；请安排一次维护升级至 0.21.0 或更新版本，此后可保留进程升级")
	}
	return nil
}

// /api/nodes/{id}/jdks[...]：JDK 列表 / 上传安装（zip、tar.gz）/ 删除
func (a *apiServer) handleJdks(w http.ResponseWriter, r *http.Request, parts []string) {
	nodeID := parts[0]
	switch {
	case len(parts) == 2 && r.Method == http.MethodGet:
		data, err := a.hub.Call(nodeID, proto.ActionJdkList, "", nil)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	case len(parts) == 2 && r.Method == http.MethodPost:
		id, sha, size, fields, err := a.receiveUpload(w, r, ".bin")
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		defer os.Remove(filepath.Join(a.paths.UploadsDir(), id))
		name := strings.TrimSpace(fields["name"])
		if name == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("缺少 JDK 名称"))
			return
		}
		fn := strings.ToLower(fields["filename"])
		format := ""
		if strings.HasSuffix(fn, ".zip") {
			format = "zip"
		} else if strings.HasSuffix(fn, ".tar.gz") || strings.HasSuffix(fn, ".tgz") {
			format = "tgz"
		} else {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("仅支持 zip / tar.gz 压缩包"))
			return
		}
		payload := proto.JdkInstallPayload{FileID: id, SHA256: sha, Size: size, Name: name, Format: format}
		data, err := a.callFile(nodeID, proto.ActionJdkInstall, "", payload, 15*time.Minute)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	case len(parts) == 3 && r.Method == http.MethodDelete:
		data, err := a.hub.Call(nodeID, proto.ActionJdkDelete, "", proto.JdkNamePayload{Name: parts[2]})
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	default:
		writeErr(w, http.StatusNotFound, fmt.Errorf("未知路径或方法"))
	}
}

// 上传文件到反向代理配置目录（multipart：可选 path 字段，省略用文件名）
func (a *apiServer) handleNginxUpload(w http.ResponseWriter, r *http.Request, nodeID string) {
	id, sha, size, fields, err := a.receiveUpload(w, r, ".bin")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer os.Remove(filepath.Join(a.paths.UploadsDir(), id))

	extract := fields["extract"] == "1"
	path := fields["path"]
	if path == "" && !extract {
		path = fields["filename"]
	}
	if path == "" && !extract {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("缺少目标路径"))
		return
	}
	payload := proto.PutFilePayload{FileID: id, SHA256: sha, Size: size, Path: path, Dest: fields["dest"], Extract: extract}
	data, err := a.callFile(nodeID, proto.ActionNginxPutFile, "", payload, 10*time.Minute)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// receiveUpload 流式接收 multipart 上传，暂存到 uploads/ 并返回 id、sha256、大小
// 及 file 之前出现的表单字段；调用方负责删除暂存文件
func (a *apiServer) receiveUpload(w http.ResponseWriter, r *http.Request, ext string) (id, sha string, size int64, fields map[string]string, err error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	mr, err := r.MultipartReader()
	if err != nil {
		return "", "", 0, nil, err
	}
	fields = map[string]string{}
	var part *multipart.Part
	for {
		p, perr := mr.NextPart()
		if perr != nil {
			return "", "", 0, nil, fmt.Errorf("缺少文件字段 file")
		}
		if p.FormName() == "file" {
			part = p
			break
		}
		val, _ := io.ReadAll(io.LimitReader(p, 4096))
		fields[p.FormName()] = string(val)
	}
	if fields["filename"] == "" {
		fields["filename"] = part.FileName()
	}

	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", "", 0, nil, err
	}
	id = hex.EncodeToString(buf) + ext
	dst := filepath.Join(a.paths.UploadsDir(), id)
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return "", "", 0, nil, err
	}
	h := sha256.New()
	size, err = io.Copy(io.MultiWriter(f, h), part)
	closeErr := f.Close()
	if err != nil {
		_ = os.Remove(dst)
		return "", "", 0, nil, fmt.Errorf("接收上传失败: %w", err)
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return "", "", 0, nil, closeErr
	}
	return id, hex.EncodeToString(h.Sum(nil)), size, fields, nil
}

// 浏览器上传 jar -> 暂存 -> 通知 agent 拉取替换 -> 删除暂存
func (a *apiServer) handleJarUpload(w http.ResponseWriter, r *http.Request, nodeID, svcName string) {
	id, sha, size, fields, err := a.receiveUpload(w, r, ".jar")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer os.Remove(filepath.Join(a.paths.UploadsDir(), id))

	payload := proto.UpdateJarPayload{
		FileID:  id,
		SHA256:  sha,
		Size:    size,
		Restart: r.URL.Query().Get("restart") == "1",
	}

	// 批量分发：targets 为逗号分隔的额外节点 id（各节点上的同名服务），暂存文件复用一次上传
	targets := []string{nodeID}
	if t := strings.TrimSpace(fields["targets"]); t != "" {
		for _, x := range strings.Split(t, ",") {
			x = strings.TrimSpace(x)
			if x != "" && x != nodeID {
				targets = append(targets, x)
			}
		}
	}
	results := make([]map[string]any, 0, len(targets))
	for _, nid := range targets {
		entry := map[string]any{"node": nid, "node_name": a.hub.NodeLabel(nid)}
		data, err := a.callFile(nid, proto.ActionUpdateJar, svcName, payload, updateJarTimeout)
		if err != nil {
			entry["ok"] = false
			entry["error"] = err.Error()
		} else {
			entry["ok"] = true
			var d map[string]any
			if json.Unmarshal(data, &d) == nil {
				entry["backup"] = d["backup"]
				entry["restarted"] = d["restarted"]
			}
			a.hub.RefreshServices(nid)
		}
		results = append(results, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// 推送任意文件（配置文件等）到目标机器：multipart 带可选 path 字段，
// 省略时用上传文件名，相对路径落到该服务 jar 同目录
func (a *apiServer) handleFilePush(w http.ResponseWriter, r *http.Request, nodeID, svcName string) {
	id, sha, size, fields, err := a.receiveUpload(w, r, ".bin")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer os.Remove(filepath.Join(a.paths.UploadsDir(), id))

	extract := fields["extract"] == "1"
	path := fields["path"]
	if path == "" && !extract {
		path = fields["filename"]
	}
	if path == "" && !extract {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("缺少目标路径"))
		return
	}
	webUpload := fields["scope"] == "web" || strings.HasPrefix(fields["scope"], "web:")
	if (webUpload || fields["web_backup_id"] != "") && !a.nodeHasWebBackups(nodeID) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请先升级目标节点 Agent，当前节点不支持前端自动压缩备份"))
		return
	}
	if fields["web_backup_id"] != "" && !validWebBackupScope(fields["scope"]) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("前端备份仅可用于 web 或 web:N 上传范围"))
		return
	}
	payload := proto.PutFilePayload{FileID: id, SHA256: sha, Size: size, Path: path, Scope: fields["scope"], Extract: extract, WebBackupID: fields["web_backup_id"]}
	data, err := a.callFile(nodeID, proto.ActionPutFile, svcName, payload, updateJarTimeout)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// roleOf 判定请求身份：admin 全权 / viewer 只读 / "" 未认证
func (a *apiServer) roleOf(r *http.Request) string {
	if a.cfg.UIPassword == "" && a.cfg.ViewerPassword == "" {
		return "admin"
	}
	_, pass, ok := r.BasicAuth()
	if !ok {
		return ""
	}
	if a.cfg.UIPassword != "" &&
		subtle.ConstantTimeCompare([]byte(pass), []byte(a.cfg.UIPassword)) == 1 {
		return "admin"
	}
	if a.cfg.ViewerPassword != "" &&
		subtle.ConstantTimeCompare([]byte(pass), []byte(a.cfg.ViewerPassword)) == 1 {
		return "viewer"
	}
	return ""
}

func (a *apiServer) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		role := a.roleOf(r)
		if role == "" {
			w.Header().Set("WWW-Authenticate", `Basic realm="JarPilot"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if role == "viewer" && r.Method != http.MethodGet {
			writeErr(w, http.StatusForbidden, fmt.Errorf("只读账号无权执行此操作"))
			a.audit.Log(role, r, http.StatusForbidden)
			return
		}
		if !safeMethod(r.Method) && !requestOriginAllowed(r, a.cfg.AllowedOrigins) {
			writeErr(w, http.StatusForbidden, fmt.Errorf("拒绝跨站请求"))
			a.audit.Log(role, r, http.StatusForbidden)
			return
		}
		if err := limitRequestBody(w, r); err != nil {
			code := requestErrorStatus(http.StatusBadRequest, err)
			writeErr(w, code, err)
			if !safeMethod(r.Method) {
				a.audit.Log(role, r, code)
			}
			return
		}
		// 变更操作记审计（GET 只读不记）
		if r.Method != http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/") {
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next(rec, r)
			a.audit.Log(role, r, rec.status)
			return
		}
		next(w, r)
	}
}

func (a *apiServer) handleAudit(w http.ResponseWriter, r *http.Request) {
	if a.roleOf(r) != "admin" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅管理账号可查看操作记录"))
		return
	}
	n, _ := strconv.Atoi(r.URL.Query().Get("n"))
	writeJSON(w, http.StatusOK, map[string]any{"entries": a.audit.ReadLast(n)})
}

func (a *apiServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	data, err := webFS.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, requestErrorStatus(code, err), map[string]string{"error": err.Error()})
}

func requestErrorStatus(code int, err error) int {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return http.StatusRequestEntityTooLarge
	}
	return code
}

func (a *apiServer) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"role": a.roleOf(r)})
}

// 控制端所在机器的设备信息 + 服务端元信息
func (a *apiServer) handleServerInfo(w http.ResponseWriter, r *http.Request) {
	nodes := a.hub.Nodes()
	online := 0
	for _, n := range nodes {
		if n.Online {
			online++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sysinfo":     agent.CollectSysInfo(a.paths.Base),
		"version":     agent.Version,
		"listen_addr": a.cfg.ListenAddr,
		"data_dir":    a.paths.Base,
		"nodes":       len(nodes),
		"online":      online,
		"started_at":  a.startedAt.Format("2006-01-02 15:04:05"),
		"upgrade":     a.updater.Info(),
	})
}

func (a *apiServer) handleNodes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	writeJSON(w, http.StatusOK, a.hub.Nodes())
}

// /api/nodes/{id}/services[...]
func (a *apiServer) handleNode(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/nodes/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 2 && parts[0] != "" && parts[1] == "group" {
		a.handleNodeGroupAssignment(w, r, parts[0])
		return
	}
	if len(parts) == 1 && parts[0] != "" && r.Method == http.MethodDelete {
		if err := a.hub.RemoveNode(parts[0]); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
		return
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "label" && r.Method == http.MethodPost {
		var p struct {
			Label string `json:"label"`
		}
		_ = json.NewDecoder(r.Body).Decode(&p)
		if err := a.hub.SetNodeLabel(parts[0], p.Label); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
		return
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "sysinfo" && r.Method == http.MethodGet {
		data, err := a.hub.Call(parts[0], proto.ActionSysInfo, "", nil)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
		return
	}
	if len(parts) >= 2 && parts[0] != "" && parts[1] == "nginx" {
		a.handleNginx(w, r, parts)
		return
	}
	if len(parts) >= 2 && parts[0] != "" && parts[1] == "existing-service" {
		a.handleExistingService(w, r, parts)
		return
	}
	if len(parts) >= 2 && parts[0] != "" && parts[1] == "db" {
		a.handleDB(w, r, parts)
		return
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "tomcat" && r.Method == http.MethodPost {
		a.handleTomcat(w, r, parts[0])
		return
	}
	if len(parts) >= 2 && parts[0] != "" && parts[1] == "jdks" {
		a.handleJdks(w, r, parts)
		return
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "agent" && r.Method == http.MethodPost {
		a.handleAgentUpdate(w, r, parts[0])
		return
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "agentlog" && r.Method == http.MethodGet {
		n, _ := strconv.Atoi(r.URL.Query().Get("lines"))
		data, err := a.hub.Call(parts[0], proto.ActionAgentLog, "",
			proto.LogsPayload{Lines: n, Prev: r.URL.Query().Get("prev") == "1", File: r.URL.Query().Get("file"), Encoding: r.URL.Query().Get("encoding")})
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
		return
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "export" && r.Method == http.MethodGet {
		data, err := a.hub.Call(parts[0], proto.ActionExportSpecs, "", nil)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", "attachment; filename=jarpilot-services.json")
		_, _ = w.Write(data)
		return
	}
	if len(parts) == 3 && parts[0] != "" && parts[1] == "agentlog" && parts[2] == "clear" {
		a.handleRemoteLogClear(w, r, parts[0], proto.ActionAgentLogClear, "")
		return
	}
	if len(parts) < 2 || parts[0] == "" || parts[1] != "services" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("未知路径"))
		return
	}
	nodeID := parts[0]

	var data json.RawMessage
	var err error
	mutating := false
	switch {
	case len(parts) == 5 && parts[3] == "logs" && parts[4] == "clear":
		a.handleRemoteLogClear(w, r, nodeID, proto.ActionClearLogs, parts[2])
		return
	case len(parts) == 2 && r.Method == http.MethodGet:
		data, err = a.hub.Call(nodeID, proto.ActionList, "", nil)
	case len(parts) == 2 && r.Method == http.MethodPost:
		mutating = true
		var spec json.RawMessage
		if spec, err = io.ReadAll(r.Body); err == nil {
			data, err = a.hub.Call(nodeID, proto.ActionAdd, "", spec)
		}
	case len(parts) == 3 && r.Method == http.MethodGet:
		data, err = a.hub.Call(nodeID, proto.ActionGet, parts[2], nil)
	case len(parts) == 3 && r.Method == http.MethodPut:
		mutating = true
		var spec json.RawMessage
		if spec, err = io.ReadAll(r.Body); err == nil {
			data, err = a.hub.Call(nodeID, proto.ActionUpsert, parts[2], spec)
		}
	case len(parts) == 3 && r.Method == http.MethodDelete:
		mutating = true
		data, err = a.hub.Call(nodeID, proto.ActionRemove, parts[2], nil)
	case len(parts) == 4 && r.Method == http.MethodPost &&
		(parts[3] == "start" || parts[3] == "stop" || parts[3] == "restart"):
		mutating = true
		data, err = a.hub.Call(nodeID, parts[3], parts[2], nil)
	case len(parts) == 4 && r.Method == http.MethodGet && parts[3] == "logs":
		n, _ := strconv.Atoi(r.URL.Query().Get("lines"))
		data, err = a.hub.Call(nodeID, proto.ActionLogs, parts[2],
			proto.LogsPayload{Lines: n, Prev: r.URL.Query().Get("prev") == "1",
				Encoding: r.URL.Query().Get("encoding"),
				File:     r.URL.Query().Get("file")})
	case len(parts) == 4 && r.Method == http.MethodPost && parts[3] == "jar":
		a.handleJarUpload(w, r, nodeID, parts[2])
		return
	case len(parts) == 4 && r.Method == http.MethodPost && parts[3] == "file":
		a.handleFilePush(w, r, nodeID, parts[2])
		return
	case len(parts) == 4 && r.Method == http.MethodGet && parts[3] == "files":
		var payload proto.FilePathPayload
		payload, err = parseFileListQuery(r)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		data, err = a.hub.Call(nodeID, proto.ActionListFiles, parts[2], payload)
	case len(parts) == 5 && parts[3] == "backups" && parts[4] == "delete":
		a.handleDeleteBackup(w, r, nodeID, parts[2], false)
		return
	case len(parts) == 6 && parts[3] == "webdir" && parts[4] == "backups" && parts[5] == "delete":
		a.handleDeleteBackup(w, r, nodeID, parts[2], true)
		return
	case len(parts) == 5 && parts[3] == "webdir" && (parts[4] == "backup" || parts[4] == "backups"):
		a.handleWebBackup(w, r, nodeID, parts[2], parts[4])
		return
	case len(parts) == 5 && r.Method == http.MethodPost && parts[3] == "webdir" && parts[4] == "rename":
		var body json.RawMessage
		if body, err = io.ReadAll(r.Body); err == nil {
			data, err = a.hub.Call(nodeID, proto.ActionRenameDir, parts[2], body)
		}
	case len(parts) == 5 && r.Method == http.MethodPost && parts[3] == "files" && parts[4] == "read":
		var body json.RawMessage
		if body, err = io.ReadAll(r.Body); err == nil {
			data, err = a.hub.Call(nodeID, proto.ActionReadFile, parts[2], body)
		}
	case len(parts) == 5 && r.Method == http.MethodPost && parts[3] == "files" && parts[4] == "rename":
		var body json.RawMessage
		if body, err = io.ReadAll(r.Body); err == nil {
			data, err = a.hub.Call(nodeID, proto.ActionRenameFile, parts[2], body)
		}
	case len(parts) == 5 && r.Method == http.MethodPost && parts[3] == "files" && parts[4] == "delete":
		var body json.RawMessage
		if body, err = io.ReadAll(r.Body); err == nil {
			data, err = a.hub.Call(nodeID, proto.ActionDeleteFile, parts[2], body)
		}
	case len(parts) == 5 && r.Method == http.MethodPost && parts[3] == "files" && parts[4] == "write":
		var body json.RawMessage
		if body, err = io.ReadAll(r.Body); err == nil {
			data, err = a.hub.Call(nodeID, proto.ActionWriteFile, parts[2], body)
		}
	case len(parts) == 4 && r.Method == http.MethodGet && parts[3] == "backups":
		data, err = a.hub.Call(nodeID, proto.ActionBackups, parts[2], nil)
	case len(parts) == 4 && r.Method == http.MethodPost && parts[3] == "rollback":
		mutating = true
		var p proto.RollbackPayload
		_ = json.NewDecoder(r.Body).Decode(&p)
		data, err = a.hub.CallT(nodeID, proto.ActionRollback, parts[2], p, 3*time.Minute)
	default:
		writeErr(w, http.StatusNotFound, fmt.Errorf("未知路径或方法"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if mutating {
		a.hub.RefreshServices(nodeID)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// /api/nodes/{id}/db[...]：数据库连接管理与查询
func (a *apiServer) handleDB(w http.ResponseWriter, r *http.Request, parts []string) {
	nodeID := parts[0]
	var data json.RawMessage
	var err error
	switch {
	case len(parts) == 2 && r.Method == http.MethodGet:
		data, err = a.hub.Call(nodeID, proto.ActionDBList, "", nil)
	case len(parts) == 2 && r.Method == http.MethodPost:
		var body json.RawMessage
		if body, err = io.ReadAll(r.Body); err == nil {
			data, err = a.hub.Call(nodeID, proto.ActionDBSet, "", body)
		}
	case len(parts) == 3 && r.Method == http.MethodDelete:
		data, err = a.hub.Call(nodeID, proto.ActionDBRemove, "", proto.DBNamePayload{Name: parts[2]})
	case len(parts) == 4 && r.Method == http.MethodPost && parts[3] == "ping":
		data, err = a.hub.CallT(nodeID, proto.ActionDBPing, "", proto.DBNamePayload{Name: parts[2]}, 30*time.Second)
	case len(parts) == 4 && r.Method == http.MethodPost && parts[3] == "query":
		var q struct {
			Query string `json:"query"`
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		data, err = a.hub.CallT(nodeID, proto.ActionDBQuery, "",
			proto.DBQueryPayload{Name: parts[2], Query: q.Query}, 60*time.Second)
	default:
		writeErr(w, http.StatusNotFound, fmt.Errorf("未知路径或方法"))
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// POST /api/nodes/{id}/tomcat：按节点 OS 生成 catalina 受管服务（exec 方式），加入服务列表
func (a *apiServer) handleTomcat(w http.ResponseWriter, r *http.Request, nodeID string) {
	var in struct {
		Name      string `json:"name"`
		Home      string `json:"home"`      // CATALINA_HOME
		JavaHome  string `json:"java_home"` // 可选
		Port      int    `json:"port"`      // 健康检查端口，默认 8080
		JvmOpts   string `json:"jvm_opts"`  // 空格分隔，写入 CATALINA_OPTS
		Autostart bool   `json:"auto_start"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Name == "" || in.Home == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("名称和 CATALINA_HOME 必填"))
		return
	}
	win := a.hub.NodeOS(nodeID) == "windows"
	sep := "/"
	catalina := ""
	if win {
		sep = "\\"
		catalina = in.Home + `\bin\catalina.bat`
	} else {
		catalina = in.Home + "/bin/catalina.sh"
	}
	port := in.Port
	if port == 0 {
		port = 8080
	}
	env := map[string]string{"CATALINA_HOME": in.Home}
	if in.JavaHome != "" {
		env["JAVA_HOME"] = in.JavaHome
	}
	if strings.TrimSpace(in.JvmOpts) != "" {
		env["CATALINA_OPTS"] = strings.TrimSpace(in.JvmOpts)
	}
	spec := map[string]any{
		"name":       in.Name,
		"label":      "Tomcat",
		"jar":        "",
		"exec":       []string{catalina, "run"},
		"workdir":    in.Home,
		"env":        env,
		"web_dirs":   []string{in.Home + sep + "webapps"},
		"auto_start": in.Autostart,
		"restart":    map[string]any{"enabled": true, "max_retries": 10, "backoff_seconds": 5},
		"health_check": map[string]any{
			"type": "tcp", "target": strconv.Itoa(port), "startup_grace_seconds": 20,
		},
	}
	body, _ := json.Marshal(spec)
	data, err := a.hub.Call(nodeID, proto.ActionAdd, "", json.RawMessage(body))
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	a.hub.RefreshServices(nodeID)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func (a *apiServer) handleDial(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"endpoints": a.dialer.List()})
	case http.MethodPost:
		var in struct {
			Endpoint string `json:"endpoint"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if err := a.dialer.Add(in.Endpoint); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
	default:
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
	}
}

func (a *apiServer) handleDialRemove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	var in struct {
		Endpoint string `json:"endpoint"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := a.dialer.Remove(in.Endpoint); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
}
