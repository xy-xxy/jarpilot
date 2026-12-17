package agent

import (
	"fmt"
	"io"
	"jarpilot/internal/spec"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"jarpilot/internal/securefile"
)

const DefaultListenAddr = "127.0.0.1:7717"

type AgentConfig struct {
	NodeName   string `yaml:"node_name,omitempty" json:"node_name,omitempty"`
	ListenAddr string `yaml:"listen_addr,omitempty" json:"listen_addr,omitempty"`
	// ServerURL 控制端地址，如 ws://192.168.1.10:7700；留空则不连接控制端
	ServerURL string `yaml:"server_url,omitempty" json:"server_url,omitempty"`
	// Token 控制端认证令牌（与 server 配置一致）
	Token string `yaml:"token,omitempty" json:"token,omitempty"`
	// ControlListen 正向连接监听地址（如 0.0.0.0:7720）；设置后控制端可按 IP 拨号连本 agent。空=关闭
	ControlListen string `yaml:"control_listen,omitempty" json:"control_listen,omitempty"`
	// ControlWSListen provides an HTTP(S) WebSocket control endpoint behind a path proxy.
	ControlWSListen string `yaml:"control_ws_listen,omitempty" json:"control_ws_listen,omitempty"`
	// ControlWSPath is the optional path prefix before /ws/control, e.g. /jarpilot.
	ControlWSPath string `yaml:"control_ws_path,omitempty" json:"control_ws_path,omitempty"`
	// ControlAllow 正向连接来源 IP 白名单；可变来源 IP 时可留空并依赖 TLS 与 Token。
	ControlAllow []string `yaml:"control_allow,omitempty" json:"control_allow,omitempty"`
	// 正向控制连接的服务端证书；配置后仅接受 TLS，保留 token 认证。
	ControlTLSCertFile string `yaml:"control_tls_cert_file,omitempty" json:"control_tls_cert_file,omitempty"`
	ControlTLSKeyFile  string `yaml:"control_tls_key_file,omitempty" json:"control_tls_key_file,omitempty"`
	// RelayAllow 允许通过本 Agent 转发的目标 host:port；空列表表示禁用跳板。
	RelayAllow []string `yaml:"relay_allow,omitempty" json:"relay_allow,omitempty"`
	// TLSCAFile 用于校验控制端 HTTPS/WSS 证书；留空使用系统 CA。
	TLSCAFile string `yaml:"tls_ca_file,omitempty" json:"tls_ca_file,omitempty"`
	// JavaHome 本机所有服务的默认 JDK，服务可单独覆盖
	JavaHome string `yaml:"java_home,omitempty" json:"java_home,omitempty"`
	// Nginx 本机反向代理管理配置（nginx 或 crest；yaml 键保留 nginx 以兼容旧配置）
	Nginx *NginxConfig `yaml:"nginx,omitempty" json:"nginx,omitempty"`
}

type NginxConfig struct {
	// Type 反向代理类型：nginx（默认）| crest
	Type string `yaml:"type,omitempty" json:"type,omitempty"`
	// Bin 可执行文件：windows 如 C:\nginx\nginx.exe、D:\crest\crest.exe；留空取 PATH
	Bin string `yaml:"bin,omitempty" json:"bin,omitempty"`
	// Prefix nginx 专用：-p 前缀目录，留空取 bin 所在目录
	Prefix string `yaml:"prefix,omitempty" json:"prefix,omitempty"`
	// ConfDir 配置文件目录（文件列表/在线编辑的根）：nginx 默认 <prefix>/conf 或 /etc/nginx；
	// crest 默认取配置文件所在目录
	ConfDir string `yaml:"conf_dir,omitempty" json:"conf_dir,omitempty"`
	// ConfFile 配置文件路径；crest 留空取 <bin目录>/crest.yml，nginx 留空用其默认配置。
	ConfFile string `yaml:"conf_file,omitempty" json:"conf_file,omitempty"`
	// ConsoleURL is Crest's full local management URL, including its /ui path and token.
	ConsoleURL      string `yaml:"console_url,omitempty" json:"console_url,omitempty"`
	ClearConsoleURL bool   `yaml:"-" json:"clear_console_url,omitempty"`
	// AutoRestart: the Agent starts the proxy again when it ended without
	// being stopped on the page, and after the machine restarted.
	AutoRestart bool `yaml:"auto_restart,omitempty" json:"auto_restart,omitempty"`
}

// Resolved 补全默认值后的生效配置
func (n *NginxConfig) Resolved() NginxConfig {
	out := NginxConfig{}
	if n != nil {
		out = *n
	}
	if out.Type == "" {
		out.Type = "nginx"
	}
	if out.Type == "crest" {
		if out.Bin == "" {
			out.Bin = "crest" + exeSuffix()
		}
		if out.ConfFile == "" && filepath.Dir(out.Bin) != "." {
			out.ConfFile = filepath.Join(filepath.Dir(out.Bin), "crest.yml")
		}
		if out.ConfDir == "" && out.ConfFile != "" {
			out.ConfDir = filepath.Dir(out.ConfFile)
		}
		return out
	}
	if out.Bin == "" {
		out.Bin = "nginx" + exeSuffix()
	}
	if out.Prefix == "" && filepath.Dir(out.Bin) != "." {
		// A system nginx with an explicit config path or /etc/nginx uses its
		// compiled prefix. Supplying -p <binary directory> would change it.
		if out.ConfFile == "" && !(runtime.GOOS == "linux" && out.ConfDir == "/etc/nginx") {
			out.Prefix = filepath.Dir(out.Bin)
		}
	}
	if out.ConfDir == "" {
		if out.ConfFile != "" {
			out.ConfDir = filepath.Dir(out.ConfFile)
		} else if out.Prefix != "" {
			out.ConfDir = filepath.Join(out.Prefix, "conf")
		} else if runtime.GOOS != "windows" {
			out.ConfDir = "/etc/nginx"
		}
	}
	return out
}

func (c *AgentConfig) applyDefaults() {
	if c.ListenAddr == "" {
		c.ListenAddr = DefaultListenAddr
	}
	if c.NodeName == "" {
		host, err := os.Hostname()
		if err == nil {
			c.NodeName = host
		} else {
			c.NodeName = "unknown"
		}
	}
}

func validAgentAddress(address string) error {
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("端口必须在 1–65535 之间")
	}
	return nil
}

func (c *AgentConfig) Validate() error {
	if err := validAgentAddress(c.ListenAddr); err != nil {
		return fmt.Errorf("listen_addr %q 无效: %w", c.ListenAddr, err)
	}
	if c.Nginx != nil && c.Nginx.Type == "crest" && c.Nginx.ConsoleURL != "" {
		if _, _, err := crestConsoleTarget(c.Nginx.ConsoleURL); err != nil {
			return err
		}
	}
	if c.ControlListen != "" {
		if err := validAgentAddress(c.ControlListen); err != nil {
			return fmt.Errorf("control_listen %q 无效: %w", c.ControlListen, err)
		}
	}
	if c.ControlWSListen != "" {
		if err := validAgentAddress(c.ControlWSListen); err != nil {
			return fmt.Errorf("control_ws_listen %q 无效: %w", c.ControlWSListen, err)
		}
	}
	if c.ControlWSPath != "" && !validControlWSPath(c.ControlWSPath) {
		return fmt.Errorf("control_ws_path 必须是 /jarpilot 形式的路径前缀")
	}
	if (c.ServerURL != "" || c.ControlListen != "" || c.ControlWSListen != "") && strings.TrimSpace(c.Token) == "" {
		return fmt.Errorf("配置 server_url、control_listen 或 control_ws_listen 时必须设置非空 token")
	}
	if c.ServerURL != "" {
		u, err := url.Parse(NormalizeServerURL(c.ServerURL))
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "ws" && u.Scheme != "wss") {
			return fmt.Errorf("server_url %q 无效", c.ServerURL)
		}
		if port := u.Port(); port != "" {
			n, err := strconv.Atoi(port)
			if err != nil || n < 1 || n > 65535 {
				return fmt.Errorf("server_url %q 端口无效", c.ServerURL)
			}
		}
	}
	if (c.ControlTLSCertFile == "") != (c.ControlTLSKeyFile == "") {
		return fmt.Errorf("control_tls_cert_file 和 control_tls_key_file 必须同时配置")
	}
	for _, item := range c.ControlAllow {
		if net.ParseIP(item) == nil {
			if _, _, err := net.ParseCIDR(item); err != nil {
				return fmt.Errorf("control_allow 包含无效 IP/CIDR %q", item)
			}
		}
	}
	for _, item := range c.RelayAllow {
		host, _, err := net.SplitHostPort(item)
		if err != nil || host == "" || validAgentAddress(item) != nil {
			return fmt.Errorf("relay_allow 包含无效目标 %q", item)
		}
	}
	return nil
}

func validControlWSPath(path string) bool {
	if !strings.HasPrefix(path, "/") || path == "/" || strings.HasSuffix(path, "/") {
		return false
	}
	for _, part := range strings.Split(path[1:], "/") {
		if part == "" || strings.IndexFunc(part, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_')
		}) >= 0 {
			return false
		}
	}
	return true
}

func LoadAgentConfig(path string) (*AgentConfig, error) {
	cfg := &AgentConfig{}
	data, err := securefile.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			cfg.applyDefaults()
			return cfg, nil
		}
		return nil, err
	}
	decoder := yaml.NewDecoder(strings.NewReader(string(data)))
	decoder.KnownFields(true)
	if err := decoder.Decode(cfg); err != nil && err != io.EOF {
		return nil, fmt.Errorf("解析 %s 失败: %w", path, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("解析 %s 失败: 只能包含一个 YAML 文档", path)
	}
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("配置 %s 无效: %w", path, err)
	}
	return cfg, nil
}

func SaveAgentConfig(path string, cfg *AgentConfig) error {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	// 含 token，收紧权限仅属主可读
	return securefile.WriteFile(path, data)
}

// WriteDefaultConfig 生成默认配置文件；已存在则不动
func WriteDefaultConfig(path string) error {
	if err := securefile.Restrict(path); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	cfg := &AgentConfig{ListenAddr: DefaultListenAddr}
	cfg.applyDefaults()
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return securefile.WriteFile(path, data)
}

// Service definitions are shared with the Server; see package spec.
type (
	ServiceSpec   = spec.ServiceSpec
	ContainerSpec = spec.Container
	HealthCheck   = spec.HealthCheck
	RestartPolicy = spec.RestartPolicy
)

var nameRe = spec.NameRe

func LoadServiceSpec(path string) (*ServiceSpec, error) {
	data, err := securefile.ReadFile(path)
	if err != nil {
		return nil, err
	}
	spec := &ServiceSpec{}
	if err := yaml.Unmarshal(data, spec); err != nil {
		return nil, fmt.Errorf("解析 %s 失败: %w", path, err)
	}
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	return spec, nil
}

func SaveServiceSpec(path string, spec *ServiceSpec) error {
	data, err := yaml.Marshal(spec)
	if err != nil {
		return err
	}
	// 可能含 env 中的敏感值，收紧权限
	return securefile.WriteFile(path, data)
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// ResolveJava 优先级：服务级 java_home > agent 级 java_home > 环境变量 JAVA_HOME > PATH 里的 java
func ResolveJava(spec *ServiceSpec, cfg *AgentConfig) string {
	home := spec.JavaHome
	if home == "" {
		home = cfg.JavaHome
	}
	if home == "" {
		home = os.Getenv("JAVA_HOME")
	}
	if home != "" {
		return filepath.Join(home, "bin", "java"+exeSuffix())
	}
	return "java"
}
