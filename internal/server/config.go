package server

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"jarpilot/internal/datadir"
	"jarpilot/internal/proto"
	"jarpilot/internal/securefile"
)

const DefaultListenAddr = "0.0.0.0:7700"

type Config struct {
	ListenAddr string `yaml:"listen_addr,omitempty"`
	// PublicURL 是 Agent 可访问的 HTTP(S) 基址；用于反代或多网卡下的文件下载。
	PublicURL string `yaml:"public_url,omitempty"`
	// Token agent 接入令牌，首次启动自动生成
	Token string `yaml:"token,omitempty"`
	// UIPassword 管理密码：可执行全部操作（用户名任意）；留空且未设只读密码则面板免密
	UIPassword string `yaml:"ui_password,omitempty"`
	// ViewerPassword 只读密码：仅可查看节点/服务状态与日志，不能执行任何变更操作
	ViewerPassword string `yaml:"viewer_password,omitempty"`
	// DialAgents 正向连接：控制端主动拨号连这些 agent（IP:端口）
	DialAgents  []string `yaml:"dial_agents,omitempty"`
	TLSCertFile string   `yaml:"tls_cert_file,omitempty"`
	TLSKeyFile  string   `yaml:"tls_key_file,omitempty"`
	// AllowedOrigins limits browser WebSocket and mutating API request origins.
	AllowedOrigins []string `yaml:"allowed_origins,omitempty"`
	DialTLS        bool     `yaml:"dial_tls,omitempty"`
	DialTLSCAFile  string   `yaml:"dial_tls_ca_file,omitempty"`
}

func DefaultDataDir() string {
	return datadir.Default("JARPILOT_SERVER_HOME", "jarpilot-server")
}

type Paths struct {
	Base string
}

func NewPaths(base string) Paths   { return Paths{Base: base} }
func (p Paths) Config() string     { return filepath.Join(p.Base, "server.yaml") }
func (p Paths) LogsDir() string    { return filepath.Join(p.Base, "logs") }
func (p Paths) ServerLog() string  { return filepath.Join(p.LogsDir(), "server.log") }
func (p Paths) UploadsDir() string { return filepath.Join(p.Base, "uploads") }
func (p Paths) NodesFile() string  { return filepath.Join(p.Base, "nodes.json") }
func (p Paths) AuditLog() string   { return filepath.Join(p.Base, "audit.log") }
func (p Paths) DialAgents() string { return filepath.Join(p.Base, "dial_agents.json") }
func (p Paths) EnsureDirs() error {
	for _, d := range []string{p.Base, p.LogsDir(), p.UploadsDir()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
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
	if cfg.Token == "" {
		buf := make([]byte, 16)
		if _, err := rand.Read(buf); err != nil {
			return nil, err
		}
		cfg.Token = hex.EncodeToString(buf)
		changed = true
	}
	if cfg.PublicURL != "" {
		base, err := proto.NormalizeDownloadBase(cfg.PublicURL)
		if err != nil {
			return nil, fmt.Errorf("public_url 配置无效: %w", err)
		}
		cfg.PublicURL = base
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
