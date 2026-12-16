package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
)

func (a *apiServer) handleDialCertificate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	role := a.roleOf(r)
	if !canAddMachine(role) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号无权添加机器或更新拨号证书"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxDialCertificateSize+(64<<10))
	if err := r.ParseMultipartForm(maxDialCertificateSize); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("解析 CRT 上传失败: %w", err))
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	ep := strings.TrimSpace(r.FormValue("endpoint"))
	if !a.canUseDialEndpoint(a.principalOf(r), ep, true) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("拨号地址不存在"))
		return
	}
	if role != "admin" {
		if _, legacy := splitLegacyEndpoint(ep); legacy {
			writeErr(w, http.StatusForbidden, fmt.Errorf("旧协议拨号仅超级管理员可启用"))
			return
		}
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("请选择 CRT 证书文件"))
		return
	}
	defer file.Close()
	cert, err := io.ReadAll(io.LimitReader(file, maxDialCertificateSize+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := a.dialer.AddWithCertificate(ep, cert); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "ok", "endpoint": normalizeDialEndpoint(ep)})
}

// maxDialEditJSONSize bounds the JSON form of an address edit.
const maxDialEditJSONSize = 8 << 10

// handleDialEdit changes a saved dial address in place. JSON carries the old
// and new address; multipart carries them with an optional new Agent CRT.
// Editing can disconnect a machine, so it needs what removing an address needs.
func (a *apiServer) handleDialEdit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("仅支持 POST"))
		return
	}
	var in struct {
		OldEndpoint string `json:"old_endpoint"`
		Endpoint    string `json:"endpoint"`
		ClearCert   bool   `json:"clear_cert"`
	}
	var cert []byte
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType == "multipart/form-data" {
		r.Body = http.MaxBytesReader(w, r.Body, maxDialCertificateSize+(64<<10))
		if err := r.ParseMultipartForm(maxDialCertificateSize); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("解析 CRT 上传失败: %w", err))
			return
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		in.OldEndpoint, in.Endpoint = r.FormValue("old_endpoint"), r.FormValue("endpoint")
		switch strings.ToLower(strings.TrimSpace(r.FormValue("clear_cert"))) {
		case "1", "true", "on", "yes":
			in.ClearCert = true
		}
		file, _, err := r.FormFile("file")
		switch {
		case err == nil:
			cert, err = io.ReadAll(io.LimitReader(file, maxDialCertificateSize+1))
			_ = file.Close()
			if err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			if len(cert) == 0 {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("CRT 证书为空或超过 256 KiB"))
				return
			}
		case !errors.Is(err, http.ErrMissingFile):
			writeErr(w, http.StatusBadRequest, fmt.Errorf("解析 CRT 上传失败: %w", err))
			return
		}
	} else {
		// Two addresses and a flag: the JSON form has its own small limit.
		r.Body = http.MaxBytesReader(w, r.Body, maxDialEditJSONSize)
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeErr(w, http.StatusRequestEntityTooLarge, fmt.Errorf("修改拨号地址的请求不能超过 %d KiB", maxDialEditJSONSize>>10))
				return
			}
			writeErr(w, http.StatusBadRequest, fmt.Errorf("请提供原拨号地址和新拨号地址"))
			return
		}
	}
	p := a.principalOf(r)
	oldRaw, nextRaw := strings.TrimSpace(in.OldEndpoint), strings.TrimSpace(in.Endpoint)
	oldEp := normalizeDialEndpoint(oldRaw)
	if oldEp == "" || !a.canUseDialEndpoint(p, oldEp, false) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("拨号地址不存在"))
		return
	}
	// The old handshake sends the raw Token: only the super administrator may
	// turn it on, or point an address that uses it somewhere else.
	nextEp := normalizeDialEndpoint(nextRaw)
	if a.roleOf(r) != "admin" {
		for _, ep := range []string{oldRaw, oldEp, nextRaw, nextEp} {
			if _, legacy := splitLegacyEndpoint(ep); legacy {
				writeErr(w, http.StatusForbidden, fmt.Errorf("旧协议拨号仅超级管理员可修改或启用"))
				return
			}
		}
	}
	if nextEp == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("地址格式应为 IP:端口[/路径]、tls://IP:端口 或 via://跳板ID/目标IP:端口[/路径]"))
		return
	}
	// An address another account's machines use is refused like an unknown
	// one, without saying whose it is.
	if nextEp != oldEp && !a.canUseDialEndpoint(p, nextEp, true) {
		writeErr(w, http.StatusNotFound, fmt.Errorf("新拨号地址不可用"))
		return
	}
	saved, err := a.dialer.Edit(oldEp, nextEp, cert, in.ClearCert)
	if err != nil {
		code, refusal := a.dialEditFailure(p, nextEp, err)
		writeErr(w, code, refusal)
		return
	}
	if record := auditResultOf(r); record != nil {
		record.Result = dialEditSummary(oldEp, saved)
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "ok", "endpoint": saved.Endpoint})
}

// dialEditFailure turns what Dialer.Edit refused into the answer. The new
// address was free when it was checked above; when another request takes it
// before the save, an account that may not see that address is told what it
// would have been told a moment later, not that the address exists.
func (a *apiServer) dialEditFailure(p principal, nextEp string, err error) (int, error) {
	switch {
	case errors.Is(err, errDialEndpointMissing):
		return http.StatusNotFound, fmt.Errorf("拨号地址不存在")
	case errors.Is(err, errDialEndpointExists):
		if !a.canUseDialEndpoint(p, nextEp, false) {
			return http.StatusNotFound, fmt.Errorf("新拨号地址不可用")
		}
		return http.StatusConflict, err
	}
	return http.StatusBadRequest, err
}

// dialEditSummary is the operation record of a saved edit: the address change
// and what became of the pinned CRT, as Dialer.Edit reports them.
func dialEditSummary(oldEp string, saved dialEditResult) string {
	summary := oldEp + " -> " + saved.Endpoint
	switch saved.Cert {
	case dialCertUploaded:
		summary += "；已上传新 CRT"
	case dialCertKept:
		summary += "；保留原 CRT"
	case dialCertCleared:
		summary += "；已清除原 CRT"
	}
	return summary
}
