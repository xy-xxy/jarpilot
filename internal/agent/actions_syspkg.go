package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"

	"jarpilot/internal/proto"
)

func handleSystemPkgInfo(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	return json.Marshal(c.sysPkgMgr().Info())
}

func handleSystemPkgPreflight(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.SystemPkgPreflightPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	if p.FileID == "" {
		return nil, errors.New("缺少归档文件标识 file_id")
	}
	log.Printf("收到系统包离线预检请求: %s (%d bytes)", p.Filename, p.Size)
	out, err := c.sysPkgMgr().Preflight(p, func(dst string) error {
		return c.downloadPayload(p.FileID, dst, p.SHA256, p.Size, p.TransferID, p.DownloadBaseURL, downloaders...)
	})
	if err != nil {
		log.Printf("系统包离线预检未通过 (%s): %v", p.Filename, err)
		return nil, err
	}
	log.Printf("系统包离线预检通过: batch=%s format=%s tool=%s total=%d", out.BatchID, out.Format, out.Tool, out.TotalPackages)
	return json.Marshal(out)
}

func handleSystemPkgInstall(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.SystemPkgInstallPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.sysPkgMgr().Install(p)
	if err != nil {
		return nil, err
	}
	log.Printf("开始后台安装系统包: batch=%s tool=%s total=%d", out.BatchID, out.Tool, out.TotalPackages)
	return json.Marshal(out)
}

func handleSystemPkgOutput(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.SystemPkgOutputPayload
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		return nil, err
	}
	out, err := c.sysPkgMgr().Output(p)
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func handleSystemPkgCancel(c *Connector, msg *proto.Message, downloaders []fileDownloader) (json.RawMessage, error) {
	var p proto.SystemPkgCancelPayload
	if len(msg.Payload) > 0 {
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, err
		}
	}
	return okResult(c.sysPkgMgr().Cancel(p))
}

// downloadSysPkgControlFile uses the parallel SHA-verified downloader when
// wantSHA is provided, and falls back to sequential chunked transfer when the
// caller omitted SHA256.
func downloadSysPkgControlFile(f *controlFileClient, fileID, dst, wantSHA string, size int64, transferID string) (err error) {
	if wantSHA != "" {
		return f.download(fileID, dst, wantSHA, size, transferID)
	}
	if transferID == "" || !downloadFileIDRe.MatchString(fileID) {
		return fmt.Errorf("非法控制通道文件传输标识")
	}
	if size < 0 || size > proto.MaxFileSize {
		return fmt.Errorf("文件大小超出限制")
	}
	clock, ctx, cancel := newTransferClock(proto.FileTransferTimeout(size))
	defer cancel()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		closeErr := out.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(dst)
		}
	}()
	transfer := &chunkTransfer{files: f, transferID: transferID, fileID: fileID, size: size, chunkSize: proto.FileChunkSize,
		chunkTimeout: f.chunkTimeout, retries: 2, clock: clock}
	for offset := int64(0); ; {
		data, _, err := transfer.fetch(ctx, offset)
		if err != nil {
			return err
		}
		if err := writeChunk(out, data, offset); err != nil {
			return err
		}
		offset += int64(len(data))
		if offset >= size {
			return nil
		}
	}
}
