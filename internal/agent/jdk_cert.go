package agent

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/securefile"
)

const maxJdkCertificateSize = 1 << 20

var jdkCertificateAlias = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func jdkCertRecordPath(root string) (string, error) {
	path, err := containedPath(root, ".jarpilot-certificates.json")
	if err != nil {
		return "", err
	}
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return "", fmt.Errorf("JDK 证书记录不是普通文件")
	} else if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	return path, nil
}

func readJdkCertRecords(root string) ([]proto.JdkCertInfo, error) {
	path, err := jdkCertRecordPath(root)
	if err != nil {
		return nil, err
	}
	data, err := securefile.ReadFile(path)
	if os.IsNotExist(err) {
		return []proto.JdkCertInfo{}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(data) > 128<<10 {
		return nil, fmt.Errorf("JDK 证书记录过大")
	}
	var records []proto.JdkCertInfo
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("读取 JDK 证书记录失败: %w", err)
	}
	return records, nil
}

func writeJdkCertRecords(root string, records []proto.JdkCertInfo) error {
	path, err := jdkCertRecordPath(root)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	if len(data) > 128<<10 {
		return fmt.Errorf("JDK 证书记录过大")
	}
	tmp, err := os.CreateTemp(root, ".jarpilot-cert-records-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)
	if err := securefile.WriteFile(tmpPath, data); err != nil {
		return err
	}
	backup := ""
	if _, err := os.Lstat(path); err == nil {
		f, err := os.CreateTemp(root, ".jarpilot-cert-records-*.bak")
		if err != nil {
			return err
		}
		backup = f.Name()
		_ = f.Close()
		if err := os.Remove(backup); err != nil {
			return err
		}
		if err := os.Rename(path, backup); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		if backup != "" {
			_ = os.Rename(backup, path)
		}
		return err
	}
	if backup != "" {
		_ = os.Remove(backup)
	}
	return nil
}

func jdkTrustStore(dir string) (string, error) {
	for _, rel := range []string{"lib/security/cacerts", "jre/lib/security/cacerts"} {
		path, err := containedPath(dir, rel)
		if err != nil {
			return "", err
		}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("JDK 信任库不是普通文件: %s", path)
		}
		return path, nil
	}
	return "", fmt.Errorf("此 JDK 缺少 lib/security/cacerts 或 jre/lib/security/cacerts")
}

func validJdkCertificate(data []byte) error {
	if block, _ := pem.Decode(data); block != nil {
		for rest := data; len(strings.TrimSpace(string(rest))) > 0; {
			block, remaining := pem.Decode(rest)
			if block == nil || block.Type != "CERTIFICATE" {
				return fmt.Errorf("只能导入 X.509 证书，不能导入私钥")
			}
			if _, err := x509.ParseCertificate(block.Bytes); err != nil {
				return fmt.Errorf("证书格式无效: %w", err)
			}
			rest = remaining
		}
		return nil
	}
	if _, err := x509.ParseCertificate(data); err != nil {
		return fmt.Errorf("证书格式无效: %w", err)
	}
	return nil
}

func copyJdkTrustStore(dst, src string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_TRUNC, mode.Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func (c *Connector) JdkCertImport(p proto.JdkCertImportPayload, downloaders ...fileDownloader) (map[string]any, error) {
	c.jdkMu.Lock()
	defer c.jdkMu.Unlock()
	if !validFileName(p.Name) || !jdkCertificateAlias.MatchString(p.Alias) {
		return nil, fmt.Errorf("JDK 名称或证书别名无效")
	}
	if p.Size < 1 || p.Size > maxJdkCertificateSize {
		return nil, fmt.Errorf("CRT 文件大小须在 1 B–1 MiB 之间")
	}
	password := p.StorePassword
	if password == "" {
		password = "changeit"
	}
	if len(password) > 256 || strings.ContainsAny(password, "\r\n") {
		return nil, fmt.Errorf("信任库密码无效")
	}
	root := filepath.Join(c.paths.JDKDir(), p.Name)
	if external, err := c.externalJDKPath(p.Name); err != nil {
		return nil, err
	} else if external != "" {
		root = external
	}
	if info, err := os.Lstat(root); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("已安装的 JDK %q 不存在", p.Name)
	}
	store, err := jdkTrustStore(root)
	if err != nil {
		return nil, err
	}
	keytool, err := containedPath(root, "bin/keytool"+exeSuffix())
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(keytool); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("此 JDK 缺少 bin/keytool")
	}
	cert, err := os.CreateTemp(c.paths.JDKDir(), ".jarpilot-cert-*.bin")
	if err != nil {
		return nil, err
	}
	certPath := cert.Name()
	_ = cert.Close()
	defer os.Remove(certPath)
	if err := c.downloadPayload(p.FileID, certPath, p.SHA256, p.Size, p.TransferID, p.DownloadBaseURL, downloaders...); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(certPath)
	if err != nil {
		return nil, err
	}
	if len(data) < 1 || len(data) > maxJdkCertificateSize {
		return nil, fmt.Errorf("证书文件大小无效")
	}
	if err := validJdkCertificate(data); err != nil {
		return nil, err
	}
	der := data
	if block, _ := pem.Decode(data); block != nil {
		der = block.Bytes
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	records, err := readJdkCertRecords(root)
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		if strings.EqualFold(record.Alias, p.Alias) {
			return nil, fmt.Errorf("证书别名 %q 已由 JarPilot 导入", p.Alias)
		}
	}
	fingerprint := sha256.Sum256(parsed.Raw)
	records = append(records, proto.JdkCertInfo{
		Alias: p.Alias, Subject: parsed.Subject.String(), Issuer: parsed.Issuer.String(),
		SHA256: hex.EncodeToString(fingerprint[:]), NotBefore: parsed.NotBefore.UTC().Format(time.RFC3339),
		NotAfter: parsed.NotAfter.UTC().Format(time.RFC3339), ImportedAt: time.Now().UTC().Format(time.RFC3339),
	})
	info, err := os.Stat(store)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(store), ".jarpilot-cacerts-*.tmp")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)
	if err := copyJdkTrustStore(tmpPath, store, info.Mode()); err != nil {
		return nil, err
	}
	if err := os.Chmod(tmpPath, info.Mode().Perm()); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, keytool, "-importcert", "-noprompt", "-trustcacerts", "-alias", p.Alias, "-file", certPath, "-keystore", tmpPath)
	cmd.Stdin = strings.NewReader(password + "\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("keytool 导入失败: %w: %s", err, strings.TrimSpace(string(out)))
	}
	backupFile, err := os.CreateTemp(filepath.Dir(store), ".jarpilot-cacerts-*.bak")
	if err != nil {
		return nil, err
	}
	backup := backupFile.Name()
	_ = backupFile.Close()
	if err := os.Remove(backup); err != nil {
		return nil, err
	}
	if err := os.Rename(store, backup); err != nil {
		return nil, fmt.Errorf("备份原信任库失败: %w", err)
	}
	if err := os.Rename(tmpPath, store); err != nil {
		if restoreErr := os.Rename(backup, store); restoreErr != nil {
			return nil, fmt.Errorf("更新信任库失败: %v；恢复原信任库也失败: %v", err, restoreErr)
		}
		return nil, fmt.Errorf("更新信任库失败，已恢复原文件: %w", err)
	}
	if err := writeJdkCertRecords(root, records); err != nil {
		if removeErr := os.Remove(store); removeErr != nil {
			return nil, fmt.Errorf("保存证书记录失败: %v；撤销信任库更新失败: %v", err, removeErr)
		}
		if restoreErr := os.Rename(backup, store); restoreErr != nil {
			return nil, fmt.Errorf("保存证书记录失败: %v；恢复原信任库失败: %v", err, restoreErr)
		}
		return nil, fmt.Errorf("保存证书记录失败，已恢复原信任库: %w", err)
	}
	return map[string]any{"result": "ok", "alias": p.Alias, "trust_store": store, "backup": backup}, nil
}
