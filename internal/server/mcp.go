package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"jarpilot/internal/version"
)

// The MCP endpoint speaks the Streamable HTTP transport with plain JSON
// replies: no sessions, no server-sent events. It accepts the per-request
// _meta versioning of 2026-07-28 (with server/discover) and the initialize
// handshake of 2024-11-05 through 2025-11-25, so current and older clients
// both connect.

const (
	mcpModernVersion = "2026-07-28"
	mcpLegacyLatest  = "2025-11-25"
	// mcpUnversioned is how a request without any version is read, as the
	// specification allows for clients older than 2025-06-18.
	mcpUnversioned = "2025-03-26"
	maxMCPBody     = 24 << 20 // an upload of up to 16 MiB in base64, and the rest
	// mcpSmallBody is the size up to which requests need no turn for large ones.
	mcpSmallBody = 1 << 20
	mcpListTTL   = 5 * time.Minute
)

var (
	mcpVersions       = []string{mcpModernVersion, "2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}
	mcpLegacyVersions = map[string]bool{"2025-11-25": true, "2025-06-18": true, "2025-03-26": true, "2024-11-05": true}
)

const (
	rpcParseError     = -32700
	rpcInvalidRequest = -32600
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
	rpcHeaderMismatch = -32020
	rpcBadVersion     = -32022
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

var rpcNullID = json.RawMessage("null")

// mcpCall is one JSON-RPC request in the context of the HTTP request and the
// account it came with.
type mcpCall struct {
	api     *apiServer
	http    *http.Request
	who     principal
	version string
	// changed is set once the call sent a request that is recorded by
	// itself; readPath and readStatus are the last request that only read.
	changed    bool
	readPath   string
	readStatus int
}

func (a *apiServer) handleMCP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/mcp" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		// No standalone event stream and no sessions to end.
		w.Header().Set("Allow", http.MethodPost)
		writeRPCError(w, http.StatusMethodNotAllowed, rpcNullID, rpcInvalidRequest, "MCP 端点只接受 POST", nil)
		return
	}
	// Browsers send Origin; pages of other sites are turned away, as the
	// specification asks. What really keeps them out is the token: a browser
	// never adds it by itself, DNS rebinding or not. Command-line clients
	// send no Origin.
	if origin := r.Header.Get("Origin"); origin != "" && !originAllowed(origin, r, a.cfg.AllowedOrigins) {
		writeRPCError(w, http.StatusForbidden, rpcNullID, rpcInvalidRequest, "拒绝跨站请求", nil)
		return
	}
	limiter := a.getTokenLimiter()
	ip := clientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"), a.cfg.TrustedProxies)
	if wait := limiter.retryAfter(ip, time.Now()); wait > 0 {
		w.Header().Set("Retry-After", retrySeconds(wait))
		writeRPCError(w, http.StatusTooManyRequests, rpcNullID, rpcInvalidRequest, "令牌校验失败次数过多，请稍后重试", nil)
		return
	}
	who, err := a.mcpPrincipal(r)
	if err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, errMCPToken) {
			limiter.failure(ip, time.Now())
			w.Header().Set("WWW-Authenticate", `Bearer realm="jarpilot", error="invalid_token"`)
		} else {
			status = http.StatusForbidden // off, or not from the LAN: a token would not help
		}
		writeRPCError(w, status, rpcNullID, rpcInvalidRequest, err.Error(), nil)
		return
	}
	limiter.success(ip)
	if r.ContentLength < 0 || r.ContentLength > mcpSmallBody {
		// Uploads carry their file in the body, held in memory several times
		// while it is decoded: take turns.
		select {
		case a.mcpLarge <- struct{}{}:
			defer func() { <-a.mcpLarge }()
		case <-r.Context().Done():
			return
		}
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMCPBody))
	if err != nil {
		writeRPCError(w, http.StatusRequestEntityTooLarge, rpcNullID, rpcInvalidRequest, fmt.Sprintf("请求超过 %d MiB", maxMCPBody>>20), nil)
		return
	}
	data = bytes.TrimSpace(data)
	if len(data) > 0 && data[0] == '[' {
		a.handleMCPBatch(w, r, who, data) // 2025-03-26 allowed batches
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(data, &req); err != nil {
		writeRPCError(w, http.StatusBadRequest, rpcNullID, rpcParseError, "请求不是有效的 JSON-RPC 消息", nil)
		return
	}
	status, resp := a.serveRPC(r, who, req, true)
	if resp == nil {
		w.WriteHeader(status)
		return
	}
	writeJSON(w, status, resp)
}

func (a *apiServer) handleMCPBatch(w http.ResponseWriter, r *http.Request, who principal, data []byte) {
	var batch []json.RawMessage
	if err := json.Unmarshal(data, &batch); err != nil {
		writeRPCError(w, http.StatusBadRequest, rpcNullID, rpcParseError, "请求不是有效的 JSON", nil)
		return
	}
	if len(batch) == 0 || len(batch) > 32 {
		writeRPCError(w, http.StatusBadRequest, rpcNullID, rpcInvalidRequest, "批量消息应有 1 到 32 条", nil)
		return
	}
	var out []*rpcResponse
	for _, raw := range batch {
		var req rpcRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			_, resp := rpcFail(http.StatusOK, rpcNullID, rpcInvalidRequest, "不是 JSON-RPC 2.0 请求", nil)
			out = append(out, resp)
			continue
		}
		if _, resp := a.serveRPC(r, who, req, false); resp != nil {
			out = append(out, resp)
		}
	}
	if len(out) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func writeRPCError(w http.ResponseWriter, status int, id json.RawMessage, code int, message string, data any) {
	writeJSON(w, status, rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message, Data: data}})
}

func rpcFail(status int, id json.RawMessage, code int, message string, data any) (int, *rpcResponse) {
	return status, &rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message, Data: data}}
}

// serveRPC handles one message. A notification returns no response. single
// is false inside a batch, where header checks do not apply.
func (a *apiServer) serveRPC(r *http.Request, who principal, req rpcRequest, single bool) (int, *rpcResponse) {
	notification := len(req.ID) == 0
	id := req.ID
	if notification {
		id = rpcNullID
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		return rpcFail(http.StatusBadRequest, id, rpcInvalidRequest, "不是 JSON-RPC 2.0 请求", nil)
	}
	if single {
		if method := r.Header.Get("Mcp-Method"); method != "" && method != req.Method {
			return rpcFail(http.StatusBadRequest, id, rpcHeaderMismatch, "Mcp-Method 请求头与消息中的 method 不一致", nil)
		}
	}
	if notification {
		// notifications/initialized, cancellations and the like need no reply.
		return http.StatusAccepted, nil
	}
	if req.Method == "initialize" {
		return http.StatusOK, &rpcResponse{JSONRPC: "2.0", ID: id, Result: a.mcpInitialize(req.Params)}
	}
	version, modern, status, failure := mcpRequestVersion(r, req, single)
	if failure != nil {
		failure.ID = id
		return status, failure
	}
	call := &mcpCall{api: a, http: r, who: who, version: version}
	notFound := http.StatusOK
	if modern {
		notFound = http.StatusNotFound
	}
	switch req.Method {
	case "ping":
		return http.StatusOK, &rpcResponse{JSONRPC: "2.0", ID: id, Result: map[string]any{}}
	case "server/discover":
		return http.StatusOK, &rpcResponse{JSONRPC: "2.0", ID: id, Result: a.mcpDiscover()}
	case "tools/list":
		return http.StatusOK, &rpcResponse{JSONRPC: "2.0", ID: id, Result: map[string]any{
			"resultType": "complete", "tools": call.toolList(), "ttlMs": mcpListTTL.Milliseconds(), "cacheScope": "private"}}
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
			return rpcFail(http.StatusOK, id, rpcInvalidParams, "tools/call 缺少 name", nil)
		}
		if single {
			if name := r.Header.Get("Mcp-Name"); name != "" && name != params.Name {
				return rpcFail(http.StatusBadRequest, id, rpcHeaderMismatch, "Mcp-Name 请求头与要调用的工具不一致", nil)
			}
		}
		tool := call.tool(params.Name)
		if tool == nil {
			return rpcFail(http.StatusOK, id, rpcInvalidParams, "没有这个工具: "+params.Name, nil)
		}
		return http.StatusOK, &rpcResponse{JSONRPC: "2.0", ID: id, Result: call.run(tool, params.Arguments)}
	case "resources/list", "prompts/list":
		// Not offered, but some clients list them regardless.
		key := strings.TrimSuffix(req.Method, "/list")
		return http.StatusOK, &rpcResponse{JSONRPC: "2.0", ID: id, Result: map[string]any{
			"resultType": "complete", key: []any{}, "ttlMs": mcpListTTL.Milliseconds(), "cacheScope": "public"}}
	}
	return rpcFail(notFound, id, rpcMethodNotFound, "不支持的方法: "+req.Method, nil)
}

// mcpRequestVersion reads the version a request declares in _meta or in the
// MCP-Protocol-Version header. A request with neither is a legacy one.
func mcpRequestVersion(r *http.Request, req rpcRequest, single bool) (string, bool, int, *rpcResponse) {
	var params struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	_ = json.Unmarshal(req.Params, &params)
	var inBody string
	if raw, ok := params.Meta["io.modelcontextprotocol/protocolVersion"]; ok {
		_ = json.Unmarshal(raw, &inBody)
	}
	header := ""
	if single {
		header = r.Header.Get("MCP-Protocol-Version")
	}
	if inBody != "" && header != "" && inBody != header {
		_, resp := rpcFail(http.StatusBadRequest, nil, rpcHeaderMismatch, "MCP-Protocol-Version 请求头与消息 _meta 中的协议版本不一致", nil)
		return "", false, http.StatusBadRequest, resp
	}
	version := inBody
	if version == "" {
		version = header
	}
	if version == "" {
		return mcpUnversioned, false, http.StatusOK, nil
	}
	for _, supported := range mcpVersions {
		if version == supported {
			return version, !mcpLegacyVersions[version], http.StatusOK, nil
		}
	}
	_, resp := rpcFail(http.StatusBadRequest, nil, rpcBadVersion, "Unsupported protocol version",
		map[string]any{"supported": mcpVersions, "requested": version})
	return "", false, http.StatusBadRequest, resp
}

func mcpServerInfo() map[string]any {
	return map[string]any{"name": "jarpilot", "title": "JarPilot 控制端", "version": version.Version}
}

func (a *apiServer) mcpInitialize(params json.RawMessage) map[string]any {
	var input struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &input)
	negotiated := mcpLegacyLatest
	if mcpLegacyVersions[input.ProtocolVersion] {
		negotiated = input.ProtocolVersion
	}
	return map[string]any{
		"protocolVersion": negotiated,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      mcpServerInfo(),
		"instructions":    mcpInstructions,
	}
}

func (a *apiServer) mcpDiscover() map[string]any {
	return map[string]any{
		"resultType":        "complete",
		"supportedVersions": mcpVersions,
		"capabilities":      map[string]any{"tools": map[string]any{}},
		"_meta":             map[string]any{"io.modelcontextprotocol/serverInfo": mcpServerInfo()},
		"instructions":      mcpInstructions,
		"ttlMs":             mcpListTTL.Milliseconds(),
		"cacheScope":        "public",
	}
}

// mcpToolError is a tool result that tells the model what went wrong, so it
// can correct the call; protocol errors are kept for malformed requests.
func mcpToolError(format string, args ...any) map[string]any {
	return mcpToolText(fmt.Sprintf(format, args...), true)
}

func mcpToolText(text string, isError bool) map[string]any {
	return map[string]any{"resultType": "complete", "content": []any{map[string]any{"type": "text", "text": text}}, "isError": isError}
}
