package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// GET  /api/children/upgrade-info?id=    the child's version, platform and upgrade support
// POST /api/children/upgrade?id=         upload a jarpilot-server program for the child
// GET  /api/children/upgrade-status?id=  the child's upgrade progress
//
// The child upgrades itself exactly as from its own page, so the stored
// account must be the child's super admin; the child checks that again.
func (a *apiServer) handleChildUpgrade(w http.ResponseWriter, r *http.Request, action string) {
	if a.principalOf(r).Role != "admin" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅超级管理员可升级下级控制端"))
		return
	}
	want := http.MethodGet
	if action == "upgrade" {
		want = http.MethodPost
	}
	if r.Method != want {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	id := r.URL.Query().Get("id")
	state := a.children.get(id)
	if !childIDRe.MatchString(id) || state == nil || state.client == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("下级控制端不存在或配置无效"))
		return
	}
	switch action {
	case "upgrade-info":
		a.childUpgradeInfo(w, r, state)
	case "upgrade-status":
		a.childUpgradeStatus(w, r, state)
	default:
		a.upgradeChildServer(w, r, state)
	}
}

// childUpgradeRefusal explains why the stored account cannot upgrade the
// child, or returns "" when it may try.
func (a *apiServer) childUpgradeRefusal(state *childState) string {
	if !a.children.online(state.cfg.ID) {
		return childDisplayName(state) + "未连接，无法升级"
	}
	role, roleName := state.client.account()
	if role != "" && role != "admin" {
		if roleName == "" {
			roleName = role
		}
		return fmt.Sprintf("保存的下级账号 %s 在下级控制端的角色是“%s”，只有下级的超级管理员能升级下级控制端；请在“修改”中换成下级的超级管理员账号", state.cfg.Username, roleName)
	}
	return ""
}

func (a *apiServer) childUpgradeInfo(w http.ResponseWriter, r *http.Request, state *childState) {
	if refusal := a.childUpgradeRefusal(state); refusal != "" {
		writeErr(w, http.StatusConflict, errors.New(refusal))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var info struct {
		Version string `json:"version"`
		Sysinfo struct {
			OS   string `json:"os"`
			Arch string `json:"arch"`
		} `json:"sysinfo"`
		Upgrade struct {
			Supported bool   `json:"supported"`
			Busy      bool   `json:"busy"`
			Reason    string `json:"reason"`
		} `json:"upgrade"`
	}
	if _, err := state.client.getJSON(ctx, "/api/server/info", 4<<20, &info); err != nil {
		writeChildError(w, state, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"version": info.Version, "os": info.Sysinfo.OS, "arch": info.Sysinfo.Arch,
		"supported": info.Upgrade.Supported, "busy": info.Upgrade.Busy, "reason": info.Upgrade.Reason})
}

func (a *apiServer) childUpgradeStatus(w http.ResponseWriter, r *http.Request, state *childState) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	var status struct {
		ID              string          `json:"id"`
		State           string          `json:"state"`
		Message         string          `json:"message"`
		PreviousVersion string          `json:"previous_version"`
		NewVersion      string          `json:"new_version"`
		UpdatedAt       json.RawMessage `json:"updated_at,omitempty"`
	}
	if _, err := state.client.getJSON(ctx, "/api/server/upgrade/status", 64<<10, &status); err != nil {
		// The child restarts during an upgrade; the page keeps asking.
		writeChildError(w, state, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// upgradeChildServer takes the program here, forwards it to the child in
// chunks and starts the child's own upgrade, answering with the child's
// reply (202 and the upgrade ID once it has accepted).
func (a *apiServer) upgradeChildServer(w http.ResponseWriter, r *http.Request, state *childState) {
	if refusal := a.childUpgradeRefusal(state); refusal != "" {
		if stagedID := r.Header.Get("X-JarPilot-Staged-Upload"); stagedID != "" {
			if id, _, _, _, err := a.takeStagedUpload(r, stagedID, ".bin"); err == nil {
				_ = os.Remove(filepath.Join(a.paths.UploadsDir(), id))
			}
		}
		writeErr(w, http.StatusConflict, errors.New(refusal))
		return
	}
	fileID, _, size, fields, err := a.receiveUpload(w, r, ".bin")
	if err != nil {
		writeErr(w, requestErrorStatus(http.StatusBadRequest, err), err)
		return
	}
	path := filepath.Join(a.paths.UploadsDir(), fileID)
	defer os.Remove(path)
	if size == 0 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("升级文件为空"))
		return
	}
	a.operationPhase(r, "正在转发到"+childDisplayName(state), 0, 0)
	upload, err := a.sendFileToChild(r, state, "/api/server/upgrade", fileID, path, size, map[string]string{"filename": fields["filename"]})
	if err != nil {
		writeChildError(w, state, err)
		return
	}
	a.operationPhase(r, childDisplayName(state)+"正在校验并准备升级", 0, 0)
	resp, err := state.client.do(r.Context(), childRequest{method: http.MethodPost, uri: "/api/server/upgrade",
		header: http.Header{"X-JarPilot-Staged-Upload": {upload}}, body: []byte{}})
	if err != nil {
		writeChildError(w, state, err)
		return
	}
	a.children.wake(state.cfg.ID)
	writeChildResponse(w, state, resp)
}
