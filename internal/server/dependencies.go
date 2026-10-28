package server

import (
	"encoding/json"
	"fmt"
)

// Older Agents ignore unknown JSON fields. Reject unsupported service options
// before forwarding so configuration is never silently discarded.
func (a *apiServer) requireServiceCapabilities(nodeID string, body []byte, nested bool) error {
	var payload struct {
		DependsOn   []string          `json:"depends_on"`
		WebDirNotes map[string]string `json:"web_dir_notes"`
		Spec        struct {
			DependsOn   []string          `json:"depends_on"`
			WebDirNotes map[string]string `json:"web_dir_notes"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return err
	}
	dependencies := payload.DependsOn
	notes := payload.WebDirNotes
	if nested {
		dependencies = payload.Spec.DependsOn
		notes = payload.Spec.WebDirNotes
	}
	if len(dependencies) == 0 && len(notes) == 0 {
		return nil
	}
	a.hub.mu.Lock()
	entry := a.hub.nodes[nodeID]
	dependencyReady := entry != nil && entry.conn != nil && entry.info.StartDependencies
	notesReady := entry != nil && entry.conn != nil && entry.info.WebDirNotes
	a.hub.mu.Unlock()
	if len(dependencies) > 0 && !dependencyReady {
		return fmt.Errorf("启动依赖需要目标机器升级到支持该功能的 Agent 后再保存")
	}
	if len(notes) > 0 && !notesReady {
		return fmt.Errorf("前端目录备注需要目标机器升级到支持该功能的 Agent 后再保存")
	}
	return nil
}
