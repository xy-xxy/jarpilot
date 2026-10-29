package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

func (a *apiServer) nodeGroupAdmin(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("分组变更需要 POST 请求"))
		return false
	}
	if !canManage(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅管理账号可修改节点分组"))
		return false
	}
	if a.accounts != nil && !a.accounts.allNodes(a.principalOf(r).Username) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅可查看部分机器的账号不能修改全局节点分组"))
		return false
	}
	return true
}

func (a *apiServer) handleNodeGroups(w http.ResponseWriter, r *http.Request) {
	suffix := strings.TrimPrefix(r.URL.Path, "/api/node-groups")
	if suffix == "/order" {
		a.handleNodeOrder(w, r)
		return
	}
	if suffix == "/group-order" {
		a.handleNodeGroupOrder(w, r)
		return
	}
	if suffix == "" || suffix == "/" {
		if r.Method == http.MethodGet {
			groups, err := a.hub.NodeGroups()
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			p := a.principalOf(r)
			if a.accounts != nil && !a.accounts.allNodes(p.Username) {
				visible := make(map[string]bool)
				for _, node := range a.visibleNodes(p, a.hub.Nodes()) {
					visible[node.GroupID] = true
				}
				filtered := make([]NodeGroup, 0, len(groups))
				for _, group := range groups {
					if visible[group.ID] {
						filtered = append(filtered, group)
					}
				}
				groups = filtered
			}
			writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
			return
		}
		if !a.nodeGroupAdmin(w, r) {
			return
		}
		var body struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("分组名称参数无效: %w", err))
			return
		}
		group, err := a.hub.CreateNodeGroup(body.Name)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"group": group})
		return
	}
	parts := strings.Split(strings.Trim(suffix, "/"), "/")
	if len(parts) != 2 || parts[0] == "" || (parts[1] != "rename" && parts[1] != "delete") {
		http.NotFound(w, r)
		return
	}
	if !a.nodeGroupAdmin(w, r) {
		return
	}
	var err error
	if parts[1] == "rename" {
		var body struct {
			Name string `json:"name"`
		}
		if decodeErr := json.NewDecoder(r.Body).Decode(&body); decodeErr != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("分组名称参数无效: %w", decodeErr))
			return
		}
		err = a.hub.RenameNodeGroup(parts[0], body.Name)
	} else {
		err = a.hub.DeleteNodeGroup(parts[0])
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
}

func (a *apiServer) handleNodeGroupOrder(w http.ResponseWriter, r *http.Request) {
	if !a.nodeGroupAdmin(w, r) {
		return
	}
	var body struct {
		GroupIDs *[]string `json:"group_ids"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || body.GroupIDs == nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请提供 group_ids 数组，空数组用于恢复默认分组顺序"))
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("分组排序参数含有多余数据"))
		return
	}
	if err := a.hub.SetNodeGroupOrder(*body.GroupIDs); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errNodeGroupOrderMembersChanged) {
			status = http.StatusConflict
		}
		writeErr(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
}

func (a *apiServer) handleNodeOrder(w http.ResponseWriter, r *http.Request) {
	if !a.nodeGroupAdmin(w, r) {
		return
	}
	var body struct {
		GroupID *string   `json:"group_id"`
		NodeIDs *[]string `json:"node_ids"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || body.GroupID == nil || body.NodeIDs == nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请提供 group_id 和 node_ids 数组，空数组用于恢复默认顺序"))
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("机器排序参数含有多余数据"))
		return
	}
	if err := a.hub.SetNodeOrder(*body.GroupID, *body.NodeIDs); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errNodeOrderMembersChanged) {
			status = http.StatusConflict
		}
		writeErr(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
}

func (a *apiServer) handleNodeGroupAssignment(w http.ResponseWriter, r *http.Request, nodeID string) {
	if !a.nodeGroupAdmin(w, r) {
		return
	}
	var body struct {
		GroupID *string `json:"group_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.GroupID == nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请提供 group_id，空字符串表示根目录"))
		return
	}
	if err := a.hub.SetNodeGroup(nodeID, *body.GroupID); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
}
