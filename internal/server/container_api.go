package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/spec"
)

const (
	maxContainerSpec = 64 << 10
	// Importing or pulling a large image takes a while.
	containerImageTimeout = 70 * time.Minute
)

// mayDeployContainers lets the pages that add a service look at the images; a
// role may hold that right without seeing anything else of the machine.
func (a *apiServer) mayDeployContainers(r *http.Request) bool {
	if a.accounts == nil {
		return canAddService(a.roleOf(r))
	}
	p := a.principalOf(r)
	roleID := p.RoleID
	if roleID == "" {
		roleID = p.Role
	}
	for _, path := range []string{"/api/nodes/n/containers", "/api/nodes/n/services/app/container"} {
		if roleMayMutate(a.accounts.effectiveRole(roleID, p.Role, http.MethodPost, path), http.MethodPost, path) && a.accounts.actionAllowed(roleID, http.MethodPost, path) {
			return true
		}
	}
	return false
}

func (a *apiServer) containersSupported(w http.ResponseWriter, nodeID string) bool {
	a.hub.mu.Lock()
	entry := a.hub.nodes[nodeID]
	ok := entry != nil && entry.conn != nil && entry.info.Containers
	a.hub.mu.Unlock()
	if !ok {
		writeErr(w, http.StatusConflict, fmt.Errorf("目标 Agent 离线或版本过旧，请先升级并连接"))
	}
	return ok
}

// GET /api/nodes/{id}/containers[?image=ref]
func (a *apiServer) handleContainerInfo(w http.ResponseWriter, r *http.Request, nodeID string) {
	if !a.mayDeployContainers(r) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权部署容器"))
		return
	}
	if !a.containersSupported(w, nodeID) {
		return
	}
	data, err := a.hub.CallT(nodeID, proto.ActionContainerInfo, "", proto.ContainerInfoPayload{Image: r.URL.Query().Get("image")}, 90*time.Second)
	a.writeAgentReply(w, nodeID, data, err, false)
}

// receiveContainerRequest reads the fields of a container operation: with an
// image archive as an upload, otherwise as JSON. The caller removes the upload.
func (a *apiServer) receiveContainerRequest(w http.ResponseWriter, r *http.Request, source *proto.ContainerSource, fields map[string]any) (cleanup func(), ok bool) {
	cleanup = func() {}
	fail := func(err error) (func(), bool) {
		writeErr(w, requestErrorStatus(http.StatusBadRequest, err), err)
		return cleanup, false
	}
	var raw []byte
	multipart := strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data")
	if multipart || r.Header.Get("X-JarPilot-Staged-Upload") != "" {
		id, sha, size, values, err := a.receiveUpload(w, r, ".bin")
		if err != nil {
			return fail(err)
		}
		cleanup = func() { _ = os.Remove(filepath.Join(a.paths.UploadsDir(), id)) }
		*source = proto.ContainerSource{Type: "upload", FileID: id, SHA256: sha, Size: size}
		raw = []byte(values["request"])
	} else {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxContainerSpec))
		if err != nil {
			return fail(err)
		}
		raw = body
	}
	var input struct {
		Source json.RawMessage `json:"source"`
		Fields json.RawMessage `json:"fields"`
	}
	if len(raw) > maxContainerSpec || json.Unmarshal(raw, &input) != nil {
		return fail(fmt.Errorf("容器参数无效"))
	}
	if source.Type == "" {
		var given struct {
			Type     string `json:"type"`
			Path     string `json:"path"`
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if len(input.Source) > 0 && json.Unmarshal(input.Source, &given) != nil {
			return fail(fmt.Errorf("镜像来源无效"))
		}
		switch given.Type {
		case "local", "pull", "path", "history":
		default:
			return fail(fmt.Errorf("镜像来源无效，或缺少上传的镜像包"))
		}
		*source = proto.ContainerSource{Type: given.Type, Path: given.Path, Username: given.Username, Password: given.Password}
	}
	for name, target := range fields {
		var all map[string]json.RawMessage
		if len(input.Fields) > 0 && json.Unmarshal(input.Fields, &all) != nil {
			return fail(fmt.Errorf("容器参数无效"))
		}
		if value, present := all[name]; present {
			if err := json.Unmarshal(value, target); err != nil {
				return fail(fmt.Errorf("容器参数 %s 无效: %w", name, err))
			}
		}
	}
	return cleanup, true
}

// callContainer sends an operation, along with the uploaded archive if any.
func (a *apiServer) callContainer(nodeID, action, service string, source proto.ContainerSource, payload any) (json.RawMessage, error) {
	if source.Type == "upload" {
		return a.callFile(nodeID, action, service, payload, proto.FileTransferTimeout(source.Size)+containerImageTimeout)
	}
	return a.hub.CallT(nodeID, action, service, payload, containerImageTimeout)
}

// POST /api/nodes/{id}/containers
func (a *apiServer) handleContainerDeploy(w http.ResponseWriter, r *http.Request, nodeID string) {
	if !a.containersSupported(w, nodeID) {
		return
	}
	var p proto.ContainerDeployPayload
	cleanup, ok := a.receiveContainerRequest(w, r, &p.ContainerSource, map[string]any{"spec": &p.Spec, "start": &p.Start, "replace": &p.Replace})
	defer func() { cleanup() }()
	if !ok {
		return
	}
	p.Spec.Kind = spec.KindContainer
	if p.Spec.Container == nil || !spec.NameRe.MatchString(p.Spec.Name) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请填写有效的服务名和容器配置"))
		return
	}
	if body, err := json.Marshal(p.Spec); err == nil {
		if err := a.requireServiceCapabilities(nodeID, body, false); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	data, err := a.callContainer(nodeID, proto.ActionContainerDeploy, "", p.ContainerSource, p)
	a.writeAgentReply(w, nodeID, data, err, true)
}

// POST /api/nodes/{id}/services/{name}/container: change or roll back the image
func (a *apiServer) handleContainerUpdate(w http.ResponseWriter, r *http.Request, nodeID, service string) {
	if !a.containersSupported(w, nodeID) {
		return
	}
	var p proto.ContainerUpdatePayload
	cleanup, ok := a.receiveContainerRequest(w, r, &p.ContainerSource, map[string]any{"image": &p.Image, "history_id": &p.HistoryID})
	defer func() { cleanup() }()
	if !ok {
		return
	}
	if (p.Type == "history") != (p.HistoryID != "") || p.HistoryID != "" && !spec.ValidImageID(p.HistoryID) {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("历史镜像无效"))
		return
	}
	data, err := a.callContainer(nodeID, proto.ActionContainerUpdate, service, p.ContainerSource, p)
	a.writeAgentReply(w, nodeID, data, err, true)
}
