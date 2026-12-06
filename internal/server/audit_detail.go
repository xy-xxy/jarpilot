package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"
)

// The operation record keeps, for the super administrator, what a request
// carried: the full terminal command, the query and the JSON body. Secrets
// are hidden, file contents are only measured and uploaded files are not
// kept; neither is any output.

const (
	auditTextLimit = 4096 // longest string kept, the length of a command
	// Queries over 64 KiB (up to maxDBQueryBytes = 1 MiB) still execute in
	// full; the audit log caps each recorded SQL/Redis command at 64 KiB and
	// appends the total byte count so GET /api/audit responses stay bounded.
	auditSQLLimit     = 65536
	auditArrayLimit   = 100      // items kept of a list
	auditQueryLimit   = 2000     // longest query kept
	auditRequestLimit = 16 << 10 // longest body kept, as JSON
)

type auditDetail struct {
	Command   string
	Query     string
	Request   json.RawMessage
	CommandID string
	Exit      *auditExit
	Result    string
}

// auditResult is what a handler adds to the record of its own request: the
// id of the command it started, or how a command it ran to the end ended.
type auditResult struct {
	CommandID string
	Exit      *auditExit
	Result    string
}

type auditResultKey struct{}

// withAuditResult gives the handler a place for what it adds to the record.
func withAuditResult(r *http.Request) (*http.Request, *auditResult) {
	result := &auditResult{}
	return r.WithContext(context.WithValue(r.Context(), auditResultKey{}, result)), result
}

// auditResultOf is that place, or nil when the request is not recorded.
func auditResultOf(r *http.Request) *auditResult {
	result, _ := r.Context().Value(auditResultKey{}).(*auditResult)
	return result
}

// replayBody gives a handler the body that was read for the record, then the
// rest of it.
type replayBody struct {
	io.Reader
	io.Closer
}

// captureAuditDetail reads what a request carries for the operation record
// and leaves the body for the handler as it was.
func captureAuditDetail(r *http.Request) auditDetail {
	var d auditDetail
	d.Query = auditQuery(r.URL.Query())
	if safeMethod(r.Method) || r.Body == nil || r.Body == http.NoBody {
		return d
	}
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "" && mediaType != "application/json" {
		return d // multipart uploads and raw chunks: the file is not recorded
	}
	if r.ContentLength > maxRequestBodySize {
		d.Request = auditNote(fmt.Sprintf("（请求内容 %d 字节，过大未记录）", r.ContentLength))
		return d
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodySize+1))
	r.Body = replayBody{Reader: io.MultiReader(bytes.NewReader(data), r.Body), Closer: r.Body}
	if err != nil || len(bytes.TrimSpace(data)) == 0 {
		return d
	}
	if len(data) > maxRequestBodySize {
		d.Request = auditNote("（请求内容超过 4 MiB，未记录）")
		return d
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var body any
	if decoder.Decode(&body) != nil {
		d.Request = auditNote(fmt.Sprintf("（%d 字节，不是 JSON）", len(data)))
		return d
	}
	if fields, ok := body.(map[string]any); ok && terminalCommandPath(r.URL.Path) {
		if command, ok := fields["command"].(string); ok {
			d.Command = cutAuditText(command, auditTextLimit)
			delete(fields, "command")
		}
	}
	if fields, ok := body.(map[string]any); ok && databaseQueryPath(r.URL.Path) {
		if query, ok := fields["query"].(string); ok {
			d.Command = cutAuditText(query, auditSQLLimit)
			delete(fields, "query")
		}
	}
	kept := auditValue("", body, 0)
	if fields, ok := kept.(map[string]any); ok && len(fields) == 0 {
		return d
	}
	encoded, err := json.Marshal(kept)
	if err != nil {
		return d
	}
	if len(encoded) > auditRequestLimit {
		encoded = auditNote(cutAuditText(string(encoded), auditRequestLimit) + "（已截断）")
	}
	d.Request = encoded
	return d
}

func auditNote(text string) json.RawMessage {
	data, _ := json.Marshal(text)
	return data
}

// terminalCommandPath reports the requests that run a terminal command.
func terminalCommandPath(p string) bool {
	if !strings.HasPrefix(p, "/api/nodes/") {
		return false
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(p, "/api/nodes/"), "/"), "/")
	return len(parts) == 2 && parts[1] == "terminal" || len(parts) == 3 && parts[1] == "terminal" && parts[2] == "start"
}

// databaseQueryPath reports the requests that run SQL or a Redis command.
func databaseQueryPath(p string) bool {
	if !strings.HasPrefix(p, "/api/nodes/") {
		return false
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(p, "/api/nodes/"), "/"), "/")
	return len(parts) == 4 && parts[1] == "db" && parts[3] == "query"
}

// databaseQuerySummary sums up a query's reply for the record: how many
// rows came back or were changed, never the rows themselves.
func databaseQuerySummary(data []byte) string {
	var reply struct {
		Rows      []json.RawMessage `json:"rows"`
		Columns   []json.RawMessage `json:"columns"`
		Truncated bool              `json:"truncated"`
		Affected  *int64            `json:"affected"`
		Results   []struct {
			Rows     []json.RawMessage `json:"rows"`
			Columns  []json.RawMessage `json:"columns"`
			Affected *int64            `json:"affected"`
		} `json:"results"`
	}
	if json.Unmarshal(data, &reply) != nil {
		return "完成"
	}
	switch {
	case reply.Results != nil:
		var affected int64
		returned := 0
		for _, item := range reply.Results {
			if item.Affected != nil {
				affected += *item.Affected
			}
			returned += len(item.Rows)
		}
		return fmt.Sprintf("批量 %d 条：影响 %d 行，返回 %d 行", len(reply.Results), affected, returned)
	case reply.Affected != nil:
		return fmt.Sprintf("影响 %d 行", *reply.Affected)
	case reply.Columns != nil:
		if reply.Truncated {
			return fmt.Sprintf("返回 %d 行（超过上限，已截断）", len(reply.Rows))
		}
		return fmt.Sprintf("返回 %d 行", len(reply.Rows))
	}
	return "完成" // a Redis reply: its text is data
}

// auditSecretKey reports fields whose text is hidden: passwords, tokens,
// keys and the like.
func auditSecretKey(key string) bool {
	k := strings.ToLower(key)
	for _, word := range []string{"password", "passwd", "secret", "token", "credential", "private"} {
		if strings.Contains(k, word) {
			return true
		}
	}
	return k == "identity_value" || k == "license" || k == "key_pem"
}

// auditValue copies a decoded body with secrets hidden, file contents
// measured and long texts and lists cut.
func auditValue(key string, v any, depth int) any {
	switch value := v.(type) {
	case string:
		switch {
		case value == "":
			return value
		case auditSecretKey(key):
			return "（已隐藏）"
		case strings.EqualFold(key, "content"):
			return fmt.Sprintf("（%d 字节，内容未记录）", len(value))
		}
		return cutAuditText(value, auditTextLimit)
	case map[string]any:
		if auditSecretKey(key) && len(value) > 0 {
			return "（已隐藏）"
		}
		if depth > 8 {
			return "…"
		}
		out := make(map[string]any, len(value))
		for k, item := range value {
			out[k] = auditValue(k, item, depth+1)
		}
		return out
	case []any:
		if auditSecretKey(key) && len(value) > 0 {
			return "（已隐藏）"
		}
		if depth > 8 {
			return "…"
		}
		n := len(value)
		if n > auditArrayLimit {
			n = auditArrayLimit
		}
		out := make([]any, 0, n+1)
		for _, item := range value[:n] {
			out = append(out, auditValue(key, item, depth+1))
		}
		if len(value) > n {
			out = append(out, fmt.Sprintf("…（共 %d 项）", len(value)))
		}
		return out
	}
	return v // numbers, booleans and null: password_set and the like stay
}

func cutAuditText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + fmt.Sprintf("…（共 %d 字节）", len(text))
}

// auditQuery writes the query decoded, secrets hidden.
func auditQuery(values url.Values) string {
	if len(values) == 0 {
		return ""
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var parts []string
	for _, key := range keys {
		for _, value := range values[key] {
			if auditSecretKey(key) && value != "" {
				value = "（已隐藏）"
			}
			parts = append(parts, key+"="+value)
		}
	}
	return cutAuditText(strings.Join(parts, "&"), auditQueryLimit)
}
