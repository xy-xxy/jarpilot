package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"jarpilot/internal/proto"
)

func (a *apiServer) machineFilesAllowed(r *http.Request) bool {
	if a.accounts == nil {
		return canManage(a.roleOf(r))
	}
	p := a.principalOf(r)
	roleID := p.RoleID
	if roleID == "" {
		roleID = p.Role
	}
	return a.accounts.actionAllowed(roleID, http.MethodPost, "/api/nodes/n/machine-files")
}

func (a *apiServer) streamMachineFolder(w http.ResponseWriter, r *http.Request, nodeID string) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 GET"))
		return
	}
	if !a.machineFilesAllowed(r) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权下载机器文件夹"))
		return
	}
	folder := r.URL.Query().Get("path")
	if folder == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请选择文件夹"))
		return
	}
	data, err := a.hub.CallT(nodeID, proto.ActionMachineArchiveCreate, "", proto.FilePathPayload{Path: folder}, 30*time.Minute)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	var archive struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(data, &archive); err != nil || archive.Path == "" {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("Agent 返回的压缩包无效"))
		return
	}
	defer func() {
		_, _ = a.hub.CallT(nodeID, proto.ActionMachineArchiveDelete, "", proto.FilePathPayload{Path: archive.Path}, 30*time.Second)
	}()
	copy := r.Clone(r.Context())
	u := *r.URL
	query := u.Query()
	query.Set("path", archive.Path)
	query.Set("download_name", path.Base(strings.ReplaceAll(strings.TrimRight(folder, "/\\"), "\\", "/"))+".zip")
	u.RawQuery = query.Encode()
	copy.URL = &u
	a.streamAgentFile(w, copy, nodeID, "", proto.ActionMachineFileChunk, "")
}

func (a *apiServer) handleMachineFiles(w http.ResponseWriter, r *http.Request, nodeID string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	if !a.machineFilesAllowed(r) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权管理机器文件"))
		return
	}
	var p proto.MachineFilePayload
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	data, err := a.hub.CallT(nodeID, proto.ActionMachineFiles, "", p, 2*time.Minute)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func (a *apiServer) handleMachineFileUpload(w http.ResponseWriter, r *http.Request, nodeID string) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	if !a.machineFilesAllowed(r) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权上传机器文件"))
		return
	}
	id, sha, size, fields, err := a.receiveUpload(w, r, ".bin")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer os.Remove(filepath.Join(a.paths.UploadsDir(), id))
	if fields["path"] == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("缺少目标绝对路径"))
		return
	}
	payload := proto.PutFilePayload{FileID: id, SHA256: sha, Size: size, Path: fields["path"], Replace: fields["replace"] == "1"}
	data, err := a.callFile(nodeID, proto.ActionMachinePutFile, "", payload, proto.FileTransferTimeout(size)+10*time.Minute)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}
