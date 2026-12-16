package server

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"

	"jarpilot/internal/securefile"
	"jarpilot/internal/version"
)

// serverBackupFiles is the controller state that a backup carries. Logs,
// audit history, uploads and monitoring samples are deliberately excluded.
// server.yaml holds the Agent token, so restoring it lets existing Agents
// reconnect without changes.
var serverBackupFiles = []string{
	"server.yaml", "users.json", "roles.json", "nodes.json", "node_groups.json",
	"dial_agents.json", "remote_web_links.json", "api-crypto.key", "events.json", "releases.json", "children.json", mcpFileName,
}

const (
	serverBackupManifest = "jarpilot-backup.json"
	maxBackupEntrySize   = 4 << 20
)

type serverBackupManifestData struct {
	Product string    `json:"product"`
	Version string    `json:"version"`
	Created time.Time `json:"created"`
	Files   []string  `json:"files"`
}

// WriteServerBackup writes a ZIP of the controller state in dataDir to w.
func WriteServerBackup(dataDir string, w io.Writer) ([]string, error) {
	zw := zip.NewWriter(w)
	manifest := serverBackupManifestData{Product: "jarpilot-server", Version: version.Version, Created: time.Now()}
	for _, name := range serverBackupFiles {
		data, err := readBackupSource(filepath.Join(dataDir, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		entry, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Now()})
		if err != nil {
			return nil, err
		}
		if _, err := entry.Write(data); err != nil {
			return nil, err
		}
		manifest.Files = append(manifest.Files, name)
	}
	data, _ := json.MarshalIndent(manifest, "", "  ")
	entry, err := zw.Create(serverBackupManifest)
	if err != nil {
		return nil, err
	}
	if _, err := entry.Write(data); err != nil {
		return nil, err
	}
	return manifest.Files, zw.Close()
}

// readBackupSource reads one state file, retrying briefly if a JSON file is
// caught mid-write, and enforces the same size limit a restore applies.
func readBackupSource(path string) ([]byte, error) {
	var data []byte
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if data, err = os.ReadFile(path); err != nil {
			return nil, err
		}
		if filepath.Ext(path) != ".json" || json.Valid(data) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if filepath.Ext(path) == ".json" && !json.Valid(data) {
		return nil, fmt.Errorf("%s 不是有效 JSON，无法备份", filepath.Base(path))
	}
	if len(data) > maxBackupEntrySize {
		return nil, fmt.Errorf("%s 超过 %d MiB，无法备份", filepath.Base(path), maxBackupEntrySize>>20)
	}
	return data, nil
}

// readServerBackup validates every entry before anything is written.
func readServerBackup(archive []byte) (map[string][]byte, error) {
	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, fmt.Errorf("不是有效的备份 ZIP: %w", err)
	}
	allowed := map[string]bool{}
	for _, name := range serverBackupFiles {
		allowed[name] = true
	}
	files := map[string][]byte{}
	sawManifest := false
	for _, entry := range reader.File {
		if entry.Name == serverBackupManifest {
			sawManifest = true
		}
		if entry.Name != serverBackupManifest && !allowed[entry.Name] {
			return nil, fmt.Errorf("备份包含未知文件 %q", entry.Name)
		}
		if entry.UncompressedSize64 > maxBackupEntrySize {
			return nil, fmt.Errorf("备份文件 %s 过大", entry.Name)
		}
		rc, err := entry.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(rc, maxBackupEntrySize+1))
		rc.Close()
		if err != nil {
			return nil, err
		}
		if len(data) > maxBackupEntrySize {
			return nil, fmt.Errorf("备份文件 %s 过大", entry.Name)
		}
		files[entry.Name] = data
	}
	if !sawManifest {
		return nil, fmt.Errorf("不是 JarPilot 控制端备份（缺少 %s）", serverBackupManifest)
	}
	var manifest serverBackupManifestData
	if err := json.Unmarshal(files[serverBackupManifest], &manifest); err != nil || manifest.Product != "jarpilot-server" {
		return nil, fmt.Errorf("备份清单无效")
	}
	delete(files, serverBackupManifest)
	for name, data := range files {
		switch filepath.Ext(name) {
		case ".json":
			if !json.Valid(data) {
				return nil, fmt.Errorf("备份文件 %s 不是有效 JSON", name)
			}
		case ".yaml":
			var cfg Config
			if err := yaml.Unmarshal(data, &cfg); err != nil {
				return nil, fmt.Errorf("备份文件 %s 无效: %w", name, err)
			}
			if cfg.Token == "" {
				return nil, fmt.Errorf("备份的 server.yaml 缺少 Agent token")
			}
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("备份不包含任何控制端数据")
	}
	return files, nil
}

// RestoreServerBackup replaces controller state in dataDir with the backup.
// The current files are first saved to backups/pre-restore-*.zip. The server
// must be restarted for the restored state to take effect.
func RestoreServerBackup(dataDir string, archive []byte) (restored []string, safety string, err error) {
	files, err := readServerBackup(archive)
	if err != nil {
		return nil, "", err
	}
	backupDir := filepath.Join(dataDir, "backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return nil, "", err
	}
	safety = filepath.Join(backupDir, "pre-restore-"+time.Now().Format("20060102-150405")+".zip")
	var current bytes.Buffer
	if _, err := WriteServerBackup(dataDir, &current); err != nil {
		return nil, "", fmt.Errorf("备份当前数据失败: %w", err)
	}
	if err := securefile.WriteFile(safety, current.Bytes()); err != nil {
		return nil, "", fmt.Errorf("备份当前数据失败: %w", err)
	}
	for _, name := range serverBackupFiles {
		data, ok := files[name]
		if !ok {
			continue
		}
		if err := securefile.WriteFile(filepath.Join(dataDir, name), data); err != nil {
			return restored, safety, fmt.Errorf("写入 %s 失败（当前数据已备份到 %s）: %w", name, safety, err)
		}
		restored = append(restored, name)
	}
	return restored, safety, nil
}

const pendingRestoreName = "restore-pending.zip"

// ApplyPendingRestore applies a backup staged through the web console. It runs
// at startup before any state is loaded, so running stores cannot overwrite
// the restored files.
func ApplyPendingRestore(dataDir string) ([]string, error) {
	path := filepath.Join(dataDir, pendingRestoreName)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	restored, safety, err := RestoreServerBackup(dataDir, data)
	if err != nil {
		// Keep the staged file for inspection; do not retry it forever.
		_ = os.Rename(path, path+".failed")
		return nil, err
	}
	if err := os.Remove(path); err != nil {
		return restored, err
	}
	log.Printf("已应用控制端备份恢复：%v；恢复前数据已保存到 %s", restored, safety)
	return restored, nil
}

var errBackupTooLarge = errors.New("备份文件无效或超过 4 MiB")

// restoreUpload returns the backup a restore request carries: the file the
// page uploaded in chunks, or a multipart "file".
func (a *apiServer) restoreUpload(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	if stagedID := r.Header.Get("X-JarPilot-Staged-Upload"); stagedID != "" {
		id, _, size, _, err := a.takeStagedUpload(r, stagedID, ".bin")
		if err != nil {
			return nil, err
		}
		stagedPath := filepath.Join(a.paths.UploadsDir(), id)
		defer os.Remove(stagedPath)
		if size > maxRequestBodySize {
			return nil, errBackupTooLarge
		}
		data, err := os.ReadFile(stagedPath)
		if err != nil || int64(len(data)) != size {
			return nil, errBackupTooLarge
		}
		return data, nil
	}
	// The route takes uploads, so the request was not held to 4 MiB before
	// it got here; the form around the file needs a little room of its own.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize+64<<10)
	file, _, err := r.FormFile("file")
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, errBackupTooLarge
		}
		return nil, fmt.Errorf("请选择备份文件")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxRequestBodySize+1))
	if err != nil || len(data) > maxRequestBodySize {
		return nil, errBackupTooLarge
	}
	return data, nil
}

// GET /api/server/backup  and  POST /api/server/restore (multipart "file", or
// the file uploaded in chunks and named by X-JarPilot-Staged-Upload)
func (a *apiServer) handleServerBackup(w http.ResponseWriter, r *http.Request) {
	if a.principalOf(r).Role != "admin" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅超级管理员可备份或恢复控制端数据"))
		return
	}
	switch {
	case r.URL.Path == "/api/server/backup" && r.Method == http.MethodGet:
		var buf bytes.Buffer
		if _, err := WriteServerBackup(a.paths.Base, &buf); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="jarpilot-server-backup-%s.zip"`, time.Now().Format("20060102-150405")))
		_, _ = w.Write(buf.Bytes())
	case r.URL.Path == "/api/server/restore" && r.Method == http.MethodPost:
		data, err := a.restoreUpload(w, r)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		files, err := readServerBackup(data)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if err := securefile.WriteFile(filepath.Join(a.paths.Base, pendingRestoreName), data); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		names := make([]string, 0, len(files))
		for _, name := range serverBackupFiles {
			if _, ok := files[name]; ok {
				names = append(names, name)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"staged": names, "restart_required": true})
	case r.URL.Path == "/api/server/restore" && r.Method == http.MethodDelete:
		err := os.Remove(filepath.Join(a.paths.Base, pendingRestoreName))
		if err != nil && !os.IsNotExist(err) {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"result": "cancelled"})
	case r.URL.Path == "/api/server/restore" && r.Method == http.MethodGet:
		_, err := os.Stat(filepath.Join(a.paths.Base, pendingRestoreName))
		writeJSON(w, http.StatusOK, map[string]any{"pending": err == nil})
	default:
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("未知路径或方法"))
	}
}
