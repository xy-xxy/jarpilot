package server

import (
	"fmt"
	"io"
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
