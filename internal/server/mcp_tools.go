package server

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"jarpilot/internal/proto"
)

// The tools replay API requests into the Server's own handlers as the token's
// account, so permissions, machine access, operation tracking and audit are
// exactly those of the browser.

const (
	mcpResponseLimit = 1 << 20  // response text handed back to the model
	mcpCaptureLimit  = 8 << 20  // response bytes kept while a handler writes
	maxMCPUpload     = 16 << 20 // decoded upload size through the upload tool
)

//go:embed mcp_api.md
var mcpAPIReference string

// mcpGuide is the Chinese guide to the tools and endpoints, shown on the
// “MCP 接入” card.
//
//go:embed mcp_guide.md
var mcpGuide string

const mcpInstructions = `JarPilot 控制端：统一管理多台机器（节点）上的 Java/JAR 服务、中间件（Nacos、Redis、MinIO 等）、容器、文件、数据库和 Agent。
你以令牌绑定的账号身份操作，权限、可见机器和审计与该账号在网页上完全一致；被拒绝时说明当前账号没有这项权限，不要换方法绕过。
常用：jarpilot_list_machines 查机器与在线状态 → jarpilot_list_services 看某台机器的服务 → jarpilot_service_control 启停 → jarpilot_service_logs 看日志 → jarpilot_run_command 在机器上执行命令。
其余功能（部署、配置、文件、数据库、Nginx、JDK、发布与回退、下级控制端、升级等）用 jarpilot_api 调用 HTTP 接口；先用 jarpilot_api_reference 查接口和参数，不要猜路径。小文件（≤16 MiB）用 jarpilot_upload；超过 16 MiB 的大文件（如发布 JAR、上传安装包，最大 2 GiB）调用 jarpilot_large_upload 获取大文件直接上传 curl 命令。
修改账号/密码/角色、下载或恢复控制端备份、管理 MCP 令牌、打开网页代理和中间件控制台只能由用户在网页上操作，MCP 会拒绝。
停止、重启、删除、覆盖、执行命令都会影响正在运行的业务，执行前向用户确认目标机器和服务。接口返回的报错是中文，原样转述给用户。`

type mcpTool struct {
	name, title, description string
	schema                   map[string]any
	// readOnly tools only read. mutates tools can only change things, so a
	// read-only token does not see them.
	readOnly, mutates, destructive bool
	run                            func(c *mcpCall, args json.RawMessage) map[string]any
}

var mcpTools []*mcpTool

func init() {
	mcpTools = []*mcpTool{
		{name: "jarpilot_api", title: "调用控制端接口", destructive: true,
			description: "调用 JarPilot 控制端的任意 HTTP 接口（路径以 /api/ 开头），身份和权限与令牌绑定的账号相同。可完成网页上的所有操作。先用 jarpilot_api_reference 查接口。返回 HTTP 状态和响应内容（JSON 原样返回，二进制以 base64 返回）。",
			schema: mcpObject(map[string]any{
				"method": map[string]any{"type": "string", "enum": []string{"GET", "POST", "PUT", "DELETE"}, "description": "HTTP 方法"},
				"path":   map[string]any{"type": "string", "description": "接口路径，如 /api/nodes 或 /api/nodes/{机器ID}/services；可带查询串。路径中的机器 ID、服务名按 URL 规则转义"},
				"query":  map[string]any{"type": "object", "description": "查询参数，会追加到 path 后", "additionalProperties": map[string]any{"type": []string{"string", "number", "boolean"}}},
				"body":   map[string]any{"description": "请求体，按接口要求传 JSON 对象或数组；GET/DELETE 一般不传"},
			}, "method", "path"),
			run: (*mcpCall).toolAPI},
		{name: "jarpilot_upload", title: "上传文件到控制端接口", mutates: true,
			description: "向需要上传文件的接口发送 multipart 请求（例如发布小体积 JAR、上传配置文件、上传小机器文件）。文件内容用 content_base64（二进制）或 content_text（文本）传入，解码后最多 16 MiB；超过 16 MiB 的大文件或本机磁盘上的安装包（如几十 MB 以上的 JAR、JDK/中间件包、Linux 离线系统包，最大 2 GiB）不要转 base64，请调用 jarpilot_large_upload 获取大文件直接上传 curl 命令。fields 是与文件一起提交的表单字段，字段名见 jarpilot_api_reference。",
			schema: mcpObject(map[string]any{
				"path":           map[string]any{"type": "string", "description": "上传接口路径，如 /api/nodes/{机器ID}/services/{服务名}/jar"},
				"filename":       map[string]any{"type": "string", "description": "文件名，如 app.jar"},
				"content_base64": map[string]any{"type": "string", "description": "文件内容的 base64"},
				"content_text":   map[string]any{"type": "string", "description": "文本文件内容（与 content_base64 二选一）"},
				"fields":         map[string]any{"type": "object", "description": "其他表单字段", "additionalProperties": map[string]any{"type": []string{"string", "number", "boolean"}}},
				"file_field":     map[string]any{"type": "string", "description": "文件字段名，默认 file"},
			}, "path", "filename"),
			run: (*mcpCall).toolUpload},
		{name: "jarpilot_large_upload", title: "大文件直接上传提示", mutates: true, destructive: true,
			description: "上传超过 16 MiB 的大文件或本机磁盘上的安装包（如发布几十 MB 以上的 JAR、上传 JDK/Tomcat/Nacos/中间件安装包、Linux 离线系统包、容器镜像包、大机器文件，单个最大 2 GiB）。不要读取大文件内容或转 base64；调用本工具生成针对目标接口的大文件直接上传 curl 命令（含 30 分钟有效临时上传凭证，原 MCP 令牌同样有效），再由本机终端或用户执行 curl 流式上传。",
			schema: mcpObject(map[string]any{
				"machine":    map[string]any{"type": "string", "description": "可选，机器 ID，或机器名称/备注名（唯一匹配时）；与 service 一起传时自动生成发布 JAR 接口路径"},
				"service":    map[string]any{"type": "string", "description": "可选，服务名（配合 machine 生成 /api/nodes/{机器ID}/services/{服务名}/jar）"},
				"path":       map[string]any{"type": "string", "description": "可选，上传接口路径（以 /api/ 开头，可带查询串），如 /api/nodes/{机器ID}/jdks、/api/nodes/{机器ID}/system-packages/preflight、/api/nodes/{机器ID}/machine-files/upload"},
				"local_file": map[string]any{"type": "string", "description": "可选，本机待上传文件路径，如 app.jar 或 ./target/demo.jar，默认 app.jar"},
				"restart":    map[string]any{"type": "boolean", "description": "可选，发布 JAR 时替换后是否重启服务（machine+service 快捷模式下默认 true）"},
				"verify":     map[string]any{"type": "boolean", "description": "可选，发布 JAR 时是否等待健康检查并在失败时自动回滚"},
				"fields":     map[string]any{"type": "object", "description": "可选，与文件一起提交的表单字段（生成的 curl 中自动排在文件字段之前）", "additionalProperties": map[string]any{"type": []string{"string", "number", "boolean"}}},
				"file_field": map[string]any{"type": "string", "description": "可选，文件表单字段名，默认 file"},
			}),
			run: (*mcpCall).toolLargeUpload},
		{name: "jarpilot_api_reference", title: "查询控制端接口说明", readOnly: true,
			description: "查询 JarPilot 控制端 HTTP 接口说明：不带参数返回目录和通用约定；section 返回某一章节；search 返回包含关键词的接口条目。调用 jarpilot_api 前先查这里，不要猜接口路径和字段。",
			schema: mcpObject(map[string]any{
				"section": map[string]any{"type": "string", "description": "章节标题（或其中一部分），如 Services、Terminal、Databases"},
				"search":  map[string]any{"type": "string", "description": "关键词，如 jar、restart、nginx、backup"},
			}),
			run: (*mcpCall).toolReference},
	}
	mcpTools = append(mcpTools, mcpTaskTools()...)
}

func mcpObject(properties map[string]any, required ...string) map[string]any {
	schema := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func (c *mcpCall) visible(t *mcpTool) bool { return !t.mutates || !c.who.ReadOnly }

func (c *mcpCall) toolList() []map[string]any {
	out := make([]map[string]any, 0, len(mcpTools))
	for _, t := range mcpTools {
		if !c.visible(t) {
			continue
		}
		out = append(out, map[string]any{
			"name": t.name, "title": t.title, "description": t.description, "inputSchema": t.schema,
			"annotations": map[string]any{"title": t.title, "readOnlyHint": t.readOnly, "destructiveHint": t.destructive,
				"idempotentHint": t.readOnly, "openWorldHint": false},
		})
	}
	return out
}

func (c *mcpCall) tool(name string) *mcpTool {
	for _, t := range mcpTools {
		if t.name == name && c.visible(t) {
			return t
		}
	}
	return nil
}

func (c *mcpCall) run(t *mcpTool, args json.RawMessage) (result map[string]any) {
	started := time.Now()
	defer func() {
		if recovered := recover(); recovered != nil {
			result = mcpToolError("工具执行出错: %v", recovered)
		}
		c.recordRead(t, result, time.Since(started))
	}()
	if len(bytes.TrimSpace(args)) == 0 || string(bytes.TrimSpace(args)) == "null" {
		args = json.RawMessage("{}")
	}
	return t.run(c, args)
}

// recordRead puts a call that only read (or was refused) into the operation
// record, once, under the last path it read; a call that changed something is
// recorded by its own requests, and one that read nothing on the Server is
// not recorded.
func (c *mcpCall) recordRead(t *mcpTool, result map[string]any, took time.Duration) {
	if c.changed || c.readPath == "" || c.api.audit == nil {
		return
	}
	status := c.readStatus
	if failed, _ := result["isError"].(bool); failed && status < 400 {
		status = http.StatusBadRequest
	}
	ip := clientIP(c.http.RemoteAddr, c.http.Header.Get("X-Forwarded-For"), c.api.cfg.TrustedProxies)
	c.api.audit.LogMCPRead(c.who, ip, c.readPath, t.title, status, took.Milliseconds())
}

// mcpRecorder collects a handler's response in memory. Past the limit its
// writes fail, so that a handler streaming a large download from an Agent
// stops instead of fetching all of it for nothing.
type mcpRecorder struct {
	status int
	header http.Header
	body   bytes.Buffer
	total  int64
	wrote  bool
	full   bool
}

var errMCPResponseFull = errors.New("响应超过 MCP 能返回的大小")

func (m *mcpRecorder) Header() http.Header { return m.header }

func (m *mcpRecorder) WriteHeader(code int) {
	if !m.wrote {
		m.status, m.wrote = code, true
	}
}

func (m *mcpRecorder) Write(p []byte) (int, error) {
	m.WriteHeader(http.StatusOK)
	room := mcpCaptureLimit - m.body.Len()
	if len(p) > room {
		m.full = true
		if room <= 0 {
			return 0, errMCPResponseFull
		}
		m.body.Write(p[:room])
		m.total += int64(room)
		return room, errMCPResponseFull
	}
	m.body.Write(p)
	m.total += int64(len(p))
	return len(p), nil
}

func (m *mcpRecorder) Flush() {}

// do sends one API request as the token's account and returns the response.
// body may be nil.
func (c *mcpCall) do(method, target string, body io.Reader, contentType string) (*mcpRecorder, error) {
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || !strings.HasPrefix(u.Path, "/api/") {
		return nil, fmt.Errorf("path 必须是以 /api/ 开头的接口路径")
	}
	if cleaned := path.Clean(u.Path); cleaned != u.Path && cleaned+"/" != u.Path {
		return nil, fmt.Errorf("path 不能包含 . 或 .. 段")
	}
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete:
	default:
		return nil, fmt.Errorf("method 只能是 GET、POST、PUT 或 DELETE")
	}
	if reason := mcpForbidden(method, u.Path, c.who.ReadOnly); reason != "" {
		// The refusal is recorded, so that what an assistant tried is visible.
		c.readPath, c.readStatus = u.Path, http.StatusForbidden
		return nil, errors.New(reason)
	}
	who, err := c.api.refreshMCPPrincipal(c.who)
	if err != nil {
		return nil, err
	}
	c.who = who
	if body == nil {
		body = http.NoBody
	}
	outer := c.http
	req, err := http.NewRequestWithContext(outer.Context(), method, u.RequestURI(), body)
	if err != nil {
		return nil, err
	}
	if _, sized := body.(*bytes.Reader); !sized && body != http.NoBody {
		req.ContentLength = -1
	}
	req.URL, req.RequestURI = u, u.RequestURI()
	req.Host, req.RemoteAddr, req.TLS = outer.Host, outer.RemoteAddr, outer.TLS
	if forwarded := outer.Header.Get("X-Forwarded-For"); forwarded != "" {
		req.Header.Set("X-Forwarded-For", forwarded)
	}
	req.Header.Set("User-Agent", "jarpilot-mcp")
	req.Header.Set("Accept", "application/json")
	if body != http.NoBody {
		req.Header.Set("Content-Type", contentType)
	}
	rec := &mcpRecorder{status: http.StatusOK, header: http.Header{}}
	c.api.mux.ServeHTTP(rec, withPrincipal(req, c.who))
	if method == http.MethodGet {
		c.readPath, c.readStatus = u.Path, rec.status
	} else {
		c.changed = true
	}
	return rec, nil
}

// doJSON sends a JSON request and decodes a successful JSON reply into out.
func (c *mcpCall) doJSON(method, target string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(data)
	}
	rec, err := c.do(method, target, body, "application/json")
	if err != nil {
		return 0, err
	}
	if rec.status >= 400 {
		return rec.status, fmt.Errorf("%s", responseError(rec))
	}
	if out != nil {
		if err := json.Unmarshal(rec.body.Bytes(), out); err != nil {
			return rec.status, fmt.Errorf("接口返回的不是预期的 JSON: %v", err)
		}
	}
	return rec.status, nil
}

// responseError is the message of an API error reply.
func responseError(rec *mcpRecorder) string {
	var failure struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(rec.body.Bytes(), &failure) == nil && failure.Error != "" {
		return fmt.Sprintf("HTTP %d：%s", rec.status, failure.Error)
	}
	text := strings.TrimSpace(rec.body.String())
	if len(text) > 2000 || !utf8.ValidString(text) {
		text = fmt.Sprintf("（%d 字节）", rec.total)
	}
	return fmt.Sprintf("HTTP %d：%s", rec.status, text)
}

// httpResult turns an API reply into a tool result: JSON and text as they
// are, binary content in base64, both cut at mcpResponseLimit.
func httpResult(rec *mcpRecorder) map[string]any {
	contentType := rec.header.Get("Content-Type")
	mediaType, _, _ := mime.ParseMediaType(contentType)
	var b strings.Builder
	fmt.Fprintf(&b, "HTTP %d", rec.status)
	if disposition := rec.header.Get("Content-Disposition"); disposition != "" {
		fmt.Fprintf(&b, "\nContent-Disposition: %s", disposition)
	}
	data := rec.body.Bytes()
	textual := mediaType == "" || strings.HasPrefix(mediaType, "text/") || strings.HasSuffix(mediaType, "json") ||
		strings.HasSuffix(mediaType, "xml") || mediaType == "application/javascript" || mediaType == "application/x-yaml"
	if textual && utf8.Valid(data) {
		if mediaType != "" && !strings.HasSuffix(mediaType, "json") {
			fmt.Fprintf(&b, "\nContent-Type: %s", contentType)
		}
		b.WriteString("\n\n")
		if len(data) > mcpResponseLimit {
			cut := mcpResponseLimit
			for cut > 0 && !utf8.RuneStart(data[cut]) {
				cut--
			}
			b.Write(data[:cut])
			size := fmt.Sprintf("共 %d 字节", rec.total)
			if rec.full {
				size = fmt.Sprintf("超过 %d MiB", mcpCaptureLimit>>20)
			}
			fmt.Fprintf(&b, "\n\n…（已截断：%s，只返回前 %d 字节；请用接口的分页、行数或过滤参数缩小范围）", size, cut)
		} else {
			b.Write(data)
		}
		return mcpToolText(b.String(), rec.status >= 400)
	}
	if rec.full {
		fmt.Fprintf(&b, "\nContent-Type: %s\n大小: 超过 %d MiB", contentType, mcpCaptureLimit>>20)
	} else {
		fmt.Fprintf(&b, "\nContent-Type: %s\n大小: %d 字节", contentType, rec.total)
	}
	if rec.full || rec.total > mcpResponseLimit {
		b.WriteString("\n内容过大，没有返回；请让用户在网页上下载")
		return mcpToolText(b.String(), rec.status >= 400)
	}
	b.WriteString("\n内容（base64）:\n")
	b.WriteString(base64.StdEncoding.EncodeToString(data))
	return mcpToolText(b.String(), rec.status >= 400)
}

func mcpWithQuery(target string, query map[string]any) (string, error) {
	if len(query) == 0 {
		return target, nil
	}
	u, err := url.Parse(target)
	if err != nil {
		return "", err
	}
	values := u.Query()
	keys := make([]string, 0, len(query))
	for key := range query {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		values.Set(key, scalarString(query[key]))
	}
	u.RawQuery = values.Encode()
	return u.String(), nil
}

func scalarString(v any) string {
	switch value := v.(type) {
	case string:
		return value
	case bool:
		return strconv.FormatBool(value)
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	case nil:
		return ""
	}
	data, _ := json.Marshal(v)
	return string(data)
}

func (c *mcpCall) toolAPI(args json.RawMessage) map[string]any {
	var in struct {
		Method string          `json:"method"`
		Path   string          `json:"path"`
		Query  map[string]any  `json:"query"`
		Body   json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return mcpToolError("参数无效: %v", err)
	}
	target, err := mcpWithQuery(in.Path, in.Query)
	if err != nil {
		return mcpToolError("path 无效: %v", err)
	}
	var body io.Reader
	if trimmed := bytes.TrimSpace(in.Body); len(trimmed) > 0 && string(trimmed) != "null" {
		body = bytes.NewReader(trimmed)
	}
	rec, err := c.do(strings.ToUpper(in.Method), target, body, "application/json")
	if err != nil {
		return mcpToolError("%v", err)
	}
	return httpResult(rec)
}

func (c *mcpCall) toolUpload(args json.RawMessage) map[string]any {
	var in struct {
		Path          string         `json:"path"`
		Filename      string         `json:"filename"`
		ContentBase64 string         `json:"content_base64"`
		ContentText   *string        `json:"content_text"`
		Fields        map[string]any `json:"fields"`
		FileField     string         `json:"file_field"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return mcpToolError("参数无效: %v", err)
	}
	// The file is decoded on its way into the request, not held again in
	// memory; the base64 is checked and measured first without keeping it.
	var open func() io.Reader
	var size int64
	switch {
	case in.ContentText != nil && in.ContentBase64 != "":
		return mcpToolError("content_base64 和 content_text 只能传一个")
	case in.ContentText != nil:
		text := *in.ContentText
		open = func() io.Reader { return strings.NewReader(text) }
		size = int64(len(text))
	default:
		encoded := in.ContentBase64
		open = func() io.Reader { return base64.NewDecoder(base64.StdEncoding, skipSpace{strings.NewReader(encoded)}) }
		n, err := io.Copy(io.Discard, open())
		if err != nil {
			return mcpToolError("content_base64 不是有效的 base64: %v", err)
		}
		size = n
	}
	localHint := strings.TrimSpace(in.Filename)
	if localHint == "" {
		localHint = "app.jar"
	}
	if size == 0 {
		if in.ContentText == nil && strings.TrimSpace(in.ContentBase64) == "" && strings.TrimSpace(in.Path) != "" {
			if guide, err := c.largeUploadPromptForPath(in.Path, localHint, in.Fields, in.FileField); err == nil {
				return mcpToolError("文件内容为空（未传入 content_base64 或 content_text）。若要上传本机磁盘上的文件或超过 %d MiB 的大文件，请直接执行下方命令（或调用 jarpilot_large_upload）：\n\n%s", maxMCPUpload>>20, guide)
			}
		}
		return mcpToolError("文件内容为空")
	}
	if size > maxMCPUpload {
		if guide, err := c.largeUploadPromptForPath(in.Path, localHint, in.Fields, in.FileField); err == nil {
			return mcpToolError("文件超过 %d MiB（当前 %d 字节），不能通过 jarpilot_upload 传输；请直接执行下方命令流式直传（或调用 jarpilot_large_upload）：\n\n%s", maxMCPUpload>>20, size, guide)
		}
		return mcpToolError("文件超过 %d MiB，请调用 jarpilot_large_upload 获取大文件直接上传 curl 命令（原 MCP 令牌同样有效）", maxMCPUpload>>20)
	}
	field := in.FileField
	if field == "" {
		field = "file"
	}
	name := path.Base(strings.ReplaceAll(in.Filename, "\\", "/"))
	if name == "" || name == "." || name == "/" {
		return mcpToolError("filename 无效")
	}
	keys := make([]string, 0, len(in.Fields))
	for key := range in.Fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	reader, writer := io.Pipe()
	form := multipart.NewWriter(writer)
	go func() {
		var err error
		// Form fields come first: handlers read them before the file streams in.
		for _, key := range keys {
			if err = form.WriteField(key, scalarString(in.Fields[key])); err != nil {
				break
			}
		}
		if err == nil {
			var part io.Writer
			if part, err = form.CreateFormFile(field, name); err == nil {
				_, err = io.Copy(part, open())
			}
		}
		if err == nil {
			err = form.Close()
		}
		writer.CloseWithError(err)
	}()
	rec, err := c.do(http.MethodPost, in.Path, reader, form.FormDataContentType())
	// Ends the writer when the handler stopped reading, or never started.
	reader.CloseWithError(io.ErrClosedPipe)
	if err != nil {
		return mcpToolError("%v", err)
	}
	return httpResult(rec)
}

// skipSpace drops the spaces, tabs and line breaks that base64 text may carry.
type skipSpace struct{ r io.Reader }

func (s skipSpace) Read(p []byte) (int, error) {
	for {
		n, err := s.r.Read(p)
		kept := p[:0]
		for _, b := range p[:n] {
			if b != ' ' && b != '\t' && b != '\n' && b != '\r' {
				kept = append(kept, b)
			}
		}
		if len(kept) > 0 || err != nil {
			return len(kept), err
		}
	}
}

// toolReference serves the embedded API reference by section or keyword.
func (c *mcpCall) toolReference(args json.RawMessage) map[string]any {
	var in struct {
		Section string `json:"section"`
		Search  string `json:"search"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return mcpToolError("参数无效: %v", err)
	}
	sections := splitReference(mcpAPIReference)
	switch {
	case strings.TrimSpace(in.Section) != "":
		want := strings.ToLower(strings.TrimSpace(in.Section))
		var found []string
		for _, s := range sections {
			if strings.Contains(strings.ToLower(s.title), want) {
				found = append(found, s.text)
			}
		}
		if len(found) == 0 {
			return mcpToolError("没有找到章节“%s”。目录：\n%s", in.Section, referenceIndex(sections))
		}
		return mcpToolText(limitText(strings.Join(found, "\n\n")), false)
	case strings.TrimSpace(in.Search) != "":
		want := strings.ToLower(strings.TrimSpace(in.Search))
		var found []string
		for _, s := range sections {
			for _, entry := range splitEntries(s.text) {
				if strings.Contains(strings.ToLower(entry), want) {
					found = append(found, "["+s.title+"]\n"+entry)
				}
			}
		}
		if len(found) == 0 {
			return mcpToolError("没有包含“%s”的接口。目录：\n%s", in.Search, referenceIndex(sections))
		}
		return mcpToolText(limitText(strings.Join(found, "\n\n")), false)
	}
	intro := ""
	if len(sections) > 0 && sections[0].title == "" {
		intro = sections[0].text + "\n\n"
	}
	for _, s := range sections {
		if strings.EqualFold(s.title, "Conventions") {
			intro += s.text + "\n\n"
		}
	}
	return mcpToolText(limitText(intro+"## 目录（用 section 参数读取）\n"+referenceIndex(sections)), false)
}

type referenceSection struct{ title, text string }

// splitReference cuts the reference at its level-2 headings.
func splitReference(doc string) []referenceSection {
	var out []referenceSection
	current := referenceSection{}
	var lines []string
	flush := func() {
		current.text = strings.TrimSpace(strings.Join(lines, "\n"))
		if current.text != "" {
			out = append(out, current)
		}
	}
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(line, "## ") {
			flush()
			current, lines = referenceSection{title: strings.TrimSpace(strings.TrimPrefix(line, "## "))}, nil
		}
		lines = append(lines, line)
	}
	flush()
	return out
}

// splitEntries cuts a section into its endpoint entries, which start with a
// level-3 heading or a line naming an HTTP method.
func splitEntries(text string) []string {
	var out []string
	var current []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "### ") || startsWithMethod(line) {
			if len(current) > 0 {
				out = append(out, strings.TrimSpace(strings.Join(current, "\n")))
			}
			current = nil
		}
		current = append(current, line)
	}
	if len(current) > 0 {
		out = append(out, strings.TrimSpace(strings.Join(current, "\n")))
	}
	return out
}

func startsWithMethod(line string) bool {
	line = strings.TrimLeft(line, "-*` ")
	for _, method := range []string{"GET ", "POST ", "PUT ", "DELETE ", "GET|", "POST|"} {
		if strings.HasPrefix(line, method) {
			return true
		}
	}
	return false
}

func referenceIndex(sections []referenceSection) string {
	var b strings.Builder
	for _, s := range sections {
		if s.title != "" {
			fmt.Fprintf(&b, "- %s\n", s.title)
		}
	}
	return b.String()
}

func limitText(text string) string {
	if len(text) <= mcpResponseLimit/4 {
		return text
	}
	cut := mcpResponseLimit / 4
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "\n\n…（内容较多已截断，请用 search 缩小范围）"
}

var (
	mcpFormKeyRe      = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	mcpExternalHostRe = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?(?::[0-9]{1,5})?$|^\[[0-9A-Fa-f:]+\](?::[0-9]{1,5})?$`)
)

func (c *mcpCall) toolLargeUpload(args json.RawMessage) map[string]any {
	var in struct {
		Machine   string         `json:"machine"`
		Service   string         `json:"service"`
		Path      string         `json:"path"`
		LocalFile string         `json:"local_file"`
		Restart   *bool          `json:"restart"`
		Verify    *bool          `json:"verify"`
		Fields    map[string]any `json:"fields"`
		FileField string         `json:"file_field"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return mcpToolError("参数无效: %v", err)
	}
	rawPath := strings.TrimSpace(in.Path)
	machineRef := strings.TrimSpace(in.Machine)
	serviceName := strings.TrimSpace(in.Service)

	if rawPath == "" && machineRef == "" && serviceName == "" {
		who, err := c.api.refreshMCPPrincipal(c.who)
		if err != nil {
			return mcpToolError("%v", err)
		}
		if who.ReadOnly {
			return mcpToolError("%v", errMCPReadOnly)
		}
		c.who = who
		base, isHTTPS := c.serverExternalBaseURL()
		var b strings.Builder
		b.WriteString("大文件直接上传（例如发布 JAR，单个文件最大 2 GiB，令牌同样有效）\n")
		fmt.Fprintf(&b, "curl -H \"Authorization: Bearer <MCP令牌>\" -F \"file=@app.jar\" \"%s/api/nodes/机器ID/services/服务名/jar?restart=1\"\n\n", base)
		b.WriteString("常用大文件上传接口（POST multipart，其他表单字段必须写在 file 之前）：\n")
		b.WriteString("- 发布/更新 JAR：/api/nodes/{机器ID}/services/{服务名}/jar?restart=1&verify=1（可选字段 note）\n")
		b.WriteString("- 上传服务配置文件：/api/nodes/{机器ID}/services/{服务名}/file（可选字段 scope、path）\n")
		b.WriteString("- 上传机器任意文件：/api/nodes/{机器ID}/machine-files/upload（字段 dir）\n")
		b.WriteString("- 安装/更新 JDK：/api/nodes/{机器ID}/jdks（可选字段 name）\n")
		b.WriteString("- 部署中间件或容器：…/tomcat/install、…/nacos、…/binary-service、…/containers\n")
		b.WriteString("- Linux 离线系统包预检：/api/nodes/{机器ID}/system-packages/preflight\n")
		b.WriteString("- 升级 Agent / 控制端 / 下级控制端：/api/nodes/{机器ID}/agent、/api/agents/upgrade、/api/server/upgrade、/api/children/upgrade\n\n")
		b.WriteString("传入 machine + service（发布 JAR）或具体上传接口 path（可配合 local_file、fields）再次调用 jarpilot_large_upload，可直接生成含 30 分钟临时上传凭证的可执行 curl 命令。")
		if isHTTPS {
			b.WriteString("\n提示：若控制端使用自签名 HTTPS 证书且本机未信任 CA，可在 curl 中加 -k 或 --cacert <ca.crt>。")
		}
		return mcpToolText(b.String(), false)
	}

	target := rawPath
	if target == "" {
		if machineRef == "" || serviceName == "" {
			return mcpToolError("请同时提供 machine 和 service（用于发布 JAR），或直接提供具体上传接口 path（如 /api/nodes/{机器ID}/jdks）")
		}
		if strings.ContainsAny(serviceName, "/\\\r\n\x00") {
			return mcpToolError("service 名称无效")
		}
		n, err := c.machine(machineRef)
		if err != nil {
			return mcpToolError("%v", err)
		}
		q := url.Values{}
		if in.Restart == nil || *in.Restart {
			q.Set("restart", "1")
		}
		if in.Verify != nil && *in.Verify {
			q.Set("verify", "1")
		}
		target = nodePath(n, "services", serviceName, "jar")
		if encoded := q.Encode(); encoded != "" {
			target += "?" + encoded
		}
	} else if (in.Restart != nil || in.Verify != nil) && strings.Contains(target, "/jar") {
		if u, err := url.Parse(target); err == nil && strings.HasSuffix(u.Path, "/jar") {
			q := u.Query()
			if in.Restart != nil && q.Get("restart") == "" {
				if *in.Restart {
					q.Set("restart", "1")
				} else {
					q.Set("restart", "0")
				}
			}
			if in.Verify != nil && *in.Verify && q.Get("verify") == "" {
				q.Set("verify", "1")
			}
			u.RawQuery = q.Encode()
			target = u.String()
		}
	}

	guide, err := c.largeUploadPromptForPath(target, in.LocalFile, in.Fields, in.FileField)
	if err != nil {
		return mcpToolError("%v", err)
	}
	return mcpToolText(guide, false)
}

func (c *mcpCall) largeUploadPromptForPath(target, localFile string, fields map[string]any, fileField string) (string, error) {
	u, err := parseMCPUploadTarget(target)
	if err != nil {
		return "", err
	}
	if err := c.authorizeUploadTarget(u, fields); err != nil {
		return "", err
	}
	if strings.TrimSpace(localFile) == "" {
		localFile = "app.jar"
	}
	if strings.TrimSpace(fileField) == "" {
		fileField = "file"
	}
	base, isHTTPS := c.serverExternalBaseURL()
	if _, err := formatLargeUploadCurl(base, u, "jpupl_preview", localFile, fileField, fields); err != nil {
		return "", err
	}
	ticket, _, err := c.api.mcp.issueUploadTicket(c.who.MCPToken, u.Path, time.Now())
	if err != nil {
		return "", err
	}
	cmd, err := formatLargeUploadCurl(base, u, ticket, localFile, fileField, fields)
	if err != nil {
		return "", err
	}
	c.readPath, c.readStatus = u.Path, http.StatusOK
	var b strings.Builder
	b.WriteString("大文件直接上传（单个文件最大 2 GiB；下方临时上传凭证 30 分钟内仅对本接口有效，原 MCP 令牌同样有效）\n")
	b.WriteString(cmd)
	b.WriteString("\n\n说明：请在本机终端执行上方 curl 命令流式上传（表单字段已排在文件字段之前；慢网或大包也可对同一地址使用 upload_stage=init/chunk 分片上传，详见 jarpilot_api_reference 的 Appendix B）。")
	if isHTTPS {
		b.WriteString("\n提示：若控制端使用自签名 HTTPS 证书且本机尚未信任 CA，可在 curl 中加 -k 或 --cacert <ca.crt>。")
	}
	return b.String(), nil
}

func parseMCPUploadTarget(target string) (*url.URL, error) {
	target = strings.TrimSpace(target)
	if strings.ContainsAny(target, "\r\n\x00") {
		return nil, fmt.Errorf("path 不能包含换行或控制字符")
	}
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Fragment != "" || !strings.HasPrefix(u.Path, "/api/") {
		return nil, fmt.Errorf("path 必须是以 /api/ 开头的接口路径")
	}
	if cleaned := path.Clean(u.Path); cleaned != u.Path {
		return nil, fmt.Errorf("path 不能包含 .、.. 或多余斜杠")
	}
	return u, nil
}

func (c *mcpCall) authorizeUploadTarget(u *url.URL, fields map[string]any) error {
	who, err := c.api.refreshMCPPrincipal(c.who)
	if err != nil {
		return err
	}
	c.who = who
	if who.ReadOnly {
		c.readPath, c.readStatus = u.Path, http.StatusForbidden
		return errMCPReadOnly
	}
	if reason := mcpForbidden(http.MethodPost, u.Path, who.ReadOnly); reason != "" {
		c.readPath, c.readStatus = u.Path, http.StatusForbidden
		return errors.New(reason)
	}
	probeReq := withPrincipal(&http.Request{Method: http.MethodPost, URL: u}, who)
	if !uploadRequest(probeReq) {
		return fmt.Errorf("路径 %s 不是文件上传接口；请检查路径，或用 jarpilot_api_reference 搜索 upload 查看上传接口", u.Path)
	}
	roleID := who.RoleID
	if roleID == "" {
		roleID = who.Role
	}
	authorizedRole := who.Role
	if c.api.accounts != nil {
		authorizedRole = c.api.accounts.effectiveRole(roleID, who.Role, http.MethodPost, u.Path)
	}
	if !roleMayMutate(authorizedRole, http.MethodPost, u.Path) || (c.api.accounts != nil && !c.api.accounts.actionAllowed(roleID, http.MethodPost, u.Path)) {
		c.readPath, c.readStatus = u.Path, http.StatusForbidden
		return fmt.Errorf("当前账号无权执行此上传操作")
	}
	if strings.HasPrefix(u.Path, "/api/nodes/") {
		parts := strings.Split(strings.TrimPrefix(u.Path, "/api/nodes/"), "/")
		nodeID, rest := parts[0], parts[1:]
		switch {
		case matchSegments([]string{"system-packages", "preflight"}, rest) && !c.api.mayRunTerminal(probeReq):
			c.readPath, c.readStatus = u.Path, http.StatusForbidden
			return fmt.Errorf("仅超级管理员或管理员可安装系统包")
		case matchSegments([]string{"machine-files", "upload"}, rest) && !c.api.machineFilesAllowed(probeReq):
			c.readPath, c.readStatus = u.Path, http.StatusForbidden
			return fmt.Errorf("当前账号无权上传机器文件")
		case matchSegments([]string{"containers"}, rest) && !c.api.mayDeployContainers(probeReq):
			c.readPath, c.readStatus = u.Path, http.StatusForbidden
			return fmt.Errorf("当前账号无权部署容器")
		case matchSegments([]string{"binary-service"}, rest) && len(fields) > 0:
			if raw, ok := fields["kind"]; ok {
				if kind := strings.TrimSpace(scalarString(raw)); kind != "" {
					if code, err := c.api.binaryServiceKindError(probeReq, kind); err != nil {
						c.readPath, c.readStatus = u.Path, code
						return err
					}
				}
			}
		case matchSegments([]string{"jdks", "+", "certs"}, rest) && !canManage(authorizedRole):
			c.readPath, c.readStatus = u.Path, http.StatusForbidden
			return fmt.Errorf("仅管理员可导入 JDK 证书")
		}
		if !c.api.canViewNode(who, nodeID) || !c.api.uploadTargetNodeKnown(nodeID) {
			c.readPath, c.readStatus = u.Path, http.StatusNotFound
			return fmt.Errorf("节点 %q 不存在", nodeID)
		}
	}
	return nil
}

func (a *apiServer) uploadTargetNodeKnown(nodeID string) bool {
	if nodeID == "" {
		return false
	}
	if a.hub != nil {
		for _, n := range a.hub.Nodes() {
			if n.ID == nodeID {
				return true
			}
		}
	}
	if a.children != nil {
		if state, _, ok := a.children.split(nodeID); ok {
			a.children.mu.Lock()
			empty := len(state.nodes) == 0
			a.children.mu.Unlock()
			if empty {
				return true
			}
			for _, id := range a.children.nodeIDs() {
				if id == nodeID {
					return true
				}
			}
		}
	}
	return false
}

func (c *mcpCall) serverExternalBaseURL() (string, bool) {
	if c.api != nil && c.api.cfg != nil && c.api.cfg.PublicURL != "" {
		if base, err := proto.NormalizeDownloadBase(c.api.cfg.PublicURL); err == nil && base != "" {
			if bp := c.api.cfg.BasePath; bp != "" && !strings.HasSuffix(base, bp) {
				base += bp
			}
			return base, strings.HasPrefix(base, "https://")
		}
	}
	isHTTPS := false
	host := ""
	if c.http != nil {
		if c.http.TLS != nil {
			isHTTPS = true
		} else if c.api != nil && c.api.cfg != nil {
			peer, _, err := net.SplitHostPort(c.http.RemoteAddr)
			if err != nil {
				peer = strings.Trim(c.http.RemoteAddr, "[]")
			}
			if trustedProxy(peer, c.api.cfg.TrustedProxies) && strings.EqualFold(c.http.Header.Get("X-Forwarded-Proto"), "https") {
				isHTTPS = true
			}
		}
		if candidate := strings.TrimSpace(c.http.Host); mcpExternalHostRe.MatchString(candidate) && !strings.Contains(candidate, "..") {
			host = candidate
		}
	}
	if host == "" {
		host = "127.0.0.1:7700"
		if c.api != nil && c.api.cfg != nil && c.api.cfg.ListenAddr != "" {
			if _, port, err := net.SplitHostPort(c.api.cfg.ListenAddr); err == nil && port != "" {
				host = "127.0.0.1:" + port
			}
		}
	}
	scheme := "http"
	if isHTTPS {
		scheme = "https"
	}
	basePath := ""
	if c.api != nil && c.api.cfg != nil {
		basePath = c.api.cfg.BasePath
	}
	return scheme + "://" + host + basePath, isHTTPS
}

func formatLargeUploadCurl(baseURL string, u *url.URL, ticket, localFile, fileField string, fields map[string]any) (string, error) {
	if !mcpFormKeyRe.MatchString(fileField) {
		return "", fmt.Errorf("file_field 只能包含 1–64 位字母、数字、点、下划线或横线")
	}
	if hasDisallowedLineOrControl(localFile) || len(localFile) > 1024 {
		return "", fmt.Errorf("local_file 不能包含换行或控制字符，且不超过 1024 字节")
	}
	parts := []string{"curl", fmt.Sprintf("-H %q", "Authorization: Bearer "+ticket)}

	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !mcpFormKeyRe.MatchString(key) || key == fileField {
			return "", fmt.Errorf("fields 字段名 %q 无效或与文件字段重名", key)
		}
		val := scalarString(fields[key])
		limit := uploadFieldLimit(key)
		if hasDisallowedLineOrControl(val) || len(val) > limit {
			return "", fmt.Errorf("fields 字段 %q 的值不能包含换行或控制字符，且不超过 %d 字节", key, limit)
		}
		if isPlainCurlFormValue(val) {
			parts = append(parts, fmt.Sprintf(`-F "%s=%s"`, key, val))
		} else {
			parts = append(parts, "--form-string "+posixSingleQuote(key+"="+val))
		}
	}

	if isPlainCurlFilePath(localFile) {
		parts = append(parts, fmt.Sprintf(`-F "%s=@%s"`, fileField, localFile))
	} else {
		escapedFile := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(localFile)
		parts = append(parts, "-F "+posixSingleQuote(fmt.Sprintf(`%s=@"%s"`, fileField, escapedFile)))
	}

	safeBase := strings.NewReplacer(
		"$", "%24",
		`"`, "%22",
		"`", "%60",
		`\`, "%5C",
		"!", "%21",
		"'", "%27",
	).Replace(baseURL)
	safeURI := strings.NewReplacer(
		"$", "%24",
		`"`, "%22",
		"`", "%60",
		`\`, "%5C",
		"!", "%21",
		"'", "%27",
		"[", "%5B",
		"]", "%5D",
		"{", "%7B",
		"}", "%7D",
	).Replace(u.RequestURI())
	parts = append(parts, fmt.Sprintf(`"%s%s"`, safeBase, safeURI))
	return strings.Join(parts, " "), nil
}

func posixSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func hasDisallowedLineOrControl(s string) bool {
	for _, r := range s {
		if r == '\r' || r == '\n' || r == 0 || r == '\u2028' || r == '\u2029' || (unicode.IsControl(r) && r != '\t') {
			return true
		}
	}
	return false
}

func isPlainCurlFormValue(s string) bool {
	if s == "" || s[0] == '@' || s[0] == '<' {
		return s == ""
	}
	for _, r := range s {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || strings.ContainsRune(`"'$`+"`"+`\!;&|<>()*?[]~# `, r) {
			return false
		}
	}
	return true
}

func isPlainCurlFilePath(s string) bool {
	if s == "" || s[0] == '-' || s[0] == '<' {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return false
		}
		if r < 0x80 && !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' || r == '/' || r == ':') {
			return false
		}
	}
	return true
}
