package server

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"jarpilot/internal/datadir"
	"jarpilot/internal/proto"
	"jarpilot/internal/securefile"
)

const DefaultListenAddr = "0.0.0.0:7700"

type Config struct {
	ListenAddr string `yaml:"listen_addr,omitempty"`
	// ConsolePortStart is the first port in the 64-port range used by native middleware consoles.
	ConsolePortStart int `yaml:"console_port_start,omitempty"`
	// BasePath serves the same console/API/WebSocket handlers below a URL prefix.
	BasePath string `yaml:"base_path,omitempty"`
	// PublicURL 是 Agent 可访问的 HTTP(S) 基址；用于反代或多网卡下的文件下载。
	PublicURL string `yaml:"public_url,omitempty"`
	// Token agent 接入令牌，首次启动自动生成
	Token string `yaml:"token,omitempty"`
	// UIPassword 管理密码：可执行全部操作（用户名任意）；首次配置自动生成
	UIPassword string `yaml:"ui_password,omitempty"`
	// ViewerPassword 只读密码：仅可查看节点/服务状态与日志，不能执行任何变更操作
	ViewerPassword string `yaml:"viewer_password,omitempty"`
	// DialAgents 正向连接：控制端主动拨号连这些 agent（IP:端口）
	DialAgents  stringList `yaml:"dial_agents,omitempty"`
	TLSCertFile string     `yaml:"tls_cert_file,omitempty"`
	TLSKeyFile  string     `yaml:"tls_key_file,omitempty"`
	// AllowedOrigins limits browser WebSocket and mutating API request origins.
	AllowedOrigins stringList `yaml:"allowed_origins,omitempty"`
	// TrustedProxies are proxy peer IPs/CIDRs allowed to supply X-Forwarded-For.
	TrustedProxies stringList `yaml:"trusted_proxies,omitempty"`
	DialTLS        bool       `yaml:"dial_tls,omitempty"`
	DialTLSCAFile  string     `yaml:"dial_tls_ca_file,omitempty"`

	// certsCert and certsKey are the pair found in the data directory's certs
	// folder. Unexported, so they are never written to server.yaml: taking
	// the files away turns HTTPS off again.
	certsCert, certsKey string
}

// tlsFiles is the certificate and private key the Server serves HTTPS with:
// those named in server.yaml, else the pair in the certs folder; both empty
// for plain HTTP.
func (c *Config) tlsFiles() (cert, key string) {
	if c.TLSCertFile != "" || c.TLSKeyFile != "" {
		return c.TLSCertFile, c.TLSKeyFile
	}
	return c.certsCert, c.certsKey
}

func (c *Config) tlsEnabled() bool {
	cert, _ := c.tlsFiles()
	return cert != ""
}

// stringList is a list setting, written one item per line after "- ".
// Written on the same line as its name, it is refused with the line and the
// form to use, instead of yaml's "cannot unmarshal !!str into []string".
type stringList []string

func (l *stringList) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode && node.Value != "" {
		return fmt.Errorf("第 %d 行的 %s 要写成列表：冒号后换行，下一行写“  - %s”，每项一行", node.Line, node.Value, node.Value)
	}
	var items []string
	if node.Kind != yaml.ScalarNode {
		if err := node.Decode(&items); err != nil {
			return err
		}
	}
	*l = items
	return nil
}

func DefaultDataDir() string {
	return datadir.Default("JARPILOT_SERVER_HOME", "jarpilot-server")
}

type Paths struct {
	Base string
}

func NewPaths(base string) Paths       { return Paths{Base: base} }
func (p Paths) Config() string         { return filepath.Join(p.Base, "server.yaml") }
func (p Paths) LogsDir() string        { return filepath.Join(p.Base, "logs") }
func (p Paths) ServerLog() string      { return filepath.Join(p.LogsDir(), "server.log") }
func (p Paths) UploadsDir() string     { return filepath.Join(p.Base, "uploads") }
func (p Paths) NodesFile() string      { return filepath.Join(p.Base, "nodes.json") }
func (p Paths) AuditLog() string       { return filepath.Join(p.Base, "audit.log") }
func (p Paths) DialAgents() string     { return filepath.Join(p.Base, "dial_agents.json") }
func (p Paths) UsersFile() string      { return filepath.Join(p.Base, "users.json") }
func (p Paths) RemoteWebLinks() string { return filepath.Join(p.Base, "remote_web_links.json") }

// CertsDir holds the certificate (.crt) and private key (.key) that switch
// the Server to HTTPS.
func (p Paths) CertsDir() string { return filepath.Join(p.Base, "certs") }
func (p Paths) EnsureDirs() error {
	for _, d := range []string{p.Base, p.LogsDir(), p.UploadsDir()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	// Created empty so people find where the files go; private keys go in it.
	return os.MkdirAll(p.CertsDir(), 0o700)
}

// LoadOrInitConfig 读取配置；不存在或缺 token 时生成并落盘
func LoadOrInitConfig(path string) (*Config, error) {
	cfg := &Config{}
	data, err := securefile.ReadFile(path)
	if err == nil {
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("解析 %s 失败: %w", path, err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	changed := false
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = DefaultListenAddr
		changed = true
	}
	if cfg.ConsolePortStart == 0 {
		cfg.ConsolePortStart = 17800
		changed = true
	}
	if cfg.ConsolePortStart < 1 || cfg.ConsolePortStart > 65472 {
		return nil, fmt.Errorf("console_port_start 必须在 1–65472 之间")
	}
	if cfg.Token == "" {
		buf := make([]byte, 16)
		if _, err := rand.Read(buf); err != nil {
			return nil, err
		}
		cfg.Token = hex.EncodeToString(buf)
		changed = true
	}
	if cfg.UIPassword == "" && !fileExists(filepath.Join(filepath.Dir(path), "users.json")) {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return nil, err
		}
		cfg.UIPassword = hex.EncodeToString(buf)
		changed = true
	}
	if cfg.PublicURL != "" {
		base, err := proto.NormalizeDownloadBase(cfg.PublicURL)
		if err != nil {
			return nil, fmt.Errorf("public_url 配置无效: %w", err)
		}
		cfg.PublicURL = base
	}
	// An origin copied from the address bar often ends in "/"; the browser
	// sends it without one.
	for i, origin := range cfg.AllowedOrigins {
		cfg.AllowedOrigins[i] = strings.TrimRight(strings.TrimSpace(origin), "/")
	}
	if cfg.BasePath != "" {
		cfg.BasePath = strings.TrimSuffix(cfg.BasePath, "/")
		if !validBasePath(cfg.BasePath) {
			return nil, fmt.Errorf("base_path 必须是 /jarpilot 形式的路径前缀")
		}
	}
	if changed {
		out, err := yaml.Marshal(cfg)
		if err != nil {
			return nil, err
		}
		if err := securefile.WriteFile(path, out); err != nil {
			return nil, err
		}
	}
	return cfg, nil
}

func validBasePath(path string) bool {
	if path == "" {
		return true
	}
	if !strings.HasPrefix(path, "/") || path == "/" {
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

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func saveServerConfig(path string, cfg *Config) error {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return securefile.WriteFile(path, data)
}

func isExternallyBound(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" || host == "*" {
		return true
	}
	if strings.EqualFold(host, "localhost") {
		return false
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip == nil || !ip.IsLoopback()
}

// usableOrigin reports whether an allowed_origins entry can match a browser:
// "scheme://host:port", or the older "host:port" form.
func usableOrigin(origin string) bool {
	if strings.Contains(origin, "://") {
		_, ok := parseOrigin(origin)
		return ok
	}
	return origin != ""
}
