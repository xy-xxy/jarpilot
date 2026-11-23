package agent

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"jarpilot/internal/logfile"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
)

type apiServer struct {
	mgr     *Manager
	cfg     *AgentConfig
	dataDir string
}

func NewAPI(mgr *Manager, cfg *AgentConfig, dataDir string) http.Handler {
	a := &apiServer{mgr: mgr, cfg: cfg, dataDir: dataDir}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", a.handleStatus)
	mux.HandleFunc("/api/services", a.handleServices)
	mux.HandleFunc("/api/services/", a.handleService)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// This API is for CLI clients only. Even same-origin browser requests are
		// rejected so a browser cannot create or start local executable services.
		for _, header := range []string{"Origin", "Referer", "Sec-Fetch-Site"} {
			if len(r.Header.Values(header)) != 0 {
				writeErr(w, http.StatusForbidden, fmt.Errorf("本地 API 不接受浏览器请求"))
				return
			}
		}
		if cfg.Token != "" {
			tokens := r.Header.Values("X-JarPilot-Token")
			if len(tokens) != 1 || subtle.ConstantTimeCompare([]byte(tokens[0]), []byte(cfg.Token)) != 1 {
				writeErr(w, http.StatusUnauthorized, fmt.Errorf("本地 API token 无效"))
				return
			}
		} else if !localAPIRequest(r) {
			writeErr(w, http.StatusForbidden, fmt.Errorf("未配置 token 的本地 API 仅接受本机回环请求"))
			return
		}
		if mgr.UpgradeInProgress() && r.Method != http.MethodGet {
			writeErr(w, http.StatusConflict, fmt.Errorf("Agent 正在交接业务进程，请稍后再操作"))
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func localAPIRequest(r *http.Request) bool {
	remote, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(remote).IsLoopback() {
		return false
	}
	host := r.Host
	if hostname, _, err := net.SplitHostPort(host); err == nil {
		host = hostname
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (a *apiServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":   Version,
		"node_name": a.cfg.NodeName,
		"os":        runtime.GOOS,
		"arch":      runtime.GOARCH,
		"data_dir":  a.dataDir,
		"pid":       os.Getpid(),
		"services":  len(a.mgr.List()),
	})
}

func (a *apiServer) handleServices(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, a.mgr.List())
	case http.MethodPost:
		var spec ServiceSpec
		if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if err := a.mgr.Add(&spec); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
	default:
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
	}
}

// /api/services/{name}[/start|stop|restart|logs]
func (a *apiServer) handleService(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/services/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("缺少服务名"))
		return
	}
	name := parts[0]

	if len(parts) == 1 {
		a.handleServiceRoot(w, r, name)
		return
	}
	if len(parts) != 2 {
		writeErr(w, http.StatusNotFound, fmt.Errorf("未知路径"))
		return
	}

	sup, err := a.mgr.Get(name)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	action := parts[1]
	if action == "logs" {
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
			return
		}
		n, _ := strconv.Atoi(r.URL.Query().Get("lines"))
		lines, err := logfile.ReadLastLines(a.mgr.Paths().ServiceLog(name), n)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"lines": lines})
		return
	}

	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	switch action {
	case "start":
		err = a.mgr.StartWithDependencies(name)
	case "stop":
		err = sup.Stop()
	case "restart":
		err = a.mgr.RestartWithDependencies(name)
	default:
		writeErr(w, http.StatusNotFound, fmt.Errorf("未知操作 %q", action))
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
}

func (a *apiServer) handleServiceRoot(w http.ResponseWriter, r *http.Request, name string) {
	switch r.Method {
	case http.MethodGet:
		sup, err := a.mgr.Get(name)
		if err != nil {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"spec": sup.Spec(), "status": sup.Status()})
	case http.MethodPut:
		var spec ServiceSpec
		if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		spec.Name = name
		created, err := a.mgr.Upsert(&spec)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		result := "updated"
		if created {
			result = "created"
		}
		writeJSON(w, http.StatusOK, map[string]string{"result": result})
	case http.MethodDelete:
		if err := a.mgr.Remove(name); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
	default:
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
	}
}
