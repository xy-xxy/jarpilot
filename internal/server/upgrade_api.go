package server

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
)

func (a *apiServer) handleServerUpgrade(w http.ResponseWriter, r *http.Request) {
	if a.roleOf(r) != "admin" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅管理账号可升级控制端"))
		return
	}
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	if active := a.operations.others(r); len(active) > 0 {
		writeErr(w, http.StatusConflict, fmt.Errorf("仍有 %d 项用户操作正在执行，请先到“操作任务”查看", len(active)))
		return
	}
	if err := a.updater.begin(); err != nil {
		code := http.StatusServiceUnavailable
		if errors.Is(err, errUpgradeBusy) {
			code = http.StatusConflict
		}
		writeErr(w, code, err)
		return
	}
	defer a.updater.release()
	id, sha, size, _, err := a.receiveUpload(w, r, ".bin")
	if err != nil {
		writeErr(w, requestErrorStatus(http.StatusBadRequest, err), err)
		return
	}
	src := filepath.Join(a.paths.UploadsDir(), id)
	defer os.Remove(src)
	if active := a.operations.others(r); len(active) > 0 {
		writeErr(w, http.StatusConflict, fmt.Errorf("上传期间又有 %d 项用户操作开始执行，请先等待完成", len(active)))
		return
	}
	if size == 0 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("升级文件为空"))
		return
	}
	p, err := a.updater.prepare(src, sha, size, a.principalOf(r).Username)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"result": "updating", "upgrade_id": p.ID, "new_version": p.NewVersion, "sha256": p.SHA256})
	a.updater.commit(p)
}

func (a *apiServer) handleServerUpgradeStatus(w http.ResponseWriter, r *http.Request) {
	if a.roleOf(r) != "admin" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅管理账号可查看控制端升级状态"))
		return
	}
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	p := a.updater.Status()
	// Do not expose internal executable or helper paths through the web status API.
	writeJSON(w, http.StatusOK, map[string]any{"id": p.ID, "state": p.State, "message": p.Message,
		"previous_version": p.PreviousVersion, "new_version": p.NewVersion, "updated_at": p.UpdatedAt})
}
