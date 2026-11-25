// Package spec defines managed service definitions, shared by the Agent
// (which persists and runs them) and the Server (which builds and edits them).
package spec

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

type RestartPolicy struct {
	Enabled bool `yaml:"enabled" json:"enabled"`
	// MaxRetries 连续失败多少次后放弃（0 = 不限）；稳定运行 5 分钟后计数清零
	MaxRetries     int `yaml:"max_retries,omitempty" json:"max_retries,omitempty"`
	BackoffSeconds int `yaml:"backoff_seconds,omitempty" json:"backoff_seconds,omitempty"`
}

type HealthCheck struct {
	// Type: tcp | http
	Type string `yaml:"type" json:"type"`
	// Target: tcp 填端口(如 "8080")或 host:port；http 填完整 URL
	Target              string `yaml:"target" json:"target"`
	TimeoutSeconds      int    `yaml:"timeout_seconds,omitempty" json:"timeout_seconds,omitempty"`
	StartupGraceSeconds int    `yaml:"startup_grace_seconds,omitempty" json:"startup_grace_seconds,omitempty"`
	// RestartAfterFails 健康检查连续失败 N 次后自动重启服务；0 = 关闭（默认）
	RestartAfterFails int `yaml:"restart_after_fails,omitempty" json:"restart_after_fails,omitempty"`
}

type ServiceSpec struct {
	Name       string `yaml:"name" json:"name"`
	Kind       string `yaml:"kind,omitempty" json:"kind,omitempty"`
	NacosMajor int    `yaml:"nacos_major,omitempty" json:"nacos_major,omitempty"`
	// Label 中文名称/备注，仅用于展示
	Label   string `yaml:"label,omitempty" json:"label,omitempty"`
	JarPath string `yaml:"jar" json:"jar"`
	// Exec 直接指定完整命令行（替代 java -jar），用于非 jar 进程或调试
	Exec     []string `yaml:"exec,omitempty" json:"exec,omitempty"`
	JavaHome string   `yaml:"java_home,omitempty" json:"java_home,omitempty"`
	JvmOpts  []string `yaml:"jvm_opts,omitempty" json:"jvm_opts,omitempty"`
	Args     []string `yaml:"args,omitempty" json:"args,omitempty"`
	WorkDir  string   `yaml:"workdir,omitempty" json:"workdir,omitempty"`
	// WebDirs 前端静态资源目录（绝对路径，可多个），面板可上传/浏览/整目录重命名
	WebDirs      []string `yaml:"web_dirs,omitempty" json:"web_dirs,omitempty"`
	FrontendOnly bool     `yaml:"frontend_only,omitempty" json:"frontend_only,omitempty"`
	// WebDirNotes 仅用于面板展示，键为 web_dirs 中的完整路径，不改变实际目录。
	WebDirNotes map[string]string `yaml:"web_dir_notes,omitempty" json:"web_dir_notes,omitempty"`
	Env         map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	AutoStart   bool              `yaml:"auto_start" json:"auto_start"`
	// DependsOn 是同一 Agent 上必须先进入 running 状态的服务名。
	DependsOn []string `yaml:"depends_on,omitempty" json:"depends_on,omitempty"`
	// StartOrder 自动启动顺序（数字小先启动，默认 0；同序按名称）
	StartOrder int `yaml:"start_order,omitempty" json:"start_order,omitempty"`
	// StartDelaySeconds 本服务启动后等待 N 秒再启动下一个（给注册中心等预热时间）
	StartDelaySeconds int `yaml:"start_delay_seconds,omitempty" json:"start_delay_seconds,omitempty"`
	// DailyRestart 每天定时重启，格式 "HH:MM"（24小时制，本机时区）；空=关闭
	DailyRestart string        `yaml:"daily_restart,omitempty" json:"daily_restart,omitempty"`
	Restart      RestartPolicy `yaml:"restart" json:"restart"`
	HealthCheck  *HealthCheck  `yaml:"health_check,omitempty" json:"health_check,omitempty"`
	// Container is set for, and only for, kind "container".
	Container *Container `yaml:"container,omitempty" json:"container,omitempty"`
	// DeployTimeoutSeconds limits post-update verification; 0 uses the default.
	DeployTimeoutSeconds int `yaml:"deploy_timeout_seconds,omitempty" json:"deploy_timeout_seconds,omitempty"`
}

// NameRe is the allowed service (and dependency) name format.
var NameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

var dailyRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

func (s *ServiceSpec) Validate() error {
	if s.Kind != "" && s.Kind != "nacos" && s.Kind != "tomcat" && s.Kind != "redis" && s.Kind != "minio" && s.Kind != "rustfs" && s.Kind != KindContainer {
		return fmt.Errorf("未知服务类型 %q", s.Kind)
	}
	if s.NacosMajor != 0 && (s.Kind != "nacos" || s.NacosMajor != 2 && s.NacosMajor != 3) {
		return fmt.Errorf("Nacos 版本仅支持 2.x 或 3.x")
	}
	if !NameRe.MatchString(s.Name) {
		return fmt.Errorf("非法服务名 %q（只允许字母、数字、_ . - 且以字母数字开头）", s.Name)
	}
	if len(s.DependsOn) > 32 {
		return fmt.Errorf("启动依赖最多 32 个服务")
	}
	seenDependencies := make(map[string]bool, len(s.DependsOn))
	for _, dependency := range s.DependsOn {
		if !NameRe.MatchString(dependency) {
			return fmt.Errorf("非法启动依赖服务名 %q", dependency)
		}
		if dependency == s.Name {
			return fmt.Errorf("服务 %s 不能依赖自身", s.Name)
		}
		if seenDependencies[dependency] {
			return fmt.Errorf("启动依赖 %s 重复", dependency)
		}
		seenDependencies[dependency] = true
	}
	if err := s.validateContainer(); err != nil {
		return err
	}
	if s.FrontendOnly {
		if s.JarPath != "" || len(s.Exec) != 0 || len(s.WebDirs) == 0 || s.AutoStart || s.Restart.Enabled {
			return fmt.Errorf("纯前端站点只允许配置前端目录，不得配置启动程序或自动启动")
		}
		for _, dir := range s.WebDirs {
			if !filepath.IsAbs(dir) || filepath.Dir(filepath.Clean(dir)) == filepath.Clean(dir) {
				return fmt.Errorf("前端目录必须是非文件系统根目录的绝对路径: %s", dir)
			}
		}
	} else if s.JarPath == "" && len(s.Exec) == 0 && s.Container == nil {
		return fmt.Errorf("必须指定 jar 路径")
	}
	if s.JarPath != "" && !filepath.IsAbs(s.JarPath) {
		return fmt.Errorf("jar 必须是绝对路径: %s", s.JarPath)
	}
	for _, note := range s.WebDirNotes {
		if strings.TrimSpace(note) == "" || !utf8.ValidString(note) || utf8.RuneCountInString(note) > 100 {
			return fmt.Errorf("前端目录备注必须为 1 至 100 个有效字符")
		}
	}
	if s.DailyRestart != "" && !dailyRe.MatchString(s.DailyRestart) {
		return fmt.Errorf("每日定时重启格式应为 HH:MM（24小时制）: %q", s.DailyRestart)
	}
	if s.DeployTimeoutSeconds < 0 || s.DeployTimeoutSeconds > 600 {
		return fmt.Errorf("部署验收超时必须在 0 到 600 秒之间")
	}
	return nil
}
