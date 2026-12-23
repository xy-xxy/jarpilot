package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// mcpTaskTools wraps the most common tasks so that a model does not have to
// look them up: listing machines and services, controlling services, reading
// logs and running commands. Each one is a few API requests as the account.

const (
	mcpCommandWait    = 30 * time.Second  // default wait for a command to finish
	mcpCommandMaxWait = 120 * time.Second // longest one tool call waits
	mcpCommandOutput  = 256 << 10         // output kept per call; the end is kept
)

func mcpTaskTools() []*mcpTool {
	machine := map[string]any{"type": "string", "description": "机器 ID，或机器名称/备注名（唯一匹配时）；见 jarpilot_list_machines"}
	service := map[string]any{"type": "string", "description": "服务名；见 jarpilot_list_services"}
	return []*mcpTool{
		{name: "jarpilot_list_machines", title: "列出机器", readOnly: true,
			description: "列出当前账号可见的全部机器（含下级控制端的机器）：ID、名称、在线状态、系统、IP、Agent 版本、服务运行数和有问题的服务。filter 按名称、ID、IP 或分组过滤。",
			schema:      mcpObject(map[string]any{"filter": map[string]any{"type": "string", "description": "可选，按名称、备注名、ID、IP、下级控制端名称过滤（包含即可）"}}),
			run:         (*mcpCall).toolListMachines},
		{name: "jarpilot_list_services", title: "列出机器上的服务", readOnly: true,
			description: "列出一台机器上的服务及其实时状态（running/stopped/failed/backoff…）、进程号、运行时长、重启次数、健康状态、最近错误、JAR 路径或容器镜像。",
			schema:      mcpObject(map[string]any{"machine": machine}, "machine"),
			run:         (*mcpCall).toolListServices},
		{name: "jarpilot_service_control", title: "启动/停止/重启服务", mutates: true, destructive: true,
			description: "启动、停止或重启一台机器上的服务。启动和重启会先启动它依赖的服务。会影响正在运行的业务，执行前向用户确认。",
			schema: mcpObject(map[string]any{"machine": machine, "service": service,
				"action": map[string]any{"type": "string", "enum": []string{"start", "stop", "restart"}, "description": "start 启动、stop 停止、restart 重启"}},
				"machine", "service", "action"),
			run: (*mcpCall).toolServiceControl},
		{name: "jarpilot_service_logs", title: "查看服务日志", readOnly: true,
			description: "读取服务日志的最后若干行（容器服务读取容器日志）。file 可指定服务目录下的其他日志文件（相对路径，如 logs/app.log），prev=true 读取上一份滚动日志。",
			schema: mcpObject(map[string]any{"machine": machine, "service": service,
				"lines":    map[string]any{"type": "integer", "minimum": 1, "maximum": 5000, "description": "行数，默认 200"},
				"file":     map[string]any{"type": "string", "description": "可选，服务目录下的日志文件相对路径"},
				"prev":     map[string]any{"type": "boolean", "description": "可选，读取上一份滚动日志（.log.1）"},
				"encoding": map[string]any{"type": "string", "enum": []string{"auto", "utf-8", "gbk"}, "description": "可选，日志编码，默认 auto"}},
				"machine", "service"),
			run: (*mcpCall).toolServiceLogs},
		{name: "jarpilot_run_command", title: "在机器上执行命令", mutates: true, destructive: true,
			description: "在一台机器上执行一条 shell 命令（Linux/macOS 用 /bin/sh -c，Windows 用 cmd.exe /C），以 Agent 的运行账号在 Agent 数据目录执行，和网页“终端”相同。最多等待 wait_seconds 秒：结束则返回完整输出和退出码；没结束返回 command_id 和 offset，用 jarpilot_command_output 继续读取或停止。需要账号有终端权限。会修改机器的命令执行前向用户确认。",
			schema: mcpObject(map[string]any{"machine": machine,
				"command":         map[string]any{"type": "string", "description": "要执行的命令，最多 4096 字节"},
				"timeout_seconds": map[string]any{"type": "integer", "minimum": 1, "maximum": 3600, "description": "命令最长运行时间，超时由 Agent 结束，默认 600"},
				"wait_seconds":    map[string]any{"type": "integer", "minimum": 0, "maximum": 120, "description": "本次调用最多等待多久，默认 30"}},
				"machine", "command"),
			run: (*mcpCall).toolRunCommand},
		{name: "jarpilot_command_output", title: "读取或停止正在执行的命令", mutates: true,
			description: "继续读取 jarpilot_run_command 启动的命令输出，从 offset 开始，最多等待 wait_seconds 秒或直到命令结束。stop=true 先中断命令（第一次发 Ctrl+C，2 秒后强制结束；再次 stop 立即结束）。",
			schema: mcpObject(map[string]any{"machine": machine,
				"command_id":   map[string]any{"type": "string", "description": "jarpilot_run_command 返回的 command_id"},
				"offset":       map[string]any{"type": "integer", "minimum": 0, "description": "上次返回的 offset"},
				"wait_seconds": map[string]any{"type": "integer", "minimum": 0, "maximum": 120, "description": "最多等待多久，默认 30"},
				"stop":         map[string]any{"type": "boolean", "description": "是否中断命令"}},
				"machine", "command_id", "offset"),
			run: (*mcpCall).toolCommandOutput},
	}
}

// mcpNode is the part of a machine in /api/nodes the tools use.
type mcpNode struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Label          string            `json:"label,omitempty"`
	OS             string            `json:"os"`
	Arch           string            `json:"arch"`
	Version        string            `json:"version"`
	IP             string            `json:"ip,omitempty"`
	Online         bool              `json:"online"`
	TerminalStream bool              `json:"terminal_stream"`
	TerminalExec   bool              `json:"terminal_exec"`
	Upgrading      bool              `json:"agent_upgrading"`
	Services       []json.RawMessage `json:"services"`
	Child          *struct {
		Name         string   `json:"name"`
		Path         []string `json:"path"`
		ServerOnline bool     `json:"server_online"`
	} `json:"child,omitempty"`
}

type mcpServiceStatus struct {
	Name       string `json:"name"`
	Kind       string `json:"kind,omitempty"`
	Label      string `json:"label,omitempty"`
	State      string `json:"state"`
	PID        int    `json:"pid,omitempty"`
	UptimeSec  int64  `json:"uptime_sec,omitempty"`
	Restarts   int    `json:"restarts,omitempty"`
	Healthy    *bool  `json:"healthy,omitempty"`
	LastError  string `json:"last_error,omitempty"`
	AutoStart  bool   `json:"auto_start"`
	Jar        string `json:"jar,omitempty"`
	MemRSS     int64  `json:"mem_rss,omitempty"`
	CPUPercent any    `json:"cpu_percent,omitempty"`
	// Last modification times (Unix milliseconds) of the backend program and
	// of the newest file in the frontend directories, when the Agent reports them.
	BackendUpdatedAt  int64 `json:"backend_updated_at,omitempty"`
	FrontendUpdatedAt int64 `json:"frontend_updated_at,omitempty"`
	Container         *struct {
		Runtime string `json:"runtime"`
		Image   string `json:"image"`
	} `json:"container,omitempty"`
}

func serviceProblem(s mcpServiceStatus) bool {
	return s.State == "failed" || s.State == "backoff" || (s.Healthy != nil && !*s.Healthy)
}

func (c *mcpCall) nodes() ([]mcpNode, error) {
	var nodes []mcpNode
	if _, err := c.doJSON(http.MethodGet, "/api/nodes", nil, &nodes); err != nil {
		return nil, err
	}
	return nodes, nil
}

// machine finds a machine by ID, or by a name or label that only one machine has.
func (c *mcpCall) machine(ref string) (mcpNode, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return mcpNode{}, fmt.Errorf("缺少 machine")
	}
	nodes, err := c.nodes()
	if err != nil {
		return mcpNode{}, err
	}
	var named []mcpNode
	for _, n := range nodes {
		if n.ID == ref {
			return n, nil
		}
		if strings.EqualFold(n.Name, ref) || (n.Label != "" && strings.EqualFold(n.Label, ref)) {
			named = append(named, n)
		}
	}
	switch len(named) {
	case 1:
		return named[0], nil
	case 0:
		return mcpNode{}, fmt.Errorf("没有找到机器“%s”（或当前账号看不到它）；用 jarpilot_list_machines 查看机器 ID", ref)
	}
	ids := make([]string, 0, len(named))
	for _, n := range named {
		ids = append(ids, n.ID)
	}
	return mcpNode{}, fmt.Errorf("有 %d 台机器叫“%s”，请改用机器 ID：%s", len(named), ref, strings.Join(ids, "、"))
}

func nodePath(n mcpNode, rest ...string) string {
	parts := []string{"/api/nodes", url.PathEscape(n.ID)}
	for _, segment := range rest {
		parts = append(parts, url.PathEscape(segment))
	}
	return strings.Join(parts, "/")
}

func mcpJSON(v any, isError bool) map[string]any {
	data, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return mcpToolError("%v", err)
	}
	return mcpToolText(string(data), isError)
}

func (c *mcpCall) toolListMachines(args json.RawMessage) map[string]any {
	var in struct {
		Filter string `json:"filter"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return mcpToolError("参数无效: %v", err)
	}
	nodes, err := c.nodes()
	if err != nil {
		return mcpToolError("%v", err)
	}
	filter := strings.ToLower(strings.TrimSpace(in.Filter))
	type row struct {
		ID       string   `json:"id"`
		Name     string   `json:"name"`
		Label    string   `json:"label,omitempty"`
		Online   bool     `json:"online"`
		System   string   `json:"system"`
		IP       string   `json:"ip,omitempty"`
		Agent    string   `json:"agent_version"`
		Child    string   `json:"child_server,omitempty"`
		Running  int      `json:"services_running"`
		Total    int      `json:"services_total"`
		Problems []string `json:"problem_services,omitempty"`
		Terminal bool     `json:"terminal"`
		Note     string   `json:"note,omitempty"`
	}
	out := []row{}
	for _, n := range nodes {
		child := ""
		if n.Child != nil {
			child = strings.Join(n.Child.Path, " › ")
			if child == "" {
				child = n.Child.Name
			}
		}
		if filter != "" && !strings.Contains(strings.ToLower(strings.Join([]string{n.ID, n.Name, n.Label, n.IP, child}, " ")), filter) {
			continue
		}
		r := row{ID: n.ID, Name: n.Name, Label: n.Label, Online: n.Online, System: n.OS + "/" + n.Arch, IP: n.IP, Agent: n.Version,
			Child: child, Total: len(n.Services), Terminal: n.TerminalStream || n.TerminalExec}
		for _, raw := range n.Services {
			var s mcpServiceStatus
			if json.Unmarshal(raw, &s) != nil {
				continue
			}
			if s.State == "running" {
				r.Running++
			}
			if serviceProblem(s) {
				r.Problems = append(r.Problems, s.Name+"("+s.State+")")
			}
		}
		switch {
		case n.Child != nil && !n.Child.ServerOnline:
			r.Note = "下级控制端未连接，状态是最后一次读到的"
		case !n.Online:
			r.Note = "机器离线，服务状态是离线前最后一次上报的，不代表现在在运行"
		case n.Upgrading:
			r.Note = "Agent 正在升级"
		}
		out = append(out, r)
	}
	return mcpJSON(map[string]any{"machines": out, "count": len(out)}, false)
}

func (c *mcpCall) toolListServices(args json.RawMessage) map[string]any {
	var in struct {
		Machine string `json:"machine"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return mcpToolError("参数无效: %v", err)
	}
	n, err := c.machine(in.Machine)
	if err != nil {
		return mcpToolError("%v", err)
	}
	var services []mcpServiceStatus
	if _, err := c.doJSON(http.MethodGet, nodePath(n, "services"), nil, &services); err != nil {
		return mcpToolError("读取 %s 的服务失败：%v", n.Name, err)
	}
	return mcpJSON(map[string]any{"machine": map[string]any{"id": n.ID, "name": n.Name, "online": n.Online}, "services": services}, false)
}

func (c *mcpCall) toolServiceControl(args json.RawMessage) map[string]any {
	var in struct {
		Machine, Service, Action string
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return mcpToolError("参数无效: %v", err)
	}
	verb := map[string]string{"start": "启动", "stop": "停止", "restart": "重启"}[in.Action]
	if verb == "" {
		return mcpToolError("action 只能是 start、stop 或 restart")
	}
	if strings.TrimSpace(in.Service) == "" {
		return mcpToolError("缺少 service")
	}
	n, err := c.machine(in.Machine)
	if err != nil {
		return mcpToolError("%v", err)
	}
	if _, err := c.doJSON(http.MethodPost, nodePath(n, "services", in.Service, in.Action), nil, nil); err != nil {
		return mcpToolError("%s %s 上的 %s 失败：%v", verb, n.Name, in.Service, err)
	}
	return mcpToolText(fmt.Sprintf("已%s %s 上的服务 %s。可用 jarpilot_list_services 查看状态，jarpilot_service_logs 查看日志。", verb, n.Name, in.Service), false)
}

func (c *mcpCall) toolServiceLogs(args json.RawMessage) map[string]any {
	var in struct {
		Machine, Service, File, Encoding string
		Lines                            int
		Prev                             bool
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return mcpToolError("参数无效: %v", err)
	}
	if in.Lines <= 0 {
		in.Lines = 200
	}
	if in.Lines > 5000 {
		in.Lines = 5000
	}
	n, err := c.machine(in.Machine)
	if err != nil {
		return mcpToolError("%v", err)
	}
	query := url.Values{"lines": {fmt.Sprint(in.Lines)}}
	if in.File != "" {
		query.Set("file", in.File)
	}
	if in.Prev {
		query.Set("prev", "1")
	}
	if in.Encoding != "" {
		query.Set("encoding", in.Encoding)
	}
	var logs struct {
		Lines []string `json:"lines"`
	}
	if _, err := c.doJSON(http.MethodGet, nodePath(n, "services", in.Service, "logs")+"?"+query.Encode(), nil, &logs); err != nil {
		return mcpToolError("读取 %s 上 %s 的日志失败：%v", n.Name, in.Service, err)
	}
	if len(logs.Lines) == 0 {
		return mcpToolText("（日志为空）", false)
	}
	return mcpToolText(keepTail(strings.Join(logs.Lines, "\n"), mcpResponseLimit/2), false)
}

// keepTail keeps the end of text, where the latest lines of logs and command
// output are.
func keepTail(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := len(text) - limit
	for cut < len(text) && !utf8.RuneStart(text[cut]) {
		cut++
	}
	return fmt.Sprintf("…（前面 %d 字节已省略）\n", cut) + text[cut:]
}

type mcpTerminalReply struct {
	Output     string `json:"output"`
	Offset     int64  `json:"offset"`
	Skipped    bool   `json:"skipped"`
	Done       bool   `json:"done"`
	ExitCode   int    `json:"exit_code"`
	TimedOut   bool   `json:"timed_out"`
	Stopped    bool   `json:"stopped"`
	Lost       bool   `json:"lost"`
	Truncated  bool   `json:"truncated"`
	DurationMS int64  `json:"duration_ms"`
}

func waitArg(seconds *int) time.Duration {
	if seconds == nil {
		return mcpCommandWait
	}
	wait := time.Duration(*seconds) * time.Second
	if wait < 0 {
		return 0
	}
	if wait > mcpCommandMaxWait {
		return mcpCommandMaxWait
	}
	return wait
}

func (c *mcpCall) toolRunCommand(args json.RawMessage) map[string]any {
	var in struct {
		Machine        string `json:"machine"`
		Command        string `json:"command"`
		TimeoutSeconds int    `json:"timeout_seconds"`
		WaitSeconds    *int   `json:"wait_seconds"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return mcpToolError("参数无效: %v", err)
	}
	if strings.TrimSpace(in.Command) == "" {
		return mcpToolError("缺少 command")
	}
	n, err := c.machine(in.Machine)
	if err != nil {
		return mcpToolError("%v", err)
	}
	if !n.Online {
		return mcpToolError("机器 %s 当前离线", n.Name)
	}
	body := map[string]any{"command": in.Command}
	if in.TimeoutSeconds > 0 {
		body["timeout_seconds"] = in.TimeoutSeconds
	}
	if !n.TerminalStream {
		// Older Agents answer once the command has ended, within 120 seconds.
		if in.TimeoutSeconds > 120 {
			body["timeout_seconds"] = 120
		}
		var reply mcpTerminalReply
		if _, err := c.doJSON(http.MethodPost, nodePath(n, "terminal"), body, &reply); err != nil {
			return mcpToolError("在 %s 上执行命令失败：%v", n.Name, err)
		}
		reply.Done = true
		return commandResult(n, "", reply, keepTail(reply.Output, mcpCommandOutput))
	}
	var started struct {
		ID string `json:"id"`
	}
	if _, err := c.doJSON(http.MethodPost, nodePath(n, "terminal", "start"), body, &started); err != nil {
		return mcpToolError("在 %s 上执行命令失败：%v", n.Name, err)
	}
	return c.followCommand(n, started.ID, 0, waitArg(in.WaitSeconds))
}

func (c *mcpCall) toolCommandOutput(args json.RawMessage) map[string]any {
	var in struct {
		Machine     string `json:"machine"`
		CommandID   string `json:"command_id"`
		Offset      int64  `json:"offset"`
		WaitSeconds *int   `json:"wait_seconds"`
		Stop        bool   `json:"stop"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return mcpToolError("参数无效: %v", err)
	}
	if in.CommandID == "" || in.Offset < 0 {
		return mcpToolError("缺少 command_id 或 offset 无效")
	}
	n, err := c.machine(in.Machine)
	if err != nil {
		return mcpToolError("%v", err)
	}
	if in.Stop {
		if _, err := c.doJSON(http.MethodPost, nodePath(n, "terminal", "stop", in.CommandID), nil, nil); err != nil {
			return mcpToolError("中断命令失败：%v", err)
		}
	}
	return c.followCommand(n, in.CommandID, in.Offset, waitArg(in.WaitSeconds))
}

// followCommand reads a streamed command's output from offset until it ends
// or wait has passed.
func (c *mcpCall) followCommand(n mcpNode, id string, offset int64, wait time.Duration) map[string]any {
	deadline := time.Now().Add(wait)
	var output strings.Builder
	var last mcpTerminalReply
	skipped, failures := false, 0
	for {
		remaining := time.Until(deadline)
		seconds := int(remaining / time.Second)
		if seconds > 20 {
			seconds = 20
		}
		if seconds < 0 {
			seconds = 0
		}
		var reply mcpTerminalReply
		status, err := c.doJSON(http.MethodGet, nodePath(n, "terminal", "output", id)+fmt.Sprintf("?offset=%d&wait=%d", offset, seconds), nil, &reply)
		if err != nil {
			// A brief loss of the machine is retried; a refusal is final.
			if status >= 500 && failures < 3 && time.Now().Before(deadline) && c.http.Context().Err() == nil {
				failures++
				time.Sleep(2 * time.Second)
				continue
			}
			result := mcpToolError("读取命令输出失败：%v", err)
			if output.Len() > 0 {
				result = mcpToolText(fmt.Sprintf("读取命令输出失败：%v\n已读到的输出：\n%s", err, keepTail(output.String(), mcpCommandOutput)), true)
			}
			return result
		}
		failures = 0
		output.WriteString(reply.Output)
		skipped = skipped || reply.Skipped
		offset = reply.Offset
		last = reply
		if reply.Done || !time.Now().Before(deadline) || c.http.Context().Err() != nil {
			break
		}
	}
	last.Offset = offset
	last.Skipped = skipped
	return commandResult(n, id, last, keepTail(output.String(), mcpCommandOutput))
}

func commandResult(n mcpNode, id string, reply mcpTerminalReply, output string) map[string]any {
	var b strings.Builder
	switch {
	case reply.Lost:
		b.WriteString("命令已结束，但 Agent 已不再保留它的结果（Agent 重启过，或命令结束已超过 5 分钟）。")
	case reply.Done && reply.TimedOut:
		fmt.Fprintf(&b, "命令超时，已被结束（用时 %d ms）。", reply.DurationMS)
	case reply.Done && reply.Stopped:
		fmt.Fprintf(&b, "命令已被中断（用时 %d ms）。", reply.DurationMS)
	case reply.Done:
		fmt.Fprintf(&b, "命令已结束，退出码 %d（用时 %d ms）。", reply.ExitCode, reply.DurationMS)
	default:
		fmt.Fprintf(&b, "命令仍在运行。继续读取：jarpilot_command_output，machine=%q，command_id=%q，offset=%d；要中断时加 stop=true。", n.ID, id, reply.Offset)
	}
	fmt.Fprintf(&b, "\n机器：%s（%s）", n.Name, n.ID)
	if reply.Skipped {
		b.WriteString("\n输出太多，Agent 只保留最后 1 MiB，中间有一部分已丢弃。")
	}
	if reply.Truncated {
		b.WriteString("\n输出超过 256 KiB，已截断。")
	}
	if output == "" {
		b.WriteString("\n（没有输出）")
	} else {
		b.WriteString("\n输出：\n")
		b.WriteString(output)
	}
	return mcpToolText(b.String(), reply.Done && !reply.Lost && (reply.TimedOut || reply.ExitCode != 0))
}
