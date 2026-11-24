package agent

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"jarpilot/internal/proto"
)

const nacosResponseLimit = 2 << 20

// NacosManage calls only the selected service's local Nacos API. Credentials
// are supplied per request and are never persisted in Agent service YAML.
func (c *Connector) NacosManage(name string, p proto.NacosManagePayload) (map[string]any, error) {
	sup, err := c.mgr.Get(name)
	if err != nil {
		return nil, err
	}
	spec := sup.Spec()
	if spec.Kind != "nacos" {
		return nil, fmt.Errorf("服务 %s 不是 Nacos", name)
	}
	if p.Major != 2 && p.Major != 3 || spec.NacosMajor != 0 && spec.NacosMajor != p.Major {
		return nil, fmt.Errorf("Nacos 版本与服务配置不一致")
	}
	if p.Port < 1 || p.Port > 65535 {
		return nil, fmt.Errorf("Nacos 端口无效")
	}
	if spec.HealthCheck != nil && spec.HealthCheck.Target != "" {
		checkPort := spec.HealthCheck.Target
		if host, port, err := net.SplitHostPort(checkPort); err == nil {
			if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
				return nil, fmt.Errorf("Nacos 健康检查地址必须是本机回环地址")
			}
			checkPort = port
		}
		if checkPort != strconv.Itoa(p.Port) {
			return nil, fmt.Errorf("Nacos 管理端口与健康检查端口不一致")
		}
	}
	if p.Op == "admin_init" {
		if len(p.NewPassword) < 12 || len(p.NewPassword) > 128 || strings.ContainsAny(p.NewPassword, "\r\n\x00") {
			return nil, fmt.Errorf("Nacos 管理员密码需为 12–128 位且不能包含换行")
		}
		return nacosInitializeAdmin(p.Port, p.Major, p.NewPassword)
	}
	if p.Username == "" || p.Password == "" || len(p.Username) > 256 || len(p.Password) > 256 || strings.ContainsAny(p.Username+p.Password, "\r\n\x00") {
		return nil, fmt.Errorf("请输入有效的 Nacos 账号和密码")
	}
	if err := validateNacosManagePayload(p); err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	base := "http://127.0.0.1:" + strconv.Itoa(p.Port)
	token, err := nacosLogin(client, base, p.Major, p.Username, p.Password)
	if err != nil {
		return nil, err
	}
	namespace := p.NamespaceID
	if namespace == "" {
		namespace = "public"
	}
	v3 := p.Major == 3
	if p.ExpectedMD5 != "" && (p.Op == "config_publish" || p.Op == "config_delete") {
		groupKey, configPath := "group", "/nacos/v2/cs/config"
		if v3 {
			groupKey, configPath = "groupName", "/nacos/v3/admin/cs/config"
		}
		query := url.Values{"namespaceId": {namespace}, groupKey: {p.Group}, "dataId": {p.DataID}}
		current, err := nacosRequest(client, base, p.Major, token, http.MethodGet, configPath, query, nil)
		if err != nil {
			return nil, fmt.Errorf("读取当前 Nacos 配置失败，拒绝覆盖: %w", err)
		}
		if !strings.EqualFold(nacosString(nacosConfig(current)["md5"]), p.ExpectedMD5) {
			return nil, fmt.Errorf("Nacos 配置已变化，请重新打开后再操作")
		}
	}
	var method, endpoint string
	query, form := url.Values{}, url.Values{}
	switch p.Op {
	case "namespaces":
		method = http.MethodGet
		endpoint = "/nacos/v2/console/namespace/list"
		if v3 {
			endpoint = "/nacos/v3/admin/core/namespace/list"
		}
	case "namespace_create", "namespace_update", "namespace_delete":
		endpoint = "/nacos/v2/console/namespace"
		if v3 {
			endpoint = "/nacos/v3/admin/core/namespace"
		}
		switch p.Op {
		case "namespace_create":
			method = http.MethodPost
		case "namespace_update":
			method = http.MethodPut
		case "namespace_delete":
			method = http.MethodDelete
		}
		if p.Op == "namespace_delete" {
			query.Set("namespaceId", p.NamespaceID)
		} else {
			form.Set("namespaceId", p.NamespaceID)
			form.Set("namespaceName", p.NamespaceName)
			form.Set("namespaceDesc", p.NamespaceDesc)
		}
	case "configs":
		method = http.MethodGet
		pageNo, pageSize := p.PageNo, p.PageSize
		if pageNo == 0 {
			pageNo = 1
		}
		if pageSize == 0 {
			pageSize = 50
		}
		query.Set("pageNo", strconv.Itoa(pageNo))
		query.Set("pageSize", strconv.Itoa(pageSize))
		query.Set("dataId", p.DataID)
		query.Set("search", "blur")
		if v3 {
			endpoint = "/nacos/v3/admin/cs/config/list"
			query.Set("namespaceId", namespace)
			query.Set("groupName", p.Group)
			query.Set("configDetail", "")
		} else {
			endpoint = "/nacos/v1/cs/configs"
			tenant := namespace
			if tenant == "public" {
				tenant = ""
			}
			query.Set("tenant", tenant)
			query.Set("group", p.Group)
		}
	case "config_get", "config_publish", "config_delete":
		endpoint = "/nacos/v2/cs/config"
		if v3 {
			endpoint = "/nacos/v3/admin/cs/config"
		}
		groupKey := "group"
		if v3 {
			groupKey = "groupName"
		}
		if p.Op == "config_get" {
			method = http.MethodGet
		} else if p.Op == "config_publish" {
			method = http.MethodPost
		} else {
			method = http.MethodDelete
		}
		target := query
		if method == http.MethodPost {
			target = form
		}
		target.Set("namespaceId", namespace)
		target.Set(groupKey, p.Group)
		target.Set("dataId", p.DataID)
		if method == http.MethodPost {
			target.Set("content", p.Content)
			if p.ConfigType != "" {
				target.Set("type", p.ConfigType)
			}
		}
	default:
		return nil, fmt.Errorf("未知 Nacos 操作")
	}
	data, err := nacosRequest(client, base, p.Major, token, method, endpoint, query, form)
	if err != nil {
		return nil, err
	}
	switch p.Op {
	case "namespaces":
		return map[string]any{"namespaces": nacosNamespaces(data)}, nil
	case "configs":
		return nacosConfigs(data), nil
	case "config_get":
		return nacosConfig(data), nil
	default:
		var ok bool
		if json.Unmarshal(data, &ok) == nil && !ok {
			return nil, fmt.Errorf("Nacos 拒绝了该操作")
		}
		return map[string]any{"result": "ok"}, nil
	}
}

func nacosInitializeAdmin(port, major int, password string) (map[string]any, error) {
	path := "/nacos/v1/auth/users/admin"
	if major == 3 {
		path = "/nacos/v3/auth/user/admin"
	}
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	endpoint := "http://127.0.0.1:" + strconv.Itoa(port) + path
	deadline := time.Now().Add(35 * time.Second)
	for {
		form := url.Values{"password": {password}}
		req, _ := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := client.Do(req)
		if err == nil {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4097))
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 && readErr == nil && len(body) <= 4096 {
				// 2.x answers with the user, 3.x wraps it in data.
				var result struct {
					Username string `json:"username"`
					Data     struct {
						Username string `json:"username"`
					} `json:"data"`
				}
				if json.Unmarshal(body, &result) == nil && (result.Username == "nacos" || result.Data.Username == "nacos") {
					return map[string]any{"result": "ok", "username": "nacos"}, nil
				}
				return nil, fmt.Errorf("Nacos 管理员初始化响应无效")
			}
			if resp.StatusCode == http.StatusNotFound {
				return nil, fmt.Errorf("此 Nacos 版本不支持自动初始化管理员密码，请到 Nacos 控制台设置")
			}
			if resp.StatusCode != http.StatusBadGateway && resp.StatusCode != http.StatusServiceUnavailable {
				return nil, fmt.Errorf("Nacos 管理员密码初始化失败（HTTP %d），可能已经初始化", resp.StatusCode)
			}
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("等待 Nacos 就绪并初始化管理员密码超时，请启动后在管理页面重试")
		}
		time.Sleep(time.Second)
	}
}

func validateNacosManagePayload(p proto.NacosManagePayload) error {
	for _, value := range []string{p.NamespaceID, p.NamespaceName, p.NamespaceDesc, p.Group, p.DataID, p.ConfigType} {
		if len(value) > 512 || !utf8.ValidString(value) || strings.IndexFunc(value, func(r rune) bool { return r < 32 && r != '\t' }) >= 0 {
			return fmt.Errorf("Nacos 标识或说明过长或含控制字符")
		}
	}
	if !utf8.ValidString(p.Content) || len(p.Content) > 1<<20 {
		return fmt.Errorf("配置内容不能超过 1 MiB，且必须是 UTF-8 文本")
	}
	if p.ExpectedMD5 != "" && (len(p.ExpectedMD5) != 32 || strings.IndexFunc(p.ExpectedMD5, func(r rune) bool { return !strings.ContainsRune("0123456789abcdefABCDEF", r) }) >= 0) {
		return fmt.Errorf("配置版本校验值无效")
	}
	if p.PageNo < 0 || p.PageNo > 100000 || p.PageSize < 0 || p.PageSize > 100 {
		return fmt.Errorf("配置分页参数无效")
	}
	if strings.HasPrefix(p.Op, "namespace_") {
		if p.Op == "namespace_delete" && (p.NamespaceID == "" || p.NamespaceID == "public") {
			return fmt.Errorf("不能删除默认命名空间")
		}
		if p.Op != "namespace_delete" && p.NamespaceName == "" {
			return fmt.Errorf("请输入命名空间名称")
		}
		if (p.Op == "namespace_update" || p.Op == "namespace_create" && p.Major == 2) && p.NamespaceID == "" {
			return fmt.Errorf("请输入命名空间 ID")
		}
	}
	if strings.HasPrefix(p.Op, "config_") && (p.Group == "" || p.DataID == "") {
		return fmt.Errorf("配置的 Data ID 和 Group 必填")
	}
	return nil
}

func nacosLogin(client *http.Client, base string, major int, username, password string) (string, error) {
	path := "/nacos/v1/auth/login"
	if major == 3 {
		path = "/nacos/v3/auth/user/login"
	}
	form := url.Values{"username": {username}, "password": {password}}
	for attempt := 0; attempt < 2; attempt++ {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, base+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := client.Do(req)
		if err != nil {
			return "", fmt.Errorf("连接本机 Nacos 失败: %w", err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, nacosResponseLimit+1))
		resp.Body.Close()
		if readErr != nil || len(body) > nacosResponseLimit {
			return "", fmt.Errorf("Nacos 登录响应过大或读取失败")
		}
		if major == 2 && attempt == 0 && resp.StatusCode == http.StatusNotFound {
			path = "/nacos/v1/auth/users/login"
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", fmt.Errorf("Nacos 鉴权失败（HTTP %d），请核对账号和密码", resp.StatusCode)
		}
		var direct struct {
			AccessToken string `json:"accessToken"`
			Data        struct {
				AccessToken string `json:"accessToken"`
			} `json:"data"`
		}
		if json.Unmarshal(body, &direct) != nil {
			return "", fmt.Errorf("Nacos 登录响应无效")
		}
		if direct.AccessToken != "" {
			return direct.AccessToken, nil
		}
		if direct.Data.AccessToken != "" {
			return direct.Data.AccessToken, nil
		}
		return "", fmt.Errorf("Nacos 未返回访问令牌，请确认已启用账号鉴权")
	}
	return "", fmt.Errorf("Nacos 登录接口不可用")
}

func nacosRequest(client *http.Client, base string, major int, token, method, endpoint string, query, form url.Values) (json.RawMessage, error) {
	if major == 2 {
		query.Set("accessToken", token)
	}
	u := base + endpoint
	if len(query) != 0 {
		u += "?" + query.Encode()
	}
	var body io.Reader
	if method == http.MethodPost || method == http.MethodPut {
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequestWithContext(context.Background(), method, u, body)
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if major == 3 {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接本机 Nacos API 失败，请检查服务端口和运行状态")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, nacosResponseLimit+1))
	resp.Body.Close()
	if err != nil || len(data) > nacosResponseLimit {
		return nil, fmt.Errorf("Nacos 响应过大或读取失败")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Nacos API 拒绝请求（HTTP %d）", resp.StatusCode)
	}
	var envelope struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if json.Unmarshal(data, &envelope) != nil {
		return nil, fmt.Errorf("Nacos API 响应格式无效")
	}
	if envelope.Code != 0 && envelope.Code != 200 {
		return nil, fmt.Errorf("Nacos API 错误 %d: %.200s", envelope.Code, envelope.Message)
	}
	if envelope.Data != nil {
		return envelope.Data, nil
	}
	return data, nil // Nacos 2.x legacy paged list has no code/data wrapper.
}

func nacosNamespaces(raw json.RawMessage) []map[string]any {
	var list []map[string]any
	if json.Unmarshal(raw, &list) != nil {
		return []map[string]any{}
	}
	result := make([]map[string]any, 0, len(list))
	for _, item := range list {
		id := nacosString(item["namespace"])
		if id == "" {
			id = "public"
		}
		result = append(result, map[string]any{"id": id, "name": nacosString(item["namespaceShowName"]), "desc": nacosString(item["namespaceDesc"]), "config_count": item["configCount"], "type": item["type"]})
	}
	return result
}

func nacosConfigs(raw json.RawMessage) map[string]any {
	var page struct {
		TotalCount int              `json:"totalCount"`
		PageNumber int              `json:"pageNumber"`
		PageItems  []map[string]any `json:"pageItems"`
	}
	if json.Unmarshal(raw, &page) != nil {
		return map[string]any{"configs": []any{}, "total": 0}
	}
	rows := make([]map[string]any, 0, len(page.PageItems))
	for _, item := range page.PageItems {
		group := nacosString(item["groupName"])
		if group == "" {
			group = nacosString(item["group"])
		}
		rows = append(rows, map[string]any{"data_id": nacosString(item["dataId"]), "group": group, "type": nacosString(item["type"]), "md5": nacosString(item["md5"])})
	}
	return map[string]any{"configs": rows, "total": page.TotalCount, "page": page.PageNumber}
}

func nacosConfig(raw json.RawMessage) map[string]any {
	var content string
	if json.Unmarshal(raw, &content) == nil {
		digest := md5.Sum([]byte(content))
		return map[string]any{"content": content, "md5": hex.EncodeToString(digest[:])}
	}
	var item map[string]any
	if json.Unmarshal(raw, &item) != nil {
		return map[string]any{"content": ""}
	}
	digest := nacosString(item["md5"])
	if digest == "" {
		sum := md5.Sum([]byte(nacosString(item["content"])))
		digest = hex.EncodeToString(sum[:])
	}
	return map[string]any{"content": nacosString(item["content"]), "type": nacosString(item["type"]), "md5": digest, "desc": nacosString(item["desc"])}
}

func nacosString(value any) string { text, _ := value.(string); return text }
