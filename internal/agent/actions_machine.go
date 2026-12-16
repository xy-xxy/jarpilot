package agent

// Machine-level actions: files, terminal, time, environment, reboot, Agent itself.

import (
	"encoding/json"
	"errors"
	"fmt"
	"jarpilot/internal/logfile"
	"jarpilot/internal/sysinfo"
	"log"
	"time"

	"jarpilot/internal/proto"
)

func handleMachineArchiveCreate(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.FilePathPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.CreateMachineArchive(p.Path)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleMachineArchiveDelete(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.FilePathPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	if err := c.DeleteMachineArchive(p.Path); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"result": "ok"})
}

func handleMachinePutFile(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.PutFilePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.PutMachineFile(p, downloaders...)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleMachineFileChunk(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.FileChunkPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.MachineFileChunk(p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleMachineFiles(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.MachineFilePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.MachineFiles(p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleTerminalExec(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.TerminalExecPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	result, err := c.runTerminalCommand(p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

func handleTerminalStart(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.TerminalExecPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	result, err := c.terminals.start(c.paths.Base, p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

func handleTerminalRead(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.TerminalReadPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	result, err := c.terminals.read(p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

func handleTerminalStop(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.TerminalStopPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	if err := c.terminals.stop(p.ID); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"result": "ok"})
}

func handleDiskList(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	tool, reason := c.diskTool()
	if tool == nil {
		return json.Marshal(proto.DiskListResult{Reason: reason, Volumes: []proto.DiskVolume{}})
	}
	result, err := tool.List()
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

func handleDiskDirs(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.DiskDirsPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	tool, reason := c.diskTool()
	if tool == nil {
		return nil, errors.New(reason)
	}
	result, err := tool.Dirs(p.Path)
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

func handleDiskMount(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.DiskMountPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	tool, reason := c.diskTool()
	if tool == nil {
		return nil, errors.New(reason)
	}
	result, err := tool.Mount(p)
	if err != nil {
		if p.MountPoint == "" {
			log.Printf("磁盘操作失败 %s %s: %v", p.Action, p.Device, err)
		} else {
			log.Printf("磁盘操作失败 %s %s -> %s: %v", p.Action, p.Device, p.MountPoint, err)
		}
		return nil, err
	}
	switch {
	case result.Unmounted:
		log.Printf("磁盘操作完成 %s %s: 已卸载 %s (%s UUID=%s fstab=%v)", p.Action, result.Device, result.PreviousPoint, result.FSType, result.UUID, result.Persistent)
	case result.PreviousPoint != "" && result.PreviousPoint != result.MountPoint:
		log.Printf("磁盘操作完成 %s %s: %s -> %s (%s UUID=%s formatted=%v fstab=%v)", p.Action, result.Device, result.PreviousPoint, result.MountPoint, result.FSType, result.UUID, result.Formatted, result.Persistent)
	case result.PreviousPoint != "":
		log.Printf("磁盘操作完成 %s %s: %s (原地, %s UUID=%s formatted=%v fstab=%v)", p.Action, result.Device, result.MountPoint, result.FSType, result.UUID, result.Formatted, result.Persistent)
	default:
		log.Printf("磁盘操作完成 %s %s -> %s (%s UUID=%s fstab=%v)", p.Action, result.Device, result.MountPoint, result.FSType, result.UUID, result.Persistent)
	}
	return json.Marshal(result)
}

func handleSystemTimeGet(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	return json.Marshal(currentSystemTime())
}

func handleSystemTimeSet(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.SystemTimePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	result, err := syncSystemTime(p, platformSetZone, platformSetClock, time.Now)
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

func handleMachineEnvGet(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	result, err := readMachineEnv(c.paths)
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

func handleMachineEnvSet(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p MachineEnvPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	c.envMu.Lock()
	defer c.envMu.Unlock()
	current, err := readMachineEnv(c.paths)
	if err != nil {
		return nil, err
	}
	if p.Expected == "" || p.Expected != current.Revision {
		return nil, fmt.Errorf("机器环境变量已变化，请刷新后重试")
	}
	updated, err := writeMachineEnv(c.paths, p.Values)
	if err != nil {
		return nil, err
	}
	return json.Marshal(updated)
}

func handlePing(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

func handleListJavaProcesses(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	processes, err := ListManagedProcesses()
	if err != nil {
		return nil, err
	}
	return json.Marshal(processes)
}

func handleMachineReboot(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	status, err := c.scheduleMachineReboot()
	if err != nil {
		return nil, err
	}
	return json.Marshal(status)
}

func handleMachineRebootStatus(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	return json.Marshal(c.machineRebootStatus())
}

func handleMachineRebootCancel(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	status, err := c.cancelMachineReboot()
	if err != nil {
		return nil, err
	}
	return json.Marshal(status)
}

func handleSysInfo(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	return json.Marshal(sysinfo.Collect(c.paths.Base))
}

func handleAgentUpdate(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.PutFilePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	log.Printf("收到 agent 升级指令 (%d bytes)", p.Size)
	out, err := c.AgentUpdate(p, downloaders...)
	if err != nil {
		log.Printf("agent 升级失败: %v", err)
		return nil, err
	}
	return json.Marshal(out)
}

func handleAgentLog(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.LogsPayload
	if len(msg.Payload) > 0 {
		_ = json.Unmarshal(msg.Payload, &p)
	}
	if p.Lines > 10000 {
		p.Lines = 10000
	}
	file, err := agentLogFileName(p)
	if err != nil {
		return nil, err
	}
	path, err := logfile.Resolve(c.paths.LogsDir(), file)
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

func handleExportSpecs(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	specs := c.mgr.AllSpecs()
	return json.Marshal(map[string]any{"specs": specs, "node": c.cfg.NodeName})
}
