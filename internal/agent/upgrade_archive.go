package agent

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

const agentUpgradeMaxExecutable = 128 << 20

func agentUpgradeEntry(name, expected string) bool {
	clean := path.Clean(name)
	if clean != name || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "../") {
		return false
	}
	parts := strings.Split(clean, "/")
	return len(parts) >= 1 && len(parts) <= 2 && parts[len(parts)-1] == expected
}

func writeAgentUpgradeExecutable(dst string, input io.Reader, size int64) error {
	if size < 1 || size > agentUpgradeMaxExecutable {
		return fmt.Errorf("Agent 可执行文件大小无效")
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.CopyN(out, input, size)
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(dst)
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	}
	return nil
}

func extractAgentUpgrade(archivePath, dst, format, expected string) error {
	switch format {
	case "gzip":
		file, err := os.Open(archivePath)
		if err != nil {
			return err
		}
		defer file.Close()
		gz, err := gzip.NewReader(file)
		if err != nil {
			return err
		}
		defer gz.Close()
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		n, copyErr := io.Copy(out, io.LimitReader(gz, agentUpgradeMaxExecutable+1))
		closeErr := out.Close()
		if copyErr != nil || closeErr != nil || n < 1 || n > agentUpgradeMaxExecutable {
			_ = os.Remove(dst)
			return fmt.Errorf("解压 Agent 可执行文件失败或超过 128 MiB: %v %v", copyErr, closeErr)
		}
		return nil
	case "zip":
		reader, err := zip.OpenReader(archivePath)
		if err != nil {
			return err
		}
		defer reader.Close()
		var selected *zip.File
		for _, item := range reader.File {
			if !agentUpgradeEntry(item.Name, expected) {
				continue
			}
			if selected != nil || !item.Mode().IsRegular() || item.UncompressedSize64 > agentUpgradeMaxExecutable {
				return fmt.Errorf("压缩包中的 Agent 可执行文件重复或无效")
			}
			selected = item
		}
		if selected == nil {
			return fmt.Errorf("压缩包缺少 %s", expected)
		}
		input, err := selected.Open()
		if err != nil {
			return err
		}
		defer input.Close()
		return writeAgentUpgradeExecutable(dst, input, int64(selected.UncompressedSize64))
	case "tgz":
		file, err := os.Open(archivePath)
		if err != nil {
			return err
		}
		defer file.Close()
		gz, err := gzip.NewReader(file)
		if err != nil {
			return err
		}
		defer gz.Close()
		reader := tar.NewReader(gz)
		found := false
		defer func() {
			if !found {
				_ = os.Remove(dst)
			}
		}()
		for {
			header, err := reader.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			if !agentUpgradeEntry(header.Name, expected) {
				continue
			}
			if found || header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeRegA {
				_ = os.Remove(dst)
				return fmt.Errorf("压缩包中的 Agent 可执行文件重复或无效")
			}
			if err := writeAgentUpgradeExecutable(dst, reader, header.Size); err != nil {
				return err
			}
			found = true
		}
		if !found {
			return fmt.Errorf("压缩包缺少 %s", expected)
		}
		return nil
	default:
		return fmt.Errorf("不支持的 Agent 升级压缩格式")
	}
}
