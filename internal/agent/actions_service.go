package agent

// Managed service lifecycle, JAR deployment, backups and logs.

import (
	"encoding/json"
	"fmt"
	"jarpilot/internal/logfile"
	"log"
	"os"

	"jarpilot/internal/proto"
)

func handleJarPreflight(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var spec ServiceSpec
	if err := json.Unmarshal(msg.Payload, &spec); err != nil {
		return nil, err
	}
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	if _, err := os.Stat(spec.JarPath); err != nil {
		return nil, fmt.Errorf("读取目标 JAR 失败: %w", err)
	}
	result, err := CheckJarCompatibility(&spec, c.cfg, spec.JarPath)
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

func handleClearLogs(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.LogsPayload
	if len(msg.Payload) > 0 {
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
	}
	switch msg.Action {
	case proto.ActionClearLogs:
		return okResult(c.ClearLogs(msg.Name, p))
	case proto.ActionAgentLogClear:
		return okResult(c.ClearAgentLog(p))
	default:
		return okResult(c.ClearNginxLog(p))
	}
}

func handleInspectExisting(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p struct {
		PID int `json:"pid"`
	}
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := InspectExisting(p.PID)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleAddExisting(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p ExistingServicePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	if err := c.mgr.RegisterExisting(p); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"result": "created", "adopted": p.PID > 0})
}

func handleList(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	return json.Marshal(c.mgr.List())
}

func handleGet(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	sup, err := c.mgr.Get(msg.Name)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"spec": sup.Spec(), "status": sup.Status()})
}

func handleAdd(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var spec ServiceSpec
	if err := json.Unmarshal(msg.Payload, &spec); err != nil {
		return nil, err
	}
	if spec.Container != nil {
		return nil, fmt.Errorf("容器服务请在“添加服务 → 容器”部署")
	}
	if err := c.mgr.Add(&spec); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"result": "created"})
}

func handleUpsert(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var spec ServiceSpec
	if err := json.Unmarshal(msg.Payload, &spec); err != nil {
		return nil, err
	}
	if msg.Name != "" {
		spec.Name = msg.Name
	}
	created, err := c.mgr.Upsert(&spec)
	if err != nil {
		return nil, err
	}
	result := "updated"
	if created {
		result = "created"
	}
	return json.Marshal(map[string]string{"result": result})
}

func handleRemove(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.RemovePayload
	if len(msg.Payload) > 0 {
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, fmt.Errorf("删除参数无效: %w", err)
		}
	}
	out, err := c.RemoveService(msg.Name, p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleRemovePlan(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	plan, err := c.RemovePlan(msg.Name)
	if err != nil {
		return nil, err
	}
	return json.Marshal(plan)
}

func handleStart(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	sup, err := c.mgr.Get(msg.Name)
	if err != nil {
		return nil, err
	}
	switch msg.Action {
	case proto.ActionStart:
		err = c.mgr.StartWithDependencies(msg.Name)
	case proto.ActionStop:
		err = sup.Stop()
	default:
		err = c.mgr.RestartWithDependencies(msg.Name)
	}
	return okResult(err)
}

func handleUpdateJar(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.UpdateJarPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	log.Printf("收到 jar 更新指令: %s (%d bytes)", msg.Name, p.Size)
	out, err := c.UpdateJar(msg.Name, p, downloaders...)
	if err != nil {
		log.Printf("jar 更新失败 %s: %v", msg.Name, err)
		return nil, err
	}
	log.Printf("jar 更新完成 %s (备份 %v)", msg.Name, out["backup"])
	return json.Marshal(out)
}

func handleDeleteBackup(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.DeleteBackupPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.DeleteBackup(msg.Name, p)
	if err != nil {
		return nil, err
	}
	log.Printf("已删除备份 %s scope=%q file=%s", msg.Name, p.Scope, p.File)
	return json.Marshal(out)
}

func handleBackups(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	infos, err := c.ListBackups(msg.Name)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"backups": infos})
}

func handleSetBackupNote(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.BackupNotePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.SetBackupNote(msg.Name, p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleRollback(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.RollbackPayload
	if len(msg.Payload) > 0 {
		_ = json.Unmarshal(msg.Payload, &p)
	}
	out, err := c.Rollback(msg.Name, p)
	if err != nil {
		log.Printf("回滚失败 %s: %v", msg.Name, err)
		return nil, err
	}
	log.Printf("回滚完成 %s -> %v", msg.Name, out["restored"])
	return json.Marshal(out)
}

func handleLogs(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	sup, err := c.mgr.Get(msg.Name)
	if err != nil {
		return nil, err
	}
	var p proto.LogsPayload
	if len(msg.Payload) > 0 {
		_ = json.Unmarshal(msg.Payload, &p)
	}
	if p.Lines > 10000 {
		p.Lines = 10000
	}
	if sup.isContainer() && p.File == "" && !p.Prev {
		lines, err := c.containerLogs(sup, p.Lines)
		if err != nil {
			return nil, err
		}
		logfile.Decode(lines, p.Encoding)
		return json.Marshal(map[string]any{"lines": lines})
	}
	base := c.paths.LogsDir()
	file := msg.Name + ".log"
	if p.File != "" {
		// 查看服务目录内任意日志文件（logback 滚动文件等）
		base, err = c.serviceBaseDir(sup)
		if err != nil {
			return nil, err
		}
		file = p.File
	} else if p.Prev && !sup.isContainer() {
		file += ".1"
	}
	path, err := containedPath(base, file)
	if err != nil {
		return nil, err
	}
	lines, err := logfile.ReadLastLines(path, p.Lines)
	if err != nil {
		return nil, err
	}
	logfile.Decode(lines, p.Encoding)
	return json.Marshal(map[string]any{"lines": lines})
}
