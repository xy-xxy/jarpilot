package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"jarpilot/internal/proto"
)

func (a *apiServer) handleDatabaseProxy(w http.ResponseWriter, r *http.Request) {
	if a.dbProxy == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("数据库代理不可用"))
		return
	}
	p := a.principalOf(r)
	roleID := p.RoleID
	if roleID == "" {
		roleID = p.Role
	}
	if (a.accounts != nil && (!a.accounts.menuAllowed(roleID, "database") || !a.accounts.actionAllowed(roleID, http.MethodPost, "/api/db-proxy"))) || a.accounts == nil && p.Role != "admin" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前角色无权管理数据库端口代理"))
		return
	}
	switch r.Method {
	case http.MethodGet:
		visible := make([]databaseProxyView, 0)
		for _, item := range a.dbProxy.Status() {
			if a.canViewNode(p, item.NodeID) {
				visible = append(visible, item)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"proxies": visible})
	case http.MethodPost:
		var input struct {
			NodeID     string   `json:"node_id"`
			Connection string   `json:"connection"`
			Allowed    []string `json:"allowed"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if input.NodeID == "" || input.Connection == "" || strings.ContainsAny(input.Connection, "/\\") {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("机器或数据库连接无效"))
			return
		}
		if !a.canViewNode(p, input.NodeID) {
			writeErr(w, http.StatusNotFound, fmt.Errorf("机器不存在"))
			return
		}
		if a.children.isChildNode(input.NodeID) {
			writeErr(w, http.StatusConflict, fmt.Errorf("下级控制端的机器请到下级控制端开启数据库端口代理"))
			return
		}
		if _, err := normalizeProxyAllow(input.Allowed); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		var node *NodeView
		for _, item := range a.hub.Nodes() {
			if item.ID == input.NodeID {
				copy := item
				node = &copy
				break
			}
		}
		if node == nil || !node.Online || !node.EncryptedControl {
			writeErr(w, http.StatusConflict, fmt.Errorf("目标 Agent 未上线或控制通道未加密，请更新并重新连接 Agent"))
			return
		}
		data, err := a.hub.Call(input.NodeID, proto.ActionDBList, "", nil)
		if err != nil {
			writeErr(w, http.StatusBadGateway, fmt.Errorf("读取 Agent 数据库连接失败: %w", err))
			return
		}
		var list struct {
			Conns []proto.DBConn `json:"conns"`
		}
		if err := json.Unmarshal(data, &list); err != nil {
			writeErr(w, http.StatusBadGateway, fmt.Errorf("Agent 数据库连接列表无效"))
			return
		}
		var targetConn *proto.DBConn
		for i := range list.Conns {
			if list.Conns[i].Name == input.Connection {
				targetConn = &list.Conns[i]
				break
			}
		}
		if targetConn == nil {
			writeErr(w, http.StatusNotFound, fmt.Errorf("已配置的数据库连接不存在"))
			return
		}
		if targetConn.Type == "sqlite" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("SQLite 是本机文件数据库，不支持开启网络端口代理"))
			return
		}
		probe, err := newDatabaseProxyConn(a.hub, input.NodeID, input.Connection)
		if err != nil {
			writeErr(w, http.StatusBadGateway, fmt.Errorf("Agent 无法连接数据库目标: %w", err))
			return
		}
		_ = probe.Close()
		view, err := a.dbProxy.Start(input.NodeID, input.Connection, input.Allowed)
		if err != nil {
			writeErr(w, http.StatusConflict, err)
			return
		}
		writeJSON(w, http.StatusCreated, view)
	case http.MethodDelete:
		id := r.URL.Query().Get("id")
		visible := false
		for _, item := range a.dbProxy.Status() {
			if item.ID == id && a.canViewNode(p, item.NodeID) {
				visible = true
				break
			}
		}
		if len(id) != 32 || !visible || !a.dbProxy.Stop(id) {
			writeErr(w, http.StatusNotFound, fmt.Errorf("代理不存在或已关闭"))
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"closed": true})
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("方法不支持"))
	}
}
