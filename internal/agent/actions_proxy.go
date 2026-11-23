package agent

// Reverse proxy (nginx/Crest) actions.

import (
	"encoding/json"
	"log"

	"jarpilot/internal/proto"
)

func handleNginxGet(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	out, err := c.NginxGet()
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleCrestConsoleInfo(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	_, path, err := c.crestConsoleTarget()
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"path": path})
}

func handleNginxDiscover(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	out, err := DiscoverRunningProxy()
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"processes": out})
}

func handleNginxSet(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p NginxConfig
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.NginxSet(p)
	if err != nil {
		return nil, err
	}
	log.Printf("nginx 配置已更新: %+v", p)
	return json.Marshal(out)
}

func handleNginxFiles(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.FilePathPayload
	if len(msg.Payload) > 0 {
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
	}
	var out map[string]any
	var err error
	if p.Tree {
		out, err = c.NginxFileTree(p)
	} else {
		out, err = c.NginxFiles()
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleNginxRead(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.FilePathPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.NginxRead(p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleNginxReadChunk(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.FileChunkPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.ReadNginxFileChunk(p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleNginxWrite(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.WriteFilePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.NginxWrite(p)
	if err != nil {
		return nil, err
	}
	log.Printf("nginx 配置文件已保存: %s", p.Path)
	return json.Marshal(out)
}

func handleNginxPutFile(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.PutFilePayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.NginxPutFile(p, downloaders...)
	if err != nil {
		log.Printf("反向代理文件上传失败 %s: %v", p.Path, err)
		return nil, err
	}
	log.Printf("反向代理文件已上传: %v", out["path"])
	return json.Marshal(out)
}

func handleNginxLogList(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	out, err := c.NginxLogList()
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleNginxLogTail(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var pp proto.LogsPayload
	if len(msg.Payload) > 0 {
		_ = json.Unmarshal(msg.Payload, &pp)
	}
	out, err := c.NginxLogTail(pp)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleNginxDeleteFile(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var pp proto.FilePathPayload
	if err := json.Unmarshal(msg.Payload, &pp); err != nil {
		return nil, err
	}
	out, err := c.NginxDeleteFile(pp)
	if err != nil {
		return nil, err
	}
	log.Printf("反代配置文件已删除: %s", pp.Path)
	return json.Marshal(out)
}

func handleNginxRenameFile(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var pp proto.RenameFilePayload
	if err := json.Unmarshal(msg.Payload, &pp); err != nil {
		return nil, err
	}
	out, err := c.NginxRenameFile(pp)
	if err != nil {
		return nil, err
	}
	log.Printf("反代配置文件已重命名: %s -> %s", pp.Path, out["path"])
	return json.Marshal(out)
}

func handleNginxRenameDir(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var pp proto.RenameFilePayload
	if err := json.Unmarshal(msg.Payload, &pp); err != nil {
		return nil, err
	}
	out, err := c.NginxRenameDir(pp)
	if err != nil {
		return nil, err
	}
	log.Printf("反代配置目录已重命名: %s -> %s", pp.Path, out["path"])
	return json.Marshal(out)
}

func handleNginxDeleteDir(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var pp proto.FilePathPayload
	if err := json.Unmarshal(msg.Payload, &pp); err != nil {
		return nil, err
	}
	out, err := c.NginxDeleteDir(pp)
	if err != nil {
		return nil, err
	}
	log.Printf("反代配置目录已删除: %s", pp.Path)
	return json.Marshal(out)
}

func handleNginxExec(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.NginxExecPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.NginxExec(p)
	if err != nil {
		return nil, err
	}
	log.Printf("nginx %s 执行: ok=%v", p.Op, out["ok"])
	return json.Marshal(out)
}
