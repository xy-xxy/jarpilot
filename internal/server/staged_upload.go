package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"jarpilot/internal/upgradebackup"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// stagedChunkSize keeps each chunk request, with its encryption framing,
	// well under 1 MiB: the default request limit of nginx
	// (client_max_body_size 1m) and of many port forwarders in front of the
	// Server. 2 MiB chunks were refused there with 413.
	stagedChunkSize  = 512 << 10
	stagedIdleTime   = 30 * time.Minute
	maxStagedUploads = 16
)

type stagedUpload struct {
	id, target, owner, ext string
	file                   *os.File
	size                   int64
	fields                 map[string]string
	received               []string
	expires                time.Time
	timer                  *time.Timer
}

func stagedTarget(r *http.Request) string {
	query := r.URL.Query()
	query.Del("upload_stage")
	if encoded := query.Encode(); encoded != "" {
		return r.URL.Path + "?" + encoded
	}
	return r.URL.Path
}

func stagedOwner(p principal) string {
	return p.Username + "\x00" + p.RoleID + "\x00" + p.Hash
}

func (a *apiServer) expireStagedUpload(id string) {
	a.uploadMu.Lock()
	stage := a.uploads[id]
	if stage == nil {
		a.uploadMu.Unlock()
		return
	}
	if remaining := time.Until(stage.expires); remaining > 0 {
		stage.timer.Reset(remaining)
		a.uploadMu.Unlock()
		return
	}
	delete(a.uploads, id)
	_ = stage.file.Close()
	a.uploadMu.Unlock()
	_ = os.Remove(filepath.Join(a.paths.UploadsDir(), id))
}

func (a *apiServer) handleStagedUpload(w http.ResponseWriter, r *http.Request, p principal) {
	if r.Method != http.MethodPost || !uploadRequest(r) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("该路径不支持分片上传"))
		return
	}
	switch r.URL.Query().Get("upload_stage") {
	case "init":
		var input struct {
			Size     int64             `json:"size"`
			Filename string            `json:"filename"`
			Fields   map[string]string `json:"fields"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil || input.Size <= 0 || input.Size > maxUploadSize || len(input.Fields) > 64 || len(input.Filename) > 4096 {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("分片上传参数无效或文件超出 2 GiB 限制"))
			return
		}
		// A backup is refused before its chunks are sent, not after.
		if r.URL.Path == "/api/server/restore" && input.Size > maxRequestBodySize {
			writeErr(w, http.StatusBadRequest, errBackupTooLarge)
			return
		}
		for key, value := range input.Fields {
			if key == "file" || len(key) > 128 || len(value) > uploadFieldLimit(key) || strings.IndexFunc(key, func(c rune) bool { return c < 32 }) >= 0 {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("上传字段无效"))
				return
			}
		}
		if input.Fields == nil {
			input.Fields = make(map[string]string)
		}
		if input.Fields["filename"] == "" {
			input.Fields["filename"] = input.Filename
		}
		if isBinaryServiceNodePath(r.URL.Path) {
			if code, err := a.binaryServiceKindError(r, input.Fields["kind"]); err != nil {
				writeErr(w, code, err)
				return
			}
		}
		var random [8]byte
		if _, err := rand.Read(random[:]); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		ext := ".bin"
		if strings.HasSuffix(r.URL.Path, "/jar") {
			ext = ".jar"
		}
		id := hex.EncodeToString(random[:]) + ext
		path := filepath.Join(a.paths.UploadsDir(), id)
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if err := file.Truncate(input.Size); err != nil {
			_ = file.Close()
			_ = os.Remove(path)
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		stage := &stagedUpload{id: id, target: stagedTarget(r), owner: stagedOwner(p), ext: ext, file: file, size: input.Size, fields: input.Fields,
			received: make([]string, (input.Size+stagedChunkSize-1)/stagedChunkSize), expires: time.Now().Add(stagedIdleTime)}
		a.uploadMu.Lock()
		if a.uploads == nil {
			a.uploads = make(map[string]*stagedUpload)
		}
		if len(a.uploads) >= maxStagedUploads {
			a.uploadMu.Unlock()
			_ = file.Close()
			_ = os.Remove(path)
			writeErr(w, http.StatusTooManyRequests, fmt.Errorf("并发分片上传过多，请稍后重试"))
			return
		}
		a.uploads[id] = stage
		stage.timer = time.AfterFunc(stagedIdleTime, func() { a.expireStagedUpload(id) })
		a.uploadMu.Unlock()
		// rate_limit lets the browser pace its slices to the upload limit
		// itself: a forwarder in front of this Server may take a whole
		// request at full speed before passing it on at the limited one.
		writeJSON(w, http.StatusCreated, map[string]any{"upload_id": id, "chunk_size": stagedChunkSize, "chunks": len(stage.received),
			"rate_limit": a.transfer.uploadLimiter().limit()})
	case "chunk":
		id := r.Header.Get("X-JarPilot-Upload-ID")
		index, err := strconv.Atoi(r.Header.Get("X-JarPilot-Chunk-Index"))
		if err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("分片序号无效"))
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, stagedChunkSize+1))
		if err != nil {
			writeErr(w, requestErrorStatus(http.StatusBadRequest, err), err)
			return
		}
		a.uploadMu.Lock()
		stage := a.uploads[id]
		if stage == nil || stage.target != stagedTarget(r) || stage.owner != stagedOwner(p) {
			a.uploadMu.Unlock()
			writeErr(w, http.StatusNotFound, fmt.Errorf("分片上传不存在或已过期"))
			return
		}
		if index < 0 || index >= len(stage.received) || int64(len(data)) != minStagedSize(stage.size-int64(index)*stagedChunkSize) {
			a.uploadMu.Unlock()
			writeErr(w, http.StatusBadRequest, fmt.Errorf("分片大小或序号不匹配"))
			return
		}
		hash := sha256.Sum256(data)
		digest := hex.EncodeToString(hash[:])
		if existing := stage.received[index]; existing != "" && existing != digest {
			a.uploadMu.Unlock()
			writeErr(w, http.StatusConflict, fmt.Errorf("同一分片的内容不一致"))
			return
		}
		if stage.received[index] == "" {
			n, err := stage.file.WriteAt(data, int64(index)*stagedChunkSize)
			if err != nil || n != len(data) {
				a.uploadMu.Unlock()
				writeErr(w, http.StatusInternalServerError, fmt.Errorf("保存分片失败: %v", err))
				return
			}
			stage.received[index] = digest
		}
		stage.expires = time.Now().Add(stagedIdleTime)
		stage.timer.Reset(stagedIdleTime)
		a.uploadMu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"index": index, "sha256": digest})
	case "keepalive":
		// A paused upload sends no chunks; the page asks now and then to keep
		// what it has sent so far.
		id := r.Header.Get("X-JarPilot-Upload-ID")
		a.uploadMu.Lock()
		stage := a.uploads[id]
		if stage == nil || stage.target != stagedTarget(r) || stage.owner != stagedOwner(p) {
			a.uploadMu.Unlock()
			writeErr(w, http.StatusNotFound, fmt.Errorf("分片上传不存在或已过期"))
			return
		}
		stage.expires = time.Now().Add(stagedIdleTime)
		stage.timer.Reset(stagedIdleTime)
		a.uploadMu.Unlock()
		// The limit may have changed since the upload began.
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rate_limit": a.transfer.uploadLimiter().limit()})
	case "cancel":
		id := r.Header.Get("X-JarPilot-Upload-ID")
		a.uploadMu.Lock()
		stage := a.uploads[id]
		if stage == nil || stage.target != stagedTarget(r) || stage.owner != stagedOwner(p) {
			a.uploadMu.Unlock()
			writeErr(w, http.StatusNotFound, fmt.Errorf("分片上传不存在"))
			return
		}
		delete(a.uploads, id)
		stage.timer.Stop()
		_ = stage.file.Close()
		a.uploadMu.Unlock()
		_ = os.Remove(filepath.Join(a.paths.UploadsDir(), id))
		writeJSON(w, http.StatusOK, map[string]bool{"cancelled": true})
	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("未知分片上传阶段"))
	}
}

func minStagedSize(remaining int64) int64 {
	if remaining > stagedChunkSize {
		return stagedChunkSize
	}
	return remaining
}

func (a *apiServer) takeStagedUpload(r *http.Request, id, ext string) (string, string, int64, map[string]string, error) {
	if len(id) != 16+len(ext) || !strings.HasSuffix(id, ext) || !fileIDRe.MatchString(id) {
		return "", "", 0, nil, fmt.Errorf("分片上传标识无效")
	}
	a.uploadMu.Lock()
	stage := a.uploads[id]
	if stage == nil || stage.ext != ext || stage.target != stagedTarget(r) || stage.owner != stagedOwner(a.principalOf(r)) {
		a.uploadMu.Unlock()
		return "", "", 0, nil, fmt.Errorf("分片上传不存在、已过期或不属于当前请求")
	}
	for _, digest := range stage.received {
		if digest == "" {
			a.uploadMu.Unlock()
			return "", "", 0, nil, fmt.Errorf("文件尚有未上传的分片")
		}
	}
	delete(a.uploads, id)
	stage.timer.Stop()
	err := stage.file.Close()
	a.uploadMu.Unlock()
	path := filepath.Join(a.paths.UploadsDir(), id)
	if err != nil {
		_ = os.Remove(path)
		return "", "", 0, nil, err
	}
	// Antivirus scans the file once it is closed, and the first open after
	// that is where it refuses one it judges a threat.
	file, err := os.Open(path)
	if err != nil {
		_ = os.Remove(path)
		return "", "", 0, nil, stagedReadError(err, stage.fields["filename"])
	}
	hash := sha256.New()
	size, copyErr := io.Copy(hash, file)
	closeErr := file.Close()
	if upgradebackup.FileInfected(copyErr) {
		_ = os.Remove(path)
		return "", "", 0, nil, stagedReadError(copyErr, stage.fields["filename"])
	}
	if copyErr != nil || closeErr != nil || size != stage.size {
		_ = os.Remove(path)
		return "", "", 0, nil, fmt.Errorf("分片文件校验失败: %v %v", copyErr, closeErr)
	}
	return id, hex.EncodeToString(hash.Sum(nil)), size, stage.fields, nil
}

// stagedReadError explains an assembled upload that cannot be read back.
func stagedReadError(err error, filename string) error {
	if !upgradebackup.FileInfected(err) {
		return err
	}
	what := "上传的文件"
	if name := filepath.Base(filepath.Clean(strings.ReplaceAll(filename, "\\", "/"))); filename != "" && name != "." && name != "/" {
		what += "“" + name + "”"
	}
	return errors.New(infectedFile(what))
}
