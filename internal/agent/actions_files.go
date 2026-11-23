package agent

// Service directory and frontend file actions.

import (
	"encoding/json"
	"log"

	"jarpilot/internal/proto"
)

func handlePutFile(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.PutFilePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.PutFile(msg.Name, p, downloaders...)
	if err != nil {
		log.Printf("文件推送失败 %s: %v", msg.Name, err)
		return nil, err
	}
	log.Printf("文件推送完成 %s -> %v", msg.Name, out["path"])
	return json.Marshal(out)
}

func handleListFiles(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.FilePathPayload
	if len(msg.Payload) > 0 {
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
	}
	if p.Tree {
		out, err := c.ListFileTree(msg.Name, p)
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	}
	files, err := c.ListFiles(msg.Name, p.Scope)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"files": files})
}

func handleWebBackup(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.FilePathPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	var out map[string]any
	var err error
	if msg.Action == proto.ActionWebBackup {
		out, err = c.PrepareWebBackup(msg.Name, p.Scope, p.Note)
	} else {
		out, err = c.ListWebBackups(msg.Name, p.Scope)
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleWebRollback(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.WebRollbackPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.RollbackWebDir(msg.Name, p)
	if err != nil {
		return nil, err
	}
	log.Printf("前端目录已回滚 %s scope=%q file=%s", msg.Name, p.Scope, p.File)
	return json.Marshal(out)
}

func handleRenameDir(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.RenameDirPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.RenameWebDir(msg.Name, p)
	if err != nil {
		return nil, err
	}
	log.Printf("前端目录重命名 %s: %v -> %v", msg.Name, out["from"], out["to"])
	return json.Marshal(out)
}

func handleReadFile(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.FilePathPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.ReadFile(msg.Name, p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleReadFileChunk(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.FileChunkPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.ReadServiceFileChunk(msg.Name, p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleRenameFile(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.RenameFilePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.RenameFile(msg.Name, p)
	if err != nil {
		return nil, err
	}
	log.Printf("已重命名文件 %s/%s -> %s", msg.Name, p.Path, p.NewName)
	return json.Marshal(out)
}

func handleCreateDir(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.FilePathPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.CreateServiceDir(msg.Name, p.Path)
	if err != nil {
		return nil, err
	}
	log.Printf("已创建服务文件夹 %s/%s", msg.Name, p.Path)
	return json.Marshal(out)
}

func handleMoveFile(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.MoveFilePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.MoveServiceFile(msg.Name, p)
	if err != nil {
		return nil, err
	}
	log.Printf("已移动服务文件 %s/%s -> %s", msg.Name, p.Path, p.Destination)
	return json.Marshal(out)
}

func handleDeleteFile(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.FilePathPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.DeleteFile(msg.Name, p)
	if err != nil {
		return nil, err
	}
	log.Printf("已删除文件 %s/%s", msg.Name, p.Path)
	return json.Marshal(out)
}

func handleWriteFile(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.WriteFilePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.WriteFile(msg.Name, p)
	if err != nil {
		log.Printf("在线编辑写入失败 %s %s: %v", msg.Name, p.Path, err)
		return nil, err
	}
	log.Printf("在线编辑已保存 %s %s", msg.Name, p.Path)
	return json.Marshal(out)
}
