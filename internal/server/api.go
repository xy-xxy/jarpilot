package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/base64"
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
	"sync"
	"time"

	"jarpilot/internal/proto"
)

const (
	maxUploadSize    = 2 << 30          // 2GB
	maxDBQueryBytes  = 1 << 20          // 1 MiB
	updateJarTimeout = 10 * time.Minute // non-upload web backup operations
)

//go:embed web/index.html
var webFS embed.FS

//go:embed web/login.html
var loginFS embed.FS

//go:embed web/nacl-fast.min.js
var naclFS embed.FS

//go:embed web/app-crypto.js
var appCryptoClientFS embed.FS

// Console application scripts, referenced in order by web/index.html.
//
//go:embed web/app/*.js
var appScriptFS embed.FS

var appScriptNameRe = regexp.MustCompile(`^[a-z][a-z-]*\.js$`)

type apiServer struct {
	hub         *Hub
	cfg         *Config
	paths       Paths
	startedAt   time.Time
	audit       *Auditor
	dialer      *Dialer
	updater     *ServerUpdater
	loginLimit  *authLimiter
	tokenLimit  *authLimiter
	loginMu     sync.Mutex
	remoteWebMu sync.Mutex
	accounts    *accountStore
	sessions    *sessionStore
	operations  *OperationTracker
	consoles    *consolePortals
	dbProxy     *databaseProxyManager
	cryptoState appCryptoState
	uploadMu    sync.Mutex
	uploads     map[string]*stagedUpload
	events      *eventStore
	metrics     *metricsStore
	releases    *releaseStore
	terminals   terminalOwners
	tlsExpires  time.Time // zero when this server does not terminate TLS itself
	tlsError    string    // why the certs folder did not switch HTTPS on
	children    *childManager
	mcp         *mcpStore
	transfer    *transferLimits
	// mcpLarge admits two large MCP requests at a time; each holds its body
	// in memory.
	mcpLarge chan struct{}
	// mux is the router MCP tools send their API requests to.
	mux *http.ServeMux
	// checkServerProgram vets a program for a child's upgrade; nil means
	// serverProgramProblem. Tests replace it to forward placeholder files.
	checkServerProgram func(path, goos, goarch, target string) string
}

func NewHandler(hub *Hub, cfg *Config, paths Paths, dialer *Dialer, updaters ...*ServerUpdater) http.Handler {
	return newHandler(hub, cfg, paths, dialer, nil, updaters...)
}

func newHandler(hub *Hub, cfg *Config, paths Paths, dialer *Dialer, accounts *accountStore, updaters ...*ServerUpdater) http.Handler {
	a := &apiServer{hub: hub, cfg: cfg, paths: paths, startedAt: time.Now(),
		audit: NewAuditor(paths.AuditLog()), dialer: dialer, loginLimit: newAuthLimiter(), accounts: accounts, sessions: newSessionStore(), operations: newOperationTracker()}
	a.consoles = newConsolePortals(a)
	a.dbProxy = newDatabaseProxyManager(hub)
	a.events = newEventStore(filepath.Join(paths.Base, "events.json"))
	a.metrics = newMetricsStore(filepath.Join(paths.Base, "metrics"))
	a.releases = newReleaseStore(filepath.Join(paths.Base, "releases.json"))
	a.children = newChildManager(a, paths.Base)
	a.mcp = newMCPStore(paths.Base)
	a.transfer = newTransferLimits(paths.Base)
	if hub != nil {
		hub.setFileSendLimit(a.transfer.sendLimiter())
	}
	a.mcpLarge = make(chan struct{}, 2)
	a.revokeOrphanMCPTokens()
	if len(updaters) > 0 {
		a.updater = updaters[0]
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/assets/nacl-fast.min.js", a.handleNaclScript)
	mux.HandleFunc("/assets/app-crypto.js", a.handleAppCryptoClientScript)
	mux.HandleFunc("/assets/app/", a.handleAppScript)
	mux.HandleFunc("/api/crypto/key", a.handleAppCryptoKey)
	mux.HandleFunc("/ws/agent", hub.HandleAgentWS)
	mux.HandleFunc("/api/files/", a.handleFileDownload)
	mux.HandleFunc("/login", a.handleLoginPage)
	mux.HandleFunc("/api/login", a.handleLogin)
	mux.HandleFunc("/api/logout", a.auth(a.handleLogout))
	mux.HandleFunc("/api/users", a.auth(a.handleUsers))
	mux.HandleFunc("/api/users/", a.auth(a.handleUser))
	mux.HandleFunc("/api/roles", a.auth(a.handleRoles))
	mux.HandleFunc("/api/roles/", a.auth(a.handleRoles))
	mux.HandleFunc("/api/db-proxy", a.auth(a.handleDatabaseProxy))
	mux.HandleFunc("/api/me", a.auth(a.handleMe))
	mux.HandleFunc("/api/audit", a.auth(a.handleAudit))
	mux.HandleFunc("/api/audit/clear", a.auth(a.handleAuditClear))
	mux.HandleFunc("/api/operations", a.auth(a.handleOperations))
	mux.HandleFunc("/api/operations/mine", a.auth(a.handleOwnOperations))
	mux.HandleFunc("/api/operations/mine/cancel", a.auth(a.handleOwnOperationCancel))
	mux.HandleFunc("/api/operations/mine/pause", a.auth(a.handleOwnOperationPause))
	mux.HandleFunc("/api/operations/", a.auth(a.handleOperation))
	mux.HandleFunc("/api/agents/upgrade", a.auth(a.handleAgentsUpgrade))
	mux.HandleFunc("/api/dial", a.auth(a.handleDial))
	mux.HandleFunc("/api/dial/cert", a.auth(a.handleDialCertificate))
	mux.HandleFunc("/api/dial/remove", a.auth(a.handleDialRemove))
	mux.HandleFunc("/api/dial/edit", a.auth(a.handleDialEdit))
	mux.HandleFunc("/api/dial/reconnect", a.auth(a.handleDialReconnect))
	mux.HandleFunc("/api/dial/legacy", a.auth(a.handleDialLegacy))
	mux.HandleFunc("/api/dial/reboot", a.auth(a.handleDialReboot))
	mux.HandleFunc("/api/server/info", a.auth(a.handleServerInfo))
	mux.HandleFunc("/api/server/logs", a.auth(a.handleServerLogs))
	mux.HandleFunc("/api/server/logs/clear", a.auth(a.handleServerLogsClear))
	mux.HandleFunc("/api/server/upgrade", a.auth(a.handleServerUpgrade))
	mux.HandleFunc("/api/server/upgrade/status", a.auth(a.handleServerUpgradeStatus))
	mux.HandleFunc("/api/server/transfer-limit", a.auth(a.handleTransferLimit))
	mux.HandleFunc("/api/events", a.auth(a.handleEvents))
	mux.HandleFunc("/api/events/ack", a.auth(a.handleEvents))
	mux.HandleFunc("/api/releases", a.auth(a.handleReleases))
	mux.HandleFunc("/api/releases/", a.auth(a.handleReleases))
	mux.HandleFunc("/api/server/backup", a.auth(a.handleServerBackup))
	mux.HandleFunc("/api/server/restore", a.auth(a.handleServerBackup))
	mux.HandleFunc("/api/nodes", a.auth(a.handleNodes))
	mux.HandleFunc("/api/machines/sysinfo", a.auth(a.handleMachinesSysInfo))
	mux.HandleFunc("/api/children", a.auth(a.handleChildren))
	mux.HandleFunc("/api/children/", a.auth(a.handleChildren))
	mux.HandleFunc("/api/node-groups", a.auth(a.handleNodeGroups))
	mux.HandleFunc("/api/node-groups/", a.auth(a.handleNodeGroups))
	mux.HandleFunc("/api/nodes/", a.auth(a.handleNode))
	mux.HandleFunc("/api/mcp", a.auth(a.handleMCPSettings))
	mux.HandleFunc("/api/mcp/", a.auth(a.handleMCPSettings))
	mux.HandleFunc("/mcp", a.handleMCP) // authenticates its own bearer tokens
	a.mux = mux
	mux.HandleFunc("/", a.auth(a.handleIndex))
	pages := securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := cfg.BasePath
		if base != "" && (r.URL.Path == base || strings.HasPrefix(r.URL.Path, base+"/")) {
			copy := r.Clone(r.Context())
			urlCopy := *r.URL
			urlCopy.Path = strings.TrimPrefix(r.URL.Path, base)
			if urlCopy.Path == "" {
				urlCopy.Path = "/"
			}
			urlCopy.RawPath = ""
			copy.URL = &urlCopy
			a.serveAppCrypto(w, copy, mux)
			return
		}
		a.serveAppCrypto(w, r, mux)
	}))
	return &handlerWithConsoles{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A console page relayed by a parent Server keeps the middleware's own
		// headers: the console port would not add this Server's either.
		if token := r.Header.Get(consoleRelayTokenHeader); token != "" {
			a.consoles.serveRelayed(w, r, token)
			return
		}
		if a.redirectToHTTPS(w, r) {
			return
		}
		pages.ServeHTTP(w, r)
	}), consoles: a.consoles}
}

func (a *apiServer) externalPath(path string) string { return a.cfg.BasePath + path }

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
	// Older Agents download files over HTTP; the send limit paces them too.
	if limit := a.transfer.sendLimiter(); limit != nil {
		w = &limitedResponseWriter{ResponseWriter: w, limit: limit, stop: r.Context().Done()}
	}
	// Outside the limit: a paused download waits before it takes any of the
	// bandwidth that the other transfers share.
	if a.operations != nil && r.Method == http.MethodGet {
		// A resumed Agent download continues from its Range offset.
		var start int64
		if value := strings.TrimPrefix(r.Header.Get("Range"), "bytes="); strings.HasSuffix(value, "-") {
			start, _ = strconv.ParseInt(strings.TrimSuffix(value, "-"), 10, 64)
		}
		w = &transferResponseWriter{ResponseWriter: w, bytes: start,
			wait:   func() bool { return a.operations.waitFileUnpaused(r.Context(), id) },
			report: func(bytes int64) { _ = a.operations.fileProgress(id, bytes) }}
	}
	http.ServeFile(w, r, filepath.Join(a.paths.UploadsDir(), id))
}

type transferResponseWriter struct {
	http.ResponseWriter
	bytes  int64
	wait   func() bool // waits while the distribution is paused; false ends the download
	report func(int64)
}

func (w *transferResponseWriter) Write(data []byte) (int, error) {
	if w.wait != nil && !w.wait() {
		return 0, errOperationCancelled
	}
	n, err := w.ResponseWriter.Write(data)
	w.bytes += int64(n)
	if w.report != nil {
		w.report(w.bytes)
	}
	return n, err
}

// /api/nodes/{id}/nginx[...]
func (a *apiServer) handleNginx(w http.ResponseWriter, r *http.Request, parts []string) {
	nodeID := parts[0]
	if len(parts) == 3 && parts[2] == "console" {
		a.handleCrestConsole(w, r, nodeID)
		return
	}
	var data json.RawMessage
	var err error
	switch {
	case len(parts) == 4 && parts[2] == "logs" && parts[3] == "clear":
		a.handleRemoteLogClear(w, r, nodeID, proto.ActionNginxLogClear, "")
		return
	case len(parts) == 2 && r.Method == http.MethodGet:
		data, err = a.hub.Call(nodeID, proto.ActionNginxGet, "", nil)
	case len(parts) == 3 && r.Method == http.MethodGet && parts[2] == "discover":
		data, err = a.hub.CallT(nodeID, proto.ActionNginxDiscover, "", nil, 20*time.Second)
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
	case len(parts) == 3 && parts[2] == "download":
		a.streamAgentFile(w, r, nodeID, "", proto.ActionNginxReadChunk, "")
		return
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
	case len(parts) == 3 && r.Method == http.MethodPost && parts[2] == "rename-file":
		var body proto.RenameFilePayload
		if err = decodeDBJSON(r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		data, err = a.hub.Call(nodeID, proto.ActionNginxRenameFile, "", body)
	case len(parts) == 3 && r.Method == http.MethodPost && parts[2] == "rename-dir":
		var body proto.RenameFilePayload
		if err = decodeDBJSON(r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		data, err = a.hub.Call(nodeID, proto.ActionNginxRenameDir, "", body)
	case len(parts) == 3 && r.Method == http.MethodPost && parts[2] == "delete-dir":
		var body proto.FilePathPayload
		if err = decodeDBJSON(r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		data, err = a.hub.Call(nodeID, proto.ActionNginxDeleteDir, "", body)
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
	for _, nid := range targets {
		if !a.canViewNode(a.principalOf(r), nid) {
			writeErr(w, http.StatusNotFound, fmt.Errorf("节点不存在"))
			return
		}
	}
	// Machines of child controllers are upgraded by their own controller,
	// after this server's machines.
	targets, childTargets, childOrder := a.splitChildTargets(targets)
	targets, via, err := a.orderAgentUpgradeTargets(targets)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	format := agentUpgradeFormat(fields["filename"])
	if format != "" {
		for _, target := range targets {
			if !a.supportsCompressedAgentUpgrade(target) {
				writeErr(w, http.StatusConflict, fmt.Errorf("节点 %s 的 Agent 尚不支持压缩包升级，请先上传原始二进制", target))
				return
			}
		}
	}
	payload := proto.PutFilePayload{FileID: id, SHA256: sha, Size: size, Format: format}
	results := make([]map[string]any, 0, len(targets))
	blocked := make(map[string]bool)
	for i, nid := range targets {
		// A jump Agent skipped for the Agent behind it is sent nothing, so a
		// pause does not hold it back; ending the batch still does.
		proceed := true
		if blocked[nid] {
			proceed = !a.operationCancelled(r)
		} else if a.operations != nil {
			proceed = a.operations.startBatchStep(r, i == len(targets)-1 && len(childOrder) == 0)
		}
		if !proceed {
			for _, remaining := range targets[i:] {
				results = append(results, map[string]any{"node": remaining, "node_name": a.hub.NodeLabel(remaining), "ok": false, "skipped": true, "error": "操作已终止，未开始此节点"})
			}
			break
		}
		a.operationPhase(r, "正在升级 Agent："+a.hub.NodeLabel(nid), i, len(targets))
		entry := map[string]any{"node": nid, "node_name": a.hub.NodeLabel(nid)}
		if blocked[nid] {
			entry["ok"], entry["skipped"], entry["error"] = false, true, "下级 Agent 升级失败或未重新上线，跳过跳板以保留连接"
		} else {
			if err := a.requirePreservingAgent(nid); err != nil {
				entry["ok"], entry["error"] = false, err.Error()
			} else {
				release, reserveErr := a.hub.reserveNodeUpgrade(nid)
				if reserveErr != nil {
					entry["ok"], entry["error"] = false, reserveErr.Error()
				} else {
					previous := a.agentUpgradeConnection(nid)
					data, err := a.callFile(nid, proto.ActionAgentUpdate, "", payload, proto.FileTransferTimeout(size)+10*time.Minute)
					if err != nil {
						entry["ok"], entry["error"] = false, err.Error()
						release()
					} else {
						entry["ok"] = true
						var d map[string]any
						if json.Unmarshal(data, &d) == nil {
							entry["new_version"] = d["new_version"]
						}
						version, _ := entry["new_version"].(string)
						if version != "" {
							a.hub.expectUpgradedAgent(nid, version, previous)
						}
						if via[nid] != "" {
							a.operationPhase(r, "等待下级 Agent 重新上线："+a.hub.NodeLabel(nid), i, len(targets))
							if err := a.waitAgentUpgradeReconnect(nid, previous, version, func() bool { return a.operationCancelled(r) }); err != nil {
								entry["ok"], entry["error"] = false, err.Error()
							}
							release()
						} else if version != "" {
							go func(node, version string, old *agentConn, done func()) {
								defer done()
								if err := a.waitAgentUpgradeReconnect(node, old, version, func() bool { return false }); err != nil {
									log.Printf("等待 Agent %s 升级后重连失败: %v", node, err)
								}
							}(nid, version, previous, release)
						} else {
							release()
						}
					}
				}
			}
		}
		if entry["ok"] != true {
			for parent := via[nid]; parent != ""; parent = via[parent] {
				blocked[parent] = true
			}
		}
		results = append(results, entry)
		a.operationPhase(r, "已处理 Agent："+a.hub.NodeLabel(nid), i+1, len(targets))
	}
	for i, childID := range childOrder {
		nodeIDs := childTargets[childID]
		if a.operations != nil && !a.operations.startBatchStep(r, i == len(childOrder)-1) {
			for _, remaining := range childOrder[i:] {
				for _, nodeID := range childTargets[remaining] {
					full := remaining + childNodeSeparator + nodeID
					results = append(results, map[string]any{"node": full, "node_name": a.children.nodeLabel(full), "ok": false, "skipped": true, "error": "操作已终止，未开始此节点"})
				}
			}
			break
		}
		results = append(results, a.upgradeChildAgents(r, childID, nodeIDs, id, filepath.Join(a.paths.UploadsDir(), id), size, fields)...)
		a.operationPhase(r, "已处理下级控制端 Agent", i+1, len(childOrder))
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results, "cancelled": a.operationCancelled(r)})
}

// POST /api/nodes/{id}/agent：上传新版 agent 二进制远程升级（agent 换血后自动重启）
func (a *apiServer) handleAgentUpdate(w http.ResponseWriter, r *http.Request, nodeID string) {
	if err := a.requirePreservingAgent(nodeID); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	release, err := a.hub.reserveNodeUpgrade(nodeID)
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	previous := a.agentUpgradeConnection(nodeID)
	id, sha, size, fields, err := a.receiveUpload(w, r, ".bin")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// agent 会在回复后才重启，此时已完成下载，暂存可删
	defer os.Remove(filepath.Join(a.paths.UploadsDir(), id))
	format := agentUpgradeFormat(fields["filename"])
	if format != "" && !a.supportsCompressedAgentUpgrade(nodeID) {
		writeErr(w, http.StatusConflict, fmt.Errorf("该 Agent 尚不支持压缩包升级，请先上传原始二进制"))
		return
	}
	payload := proto.PutFilePayload{FileID: id, SHA256: sha, Size: size, Format: format}
	data, err := a.callFile(nodeID, proto.ActionAgentUpdate, "", payload, proto.FileTransferTimeout(size)+10*time.Minute)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	var result struct {
		NewVersion string `json:"new_version"`
	}
	_ = json.Unmarshal(data, &result)
	if result.NewVersion != "" {
		a.hub.expectUpgradedAgent(nodeID, result.NewVersion, previous)
		done := release
		release = nil
		go func() {
			defer done()
			if err := a.waitAgentUpgradeReconnect(nodeID, previous, result.NewVersion, func() bool { return false }); err != nil {
				log.Printf("等待 Agent %s 升级后重连失败: %v", nodeID, err)
			}
		}()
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
		data, err := a.callFile(nodeID, proto.ActionJdkInstall, "", payload, proto.FileTransferTimeout(size)+15*time.Minute)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	case len(parts) == 3 && parts[2] == "register" && r.Method == http.MethodPost:
		var payload proto.JdkRegisterPayload
		if err := decodeDBJSON(r, &payload); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		data, err := a.hub.Call(nodeID, proto.ActionJdkRegister, "", payload)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	case len(parts) == 4 && parts[3] == "registration" && r.Method == http.MethodDelete:
		data, err := a.hub.Call(nodeID, proto.ActionJdkUnregister, "", proto.JdkNamePayload{Name: parts[2]})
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
	case len(parts) == 4 && parts[3] == "certs" && r.Method == http.MethodPost:
		if !canManage(a.roleOf(r)) {
			writeErr(w, http.StatusForbidden, fmt.Errorf("仅管理员可导入 JDK 证书"))
			return
		}
		a.hub.mu.Lock()
		entry := a.hub.nodes[nodeID]
		supported := entry != nil && entry.conn != nil && entry.info.JdkCertImport
		a.hub.mu.Unlock()
		if !supported {
			writeErr(w, http.StatusConflict, fmt.Errorf("目标 Agent 尚不支持 JDK 证书导入，请先升级"))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		id, sha, size, fields, err := a.receiveUpload(w, r, ".bin")
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		defer os.Remove(filepath.Join(a.paths.UploadsDir(), id))
		if size < 1 || size > 1<<20 {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("CRT 文件最多 1 MiB"))
			return
		}
		p := proto.JdkCertImportPayload{FileID: id, SHA256: sha, Size: size, Name: parts[2], Alias: strings.TrimSpace(fields["alias"]), StorePassword: fields["store_password"]}
		data, err := a.callFile(nodeID, proto.ActionJdkCertImport, "", p, proto.FileTransferTimeout(size)+5*time.Minute)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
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
	if payload.Dest == "install" {
		// Installing nginx or Crest: path is the install directory on the machine.
		payload.Path, payload.ProxyType, payload.Overwrite = strings.TrimSpace(fields["path"]), fields["proxy_type"], fields["overwrite"] == "1"
		payload.AutoRestart = fields["auto_restart"] == "1"
		if payload.Path == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("请填写安装目录"))
			return
		}
	}
	data, err := a.callFile(nodeID, proto.ActionNginxPutFile, "", payload, proto.FileTransferTimeout(size)+10*time.Minute)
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
	if stagedID := r.Header.Get("X-JarPilot-Staged-Upload"); stagedID != "" {
		id, sha, size, fields, err = a.takeStagedUpload(r, stagedID, ext)
		if err != nil {
			return "", "", 0, nil, err
		}
		if a.operations != nil && !a.operations.completeUpload(r, "文件已接收，正在执行") {
			_ = os.Remove(filepath.Join(a.paths.UploadsDir(), id))
			return "", "", 0, nil, errOperationCancelled
		}
		if a.operations != nil {
			a.operations.registerFile(r, id)
		}
		return id, sha, size, fields, nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	mr, err := r.MultipartReader()
	if err != nil {
		if a.operationCancelled(r) {
			err = errOperationCancelled
		}
		return "", "", 0, nil, err
	}
	fields = map[string]string{}
	var part *multipart.Part
	for {
		p, perr := mr.NextPart()
		if perr != nil {
			if a.operationCancelled(r) {
				return "", "", 0, nil, errOperationCancelled
			}
			return "", "", 0, nil, fmt.Errorf("缺少文件字段 file")
		}
		if p.FormName() == "file" {
			part = p
			break
		}
		val, _ := io.ReadAll(io.LimitReader(p, int64(uploadFieldLimit(p.FormName()))))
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
		if a.operationCancelled(r) {
			return "", "", 0, nil, errOperationCancelled
		}
		return "", "", 0, nil, fmt.Errorf("接收上传失败: %w", err)
	}
	if closeErr != nil {
		_ = os.Remove(dst)
		return "", "", 0, nil, closeErr
	}
	if a.operations != nil && !a.operations.completeUpload(r, "文件已接收，正在执行") {
		_ = os.Remove(dst)
		return "", "", 0, nil, errOperationCancelled
	}
	if a.operations == nil {
		a.operationPhase(r, "文件已接收，正在执行", 0, 0)
	}
	if a.operations != nil {
		a.operations.registerFile(r, id)
	}
	return id, hex.EncodeToString(h.Sum(nil)), size, fields, nil
}

// 浏览器上传 jar -> 暂存 -> 通知 agent 拉取替换 -> 删除暂存
func (a *apiServer) handleJarUpload(w http.ResponseWriter, r *http.Request, nodeID, svcName string) {
	if err := a.requireSafeDeploy(nodeID); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	id, sha, size, fields, err := a.receiveUpload(w, r, ".jar")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer os.Remove(filepath.Join(a.paths.UploadsDir(), id))
	note, err := proto.NormalizeBackupNote(fields["note"])
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	payload := proto.UpdateJarPayload{
		FileID:         id,
		SHA256:         sha,
		Size:           size,
		Restart:        r.URL.Query().Get("restart") == "1",
		SkipHealthWait: r.URL.Query().Get("verify") != "1",
		Note:           note,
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
	// Only machines in the same group as this one take part; ungrouped
	// machines are deployed one at a time.
	var sourceGroup, sourceGroupName string
	if len(targets) > 1 {
		if sourceGroup, sourceGroupName, err = a.hub.NodeGroupOf(nodeID); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("无法确认机器所在分组，不能同时部署到多台机器：%w", err))
			return
		}
		if sourceGroup == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("%s 未分组，不能同时部署到其它机器；要一起部署，先把这些机器移到同一个分组", a.hub.NodeLabel(nodeID)))
			return
		}
	}
	for _, nid := range targets {
		if !a.canViewNode(a.principalOf(r), nid) {
			writeErr(w, http.StatusNotFound, fmt.Errorf("节点不存在"))
			return
		}
		if err := a.requireSafeDeploy(nid); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if nid != nodeID {
			group, groupName, err := a.hub.NodeGroupOf(nid)
			if err != nil {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("无法确认机器所在分组，不能同时部署到多台机器：%w", err))
				return
			}
			if group != sourceGroup {
				where := "未分组"
				if group != "" {
					where = "在分组“" + groupName + "”"
				}
				writeErr(w, http.StatusBadRequest, fmt.Errorf("%s %s，%s 在分组“%s”；只能同时部署到同一分组的机器", a.hub.NodeLabel(nid), where, a.hub.NodeLabel(nodeID), sourceGroupName))
				return
			}
		}
		if note != "" && !a.nodeHasBackupNotes(nid) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("节点 %s 的 Agent 尚不支持备份备注，请先升级", nid))
			return
		}
	}
	results := make([]map[string]any, 0, len(targets))
	failed := false
	for i, nid := range targets {
		// Nothing more is deployed after a failure, so a pause does not hold it back.
		if !failed && a.operations != nil && !a.operations.startBatchStep(r, i == len(targets)-1) {
			for _, remaining := range targets[i:] {
				results = append(results, map[string]any{"node": remaining, "node_name": a.hub.NodeLabel(remaining), "ok": false, "skipped": true, "error": "操作已终止，未开始此节点"})
			}
			break
		}
		a.operationPhase(r, "正在部署 JAR："+a.hub.NodeLabel(nid), i, len(targets))
		entry := map[string]any{"node": nid, "node_name": a.hub.NodeLabel(nid)}
		if failed {
			entry["ok"], entry["skipped"], entry["error"] = false, true, "前一台机器发布失败，已停止后续批量部署"
			results = append(results, entry)
			a.operationPhase(r, "已跳过 JAR："+a.hub.NodeLabel(nid), i+1, len(targets))
			continue
		}
		data, err := a.callFile(nid, proto.ActionUpdateJar, svcName, payload, proto.FileTransferTimeout(size)+15*time.Minute)
		if err != nil {
			entry["ok"] = false
			entry["error"] = err.Error()
			failed = true
		} else {
			entry["ok"] = true
			var d map[string]any
			if json.Unmarshal(data, &d) == nil {
				entry["backup"] = d["backup"]
				entry["restarted"] = d["restarted"]
				entry["restart_requested"] = d["restart_requested"]
				entry["verified"] = d["verified"]
			}
			a.hub.RefreshServices(nid)
		}
		results = append(results, entry)
		a.operationPhase(r, "已处理 JAR："+a.hub.NodeLabel(nid), i+1, len(targets))
	}
	a.recordRelease(r, svcName, fields["filename"], sha, note, size, results)
	writeJSON(w, http.StatusOK, map[string]any{"results": results, "cancelled": a.operationCancelled(r)})
}

// startBackground enables monitoring: alert events from hub changes and the
// per-minute resource sampler. Only the running server calls it.
func (a *apiServer) startBackground(stop <-chan struct{}) {
	a.events.online = a.hub.NodeOnline
	a.hub.setObserver(a.events)
	a.children.observer = a.events.childServerChanged
	a.children.start(stop)
	go a.runSampler(stop)
	go func() {
		<-stop
		_ = a.events.flush()
	}()
}

func (a *apiServer) requireSafeDeploy(nodeID string) error {
	a.hub.mu.Lock()
	entry := a.hub.nodes[nodeID]
	ready := entry != nil && entry.conn != nil && entry.info.SafeDeploy
	a.hub.mu.Unlock()
	if !ready {
		return fmt.Errorf("节点 %s 离线或 Agent 版本过旧；安全发布需要升级 Agent 后重试", nodeID)
	}
	return nil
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
	syncDirectory := fields["sync_directory"] == "1"
	if syncDirectory && (!webUpload || !extract || path != "" || fields["web_backup_id"] == "") {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("整目录替换仅支持已完成备份的前端文件夹 ZIP 上传"))
		return
	}
	if syncDirectory && !a.nodeHasWebDirectorySync(nodeID) {
		writeErr(w, http.StatusConflict, fmt.Errorf("目标 Agent 尚不支持前端整目录替换，请先升级后重试"))
		return
	}
	note, err := proto.NormalizeBackupNote(fields["note"])
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if note != "" && (!webUpload || !a.nodeHasBackupNotes(nodeID)) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("备份备注仅支持已升级 Agent 的前端目录更新"))
		return
	}
	payload := proto.PutFilePayload{FileID: id, SHA256: sha, Size: size, Path: path, Scope: fields["scope"], Extract: extract, SyncDirectory: syncDirectory, WebBackupID: fields["web_backup_id"], Note: note}
	data, err := a.callFile(nodeID, proto.ActionPutFile, svcName, payload, proto.FileTransferTimeout(size)+10*time.Minute)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// callerHasAction checks one operation of the caller's role where a route
// accepts several (the route check has already passed). Without an account
// store the built-in role boundaries apply alone.
func (a *apiServer) callerHasAction(r *http.Request, id string) bool {
	if a.accounts == nil {
		return true
	}
	p := a.principalOf(r)
	roleID := p.RoleID
	if roleID == "" {
		roleID = p.Role
	}
	return a.accounts.roleHasAction(roleID, id)
}

// roleOf 判定请求身份：admin 全权 / viewer 只读 / "" 未认证。
func (a *apiServer) roleOf(r *http.Request) string {
	p := a.principalOf(r)
	if a.accounts == nil {
		return p.Role
	}
	roleID := p.RoleID
	if roleID == "" {
		roleID = p.Role
	}
	return a.accounts.effectiveRole(roleID, p.Role, r.Method, r.URL.Path)
}

func (a *apiServer) principalOf(r *http.Request) principal {
	if p, ok := r.Context().Value(principalContextKey{}).(principal); ok {
		return p
	}
	if a.sessions != nil {
		if p, ok := a.sessions.lookup(r, a.accounts); ok {
			return p
		}
	}
	if _, bearer := bearerToken(r); bearer {
		p, _ := a.mcpAPIBearerPrincipal(r)
		return p
	}
	username, password, ok := r.BasicAuth()
	if !ok {
		return principal{}
	}
	if a.accounts != nil {
		if u, valid := a.accounts.authenticate(username, password); valid {
			return principal{Username: u.Username, Role: a.accounts.baseRole(u.Role), RoleID: u.Role, Hash: u.Hash}
		}
		return principal{}
	}
	// 测试和旧 Handler 调用仍使用原配置；服务启动时会迁移到账号文件。
	if a.cfg.UIPassword != "" && subtle.ConstantTimeCompare([]byte(password), []byte(a.cfg.UIPassword)) == 1 {
		return principal{Username: "admin", Role: "admin"}
	}
	if a.cfg.ViewerPassword != "" && subtle.ConstantTimeCompare([]byte(password), []byte(a.cfg.ViewerPassword)) == 1 {
		return principal{Username: "viewer", Role: "viewer"}
	}
	return principal{}
}

func (a *apiServer) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// The encrypted browser session lives in sessionStorage and is sent only
		// with API requests. A document navigation cannot attach that header.
		// The console HTML is static; all data and mutations remain API-gated.
		if a.accounts != nil && r.URL.Path == "/" && r.Method == http.MethodGet {
			next(w, r)
			return
		}
		limiter := a.getAuthLimiter()
		if _, bearer := bearerToken(r); bearer {
			// Tokens have their own count, so that a valid token does not clear
			// password failures from the same address, nor typos lock out MCP.
			limiter = a.getTokenLimiter()
		}
		ip := clientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"), a.cfg.TrustedProxies)
		p := a.principalOf(r)
		if p.MCPToken != "" {
			r = withPrincipal(r, p) // so that every audit record names the token
		}
		basicAttempt := r.Header.Get("Authorization") != "" && !p.Session
		if basicAttempt {
			if wait := limiter.retryAfter(ip, time.Now()); wait > 0 {
				w.Header().Set("Retry-After", retrySeconds(wait))
				writeErr(w, http.StatusTooManyRequests, fmt.Errorf("登录尝试过多，请稍后重试"))
				return
			}
		}
		if p.Role == "" {
			if _, bearer := bearerToken(r); bearer {
				_, err := a.mcpAPIBearerPrincipal(r)
				var scopeErr *mcpUploadScopeError
				switch {
				case errors.As(err, &scopeErr):
					r = withPrincipal(r, scopeErr.who)
					writeErr(w, http.StatusForbidden, err)
					a.audit.LogDetail(scopeErr.who.Role, scopeErr.who.Username, r, http.StatusForbidden, 0, captureAuditDetail(r))
				case errors.Is(err, errMCPDisabled), errors.Is(err, errMCPNotLAN), errors.Is(err, errMCPReadOnly):
					writeErr(w, http.StatusForbidden, err)
				default:
					if basicAttempt {
						limiter.failure(ip, time.Now())
					}
					writeErr(w, http.StatusUnauthorized, err)
				}
				return
			}
			if basicAttempt {
				limiter.failure(ip, time.Now())
			}
			if r.URL.Path == "/" && r.Method == http.MethodGet {
				http.Redirect(w, r, a.externalPath("/login"), http.StatusSeeOther)
				return
			}
			writeErr(w, http.StatusUnauthorized, fmt.Errorf("请先登录"))
			return
		}
		if basicAttempt {
			limiter.success(ip)
		}
		roleID := p.RoleID
		if roleID == "" {
			roleID = p.Role
		}
		if safeMethod(r.Method) && a.accounts != nil {
			if menu := roleMenuForRoute(r.URL.Path); menu != "" && !a.accounts.menuAllowed(roleID, menu) {
				writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权查看此菜单"))
				return
			}
		}
		authorizedRole := p.Role
		if a.accounts != nil {
			authorizedRole = a.accounts.effectiveRole(roleID, p.Role, r.Method, r.URL.Path)
		}
		// A refused attempt is recorded with what it carried, so that what was
		// tried (a command, say) can be seen.
		logRefused := func(code int) {
			a.audit.LogDetail(p.Role, p.Username, r, code, 0, captureAuditDetail(r))
		}
		if p.MCPToken != "" {
			if reason := mcpForbidden(r.Method, r.URL.Path, p.ReadOnly); reason != "" {
				writeErr(w, http.StatusForbidden, errors.New(reason))
				logRefused(http.StatusForbidden)
				return
			}
		}
		if p.ReadOnly && !safeMethod(r.Method) && !readOnlyPost(r) {
			writeErr(w, http.StatusForbidden, errMCPReadOnly)
			logRefused(http.StatusForbidden)
			return
		}
		if !safeMethod(r.Method) && (!roleMayMutate(authorizedRole, r.Method, r.URL.Path) || (a.accounts != nil && !a.accounts.actionAllowed(roleID, r.Method, r.URL.Path))) {
			writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权执行此操作"))
			logRefused(http.StatusForbidden)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/nodes/") {
			nodeID := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/api/nodes/"), "/", 2)[0]
			if nodeID != "" && !a.canViewNode(p, nodeID) {
				writeErr(w, http.StatusNotFound, fmt.Errorf("节点不存在"))
				if !safeMethod(r.Method) && a.audit != nil {
					logRefused(http.StatusNotFound)
				}
				return
			}
			if nodeID != "" && uploadRequest(r) && !strings.HasSuffix(r.URL.Path, "/agent") && a.hub != nil && a.hub.nodeUpgrading(nodeID) {
				writeErr(w, http.StatusConflict, fmt.Errorf("该机器 Agent 正在升级，暂不能上传或更新程序"))
				return
			}
		}
		if p.Session && !safeMethod(r.Method) && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-JarPilot-CSRF")), []byte(p.CSRF)) != 1 {
			writeErr(w, http.StatusForbidden, fmt.Errorf("请求校验失败，请刷新页面重试"))
			return
		}
		if !safeMethod(r.Method) && !requestOriginAllowed(r, a.cfg.AllowedOrigins) {
			writeErr(w, http.StatusForbidden, crossSiteError(r))
			logRefused(http.StatusForbidden)
			return
		}
		if err := limitRequestBody(w, r); err != nil {
			code := requestErrorStatus(http.StatusBadRequest, err)
			writeErr(w, code, err)
			if !safeMethod(r.Method) {
				a.audit.LogUser(p.Role, p.Username, r, code)
			}
			return
		}
		if uploadRequest(r) {
			a.limitUpload(r)
		}
		if r.URL.Query().Get("upload_stage") != "" {
			a.handleStagedUpload(w, r, p)
			return
		}
		// 变更操作记审计（GET 只读不记）
		r = withPrincipal(r, p)
		if r.Method != http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/api/operations/") {
			tracker := a.getOperations()
			var id string
			r, id = tracker.begin(r, p, ip)
			detail := captureAuditDetail(r)
			var result *auditResult
			r, result = withAuditResult(r)
			if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
				r.Body = &operationReadCloser{ReadCloser: r.Body, tracker: tracker, id: id}
				tracker.setUploadBody(id, r.Body)
			}
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			completed := false
			defer func() {
				if !completed {
					rec.status = http.StatusInternalServerError
				}
				detail.CommandID, detail.Exit, detail.Result = result.CommandID, result.Exit, result.Result
				a.audit.LogDetail(p.Role, p.Username, r, rec.status, tracker.finish(id), detail)
			}()
			next(rec, r)
			completed = true
			return
		}
		next(w, r)
	}
}

func (a *apiServer) getTokenLimiter() *authLimiter {
	a.loginMu.Lock()
	defer a.loginMu.Unlock()
	if a.tokenLimit == nil {
		a.tokenLimit = newAuthLimiter()
	}
	return a.tokenLimit
}

func (a *apiServer) getAuthLimiter() *authLimiter {
	a.loginMu.Lock()
	defer a.loginMu.Unlock()
	if a.loginLimit == nil {
		a.loginLimit = newAuthLimiter()
	}
	return a.loginLimit
}

func (a *apiServer) handleAudit(w http.ResponseWriter, r *http.Request) {
	if !a.mayReadOperations(r) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅管理账号可查看操作记录"))
		return
	}
	query := r.URL.Query()
	if search, keyword, ok, err := auditSearchOf(query); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	} else if ok {
		a.searchAudit(w, r, search, keyword)
		return
	}
	n, _ := strconv.Atoi(query.Get("n"))
	entries := a.audit.ReadLast(n)
	p := a.principalOf(r)
	visible := make([]AuditEntry, 0, len(entries))
	for _, entry := range entries {
		if a.canViewOperationPath(p, entry.Path) {
			if p.Role != "admin" {
				entry = entry.withoutDetail() // commands and bodies are the super administrator's
			}
			visible = append(visible, entry)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": visible})
}

// handleAppScript serves the static console scripts. Like index.html they hold
// no data; every API call they make is authenticated separately. no-store keeps
// a browser from mixing scripts across a controller upgrade.
func (a *apiServer) handleAppScript(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/assets/app/")
	if !appScriptNameRe.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	data, err := appScriptFS.ReadFile("web/app/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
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
	if errors.Is(err, errOperationCancelled) {
		return http.StatusConflict
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return http.StatusRequestEntityTooLarge
	}
	return code
}

func (a *apiServer) handleMe(w http.ResponseWriter, r *http.Request) {
	p := a.principalOf(r)
	all := a.accounts == nil || p.Role == "admin" || a.accounts.allNodes(p.Username)
	roleID := p.RoleID
	if roleID == "" {
		roleID = p.Role
	}
	identity := map[string]string{"role": p.Role, "role_id": roleID, "username": p.Username, "csrf": p.CSRF, "all_nodes": strconv.FormatBool(all)}
	if a.accounts != nil {
		if policy, ok := a.accounts.rolePermissions(roleID); ok {
			identity["role_name"] = policy.Name
			identity["menus"] = strings.Join(policy.Menus, ",")
			identity["actions"] = strings.Join(policy.Actions, ",")
		}
	}
	writeJSON(w, http.StatusOK, identity)
}

// 控制端所在机器的设备信息 + 服务端元信息
func (a *apiServer) handleNodes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	p := a.principalOf(r)
	views := a.visibleNodes(p, a.hub.Nodes())
	for i := range views {
		views[i].RebootAllowed = a.rebootAllowed(views[i].ID)
	}
	a.writeNodesWithChildren(w, p, views)
}

func (a *apiServer) canViewNode(p principal, nodeID string) bool {
	return a.accounts == nil || p.Role == "admin" || a.accounts.canViewNode(p.Username, nodeID)
}

func (a *apiServer) visibleNodes(p principal, nodes []NodeView) []NodeView {
	if a.accounts == nil || p.Role == "admin" {
		return nodes
	}
	filtered := make([]NodeView, 0, len(nodes))
	for _, node := range nodes {
		if a.canViewNode(p, node.ID) {
			filtered = append(filtered, node)
		}
	}
	return filtered
}

func (a *apiServer) rebootAllowed(nodeID string) bool {
	a.hub.mu.Lock()
	entry := a.hub.nodes[nodeID]
	if entry == nil || entry.conn == nil || !entry.info.RebootControl {
		a.hub.mu.Unlock()
		return false
	}
	ep := entry.conn.dialEndpoint
	a.hub.mu.Unlock()
	if ep == "" {
		return true
	} // reverse WebSocket nodes have no dial-list switch
	return a.dialer != nil && a.dialer.AllowsReboot(ep)
}

// /api/nodes/{id}/services[...]
// sqlConnType reports whether a connection is a SQL database. Redis commands
// and types this server does not know stay with the managing roles.
func sqlConnType(kind string) bool {
	switch kind {
	case "mysql", "mariadb", "postgresql", "oracle", "sqlserver", "dm", "sqlite":
		return true
	}
	return false
}

// /api/nodes/{id}/db[...]：数据库连接管理与查询
func (a *apiServer) handleDB(w http.ResponseWriter, r *http.Request, parts []string) {
	nodeID := parts[0]
	w.Header().Set("Cache-Control", "no-store")
	if len(parts) == 4 && parts[3] == "data" {
		a.handleDBData(w, r, nodeID, parts[2])
		return
	}
	role := a.roleOf(r)
	developerSQL := role == "developer" && r.Method == http.MethodPost && len(parts) == 4 && parts[3] == "query"
	developerSet := role == "developer" && r.Method == http.MethodPost && len(parts) == 2
	developerRename := role == "developer" && r.Method == http.MethodPost && len(parts) == 4 && parts[3] == "rename"
	if r.Method != http.MethodGet && !canManage(role) && !developerSQL && !developerSet && !developerRename {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅管理账号可管理数据库连接或执行命令"))
		return
	}
	allowedRevision := ""
	if developerSQL {
		list, err := a.hub.Call(nodeID, proto.ActionDBList, "", nil)
		if err != nil {
			writeErr(w, http.StatusBadGateway, fmt.Errorf("读取数据库连接失败: %w", err))
			return
		}
		var current struct {
			Conns []proto.DBConn `json:"conns"`
		}
		if err := json.Unmarshal(list, &current); err != nil {
			writeErr(w, http.StatusBadGateway, fmt.Errorf("数据库连接列表无效: %w", err))
			return
		}
		allowed := false
		for _, conn := range current.Conns {
			if conn.Name == parts[2] && sqlConnType(conn.Type) {
				allowedRevision = conn.Revision
				allowed = true
				break
			}
		}
		if !allowed {
			writeErr(w, http.StatusForbidden, fmt.Errorf("开发角色只能在已配置的 SQL 数据库连接执行 SQL"))
			return
		}
	}
	var data json.RawMessage
	var err error
	switch {
	case len(parts) == 2 && r.Method == http.MethodGet:
		data, err = a.hub.Call(nodeID, proto.ActionDBList, "", nil)
	case len(parts) == 2 && r.Method == http.MethodPost:
		var body proto.DBConn
		if err = decodeDBJSON(r, &body); err != nil {
			writeErr(w, requestErrorStatus(http.StatusBadRequest, err), fmt.Errorf("连接参数无效: %w", err))
			return
		}
		if developerSet {
			if strings.EqualFold(strings.TrimSpace(body.Type), "sqlite") {
				writeErr(w, http.StatusForbidden, fmt.Errorf("SQLite 本地文件连接仅限管理账号添加或修改"))
				return
			}
			list, listErr := a.hub.Call(nodeID, proto.ActionDBList, "", nil)
			if listErr != nil {
				writeErr(w, http.StatusBadGateway, fmt.Errorf("读取数据库连接失败: %w", listErr))
				return
			}
			var current struct {
				Conns []proto.DBConn `json:"conns"`
			}
			if err := json.Unmarshal(list, &current); err != nil {
				writeErr(w, http.StatusBadGateway, fmt.Errorf("数据库连接列表无效: %w", err))
				return
			}
			var existing *proto.DBConn
			for i := range current.Conns {
				conn := &current.Conns[i]
				if conn.Name == body.Name {
					existing = conn
					break
				}
			}
			if existing != nil && strings.EqualFold(strings.TrimSpace(existing.Type), "sqlite") {
				writeErr(w, http.StatusForbidden, fmt.Errorf("SQLite 本地文件连接仅限管理账号添加或修改"))
				return
			}
			if body.Revision == "" {
				if existing != nil {
					writeErr(w, http.StatusConflict, fmt.Errorf("数据库连接 %q 已存在，请使用编辑并刷新后重试", body.Name))
					return
				}
				body.CreateOnly = true
			} else {
				if existing == nil || existing.Revision == "" || body.Revision != existing.Revision {
					writeErr(w, http.StatusConflict, fmt.Errorf("数据库连接已变化，请刷新后重新编辑"))
					return
				}
				body.CreateOnly = false
			}
		}
		data, err = a.hub.Call(nodeID, proto.ActionDBSet, "", body)
	case len(parts) == 4 && r.Method == http.MethodPost && parts[3] == "rename":
		var body proto.DBConn
		if err = decodeDBJSON(r, &body); err != nil {
			writeErr(w, requestErrorStatus(http.StatusBadRequest, err), fmt.Errorf("连接参数无效: %w", err))
			return
		}
		if developerRename {
			if strings.EqualFold(strings.TrimSpace(body.Type), "sqlite") {
				writeErr(w, http.StatusForbidden, fmt.Errorf("SQLite 本地文件连接仅限管理账号添加或修改"))
				return
			}
			list, listErr := a.hub.Call(nodeID, proto.ActionDBList, "", nil)
			if listErr != nil {
				writeErr(w, http.StatusBadGateway, fmt.Errorf("读取数据库连接失败: %w", listErr))
				return
			}
			var current struct {
				Conns []proto.DBConn `json:"conns"`
			}
			if err := json.Unmarshal(list, &current); err != nil {
				writeErr(w, http.StatusBadGateway, fmt.Errorf("数据库连接列表无效: %w", err))
				return
			}
			for _, conn := range current.Conns {
				if (conn.Name == parts[2] || conn.Name == body.Name) && strings.EqualFold(strings.TrimSpace(conn.Type), "sqlite") {
					writeErr(w, http.StatusForbidden, fmt.Errorf("SQLite 本地文件连接仅限管理账号添加或修改"))
					return
				}
			}
		}
		if body.Name == parts[2] || body.Revision == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("请提供新连接名和原连接版本"))
			return
		}
		if a.dbProxy != nil {
			for _, proxy := range a.dbProxy.Status() {
				if proxy.NodeID == nodeID && proxy.Connection == parts[2] {
					writeErr(w, http.StatusConflict, fmt.Errorf("请先关闭此连接的临时端口代理，再修改连接名"))
					return
				}
			}
		}
		data, err = a.hub.Call(nodeID, proto.ActionDBRename, "", proto.DBRenamePayload{OldName: parts[2], Conn: body})
	case len(parts) == 3 && r.Method == http.MethodDelete:
		data, err = a.hub.Call(nodeID, proto.ActionDBRemove, "", proto.DBNamePayload{Name: parts[2], Expected: r.URL.Query().Get("expected")})
	case len(parts) == 4 && (r.Method == http.MethodGet || r.Method == http.MethodPost) && parts[3] == "ping":
		var body struct {
			Expected string `json:"expected"`
		}
		if r.Method == http.MethodGet {
			body.Expected = r.URL.Query().Get("expected")
		} else {
			if err = decodeDBJSON(r, &body); err != nil && err != io.EOF {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("探测参数无效"))
				return
			}
		}
		data, err = a.hub.CallT(nodeID, proto.ActionDBPing, "", proto.DBNamePayload{Name: parts[2], Expected: body.Expected}, 30*time.Second)
	case len(parts) == 4 && r.Method == http.MethodPost && parts[3] == "query":
		var q struct {
			Query    string `json:"query"`
			Expected string `json:"expected,omitempty"`
			Batch    bool   `json:"batch,omitempty"`
		}
		if err = decodeDBJSON(r, &q); err != nil || strings.TrimSpace(q.Query) == "" || len(q.Query) > maxDBQueryBytes {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("请输入有效命令，长度不能超过 1 MiB"))
			return
		}
		if developerSQL && (allowedRevision == "" || q.Expected != allowedRevision) {
			writeErr(w, http.StatusConflict, fmt.Errorf("数据库连接配置已变化，请刷新连接后重试"))
			return
		}
		action, timeout := proto.ActionDBQuery, 60*time.Second
		if q.Batch {
			action, timeout = proto.ActionDBBatch, 210*time.Second
		}
		data, err = a.hub.CallT(nodeID, action, "",
			proto.DBQueryPayload{Name: parts[2], Query: q.Query, Expected: q.Expected}, timeout)
		// The record keeps how it went, on the same entry as the SQL.
		if record := auditResultOf(r); record != nil {
			if err != nil {
				record.Result = "失败：" + cutAuditText(err.Error(), 500)
			} else {
				record.Result = databaseQuerySummary(data)
			}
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
		"kind":       "tomcat",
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

// POST /api/nodes/{id}/tomcat/install: upload an official Tomcat package; the
// Agent extracts it, sets the port and registers it.
func (a *apiServer) handleTomcatInstall(w http.ResponseWriter, r *http.Request, nodeID string) {
	a.hub.mu.Lock()
	e := a.hub.nodes[nodeID]
	supported := e != nil && e.conn != nil && e.info.TomcatInstall
	a.hub.mu.Unlock()
	if !supported {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("目标 Agent 未在线或不支持上传部署 Tomcat，请先升级 Agent"))
		return
	}
	id, sha, size, fields, err := a.receiveUpload(w, r, ".bin")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer os.Remove(filepath.Join(a.paths.UploadsDir(), id))
	format := ""
	filename := strings.ToLower(fields["filename"])
	switch {
	case strings.HasSuffix(filename, ".zip"):
		format = "zip"
	case strings.HasSuffix(filename, ".tar.gz") || strings.HasSuffix(filename, ".tgz"):
		format = "tgz"
	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("Tomcat 安装包须为官方 zip 或 tar.gz"))
		return
	}
	// A Tomcat package may carry the applications too (hundreds of MB); the
	// upload limit (2 GiB) is the only size limit.
	port, portErr := strconv.Atoi(fields["port"])
	name := strings.TrimSpace(fields["name"])
	if name == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请填写 Tomcat 服务名"))
		return
	}
	if portErr != nil || port < 1 || port > 65535 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("Tomcat 的 HTTP 端口应为 1–65535"))
		return
	}
	p := proto.TomcatInstallPayload{
		FileID: id, SHA256: sha, Size: size, Name: name, Format: format, Port: port,
		JavaHome: strings.TrimSpace(fields["java_home"]), JvmOpts: strings.TrimSpace(fields["jvm_opts"]),
		RemoveSamples: fields["remove_samples"] == "1", AutoStart: fields["auto_start"] == "1", Start: fields["start"] == "1",
	}
	data, err := a.callFile(nodeID, proto.ActionTomcatInstall, "", p, proto.FileTransferTimeout(size)+10*time.Minute)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	a.hub.RefreshServices(nodeID)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

// POST /api/nodes/{id}/nacos: upload an offline distribution and register it
// as a supervised Java service on the Agent.
func (a *apiServer) handleNacosInstall(w http.ResponseWriter, r *http.Request, nodeID string) {
	a.hub.mu.Lock()
	e := a.hub.nodes[nodeID]
	supported := e != nil && e.conn != nil && e.info.NacosInstall
	modes, databases := e != nil && e.info.NacosMode, e != nil && e.info.NacosDatabase
	a.hub.mu.Unlock()
	if !supported {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("目标 Agent 未在线或不支持 Nacos 安装，请先升级 Agent"))
		return
	}
	id, sha, size, fields, err := a.receiveUpload(w, r, ".bin")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer os.Remove(filepath.Join(a.paths.UploadsDir(), id))
	format := ""
	filename := strings.ToLower(fields["filename"])
	switch {
	case strings.HasSuffix(filename, ".zip"):
		format = "zip"
	case strings.HasSuffix(filename, ".tar.gz") || strings.HasSuffix(filename, ".tgz"):
		format = "tgz"
	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("Nacos 官方安装包须为 zip 或 tar.gz"))
		return
	}
	major, majorErr := strconv.Atoi(fields["major"])
	port, portErr := strconv.Atoi(fields["port"])
	memory, memoryErr := strconv.Atoi(fields["memory_mb"])
	if strings.TrimSpace(fields["name"]) == "" || majorErr != nil || portErr != nil || memoryErr != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请填写 Nacos 服务名、版本、端口和内存"))
		return
	}
	if major != 2 && major != 3 || port < 1 || port > 65535 || memory < 512 || memory > 32768 || size > 1<<30 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("Nacos 仅支持 2.x/3.x，端口 1–65535、内存 512–32768 MB，安装包最大 1 GB"))
		return
	}
	p := proto.NacosInstallPayload{
		FileID: id, SHA256: sha, Size: size, Name: strings.TrimSpace(fields["name"]), Major: major,
		Format: format, JavaHome: strings.TrimSpace(fields["java_home"]), Port: port, MemoryMB: memory,
		AutoStart: fields["auto_start"] == "1", Start: fields["start"] == "1",
		AuthConfigured: fields["auth_configured"] == "1", AuthEnabled: fields["auth_enabled"] == "1",
		TokenSecret: strings.TrimSpace(fields["token_secret"]), IdentityKey: strings.TrimSpace(fields["identity_key"]), IdentityValue: strings.TrimSpace(fields["identity_value"]),
		Mode: fields["mode"], Members: strings.Fields(fields["members"]),
	}
	if kind := strings.TrimSpace(fields["db_type"]); kind != "" {
		p.DB = &proto.NacosDatabase{Type: kind, Host: strings.TrimSpace(fields["db_host"]), Name: strings.TrimSpace(fields["db_name"]), User: strings.TrimSpace(fields["db_user"]), Password: fields["db_password"], URL: strings.TrimSpace(fields["db_url"])}
		if p.DB.URL == "" {
			if p.DB.Port, err = strconv.Atoi(fields["db_port"]); err != nil {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("数据库端口无效"))
				return
			}
		}
	}
	if !modes && (p.Mode != "" || len(p.Members) > 0) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("目标 Agent 版本不支持选择 Nacos 运行模式，请先升级 Agent"))
		return
	}
	if !databases && p.DB != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("目标 Agent 版本不支持配置 Nacos 数据库，请先升级 Agent"))
		return
	}
	data, err := a.callFile(nodeID, proto.ActionNacosInstall, "", p, proto.FileTransferTimeout(size)+15*time.Minute)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	a.hub.RefreshServices(nodeID)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func (a *apiServer) handleNacosManage(w http.ResponseWriter, r *http.Request, nodeID, service string) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	a.hub.mu.Lock()
	entry := a.hub.nodes[nodeID]
	supported := entry != nil && entry.conn != nil && entry.info.NacosManage
	a.hub.mu.Unlock()
	if !supported {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("目标 Agent 未在线或不支持 Nacos 配置管理，请先升级 Agent"))
		return
	}
	var payload proto.NacosManagePayload
	if err := decodeDBJSON(r, &payload); err != nil {
		writeErr(w, requestErrorStatus(http.StatusBadRequest, err), fmt.Errorf("Nacos 请求参数无效: %w", err))
		return
	}
	data, err := a.hub.CallT(nodeID, proto.ActionNacosManage, service, payload, 60*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

// handleNacosDatabase reads, tests and changes the datasource of a Nacos
// service; without a service it only tests a connection from the machine.
func (a *apiServer) handleNacosDatabase(w http.ResponseWriter, r *http.Request, nodeID, service string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	a.hub.mu.Lock()
	entry := a.hub.nodes[nodeID]
	supported := entry != nil && entry.conn != nil && entry.info.NacosDatabase
	a.hub.mu.Unlock()
	if !supported {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("目标 Agent 未在线或不支持配置 Nacos 数据库，请先升级 Agent"))
		return
	}
	var payload proto.NacosDatabasePayload
	if err := decodeDBJSON(r, &payload); err != nil {
		writeErr(w, requestErrorStatus(http.StatusBadRequest, err), fmt.Errorf("Nacos 数据库参数无效: %w", err))
		return
	}
	if service == "" && payload.Op != "test" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("部署前只能测试数据库连接"))
		return
	}
	data, err := a.hub.CallT(nodeID, proto.ActionNacosDatabase, service, payload, 3*time.Minute)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

// uploadFieldLimit bounds one form field sent along with an upload.
func uploadFieldLimit(name string) int {
	if name == "request" {
		return maxContainerSpec // a container definition as JSON
	}
	if name == "license" {
		return 64 << 10 // base64 of a license file of at most 32 KiB
	}
	return 4096
}

// packageFilename reports whether an upload is an archive rather than a bare
// program; Agents without BinaryPackages would run the archive itself.
func packageFilename(name string) bool {
	name = strings.ToLower(name)
	for _, suffix := range []string{".rpm", ".zip", ".tar.gz", ".tgz"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

func isBinaryServiceNodePath(p string) bool {
	if !strings.HasPrefix(p, "/api/nodes/") {
		return false
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(p, "/api/nodes/"), "/"), "/")
	return len(parts) == 2 && parts[0] != "" && parts[1] == "binary-service"
}

func (a *apiServer) callerHasBothBinaryServiceActions(r *http.Request) bool {
	return a.callerHasAction(r, "service.add.cache") && a.callerHasAction(r, "service.add.storage")
}

func (a *apiServer) binaryServiceKindError(r *http.Request, kind string) (int, error) {
	switch kind {
	case "redis", "cdm":
		if !a.callerHasAction(r, "service.add.cache") {
			return http.StatusForbidden, fmt.Errorf("当前账号无权部署缓存服务")
		}
		return 0, nil
	case "minio", "rustfs":
		if !a.callerHasAction(r, "service.add.storage") {
			return http.StatusForbidden, fmt.Errorf("当前账号无权部署文件服务")
		}
		return 0, nil
	default:
		if !a.callerHasBothBinaryServiceActions(r) {
			if kind == "" {
				return http.StatusForbidden, fmt.Errorf("当前角色仅拥有部分缓存/文件服务部署权限，须在 file 之前提供有效的 kind 字段")
			}
			return http.StatusBadRequest, fmt.Errorf("请填写有效的服务类型（redis、cdm、minio 或 rustfs）")
		}
		return 0, nil
	}
}

// POST /api/nodes/{id}/binary-service: upload one platform executable (or a
// package containing it) and register Redis, CDM, MinIO or RustFS as a
// supervised foreground process.
func (a *apiServer) handleBinaryServiceInstall(w http.ResponseWriter, r *http.Request, nodeID string) {
	a.hub.mu.Lock()
	e := a.hub.nodes[nodeID]
	supported := e != nil && e.conn != nil && e.info.BinaryServiceInstall
	packages, nodeOS := e != nil && e.info.BinaryPackages, ""
	if e != nil {
		nodeOS = e.info.OS
	}
	a.hub.mu.Unlock()
	if !supported {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("目标 Agent 未在线或不支持缓存/文件服务部署，请先升级 Agent"))
		return
	}
	id, sha, size, fields, err := a.receiveUpload(w, r, ".bin")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer os.Remove(filepath.Join(a.paths.UploadsDir(), id))
	kind := fields["kind"]
	if code, err := a.binaryServiceKindError(r, kind); err != nil {
		writeErr(w, code, err)
		return
	}
	port, portErr := strconv.Atoi(fields["port"])
	consolePort := 0
	if fields["console_port"] != "" {
		consolePort, err = strconv.Atoi(fields["console_port"])
		if err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("控制台端口无效"))
			return
		}
	}
	cache := kind == "redis" || kind == "cdm"
	if fields["name"] == "" || (!cache && kind != "minio" && kind != "rustfs") || portErr != nil || port < 1 || port > 65535 || size <= 0 || size > 1<<30 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请填写有效的服务名、类型、端口并上传不超过 1 GB 的程序文件"))
		return
	}
	if kind == "cdm" && nodeOS != "linux" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("达梦新云缓存数据库（CDM）只支持 Linux"))
		return
	}
	if !packages && (kind == "cdm" || packageFilename(fields["filename"])) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("目标 Agent 版本只能接收可执行文件，部署安装包或 CDM 请先升级 Agent"))
		return
	}
	license, err := base64.StdEncoding.DecodeString(fields["license"])
	if err != nil || len(license) > 32<<10 || len(license) > 0 && kind != "cdm" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("授权文件无效或超过 32 KB"))
		return
	}
	if !cache && (consolePort < 1 || consolePort > 65535 || consolePort == port) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("控制台端口必须与服务端口不同"))
		return
	}
	p := proto.BinaryServiceInstallPayload{
		FileID: id, SHA256: sha, Size: size, Name: strings.TrimSpace(fields["name"]), Kind: kind,
		Bind: strings.TrimSpace(fields["bind"]), Port: port, ConsolePort: consolePort,
		DataDir: strings.TrimSpace(fields["data_dir"]), Username: fields["username"], Password: fields["password"], License: license,
		AutoStart: fields["auto_start"] == "1", Start: fields["start"] == "1",
	}
	data, err := a.callFile(nodeID, proto.ActionBinaryServiceInstall, "", p, proto.FileTransferTimeout(size)+10*time.Minute)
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
		allowed := a.visibleDialEndpoints(a.principalOf(r))
		endpoints := a.dialer.List()
		reboot := a.dialer.RebootAllowed()
		certs := a.dialer.TLSCertificates()
		if allowed != nil {
			visible := make([]string, 0, len(endpoints))
			for _, ep := range endpoints {
				if allowed[ep] {
					visible = append(visible, ep)
				} else {
					delete(reboot, ep)
					delete(certs, ep)
				}
			}
			endpoints = visible
		}
		writeJSON(w, http.StatusOK, map[string]any{"endpoints": endpoints, "reboot_allowed": reboot, "tls_certificates": certs, "default_tls": a.dialer.defaultTLS})
	case http.MethodPost:
		var in struct {
			Endpoint string `json:"endpoint"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if !a.canUseDialEndpoint(a.principalOf(r), in.Endpoint, true) {
			writeErr(w, http.StatusNotFound, fmt.Errorf("拨号地址不存在"))
			return
		}
		if a.roleOf(r) != "admin" {
			if _, legacy := splitLegacyEndpoint(strings.TrimSpace(in.Endpoint)); legacy {
				writeErr(w, http.StatusForbidden, fmt.Errorf("旧协议拨号仅管理员可启用"))
				return
			}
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
	if !a.canUseDialEndpoint(a.principalOf(r), in.Endpoint, false) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("拨号地址不存在"))
		return
	}
	if err := a.dialer.Remove(in.Endpoint); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
}

func (a *apiServer) handleDialReconnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	if !canAddMachine(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权管理拨号连接"))
		return
	}
	var in struct {
		Endpoint string `json:"endpoint"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !a.canUseDialEndpoint(a.principalOf(r), in.Endpoint, false) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("拨号地址不存在"))
		return
	}
	if err := a.dialer.Reconnect(in.Endpoint); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "reconnecting"})
}

func (a *apiServer) handleDialLegacy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	var in struct {
		Endpoint string `json:"endpoint"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	next, err := a.dialer.SwitchLegacy(in.Endpoint)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"endpoint": next})
}

func (a *apiServer) handleDialReboot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	if !canManage(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅管理员可设置机器重启开关"))
		return
	}
	var in struct {
		Endpoint string `json:"endpoint"`
		Allowed  *bool  `json:"allowed"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Allowed == nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请提供拨号地址和开关状态"))
		return
	}
	if !a.canUseDialEndpoint(a.principalOf(r), in.Endpoint, false) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("拨号地址不存在"))
		return
	}
	if err := a.dialer.SetRebootAllowed(in.Endpoint, *in.Allowed); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"allowed": *in.Allowed})
}
