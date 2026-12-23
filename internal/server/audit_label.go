package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// What the operation record calls an operation, for searching it on the
// Server by the words the page shows. The page names operations itself: the
// texts here follow auditLabel, auditResultText and auditRowsHtml in
// web/app/operations.js, and TestAuditLabelsFollowThePage compares them.

type auditNodeLabel struct {
	re *regexp.Regexp
	// text names the operation, $2 being the second part the pattern holds;
	// deleting replaces it for DELETE.
	text, deleting string
}

func auditNodeLabelOf(path, text string, deleting ...string) auditNodeLabel {
	return auditNodeLabel{re: regexp.MustCompile(`^/api/nodes/([^/]+)` + path + `$`), text: text, deleting: strings.Join(deleting, "")}
}

// auditNodeLabels are the operations on a machine; the first match counts.
var auditNodeLabels = []auditNodeLabel{
	auditNodeLabelOf(`/terminal(/start)?`, "执行终端命令"),
	auditNodeLabelOf(`/terminal/stop/[^/]+`, "停止终端命令"),
	auditNodeLabelOf(`/services/([^/]+)/start`, "启动服务 $2"),
	auditNodeLabelOf(`/services/([^/]+)/stop`, "停止服务 $2"),
	auditNodeLabelOf(`/services/([^/]+)/restart`, "重启服务 $2"),
	auditNodeLabelOf(`/services/([^/]+)/nacos/database`, "读取或修改 Nacos 数据库设置（$2）"),
	auditNodeLabelOf(`/nacos/database`, "测试 Nacos 数据库连接"),
	auditNodeLabelOf(`/services/([^/]+)/nacos`, "管理 Nacos 命名空间/配置（$2）"),
	auditNodeLabelOf(`/services/([^/]+)/jar`, "更新jar → $2"),
	auditNodeLabelOf(`/services/([^/]+)/rollback`, "回滚 $2"),
	auditNodeLabelOf(`/services/([^/]+)/file`, "上传文件 → $2"),
	auditNodeLabelOf(`/services/([^/]+)/files/write`, "编辑文件（$2）"),
	auditNodeLabelOf(`/services/([^/]+)/files/delete`, "删除文件（$2）"),
	auditNodeLabelOf(`/services/([^/]+)/files/rename`, "重命名文件（$2）"),
	auditNodeLabelOf(`/services/([^/]+)/files/mkdir`, "创建文件夹（$2）"),
	auditNodeLabelOf(`/services/([^/]+)/files/move`, "移动文件（$2）"),
	auditNodeLabelOf(`/services/([^/]+)/files/read`, "查看文件（$2）"),
	auditNodeLabelOf(`/services/([^/]+)/webdir/rename`, "重命名前端目录（$2）"),
	auditNodeLabelOf(`/services/([^/]+)/webdir/rollback`, "回滚前端目录（$2）"),
	auditNodeLabelOf(`/services/([^/]+)`, "修改服务配置 $2", "删除服务 $2"),
	auditNodeLabelOf(`/services`, "添加服务"),
	auditNodeLabelOf(`/containers`, "部署容器"),
	auditNodeLabelOf(`/services/([^/]+)/container`, "更新容器镜像 → $2"),
	auditNodeLabelOf(`/nginx`, "反向代理设置"),
	auditNodeLabelOf(`/nginx/exec`, "反代 检测/重载"),
	auditNodeLabelOf(`/nginx/write`, "反代 编辑配置"),
	auditNodeLabelOf(`/nginx/read`, "反代 查看配置"),
	auditNodeLabelOf(`/nginx/upload`, "反代 上传文件"),
	auditNodeLabelOf(`/jdks`, "安装/更新 JDK"),
	auditNodeLabelOf(`/nacos`, "部署 Nacos"),
	auditNodeLabelOf(`/binary-service`, "部署缓存/文件服务"),
	auditNodeLabelOf(`/jdks/register`, "登记机器已有 JDK"),
	auditNodeLabelOf(`/jdks/([^/]+)/registration`, "移除 JDK 登记 $2"),
	auditNodeLabelOf(`/jdks/([^/]+)`, "删除 JDK $2"),
	auditNodeLabelOf(`/jdks/([^/]+)/cert[a-z]*`, "导入证书到 JDK $2"),
	auditNodeLabelOf(`/machine-files`, "机器文件操作"),
	auditNodeLabelOf(`/machine-files/upload`, "上传机器文件"),
	auditNodeLabelOf(`/machine-files/download(-folder)?`, "下载机器文件"),
	auditNodeLabelOf(`/disks/mount`, "挂载磁盘"),
	auditNodeLabelOf(`/disks/dirs`, "浏览挂载目录"),
	auditNodeLabelOf(`/resource-tune`, "调整资源占用"),
	auditNodeLabelOf(`/system-packages/preflight`, "预检系统安装包"),
	auditNodeLabelOf(`/system-packages/install`, "安装系统包"),
	auditNodeLabelOf(`/system-packages/cancel`, "取消待安装系统包"),
	auditNodeLabelOf(`/machine-env`, "修改机器环境变量"),
	auditNodeLabelOf(`/system-time`, "同步时间与时区"),
	auditNodeLabelOf(`/reboot`, "重启机器"),
	auditNodeLabelOf(`/reboot/cancel`, "取消重启机器"),
	auditNodeLabelOf(`/web-proxy`, "开启机器网页代理"),
	auditNodeLabelOf(`/web-proxy/close`, "关闭机器网页代理"),
	auditNodeLabelOf(`/tomcat`, "添加 Tomcat"),
	auditNodeLabelOf(`/tomcat/install`, "部署 Tomcat"),
	auditNodeLabelOf(`/agent`, "升级 Agent"),
	auditNodeLabelOf(`/group`, "移动机器分组"),
	auditNodeLabelOf(`/existing-service(/.*)?`, "接管已有服务"),
	auditNodeLabelOf(`/services/([^/]+)/console`, "打开 $2 的管理页面"),
	auditNodeLabelOf(`/services/([^/]+)/logs/clear`, "清空日志（$2）"),
	auditNodeLabelOf(`/services/([^/]+)/backups/delete`, "删除备份（$2）"),
	auditNodeLabelOf(`/services/([^/]+)/backups/note`, "修改备份备注（$2）"),
	auditNodeLabelOf(`/services/([^/]+)/webdir/backup`, "备份前端目录（$2）"),
	auditNodeLabelOf(`/services/([^/]+)/remote-web(/.*)?`, "关联前端目录（$2）"),
	auditNodeLabelOf(`/db`, "保存数据库连接"),
	auditNodeLabelOf(`/db/([^/]+)`, "修改数据库连接 $2", "删除数据库连接 $2"),
	auditNodeLabelOf(`/db/([^/]+)/rename`, "修改数据库连接 $2"),
	auditNodeLabelOf(`/db/([^/]+)/(query|batch)`, "执行数据库命令（$2）"),
	auditNodeLabelOf(`/db/([^/]+)/data`, "操作数据（$2）"),
	auditNodeLabelOf(`/nginx/(.*)`, "反向代理操作"),
	auditNodeLabelOf(`/label`, "设置节点中文名"),
	auditNodeLabelOf(``, "移除节点"),
}

// auditServerLabels are the operations on the Server itself, by method and
// path.
var auditServerLabels = map[string]string{
	"PUT /api/mcp":                   "修改 MCP 接入设置",
	"PUT /api/server/transfer-limit": "修改传输限速",
	"POST /api/mcp/tokens":           "生成 MCP 令牌",
	"POST /api/users":                "创建账号",
	"POST /api/users/password":       "修改本人密码",
	"DELETE /api/users/password":     "DELETE /api/users/password", // no account
	"POST /api/roles":                "创建角色",
	"POST /api/children":             "添加或修改下级控制端",
	"POST /api/children/remove":      "移除下级控制端",
	"POST /api/children/reconnect":   "重新连接下级控制端",
	"POST /api/children/retrust":     "重新信任下级控制端",
	"POST /api/children/upgrade":     "升级下级控制端",
	"POST /api/dial/edit":            "修改拨号地址",
}

// auditServerNamedLabels are those that name an account, a role or a token
// in their path: * for one part, ** for the rest.
var auditServerNamedLabels = []struct{ method, path, text string }{
	{http.MethodPut, "/api/mcp/tokens/*", "修改 MCP 令牌名称"},
	{http.MethodPost, "/api/mcp/tokens/*/reset", "重置 MCP 令牌密钥"},
	{http.MethodDelete, "/api/mcp/tokens/**", "撤销 MCP 令牌"},
	{http.MethodPut, "/api/users/*/nodes", "修改账号机器权限 $2"},
	{http.MethodPost, "/api/users/*/role", "修改账号角色 $2"},
	{http.MethodPost, "/api/users/*/reset", "重置账号密码 $2"},
	{http.MethodDelete, "/api/users/*", "删除账号 $2"},
	{http.MethodPut, "/api/roles/*", "修改角色权限 $2"},
	{http.MethodDelete, "/api/roles/*", "删除角色 $2"},
}

func auditPathPart(s string) string {
	if decoded, err := url.PathUnescape(s); err == nil {
		return decoded
	}
	return s
}

// auditLabel is the operation in words. nodeName gives the name shown for a
// machine.
func auditLabel(e AuditEntry, nodeName func(id string) string) string {
	const nodes = "/api/nodes/"
	if e.Method == "MCP" {
		tool := e.Tool
		if tool == "" {
			tool = "MCP 调用"
		}
		if !strings.HasPrefix(e.Path, nodes) || strings.HasPrefix(e.Path, nodes+"/") || e.Path == nodes {
			return tool + "（" + e.Path + "）"
		}
		parts := strings.SplitN(strings.TrimPrefix(e.Path, nodes), "/", 2)
		label := "[" + nodeName(auditPathPart(parts[0])) + "] " + tool
		if len(parts) == 2 && parts[1] != "" {
			label += "（" + parts[1] + "）"
		}
		return label
	}
	if label := auditServerLabels[e.Method+" "+e.Path]; label != "" {
		return label
	}
	if strings.HasPrefix(e.Path, nodes) {
		for _, item := range auditNodeLabels {
			m := item.re.FindStringSubmatch(e.Path)
			if m == nil {
				continue
			}
			text := item.text
			if e.Method == http.MethodDelete && item.deleting != "" {
				text = item.deleting
			}
			if len(m) > 2 {
				text = strings.Replace(text, "$2", m[2], 1)
			}
			return "[" + nodeName(auditPathPart(m[1])) + "] " + text
		}
	}
	for _, item := range auditServerNamedLabels {
		if item.method != e.Method {
			continue
		}
		before, after, _ := strings.Cut(item.path, "*")
		name := strings.TrimPrefix(e.Path, before)
		if name == e.Path {
			continue
		}
		if after != "*" {
			if !strings.HasSuffix(name, after) {
				continue
			}
			if name = strings.TrimSuffix(name, after); name == "" || strings.Contains(name, "/") {
				continue
			}
		}
		return strings.Replace(item.text, "$2", auditPathPart(name), 1)
	}
	return e.Method + " " + e.Path
}

// auditOutcome is how an operation went, in the words of the result column.
func auditOutcome(e AuditEntry) string {
	switch {
	case e.Exit != nil && e.Exit.Unknown != "":
		return "结果未知：" + e.Exit.Unknown
	case e.Exit != nil && e.Exit.TimedOut:
		return "超时被结束"
	case e.Exit != nil && e.Exit.Stopped:
		return "已中断"
	case e.Exit != nil:
		return fmt.Sprintf("退出码 %d", e.Exit.Code)
	case auditStreams(e) && e.Result == "" && e.Status < http.StatusBadRequest:
		return "已开始"
	case e.Status < http.StatusBadRequest:
		return fmt.Sprintf("完成（HTTP %d）", e.Status)
	}
	return fmt.Sprintf("失败（HTTP %d）", e.Status)
}

// auditText writes out an entry as a search sees it.
type auditText struct {
	nodes map[string]auditNodeName
	// labels holds those worked out so far: most operations repeat a path.
	labels map[string]string
}

type auditNodeName struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Label string `json:"label"`
}

// newAuditText knows the names of the machines the account may see, those of
// child Servers included.
func (a *apiServer) newAuditText(p principal) *auditText {
	t := &auditText{nodes: map[string]auditNodeName{}, labels: map[string]string{}}
	for _, node := range a.visibleNodes(p, a.hub.Nodes()) {
		t.nodes[node.ID] = auditNodeName{ID: node.ID, Name: node.Name, Label: node.Label}
	}
	for _, raw := range a.children.nodes() {
		var node auditNodeName
		if json.Unmarshal(raw, &node) == nil && a.canViewNode(p, node.ID) {
			t.nodes[node.ID] = node
		}
	}
	return t
}

func (t *auditText) nodeName(id string) string {
	node, ok := t.nodes[id]
	switch {
	case !ok && len(id) > 6:
		return id[:6] // no longer here
	case !ok:
		return id
	case node.Label != "":
		return node.Label
	}
	return node.Name
}

func (t *auditText) label(e AuditEntry) string {
	key := e.Method + " " + e.Path + " " + e.Tool
	label, ok := t.labels[key]
	if !ok {
		label = auditLabel(e, t.nodeName)
		if len(t.labels) < 20000 {
			t.labels[key] = label
		}
	}
	return label
}

// of is the text the page's own filter looks through and, on lines of their
// own so that no word runs from one into the next, what else is shown of an
// entry: how it went, the account with its role, and the machine by each of
// its names.
func (t *auditText) of(e AuditEntry) string {
	lines := []string{
		strings.Join([]string{e.Time, e.Username, e.Role, e.IP, t.label(e), e.Via, e.Command, e.Result, e.Query, auditRequestText(e.Request)}, " "),
		auditOutcome(e),
		e.Username + "（" + e.Role + "）",
	}
	if rest := strings.TrimPrefix(e.Path, "/api/nodes/"); rest != e.Path {
		id := auditPathPart(strings.SplitN(rest, "/", 2)[0])
		lines = append(lines, id, t.nodes[id].Name, t.nodes[id].Label)
	}
	return strings.Join(lines, "\n")
}

// auditRequestText is a recorded body as the page shows it: Go writes <, >
// and & as \u003c and so on, a browser does not.
func auditRequestText(raw json.RawMessage) string {
	if !bytes.Contains(raw, []byte(`\u`)) {
		return string(raw)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var body any
	if decoder.Decode(&body) != nil {
		return string(raw)
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(body) != nil {
		return string(raw)
	}
	return strings.TrimSuffix(out.String(), "\n")
}
