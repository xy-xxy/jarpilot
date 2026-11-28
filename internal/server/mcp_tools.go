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
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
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
其余功能（部署、配置、文件、数据库、Nginx、JDK、发布与回退、下级控制端、升级等）用 jarpilot_api 调用 HTTP 接口；先用 jarpilot_api_reference 查接口和参数，不要猜路径。上传文件用 jarpilot_upload。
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
			description: "向需要上传文件的接口发送 multipart 请求（例如发布 JAR、上传配置文件、上传机器文件、部署安装包）。文件内容用 content_base64（二进制）或 content_text（文本）传入，解码后最多 16 MiB；更大的文件（如几十 MB 以上的 JAR）让用户用 curl 带同一个令牌直接上传，命令格式见 jarpilot_api_reference 的 Conventions。fields 是与文件一起提交的表单字段，字段名见 jarpilot_api_reference。",
			schema: mcpObject(map[string]any{
				"path":           map[string]any{"type": "string", "description": "上传接口路径，如 /api/nodes/{机器ID}/services/{服务名}/jar"},
				"filename":       map[string]any{"type": "string", "description": "文件名，如 app.jar"},
				"content_base64": map[string]any{"type": "string", "description": "文件内容的 base64"},
				"content_text":   map[string]any{"type": "string", "description": "文本文件内容（与 content_base64 二选一）"},
				"fields":         map[string]any{"type": "object", "description": "其他表单字段", "additionalProperties": map[string]any{"type": []string{"string", "number", "boolean"}}},
				"file_field":     map[string]any{"type": "string", "description": "文件字段名，默认 file"},
			}, "path", "filename"),
			run: (*mcpCall).toolUpload},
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
	if size == 0 {
		return mcpToolError("文件内容为空")
	}
	if size > maxMCPUpload {
		return mcpToolError("文件超过 %d MiB，请让用户用 curl 带同一个令牌直接上传（见 jarpilot_api_reference 的 Conventions）", maxMCPUpload>>20)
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
