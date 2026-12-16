package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"jarpilot/internal/proto"
)

// childAccessError applies, to a machine of a child controller, the role
// checks this server's own handlers make on top of the route table. The child
// only knows the single stored account, so without these a role here could
// read or do through a child what it may not do on a local machine.
// childAccessRoutes in the tests keeps this list in step with the node routes.
func (a *apiServer) childAccessError(ctx context.Context, r *http.Request, state *childState, fullID, childNodeID string, rest []string, body []byte) (int, error) {
	role := a.roleOf(r)
	p := a.principalOf(r)
	seg := func(i int) string {
		if i < len(rest) {
			return rest[i]
		}
		return ""
	}
	post := r.Method == http.MethodPost
	forbidden := func(message string) (int, error) { return http.StatusForbidden, fmt.Errorf("%s", message) }
	switch seg(0) {
	case "group":
		return http.StatusConflict, fmt.Errorf("下级控制端的机器分组请到下级控制端调整")
	case "disks":
		if !canManage(role) || !a.mayRunTerminal(r) {
			return forbidden("仅超级管理员或管理员可管理磁盘")
		}
	case "resource-tune":
		if p.Role != "admin" {
			return forbidden(resourceTuneForbidden)
		}
		// The child would refuse a lesser stored account too; say why here.
		if state != nil && state.client != nil {
			if stored, _ := state.client.account(); stored != "" && stored != "admin" {
				return forbidden("下级控制端保存的账号不是超级管理员，不能调整资源占用")
			}
		}
	case "system-packages":
		if !a.mayRunTerminal(r) {
			return forbidden("仅超级管理员或管理员可执行终端命令")
		}
	case "terminal":
		if !a.mayRunTerminal(r) {
			return forbidden("仅超级管理员或管理员可执行终端命令")
		}
		if (seg(1) == "output" || seg(1) == "stop") && !a.terminals.owns(seg(2), fullID, p.Username) {
			return http.StatusNotFound, fmt.Errorf("终端命令不存在，或不是由当前账号执行")
		}
	case "machine-files":
		if !a.machineFilesAllowed(r) {
			return forbidden("当前账号无权管理机器文件")
		}
	case "system-time":
		if !canRebootMachine(role) {
			return forbidden("仅超级管理员或管理员可同步机器时间和时区")
		}
	case "machine-env":
		if !canOperate(role) {
			return forbidden("当前账号无权管理机器环境变量")
		}
	case "web-proxy":
		if !a.machineWebAllowedPrincipal(p) {
			return forbidden("当前账号无权代理机器网页")
		}
	case "reboot":
		if post && !canRebootMachine(role) {
			return forbidden("仅超级管理员或管理员可重启机器")
		}
	case "existing-service":
		if !canAddService(role) {
			return forbidden("当前账号无权接管已有服务")
		}
	case "containers":
		if !a.mayDeployContainers(r) {
			return forbidden("当前账号无权部署容器")
		}
	case "binary-service":
		// Per-kind checks ("service.add.cache" vs "service.add.storage") run
		// against fields["kind"] in proxyCheckedChildBinaryService and
		// proxyChildStagedUpload once multipart/staged fields are parsed.
		if post && !a.callerHasAction(r, "service.add.cache") && !a.callerHasAction(r, "service.add.storage") {
			return forbidden("当前账号无权部署缓存或文件服务")
		}
	case "jdks":
		if post && seg(2) == "certs" && !canManage(role) {
			return forbidden("仅管理员可导入 JDK 证书")
		}
	case "nginx":
		if (seg(1) == "console" || seg(1) == "download") && !canManageProxy(role) {
			return forbidden("当前账号无权操作反向代理")
		}
	case "db":
		return a.childDatabaseAccess(ctx, r, state, childNodeID, rest, body)
	case "services":
		switch {
		case seg(2) == "console" && !canAddService(role):
			return forbidden("当前账号无权打开中间件控制台")
		case seg(2) == "files" && seg(3) == "download" && !canAddService(role):
			return forbidden("当前账号无权下载该文件")
		case seg(2) == "backups" && (seg(3) == "delete" || seg(3) == "note") && !canManageFilesAndBackups(role),
			seg(2) == "webdir" && (seg(3) == "rollback" || seg(3) == "backups" && (seg(4) == "delete" || seg(4) == "note")) && !canManageFilesAndBackups(role),
			seg(2) == "webdir" && seg(3) == "backup" && post && !canManageFilesAndBackups(role),
			seg(2) == "remote-web" && r.Method != http.MethodGet && !canManageFilesAndBackups(role):
			return forbidden("当前账号无权管理文件和备份")
		}
	}
	return 0, nil
}

// childDatabaseAccess mirrors handleDB: only managers change connections or
// run commands, except that developers may run SQL on SQL connections, add a
// connection without replacing one, and edit or rename by revision.
func (a *apiServer) childDatabaseAccess(ctx context.Context, r *http.Request, state *childState, childNodeID string, rest []string, body []byte) (int, error) {
	if r.Method == http.MethodGet {
		return 0, nil
	}
	role := a.roleOf(r)
	if canManage(role) {
		return 0, nil
	}
	parts := append([]string{childNodeID}, rest...) // the layout handleDB sees
	if len(parts) == 4 && parts[3] == "data" {
		if r.Method == http.MethodPost && role == "developer" {
			return 0, nil
		}
		return http.StatusForbidden, fmt.Errorf("仅管理账号可修改数据库数据")
	}
	developer := role == "developer" && r.Method == http.MethodPost
	switch {
	case developer && len(parts) == 4 && parts[3] == "rename":
		var input proto.DBConn
		if err := json.Unmarshal(body, &input); err != nil {
			return http.StatusBadRequest, fmt.Errorf("连接参数无效: %w", err)
		}
		if strings.EqualFold(strings.TrimSpace(input.Type), "sqlite") {
			return http.StatusForbidden, fmt.Errorf("SQLite 本地文件连接仅限管理账号添加或修改")
		}
		conns, err := a.childDatabaseList(ctx, state, childNodeID)
		if err != nil {
			return http.StatusBadGateway, err
		}
		for _, conn := range conns {
			if (conn.Name == parts[2] || conn.Name == input.Name) && strings.EqualFold(strings.TrimSpace(conn.Type), "sqlite") {
				return http.StatusForbidden, fmt.Errorf("SQLite 本地文件连接仅限管理账号添加或修改")
			}
		}
		return 0, nil
	case developer && len(parts) == 4 && parts[3] == "query":
		conns, err := a.childDatabaseList(ctx, state, childNodeID)
		if err != nil {
			return http.StatusBadGateway, err
		}
		var query struct {
			Expected string `json:"expected"`
		}
		_ = json.Unmarshal(body, &query)
		for _, conn := range conns {
			if conn.Name == parts[2] && sqlConnType(conn.Type) {
				// As handleDB: the query must name the revision that was
				// checked to be SQL, so a concurrent edit cannot swap it.
				if conn.Revision == "" || query.Expected != conn.Revision {
					return http.StatusForbidden, fmt.Errorf("开发角色只能在已配置的 SQL 数据库连接执行 SQL")
				}
				return 0, nil
			}
		}
		return http.StatusForbidden, fmt.Errorf("开发角色只能在已配置的 SQL 数据库连接执行 SQL")
	case developer && len(parts) == 2:
		var input proto.DBConn
		if err := json.Unmarshal(body, &input); err != nil {
			return http.StatusBadRequest, fmt.Errorf("连接参数无效: %w", err)
		}
		if strings.EqualFold(strings.TrimSpace(input.Type), "sqlite") {
			return http.StatusForbidden, fmt.Errorf("SQLite 本地文件连接仅限管理账号添加或修改")
		}
		conns, err := a.childDatabaseList(ctx, state, childNodeID)
		if err != nil {
			return http.StatusBadGateway, err
		}
		var existing *proto.DBConn
		for i := range conns {
			if conns[i].Name == input.Name {
				existing = &conns[i]
				break
			}
		}
		if existing != nil && strings.EqualFold(strings.TrimSpace(existing.Type), "sqlite") {
			return http.StatusForbidden, fmt.Errorf("SQLite 本地文件连接仅限管理账号添加或修改")
		}
		if input.Revision == "" {
			if existing != nil {
				return http.StatusConflict, fmt.Errorf("数据库连接 %q 已存在，请使用编辑并刷新后重试", input.Name)
			}
			if !input.CreateOnly {
				return http.StatusBadRequest, fmt.Errorf("开发角色只能新增数据库连接")
			}
			return 0, nil
		}
		if existing == nil || existing.Revision == "" || input.Revision != existing.Revision {
			return http.StatusConflict, fmt.Errorf("数据库连接已变化，请刷新后重新编辑")
		}
		return 0, nil
	}
	return http.StatusForbidden, fmt.Errorf("仅管理账号可管理数据库连接或执行命令")
}

// developerDatabaseBody marks a developer's new connection create-only, as
// handleDB does, so that it cannot replace one created meanwhile.
func developerDatabaseBody(role string, rest []string, body []byte) []byte {
	if role != "developer" || len(rest) != 1 || rest[0] != "db" {
		return body
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return body
	}
	var revision string
	_ = json.Unmarshal(fields["revision"], &revision)
	if revision != "" {
		delete(fields, "create_only")
	} else {
		fields["create_only"] = json.RawMessage("true")
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return body
	}
	return out
}

func (a *apiServer) childDatabaseList(ctx context.Context, state *childState, childNodeID string) ([]proto.DBConn, error) {
	var list struct {
		Conns []proto.DBConn `json:"conns"`
	}
	if _, err := state.client.getJSON(ctx, "/api/nodes/"+childNodeID+"/db", 8<<20, &list); err != nil {
		return nil, fmt.Errorf("读取数据库连接失败: %w", err)
	}
	return list.Conns, nil
}

// rememberChildTerminal records who started a command on a child machine so
// only that account can read or stop it, as for local machines.
func (a *apiServer) rememberChildTerminal(r *http.Request, fullID string, request []byte, resp *childResponse) *childResponse {
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	replay := &childResponse{StatusCode: resp.StatusCode, Header: resp.Header, Body: io.NopCloser(bytes.NewReader(data))}
	if err != nil {
		return replay
	}
	var result proto.TerminalStartResult
	if json.Unmarshal(data, &result) != nil || result.ID == "" {
		return replay
	}
	timeout := time.Hour
	var payload proto.TerminalExecPayload
	if json.Unmarshal(request, &payload) == nil {
		if normalized, err := proto.NormalizeTerminalStart(payload); err == nil && normalized.TimeoutSeconds > 0 {
			timeout = time.Duration(normalized.TimeoutSeconds) * time.Second
		}
	}
	a.terminals.add(result.ID, fullID, a.principalOf(r).Username, timeout)
	return replay
}

// childRestSegments returns the path segments after the node ID.
func childRestSegments(r *http.Request, fullID string) []string {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/nodes/"+fullID), "/")
	if rest == "" {
		return nil
	}
	return strings.Split(rest, "/")
}
