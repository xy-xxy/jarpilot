package agent

import (
	"fmt"
	"io"
	"os"

	"jarpilot/internal/proto"
)

func (c *Connector) ReadServiceFileChunk(name string, p proto.FileChunkPayload) (proto.FileChunkResult, error) {
	if !validRelativePath(p.Path) {
		return proto.FileChunkResult{}, fmt.Errorf("下载文件路径无效")
	}
	sup, err := c.mgr.Get(name)
	if err != nil {
		return proto.FileChunkResult{}, err
	}
	root, err := c.serviceScopeDir(sup, p.Scope)
	if err != nil {
		return proto.FileChunkResult{}, err
	}
	target, err := containedPath(root, p.Path)
	if err != nil {
		return proto.FileChunkResult{}, err
	}
	return readRegularFileChunk(target, p)
}

func (c *Connector) ReadNginxFileChunk(p proto.FileChunkPayload) (proto.FileChunkResult, error) {
	if p.Scope != "" {
		return proto.FileChunkResult{}, fmt.Errorf("反向代理下载不接受服务文件范围")
	}
	target, err := c.nginxFilePath(p.Path)
	if err != nil {
		return proto.FileChunkResult{}, err
	}
	return readRegularFileChunk(target, p)
}

func readRegularFileChunk(target string, p proto.FileChunkPayload) (proto.FileChunkResult, error) {
	if p.Limit <= 0 || p.Limit > proto.MaxFileDownloadChunk || p.Offset < 0 {
		return proto.FileChunkResult{}, fmt.Errorf("下载分块参数无效")
	}
	before, err := os.Lstat(target)
	if err != nil {
		return proto.FileChunkResult{}, err
	}
	if !before.Mode().IsRegular() {
		return proto.FileChunkResult{}, fmt.Errorf("只能下载普通文件，不能下载目录或符号链接")
	}
	f, err := os.Open(target)
	if err != nil {
		return proto.FileChunkResult{}, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return proto.FileChunkResult{}, fmt.Errorf("文件在下载期间发生变化，请重试")
	}
	revision := fmt.Sprintf("%d:%d", opened.Size(), opened.ModTime().UnixNano())
	if p.Revision != "" && p.Revision != revision {
		return proto.FileChunkResult{}, fmt.Errorf("文件在下载期间发生变化，请重试")
	}
	if p.Offset > opened.Size() {
		return proto.FileChunkResult{}, fmt.Errorf("下载位置超出文件大小")
	}
	count := int64(p.Limit)
	if remaining := opened.Size() - p.Offset; remaining < count {
		count = remaining
	}
	data := make([]byte, int(count))
	if count > 0 {
		n, err := f.ReadAt(data, p.Offset)
		if n != len(data) || err != nil && err != io.EOF {
			return proto.FileChunkResult{}, fmt.Errorf("文件在下载期间发生变化，请重试: %v", err)
		}
	}
	after, err := f.Stat()
	if err != nil || after.Size() != opened.Size() || after.ModTime() != opened.ModTime() {
		return proto.FileChunkResult{}, fmt.Errorf("文件在下载期间发生变化，请重试")
	}
	return proto.FileChunkResult{Data: data, Size: opened.Size(), Revision: revision}, nil
}
