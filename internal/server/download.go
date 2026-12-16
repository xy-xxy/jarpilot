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
	if action != proto.ActionAgentUpdate {
		release, err := a.hub.beginNodeMutation(nodeID)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	a.hub.mu.Lock()
	e := a.hub.nodes[nodeID]
	var conn *agentConn
	supported, replyPaused := false, false
	version := ""
	if e != nil {
		conn, supported, replyPaused = e.conn, e.info.ControlFiles, e.info.TransferPause
		version = e.info.Version
	}
	a.hub.mu.Unlock()
	if conn == nil {
		return nil, fmt.Errorf("节点 %q 当前离线", nodeID)
	}
	base, transferID := "", ""
	var cancelled chan struct{}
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
	case proto.TomcatInstallPayload:
		fileID, size = p.FileID, p.Size
	case proto.BinaryServiceInstallPayload:
		fileID, size = p.FileID, p.Size
	case proto.ContainerDeployPayload:
		fileID, size = p.FileID, p.Size
	case proto.ContainerUpdatePayload:
		fileID, size = p.FileID, p.Size
	case proto.SystemPkgPreflightPayload:
		fileID, size = p.FileID, p.Size
	default:
		return nil, fmt.Errorf("不支持的文件传输类型")
	}
	// pause follows the pauses of this operation from here on: what an earlier
	// machine of the batch spent paused is not this one's.
	var pause func() (<-chan struct{}, time.Duration)
	if a.operations != nil {
		a.operations.startFileTransfer(fileID, a.hub.NodeLabel(nodeID), size)
		a.operations.estimateFileWorkers(fileID, version, size)
		_, before := a.operations.filePause(fileID)
		pause = func() (<-chan struct{}, time.Duration) {
			resumed, total := a.operations.filePause(fileID)
			return resumed, total - before
		}
	}
	if supported {
		var progress func(int64) bool
		if a.operations != nil {
			progress = func(bytes int64) bool { return a.operations.fileProgress(fileID, bytes) }
		}
		id, cleanup, err := conn.allowFile(a.paths.UploadsDir(), fileID, size, timeout, progress)
		if err != nil {
			return nil, err
		}
		defer cleanup()
		if a.operations != nil {
			conn.setFileWorkerReporter(id, func(workers int) { a.operations.fileWorkers(fileID, workers) })
			conn.setFilePause(id, replyPaused,
				func() <-chan struct{} { resumed, _ := pause(); return resumed },
				func() time.Duration { _, paused := pause(); return paused })
		}
		if a.operations != nil {
			cancelled = make(chan struct{})
			if !a.operations.setFileCancel(fileID, func() { cleanup(); close(cancelled) }) {
				return nil, errOperationCancelled
			}
			defer a.operations.finishFileTransfer(fileID)
		}
		transferID = id
		if action == proto.ActionAgentUpdate {
			conn.setFileChunkLimit(id, proto.AgentUpgradeChunkSize)
		}
	} else {
		if conn.localHost != "" {
			if a.operations != nil {
				a.operations.finishFileTransfer(fileID)
			}
			return nil, fmt.Errorf("该 Agent 不支持正向 TCP 文件传输，请先升级 Agent")
		}
		var err error
		base, err = a.fileDownloadBase()
		if err != nil {
			return nil, err
		}
		// The Agent fetches the file over HTTP (handleFileDownload), which waits
		// while the operation is paused and stops when it is ended.
		if a.operations != nil {
			cancelled = make(chan struct{})
			if !a.operations.setFileCancel(fileID, func() { close(cancelled) }) {
				return nil, errOperationCancelled
			}
			defer a.operations.finishFileTransfer(fileID)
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
	case proto.TomcatInstallPayload:
		p.DownloadBaseURL = base
		p.TransferID = transferID
		payload = p
	case proto.BinaryServiceInstallPayload:
		p.DownloadBaseURL = base
		p.TransferID = transferID
		payload = p
	case proto.ContainerDeployPayload:
		p.DownloadBaseURL = base
		p.TransferID = transferID
		payload = p
	case proto.ContainerUpdatePayload:
		p.DownloadBaseURL = base
		p.TransferID = transferID
		payload = p
	case proto.SystemPkgPreflightPayload:
		p.DownloadBaseURL = base
		p.TransferID = transferID
		payload = p
	}
	return a.hub.callConnTransfer(conn, action, name, payload, timeout, cancelled, pause)
}
