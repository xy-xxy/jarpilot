package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/spec"
)

// nodeHandler serves one /api/nodes/{id}/... endpoint. parts holds every path
// segment after /api/nodes/, starting with the node ID.
type nodeHandler func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string)

// nodeRoute maps a segment pattern (the syntax of routeRule.node, matched
// against the segments after the node ID) and method to its handler. method
// "" accepts every method. Routes are ordered and the first match wins;
// permissions are declared separately in routes.go.
type nodeRoute struct {
	pattern  string
	method   string
	serve    nodeHandler
	segments []string
}

// writeAgentReply writes an Agent reply as JSON, or 502 when the call failed.
// Mutations refresh the node's cached service list first.
func (a *apiServer) writeAgentReply(w http.ResponseWriter, nodeID string, data json.RawMessage, err error, mutating bool) {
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

// diskRoute relays a disk request to the Agent, for managers only: reading
// included, because it lists directories of the whole machine.
func diskRoute(action string, timeout time.Duration) nodeHandler {
	return func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
		if !canManage(a.roleOf(r)) || !a.mayRunTerminal(r) {
			writeErr(w, http.StatusForbidden, fmt.Errorf("仅超级管理员或管理员可管理磁盘"))
			return
		}
		a.hub.mu.Lock()
		entry := a.hub.nodes[nodeID]
		supported := entry != nil && entry.conn != nil && entry.info.DiskMount
		a.hub.mu.Unlock()
		if !supported {
			writeErr(w, http.StatusConflict, fmt.Errorf("目标 Agent 离线或版本过旧，请先升级并连接"))
			return
		}
		var payload json.RawMessage
		if r.Method == http.MethodPost {
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<10))
			if err != nil || !json.Valid(body) {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("磁盘请求参数无效"))
				return
			}
			payload = body
		}
		data, err := a.hub.CallT(nodeID, action, "", payload, timeout)
		a.writeAgentReply(w, nodeID, data, err, false)
	}
}

// forwardBody relays the raw request body to an Agent action for parts[2]
// (the service name).
func forwardBody(action string, mutating bool) nodeHandler {
	return func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
		body, err := io.ReadAll(r.Body)
		var data json.RawMessage
		if err == nil {
			data, err = a.hub.Call(nodeID, action, parts[2], json.RawMessage(body))
		}
		a.writeAgentReply(w, nodeID, data, err, mutating)
	}
}

// forwardCall relays a bodiless Agent action for the node (name "") or, with
// service set, for parts[2].
func forwardCall(action string, service bool) nodeHandler {
	return func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
		name := ""
		if service {
			name = parts[2]
		}
		data, err := a.hub.Call(nodeID, action, name, nil)
		a.writeAgentReply(w, nodeID, data, err, false)
	}
}

func logsPayload(r *http.Request) proto.LogsPayload {
	n, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	return proto.LogsPayload{Lines: n, Prev: r.URL.Query().Get("prev") == "1", File: r.URL.Query().Get("file"), Encoding: r.URL.Query().Get("encoding")}
}

func buildNodeRoutes() []nodeRoute {
	get, post, del := http.MethodGet, http.MethodPost, http.MethodDelete
	routes := []nodeRoute{
		{pattern: "web-proxy", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleMachineWebProxy(w, r, nodeID, false)
		}},
		{pattern: "web-proxy/close", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleMachineWebProxy(w, r, nodeID, true)
		}},
		{pattern: "metrics", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleNodeMetrics(w, r, nodeID)
		}},
		{pattern: "disks", method: get, serve: diskRoute(proto.ActionDiskList, 60*time.Second)},
		{pattern: "disks/dirs", method: post, serve: diskRoute(proto.ActionDiskDirs, 30*time.Second)},
		{pattern: "disks/mount", method: post, serve: diskRoute(proto.ActionDiskMount, 35*time.Minute)},
		{pattern: "resource-tune", method: get, serve: resourceTuneRoute(proto.ActionResourceTuneGet)},
		{pattern: "resource-tune", method: post, serve: resourceTuneRoute(proto.ActionResourceTuneSet)},
		{pattern: "system-packages", method: get, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleSystemPkgInfo(w, r, nodeID)
		}},
		{pattern: "system-packages/preflight", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleSystemPkgPreflight(w, r, nodeID)
		}},
		{pattern: "system-packages/install", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleSystemPkgInstall(w, r, nodeID)
		}},
		{pattern: "system-packages/output", method: get, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleSystemPkgOutput(w, r, nodeID)
		}},
		{pattern: "system-packages/cancel", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleSystemPkgCancel(w, r, nodeID)
		}},
		{pattern: "terminal", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleTerminalExec(w, r, nodeID)
		}},
		{pattern: "terminal/start", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleTerminalStart(w, r, nodeID)
		}},
		{pattern: "terminal/output/+", method: get, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.handleTerminalRead(w, r, nodeID, parts[3])
		}},
		{pattern: "terminal/stop/+", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.handleTerminalStop(w, r, nodeID, parts[3])
		}},
		{pattern: "machine-files", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleMachineFiles(w, r, nodeID)
		}},
		{pattern: "machine-files/download", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.streamAgentFile(w, r, nodeID, "", proto.ActionMachineFileChunk, "")
		}},
		{pattern: "machine-files/download-folder", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.streamMachineFolder(w, r, nodeID)
		}},
		{pattern: "machine-files/upload", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleMachineFileUpload(w, r, nodeID)
		}},
		{pattern: "system-time", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleSystemTime(w, r, nodeID)
		}},
		{pattern: "machine-env", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleMachineEnv(w, r, nodeID)
		}},
		{pattern: "services/+/remote-web/**", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, _ string, parts []string) {
			a.handleRemoteWeb(w, r, parts)
		}},
		{pattern: "services/+/nacos", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.handleNacosManage(w, r, nodeID, parts[2])
		}},
		{pattern: "services/+/nacos/database", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.handleNacosDatabase(w, r, nodeID, parts[2])
		}},
		{pattern: "nacos/database", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleNacosDatabase(w, r, nodeID, "")
		}},
		{pattern: "services/+/console", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.handleServiceConsole(w, r, nodeID, parts[2])
		}},
		{pattern: "group", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleNodeGroupAssignment(w, r, nodeID)
		}},
		{pattern: "", method: del, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			if err := a.hub.RemoveNode(nodeID); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
		}},
		{pattern: "label", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			var p struct {
				Label string `json:"label"`
			}
			_ = json.NewDecoder(r.Body).Decode(&p)
			if err := a.hub.SetNodeLabel(nodeID, p.Label); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
		}},
		{pattern: "reboot", method: get, serve: forwardCall(proto.ActionMachineRebootStatus, false)},
		{pattern: "reboot", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			if !canRebootMachine(a.roleOf(r)) {
				writeErr(w, http.StatusForbidden, fmt.Errorf("仅超级管理员或管理员可重启机器"))
				return
			}
			if !a.rebootAllowed(nodeID) {
				writeErr(w, http.StatusForbidden, fmt.Errorf("请先在主动连接节点中开启“可重启机器”，或升级目标 Agent"))
				return
			}
			data, err := a.hub.CallT(nodeID, proto.ActionMachineReboot, "", nil, 20*time.Second)
			if err != nil {
				writeErr(w, http.StatusBadGateway, err)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write(data)
		}},
		{pattern: "reboot/cancel", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			if !canRebootMachine(a.roleOf(r)) {
				writeErr(w, http.StatusForbidden, fmt.Errorf("仅超级管理员或管理员可取消机器重启"))
				return
			}
			data, err := a.hub.CallT(nodeID, proto.ActionMachineRebootCancel, "", nil, 20*time.Second)
			a.writeAgentReply(w, nodeID, data, err, false)
		}},
		{pattern: "sysinfo", method: get, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleNodeSysInfo(w, nodeID)
		}},
		{pattern: "nginx/**", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, _ string, parts []string) {
			a.handleNginx(w, r, parts)
		}},
		{pattern: "existing-service/**", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, _ string, parts []string) {
			a.handleExistingService(w, r, parts)
		}},
		{pattern: "db/**", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, _ string, parts []string) {
			a.handleDB(w, r, parts)
		}},
		{pattern: "tomcat", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleTomcat(w, r, nodeID)
		}},
		{pattern: "tomcat/install", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleTomcatInstall(w, r, nodeID)
		}},
		{pattern: "nacos", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleNacosInstall(w, r, nodeID)
		}},
		{pattern: "binary-service", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleBinaryServiceInstall(w, r, nodeID)
		}},
		{pattern: "containers", method: get, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleContainerInfo(w, r, nodeID)
		}},
		{pattern: "containers", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleContainerDeploy(w, r, nodeID)
		}},
		{pattern: "jdks/**", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, _ string, parts []string) {
			a.handleJdks(w, r, parts)
		}},
		{pattern: "agent", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleAgentUpdate(w, r, nodeID)
		}},
		{pattern: "jar-preflight", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			var spec spec.ServiceSpec
			if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			data, err := a.hub.Call(nodeID, proto.ActionJarPreflight, "", spec)
			a.writeAgentReply(w, nodeID, data, err, false)
		}},
		{pattern: "agentlog", method: get, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			data, err := a.hub.Call(nodeID, proto.ActionAgentLog, "", logsPayload(r))
			a.writeAgentReply(w, nodeID, data, err, false)
		}},
		{pattern: "export", method: get, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			data, err := a.hub.Call(nodeID, proto.ActionExportSpecs, "", nil)
			if err != nil {
				writeErr(w, http.StatusBadGateway, err)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Disposition", "attachment; filename=jarpilot-services.json")
			_, _ = w.Write(data)
		}},
		{pattern: "agentlog/clear", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.handleRemoteLogClear(w, r, nodeID, proto.ActionAgentLogClear, "")
		}},
	}
	return append(routes, serviceNodeRoutes()...)
}

// serviceNodeRoutes covers /api/nodes/{id}/services[/...]. The service name
// segment may be empty here, as before; handlers that need a name match "+".
func serviceNodeRoutes() []nodeRoute {
	get, post, put, del := http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete
	routes := []nodeRoute{
		{pattern: "services/*/logs/clear", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.handleRemoteLogClear(w, r, nodeID, proto.ActionClearLogs, parts[2])
		}},
		{pattern: "services", method: get, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			data, err := a.hub.FetchServices(nodeID)
			a.writeAgentReply(w, nodeID, data, err, false)
		}},
		{pattern: "services", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, _ []string) {
			a.saveServiceSpec(w, r, nodeID, proto.ActionAdd, "")
		}},
		{pattern: "services/*", method: get, serve: forwardCall(proto.ActionGet, true)},
		{pattern: "services/*/remove-plan", method: get, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			data, err := a.hub.CallT(nodeID, proto.ActionRemovePlan, parts[2], nil, 30*time.Second)
			a.writeAgentReply(w, nodeID, data, err, false)
		}},
		{pattern: "services/*", method: put, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.saveServiceSpec(w, r, nodeID, proto.ActionUpsert, parts[2])
		}},
		{pattern: "services/*", method: del, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			linked, linkErr := a.remoteWebTargetLinked(nodeID, parts[2])
			if linkErr != nil {
				writeErr(w, http.StatusInternalServerError, linkErr)
				return
			}
			if linked {
				writeErr(w, http.StatusConflict, fmt.Errorf("该服务的前端目录正被其他机器关联，请先解除关联"))
				return
			}
			var payload *proto.RemovePayload
			if items := r.URL.Query().Get("items"); items != "" {
				a.hub.mu.Lock()
				entry := a.hub.nodes[nodeID]
				supported := entry != nil && entry.conn != nil && entry.info.RemoveFiles
				a.hub.mu.Unlock()
				if !supported {
					// An older Agent would silently remove only the definition.
					writeErr(w, http.StatusBadRequest, fmt.Errorf("目标 Agent 未在线或不支持删除服务文件，请先升级 Agent"))
					return
				}
				payload = &proto.RemovePayload{Items: strings.Split(items, ","), Revision: r.URL.Query().Get("revision")}
				// The audit entry holds the path only; say which files were chosen.
				log.Printf("%s 请求删除服务 %s/%s 及文件: %s", a.principalOf(r).Username, nodeID, parts[2], items)
			}
			var data json.RawMessage
			var err error
			if payload == nil {
				data, err = a.hub.CallT(nodeID, proto.ActionRemove, parts[2], nil, 12*time.Minute)
			} else {
				data, err = a.hub.CallT(nodeID, proto.ActionRemove, parts[2], payload, 10*time.Minute)
			}
			if err == nil {
				if cleanupErr := a.removeRemoteWebSource(nodeID, parts[2]); cleanupErr != nil {
					log.Printf("清理服务 %s/%s 的远程前端关联失败: %v", nodeID, parts[2], cleanupErr)
				}
			}
			a.writeAgentReply(w, nodeID, data, err, true)
		}},
	}
	for _, control := range []string{"start", "stop", "restart"} {
		control := control
		routes = append(routes, nodeRoute{pattern: "services/*/" + control, method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			var data json.RawMessage
			var err error
			if control == "stop" {
				// A container may take its time to end; see spec.Container.
				data, err = a.hub.CallT(nodeID, control, parts[2], nil, 12*time.Minute)
			} else {
				data, err = a.hub.CallT(nodeID, control, parts[2], nil, 10*time.Minute)
			}
			a.writeAgentReply(w, nodeID, data, err, true)
		}})
	}
	routes = append(routes,
		nodeRoute{pattern: "services/*/logs", method: get, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			data, err := a.hub.Call(nodeID, proto.ActionLogs, parts[2], logsPayload(r))
			a.writeAgentReply(w, nodeID, data, err, false)
		}},
		nodeRoute{pattern: "services/+/container", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.handleContainerUpdate(w, r, nodeID, parts[2])
		}},
		nodeRoute{pattern: "services/*/jar", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.handleJarUpload(w, r, nodeID, parts[2])
		}},
		nodeRoute{pattern: "services/*/file", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.handleFilePush(w, r, nodeID, parts[2])
		}},
		nodeRoute{pattern: "services/*/files", method: get, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			payload, err := parseFileListQuery(r)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			data, err := a.hub.Call(nodeID, proto.ActionListFiles, parts[2], payload)
			a.writeAgentReply(w, nodeID, data, err, false)
		}},
		nodeRoute{pattern: "services/*/backups/delete", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.handleDeleteBackup(w, r, nodeID, parts[2], false)
		}},
		nodeRoute{pattern: "services/*/backups/note", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.handleBackupNote(w, r, nodeID, parts[2], false)
		}},
		nodeRoute{pattern: "services/*/webdir/backups/delete", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.handleDeleteBackup(w, r, nodeID, parts[2], true)
		}},
		nodeRoute{pattern: "services/*/webdir/backups/note", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.handleBackupNote(w, r, nodeID, parts[2], true)
		}},
		nodeRoute{pattern: "services/*/webdir/rollback", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.handleWebRollback(w, r, nodeID, parts[2])
		}},
	)
	for _, kind := range []string{"backup", "backups"} {
		routes = append(routes, nodeRoute{pattern: "services/*/webdir/" + kind, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.handleWebBackup(w, r, nodeID, parts[2], parts[4])
		}})
	}
	routes = append(routes,
		nodeRoute{pattern: "services/*/webdir/rename", method: post, serve: forwardBody(proto.ActionRenameDir, true)},
		nodeRoute{pattern: "services/*/files/read", method: post, serve: forwardBody(proto.ActionReadFile, false)},
		nodeRoute{pattern: "services/*/files/download", serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			a.streamAgentFile(w, r, nodeID, parts[2], proto.ActionReadFileChunk, r.URL.Query().Get("scope"))
		}},
		nodeRoute{pattern: "services/*/files/rename", method: post, serve: forwardBody(proto.ActionRenameFile, false)},
		nodeRoute{pattern: "services/*/files/mkdir", method: post, serve: forwardBody(proto.ActionCreateDir, false)},
		nodeRoute{pattern: "services/*/files/move", method: post, serve: forwardBody(proto.ActionMoveFile, false)},
		nodeRoute{pattern: "services/*/files/delete", method: post, serve: forwardBody(proto.ActionDeleteFile, false)},
		nodeRoute{pattern: "services/*/files/write", method: post, serve: forwardBody(proto.ActionWriteFile, false)},
		nodeRoute{pattern: "services/*/backups", method: get, serve: forwardCall(proto.ActionBackups, true)},
		nodeRoute{pattern: "services/*/rollback", method: post, serve: func(a *apiServer, w http.ResponseWriter, r *http.Request, nodeID string, parts []string) {
			var p proto.RollbackPayload
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			if p.Note != "" {
				if !a.nodeHasBackupNotes(nodeID) {
					writeErr(w, http.StatusBadRequest, fmt.Errorf("请先升级目标 Agent，再使用备份备注"))
					return
				}
				var err error
				if p.Note, err = proto.NormalizeBackupNote(p.Note); err != nil {
					writeErr(w, http.StatusBadRequest, err)
					return
				}
			}
			data, err := a.hub.CallT(nodeID, proto.ActionRollback, parts[2], p, 3*time.Minute)
			a.writeAgentReply(w, nodeID, data, err, true)
		}},
	)
	return routes
}

// saveServiceSpec adds (name "") or replaces a service definition after
// checking the target Agent supports every capability the spec uses.
func (a *apiServer) saveServiceSpec(w http.ResponseWriter, r *http.Request, nodeID, action, name string) {
	body, err := io.ReadAll(r.Body)
	var data json.RawMessage
	if err == nil {
		spec := json.RawMessage(body)
		if err = a.requireServiceCapabilities(nodeID, spec, false); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		data, err = a.hub.Call(nodeID, action, name, spec)
	}
	a.writeAgentReply(w, nodeID, data, err, true)
}

var nodeRouteTable = func() []nodeRoute {
	routes := buildNodeRoutes()
	for i := range routes {
		if routes[i].pattern != "" {
			routes[i].segments = strings.Split(routes[i].pattern, "/")
		}
	}
	return routes
}()

// nodeRouteParts splits /api/nodes/{id}/... into its segments.
func nodeRouteParts(path string) []string {
	return strings.Split(strings.Trim(strings.TrimPrefix(path, "/api/nodes/"), "/"), "/")
}

// lookupNodeRoute returns the handler route for a node path's segments, or nil.
func lookupNodeRoute(method string, parts []string) *nodeRoute {
	if parts[0] == "" {
		return nil
	}
	for i := range nodeRouteTable {
		route := &nodeRouteTable[i]
		if (route.method == "" || route.method == method) && matchSegments(route.segments, parts[1:]) {
			return route
		}
	}
	return nil
}

func (a *apiServer) handleNode(w http.ResponseWriter, r *http.Request) {
	parts := nodeRouteParts(r.URL.Path)
	if len(parts) > 0 {
		if state, childNodeID, ok := a.children.split(parts[0]); ok {
			a.proxyChildNode(w, r, state, parts[0], childNodeID)
			return
		}
	}
	if route := lookupNodeRoute(r.Method, parts); route != nil {
		route.serve(a, w, r, parts[0], parts)
		return
	}
	if len(parts) < 2 || parts[0] == "" || parts[1] != "services" {
		writeErr(w, http.StatusNotFound, fmt.Errorf("未知路径"))
		return
	}
	writeErr(w, http.StatusNotFound, fmt.Errorf("未知路径或方法"))
}
