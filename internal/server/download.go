package server

import (
	"encoding/json"
	"fmt"
	"time"

	"jarpilot/internal/proto"
)

// fileDownloadBase never uses the browser's Host/forwarded headers: a browser
// may be on localhost or supply an arbitrary host that must not receive tokens.
func (a *apiServer) fileDownloadBase() (string, error) {
	if a.cfg.PublicURL != "" {
		return proto.NormalizeDownloadBase(a.cfg.PublicURL)
	}
	return "", nil // Reverse agents use their own server_url by default.
}

func (a *apiServer) callFile(nodeID, action, name string, payload any, timeout time.Duration) (json.RawMessage, error) {
	a.hub.mu.Lock()
	e := a.hub.nodes[nodeID]
	var conn *agentConn
	supported := false
	if e != nil {
		conn, supported = e.conn, e.info.ControlFiles
	}
	a.hub.mu.Unlock()
	if conn == nil {
		return nil, fmt.Errorf("节点 %q 当前离线", nodeID)
	}
	base, transferID := "", ""
	var fileID string
	var size int64
	switch p := payload.(type) {
	case proto.UpdateJarPayload:
		fileID, size = p.FileID, p.Size
	case proto.PutFilePayload:
		fileID, size = p.FileID, p.Size
	case proto.JdkInstallPayload:
		fileID, size = p.FileID, p.Size
	case proto.JdkCertImportPayload:
		fileID, size = p.FileID, p.Size
	case proto.NacosInstallPayload:
		fileID, size = p.FileID, p.Size
	case proto.BinaryServiceInstallPayload:
		fileID, size = p.FileID, p.Size
	default:
		return nil, fmt.Errorf("不支持的文件传输类型")
	}
	if a.operations != nil {
		a.operations.startFileTransfer(fileID, a.hub.NodeLabel(nodeID), size)
	}
	if supported {
		var progress func(int64)
		if a.operations != nil {
			progress = func(bytes int64) { a.operations.fileProgress(fileID, bytes) }
		}
		id, cleanup, err := conn.allowFile(a.paths.UploadsDir(), fileID, size, timeout, progress)
		if err != nil {
			return nil, err
		}
		defer cleanup()
		transferID = id
		if action == proto.ActionAgentUpdate {
			conn.setFileChunkLimit(id, proto.AgentUpgradeChunkSize)
		}
	} else {
		if conn.localHost != "" {
			return nil, fmt.Errorf("该 Agent 不支持正向 TCP 文件传输，请先升级 Agent")
		}
		var err error
		base, err = a.fileDownloadBase()
		if err != nil {
			return nil, err
		}
	}
	switch p := payload.(type) {
	case proto.UpdateJarPayload:
		p.DownloadBaseURL = base
		p.TransferID = transferID
		payload = p
	case proto.PutFilePayload:
		p.DownloadBaseURL = base
		p.TransferID = transferID
		payload = p
	case proto.JdkInstallPayload:
		p.DownloadBaseURL = base
		p.TransferID = transferID
		payload = p
	case proto.JdkCertImportPayload:
		p.DownloadBaseURL = base
		p.TransferID = transferID
		payload = p
	case proto.NacosInstallPayload:
		p.DownloadBaseURL = base
		p.TransferID = transferID
		payload = p
	case proto.BinaryServiceInstallPayload:
		p.DownloadBaseURL = base
		p.TransferID = transferID
		payload = p
	}
	return a.hub.callConn(conn, action, name, payload, timeout)
}
