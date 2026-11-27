package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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

type childServerInfo struct {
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

func childInfo(ctx context.Context, state *childState) (childServerInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var info childServerInfo
	_, err := state.client.getJSON(ctx, "/api/server/info", 4<<20, &info)
	return info, err
}

func (a *apiServer) childUpgradeInfo(w http.ResponseWriter, r *http.Request, state *childState) {
	if refusal := a.childUpgradeRefusal(state); refusal != "" {
		writeErr(w, http.StatusConflict, errors.New(refusal))
		return
	}
	info, err := childInfo(r.Context(), state)
	if err != nil {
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
	// Name a wrong file here, before sending it: an older child only says
	// that the file is not a jarpilot-server program.
	a.operationPhase(r, "正在检查升级文件", 0, 0)
	info, err := childInfo(r.Context(), state)
	if err != nil {
		writeChildError(w, state, err)
		return
	}
	check := a.checkServerProgram
	if check == nil {
		check = serverProgramProblem
	}
	if problem := check(path, info.Sysinfo.OS, info.Sysinfo.Arch, childDisplayName(state)); problem != "" {
		writeErr(w, http.StatusBadRequest, errors.New(problem))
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
	if resp.StatusCode == http.StatusBadRequest {
		message := readChildError(resp)
		if strings.HasPrefix(message, oldServerProgramRefusal) {
			message = oldChildUnreadable(state, info.Sysinfo.OS, info.Sysinfo.Arch)
		} else if childInfectedReply(message) {
			message = childInfected(state)
		}
		writeErr(w, http.StatusBadRequest, errors.New(message))
		return
	}
	writeChildResponse(w, state, resp)
}

// childInfectedReply recognises a child refusing the forwarded program because
// its antivirus judged it a threat: a child before 0.66.2 replies with the
// Windows error itself, in English or Chinese, a newer one with infectedFile.
func childInfectedReply(message string) bool {
	return strings.Contains(message, "contains a virus") || strings.Contains(message, "包含病毒") || strings.Contains(message, infectedVerdict)
}

// childInfected names the child whose antivirus refused the program, since a
// child's own message cannot tell it apart from the parent's machine.
func childInfected(state *childState) string {
	return childDisplayName(state) + "所在机器的杀毒软件（Windows 上通常是 Microsoft Defender）把收到的新程序" + infectedVerdict +
		"并拦截了，可能已隔离，下级读不了它，下级控制端没有任何改动。一级已核对过这是正确的 jarpilot-server，转发时也逐片核对了下级保存的内容。" +
		infectedAdvice("下级机器", "下级控制端")
}

// oldServerProgramRefusal is how a child before 0.66.1 refuses an upgrade
// file it cannot read, even when the file is the right program.
const oldServerProgramRefusal = "请选择构建好的 jarpilot-server 二进制"

func oldChildUnreadable(state *childState, goos, goarch string) string {
	message := fmt.Sprintf("%s没能读取收到的新程序。一级已确认它是 %s/%s 的 jarpilot-server，转发时也逐片核对了下级保存的内容，所以不是选错了文件；旧版下级把“读不了文件”也报成“请选择构建好的 jarpilot-server 二进制”。", childDisplayName(state), goos, goarch)
	if goos == "windows" {
		return message + "在 Windows 上，这通常是杀毒或安全软件拦截或隔离了刚写入的新程序（jarpilot-server.exe.new-….exe）：请在下级机器的杀毒软件里查看拦截、隔离记录并放行，或把下级控制端程序所在目录加入信任区，然后重试；也可以在下级机器上手工替换程序。"
	}
	return message + "请检查下级机器上的安全软件、磁盘空间和程序目录权限，然后重试；也可以在下级机器上手工替换程序。"
}
