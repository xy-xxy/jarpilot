package server

import (
	"bytes"
	"crypto/subtle"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const maxRequestBodySize = 4 << 20 // 普通 API 请求最多 4 MiB；上传另有 2 GiB 限制。

func validToken(got, want string) bool {
	return want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		// 保留当前 UI 的内联脚本，同时禁止嵌套页面、插件和 base URL 改写。
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

func safeMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

func parseOrigin(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.Opaque != "" || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, false
	}
	return u, true
}

func originPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

func sameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && originPort(a) == originPort(b)
}

func originAllowed(raw string, r *http.Request, allowed []string) bool {
	u, ok := parseOrigin(raw)
	if !ok {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if current, ok := parseOrigin(scheme + "://" + r.Host); ok && sameOrigin(u, current) {
		return true
	}
	for _, origin := range allowed {
		if configured, ok := parseOrigin(origin); ok && sameOrigin(u, configured) {
			return true
		}
		// 保留已有的 host:port 白名单配置格式。
		if !strings.Contains(origin, "://") && strings.EqualFold(u.Host, origin) {
			return true
		}
	}
	return false
}

func requestOriginAllowed(r *http.Request, allowed []string) bool {
	if origins := r.Header.Values("Origin"); len(origins) != 0 {
		return len(origins) == 1 && originAllowed(origins[0], r, allowed)
	}
	if refs := r.Header.Values("Referer"); len(refs) != 0 {
		if len(refs) != 1 {
			return false
		}
		u, err := url.Parse(refs[0])
		if err != nil || u.User != nil {
			return false
		}
		return originAllowed(u.Scheme+"://"+u.Host, r, allowed)
	}
	// 浏览器跨站请求即使隐藏了 Referer 也必须拒绝；CLI 不发送这些头。
	site := r.Header.Get("Sec-Fetch-Site")
	return site == "" || site == "same-origin" || site == "none"
}

func uploadRequest(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	if r.URL.Path == "/api/agents/upgrade" || r.URL.Path == "/api/server/upgrade" {
		return true
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/nodes/"), "/"), "/")
	if !strings.HasPrefix(r.URL.Path, "/api/nodes/") || len(parts) < 2 || parts[0] == "" {
		return false
	}
	return (len(parts) == 2 && (parts[1] == "agent" || parts[1] == "jdks" || parts[1] == "nacos" || parts[1] == "binary-service")) ||
		(len(parts) == 3 && parts[1] == "nginx" && parts[2] == "upload") ||
		(len(parts) == 4 && parts[1] == "services" && (parts[3] == "jar" || parts[3] == "file"))
}

// limitRequestBody 在任何变更发生前完整检查普通请求，避免解码器忽略尾部或错误后继续执行。
// 上传保持流式处理，大小错误由 receiveUpload 返回。
func limitRequestBody(w http.ResponseWriter, r *http.Request) error {
	limit := int64(maxRequestBodySize)
	upload := uploadRequest(r)
	if upload {
		limit = maxUploadSize
	}
	if r.ContentLength > limit {
		return &http.MaxBytesError{Limit: limit}
	}
	if r.Body == nil {
		return nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if upload {
		return nil
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return fmt.Errorf("读取请求失败: %w", err)
	}
	if err := r.Body.Close(); err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return nil
}
