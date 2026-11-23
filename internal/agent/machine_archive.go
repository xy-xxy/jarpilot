package agent

import (
	"archive/zip"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"jarpilot/internal/proto"
)

const machineArchiveMaxEntries = 10000

var machineArchiveName = regexp.MustCompile(`^[a-f0-9]{32}\.zip$`)

func (c *Connector) machineArchiveDir() (string, error) {
	root := filepath.Join(c.paths.Base, "machine-downloads")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("机器文件下载暂存目录无效")
	}
	return root, nil
}

func (c *Connector) CreateMachineArchive(folder string) (map[string]any, error) {
	root, err := machineFilePath(folder)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("请选择普通文件夹")
	}
	archiveDir, err := c.machineArchiveDir()
	if err != nil {
		return nil, err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	path := filepath.Join(archiveDir, hex.EncodeToString(random[:])+".zip")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(path)
		}
	}()
	writer := zip.NewWriter(file)
	count := 0
	var total int64
	walkErr := filepath.WalkDir(root, func(current string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if current == root {
			return nil
		}
		if current == archiveDir && entry.IsDir() {
			return filepath.SkipDir
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("文件夹包含符号链接: %s", current)
		}
		count++
		if count > machineArchiveMaxEntries {
			return fmt.Errorf("文件夹超过 %d 个条目", machineArchiveMaxEntries)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !entry.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("文件夹包含特殊文件: %s", current)
		}
		if info.Mode().IsRegular() {
			total += info.Size()
			if total > proto.MaxFileSize {
				return fmt.Errorf("文件夹内容超过 2 GiB")
			}
		}
		rel, err := filepath.Rel(root, current)
		if err != nil {
			return err
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(rel)
		if entry.IsDir() {
			header.Name += "/"
		} else {
			header.Method = zip.Deflate
		}
		out, err := writer.CreateHeader(header)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		in, err := os.Open(current)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, in)
		closeErr := in.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	zipErr := writer.Close()
	closeErr := file.Close()
	if walkErr != nil {
		return nil, walkErr
	}
	if zipErr != nil {
		return nil, zipErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	archiveInfo, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if archiveInfo.Size() > proto.MaxFileSize {
		return nil, fmt.Errorf("压缩文件超过 2 GiB")
	}
	keep = true
	time.AfterFunc(12*time.Hour, func() { _ = os.Remove(path) })
	return map[string]any{"path": path, "size": archiveInfo.Size()}, nil
}

func (c *Connector) DeleteMachineArchive(path string) error {
	dir, err := c.machineArchiveDir()
	if err != nil {
		return err
	}
	if filepath.Dir(path) != dir || !machineArchiveName.MatchString(filepath.Base(path)) {
		return fmt.Errorf("非法机器文件下载暂存路径")
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("下载暂存文件不是普通文件")
	}
	return os.Remove(path)
}
