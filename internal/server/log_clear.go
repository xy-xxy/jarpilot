package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"jarpilot/internal/agent"
	"jarpilot/internal/proto"
)

func decodeLogClearPayload(r *http.Request) (proto.LogsPayload, error) {
	var payload proto.LogsPayload
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		if err == io.EOF {
			return payload, nil
		}
		return payload, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("请求只能包含一个 JSON 对象")
		}
		return payload, err
	}
	return payload, nil
}

func (a *apiServer) handleRemoteLogClear(w http.ResponseWriter, r *http.Request, node, action, service string) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	payload, err := decodeLogClearPayload(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	data, err := a.hub.Call(node, action, service, payload)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func (a *apiServer) handleServerLogs(w http.ResponseWriter, r *http.Request) {
	if a.accounts != nil && !a.accounts.allNodes(a.principalOf(r).Username) {
		writeErr(w, http.StatusForbidden, fmt.Errorf("当前账号的机器范围受限，不能查看包含其他机器信息的控制端日志"))
		return
	}
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	file, err := serverLogFileName(proto.LogsPayload{File: r.URL.Query().Get("file"), Prev: r.URL.Query().Get("prev") == "1"})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	path, err := agent.ResolveLogFile(a.paths.LogsDir(), file)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	n, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	if n > 10000 {
		n = 10000
	}
	lines, err := agent.ReadLastLines(path, n)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	agent.DecodeLogLines(lines, r.URL.Query().Get("encoding"))
	writeJSON(w, http.StatusOK, map[string]any{"lines": lines})
}

func (a *apiServer) handleServerLogsClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	payload, err := decodeLogClearPayload(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	file, err := serverLogFileName(payload)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := agent.TruncateLogFile(a.paths.LogsDir(), file); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
}

func serverLogFileName(p proto.LogsPayload) (string, error) {
	file := p.File
	switch file {
	case "", "server.log":
		file = "server.log"
	case "server-upgrade.log":
	default:
		return "", fmt.Errorf("不支持的控制端日志文件")
	}
	if p.Prev {
		file += ".1"
	}
	return file, nil
}

func (a *apiServer) handleAuditClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed"))
		return
	}
	if a.roleOf(r) != "admin" {
		writeErr(w, http.StatusForbidden, fmt.Errorf("仅管理账号可清空审计记录"))
		return
	}
	payload, err := decodeLogClearPayload(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if payload.File != "" || payload.Prev {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("审计清空范围固定为当前和轮转记录"))
		return
	}
	if err := a.audit.Clear(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// The auth wrapper records this successful request after the handler returns.
	writeJSON(w, http.StatusOK, map[string]string{"result": "ok"})
}
