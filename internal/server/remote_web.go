package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"

	"jarpilot/internal/agent"
	"jarpilot/internal/proto"
	"jarpilot/internal/securefile"
)

// A remote frontend is linked to a service but always operated on the target
// Agent. The target Agent's own service definition remains the path authority.
type remoteWebLink struct {
	ID            string `json:"id"`
	SourceNode    string `json:"source_node"`
	SourceService string `json:"source_service"`
	TargetNode    string `json:"target_node"`
	TargetService string `json:"target_service"`
	Scope         string `json:"scope"`
	Path          string `json:"path"`
	Managed       bool   `json:"managed,omitempty"`
}

func (a *apiServer) readRemoteWebLinks() ([]remoteWebLink, error) {
	data, err := securefile.ReadFile(a.paths.RemoteWebLinks())
	if os.IsNotExist(err) {
		return []remoteWebLink{}, nil
	}
	if err != nil {
		return nil, err
	}
	var links []remoteWebLink
	if err := json.Unmarshal(data, &links); err != nil {
		return nil, fmt.Errorf("远程前端关联配置无效: %w", err)
	}
	return links, nil
}

func (a *apiServer) writeRemoteWebLinks(links []remoteWebLink) error {
	data, err := json.MarshalIndent(links, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(a.paths.Base, ".remote-web-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), a.paths.RemoteWebLinks())
}

func remoteWebID(sourceNode, sourceService, targetNode, targetService, scope string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{sourceNode, sourceService, targetNode, targetService, scope}, "\x00")))
	return hex.EncodeToString(sum[:8])
}

func managedWebName(targetNode, directory string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{targetNode, directory}, "\x00")))
	return "jp-web-" + hex.EncodeToString(sum[:8])
}

func remoteAbsolutePath(goos, directory string) bool {
	if goos == "windows" {
		return len(directory) >= 3 && ((directory[0] >= 'A' && directory[0] <= 'Z') || (directory[0] >= 'a' && directory[0] <= 'z')) && directory[1] == ':' && (directory[2] == '\\' || directory[2] == '/') || strings.HasPrefix(directory, `\\`)
	}
	return strings.HasPrefix(directory, "/")
}

func (a *apiServer) handleRemoteWeb(w http.ResponseWriter, r *http.Request, parts []string) {
	sourceNode, sourceService := parts[0], parts[2]
	if len(parts) == 4 && r.Method == http.MethodGet {
		a.remoteWebMu.Lock()
		links, err := a.readRemoteWebLinks()
		a.remoteWebMu.Unlock()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		selected := []remoteWebLink{}
		for _, link := range links {
			if link.SourceNode == sourceNode && link.SourceService == sourceService && a.canViewNode(a.principalOf(r), link.TargetNode) {
				selected = append(selected, link)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"links": selected})
		return
	}
	if !canManageFilesAndBackups(a.roleOf(r)) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权管理远程前端目录"))
		return
	}
	if len(parts) == 5 && r.Method == http.MethodDelete {
		a.remoteWebMu.Lock()
		links, err := a.readRemoteWebLinks()
		if err != nil {
			a.remoteWebMu.Unlock()
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		index := -1
		for i, link := range links {
			if link.ID == parts[4] && link.SourceNode == sourceNode && link.SourceService == sourceService {
				index = i
				break
			}
		}
		if index < 0 {
			a.remoteWebMu.Unlock()
			writeErr(w, http.StatusNotFound, fmt.Errorf("远程前端关联不存在"))
			return
		}
		removed := links[index]
		if !a.canViewNode(a.principalOf(r), removed.TargetNode) {
			a.remoteWebMu.Unlock()
			writeErr(w, http.StatusNotFound, fmt.Errorf("远程前端关联不存在"))
			return
		}
		links = append(links[:index], links[index+1:]...)
		stillUsed := false
		for _, link := range links {
			if link.TargetNode == removed.TargetNode && link.TargetService == removed.TargetService {
				stillUsed = true
				break
			}
		}
		err = a.writeRemoteWebLinks(links)
		a.remoteWebMu.Unlock()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if removed.Managed && !stillUsed {
			// Removing the managed definition never removes the frontend files.
			_, _ = a.hub.Call(removed.TargetNode, proto.ActionRemove, removed.TargetService, nil)
		}
		writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
		return
	}
	if len(parts) != 4 || r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("远程前端关联只支持 GET、POST 或按 ID 删除"))
		return
	}
	var input struct {
		TargetNode    string `json:"target_node"`
		TargetService string `json:"target_service"`
		Scope         string `json:"scope"`
		Path          string `json:"path"`
	}
	if err := decodeDBJSON(r, &input); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if input.TargetNode == "" || input.TargetNode == sourceNode {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请选择另一台目标机器"))
		return
	}
	if !a.canViewNode(a.principalOf(r), input.TargetNode) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("目标机器不存在"))
		return
	}
	if _, err := a.hub.Call(sourceNode, proto.ActionGet, sourceService, nil); err != nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("读取来源服务失败: %w", err))
		return
	}
	a.hub.mu.Lock()
	target := a.hub.nodes[input.TargetNode]
	ready := target != nil && target.conn != nil
	var targetOS string
	var canCreate bool
	if ready {
		targetOS, canCreate = target.info.OS, target.info.FrontendOnly
	}
	a.hub.mu.Unlock()
	if !ready {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("目标机器不在线"))
		return
	}
	link := remoteWebLink{SourceNode: sourceNode, SourceService: sourceService, TargetNode: input.TargetNode}
	if input.TargetService == "" {
		if !canCreate || !remoteAbsolutePath(targetOS, input.Path) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("目标 Agent 需更新，且前端目录必须是该机器上的绝对路径"))
			return
		}
		link.TargetService = managedWebName(input.TargetNode, input.Path)
		link.Path, link.Scope, link.Managed = input.Path, "web:0", true
		site := agent.ServiceSpec{Name: link.TargetService, Label: sourceService + " 前端资源", FrontendOnly: true, WorkDir: input.Path, WebDirs: []string{input.Path}}
		if _, err := a.hub.Call(input.TargetNode, proto.ActionAdd, "", site); err != nil {
			data, lookupErr := a.hub.Call(input.TargetNode, proto.ActionGet, link.TargetService, nil)
			var existing struct {
				Spec agent.ServiceSpec `json:"spec"`
			}
			if lookupErr != nil || json.Unmarshal(data, &existing) != nil || !existing.Spec.FrontendOnly || len(existing.Spec.WebDirs) != 1 || existing.Spec.WebDirs[0] != input.Path {
				writeErr(w, http.StatusBadGateway, fmt.Errorf("在目标机器登记前端目录失败: %w", err))
				return
			}
		}
	} else {
		if !validWebBackupScope(input.Scope) {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("目标前端目录 scope 无效"))
			return
		}
		index := 0
		if input.Scope != "web" {
			index, _ = strconv.Atoi(strings.TrimPrefix(input.Scope, "web:"))
		}
		data, err := a.hub.Call(input.TargetNode, proto.ActionGet, input.TargetService, nil)
		if err != nil {
			writeErr(w, http.StatusBadGateway, fmt.Errorf("读取目标服务失败: %w", err))
			return
		}
		var existing struct {
			Spec agent.ServiceSpec `json:"spec"`
		}
		if err := json.Unmarshal(data, &existing); err != nil || index >= len(existing.Spec.WebDirs) || existing.Spec.WebDirs[index] == "" {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("目标服务没有该前端目录"))
			return
		}
		link.TargetService, link.Scope, link.Path = input.TargetService, "web:"+strconv.Itoa(index), existing.Spec.WebDirs[index]
	}
	link.ID = remoteWebID(sourceNode, sourceService, link.TargetNode, link.TargetService, link.Scope)
	a.remoteWebMu.Lock()
	links, err := a.readRemoteWebLinks()
	if err == nil {
		for _, current := range links {
			if current.ID == link.ID {
				a.remoteWebMu.Unlock()
				writeJSON(w, http.StatusOK, current)
				return
			}
		}
		links = append(links, link)
		err = a.writeRemoteWebLinks(links)
	}
	a.remoteWebMu.Unlock()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, link)
}

func (a *apiServer) removeRemoteWebSource(sourceNode, sourceService string) error {
	a.remoteWebMu.Lock()
	links, err := a.readRemoteWebLinks()
	if err != nil {
		a.remoteWebMu.Unlock()
		return err
	}
	remaining := make([]remoteWebLink, 0, len(links))
	removed := []remoteWebLink{}
	for _, link := range links {
		if link.SourceNode == sourceNode && link.SourceService == sourceService {
			removed = append(removed, link)
		} else {
			remaining = append(remaining, link)
		}
	}
	if len(removed) > 0 {
		err = a.writeRemoteWebLinks(remaining)
	}
	a.remoteWebMu.Unlock()
	if err != nil {
		return err
	}
	cleaned := map[string]bool{}
	for _, link := range removed {
		if !link.Managed {
			continue
		}
		key := link.TargetNode + "\x00" + link.TargetService
		if cleaned[key] {
			continue
		}
		cleaned[key] = true
		used := false
		for _, other := range remaining {
			if other.TargetNode == link.TargetNode && other.TargetService == link.TargetService {
				used = true
				break
			}
		}
		if !used {
			if _, err := a.hub.Call(link.TargetNode, proto.ActionRemove, link.TargetService, nil); err != nil {
				log.Printf("清理节点 %s 的远程前端管理条目 %s 失败: %v", link.TargetNode, link.TargetService, err)
			}
		}
	}
	return nil
}

func (a *apiServer) remoteWebTargetLinked(nodeID, service string) (bool, error) {
	a.remoteWebMu.Lock()
	defer a.remoteWebMu.Unlock()
	links, err := a.readRemoteWebLinks()
	if err != nil {
		return false, err
	}
	for _, link := range links {
		if link.TargetNode == nodeID && link.TargetService == service {
			return true, nil
		}
	}
	return false, nil
}
