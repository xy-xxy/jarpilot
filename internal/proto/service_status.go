package proto

import "time"

// ServiceState is a managed service's supervisor state.
type ServiceState string

const (
	StateStopped  ServiceState = "stopped"
	StateStarting ServiceState = "starting"
	StateRunning  ServiceState = "running"
	StateBackoff  ServiceState = "backoff"
	StateFailed   ServiceState = "failed"
)

// ServiceStatus is reported by Agents for each managed service.
type ServiceStatus struct {
	Name         string            `json:"name"`
	Kind         string            `json:"kind,omitempty"`
	NacosMajor   int               `json:"nacos_major,omitempty"`
	Label        string            `json:"label,omitempty"`
	State        ServiceState      `json:"state"`
	PID          int               `json:"pid,omitempty"`
	StartedAt    time.Time         `json:"started_at,omitempty"`
	UptimeSec    int64             `json:"uptime_sec"`
	Restarts     int               `json:"restarts"`
	Healthy      *bool             `json:"healthy,omitempty"`
	LastError    string            `json:"last_error,omitempty"`
	AutoStart    bool              `json:"auto_start"`
	Jar          string            `json:"jar"`
	WebDirs      []string          `json:"web_dirs,omitempty"`
	FrontendOnly bool              `json:"frontend_only,omitempty"`
	WebDirNotes  map[string]string `json:"web_dir_notes,omitempty"`
	// HealthTarget 健康检查目标（端口或 URL），未配置为空
	HealthTarget string `json:"health_target,omitempty"`
	// MemRSS 进程常驻内存（字节），仅 running 时有值
	MemRSS     uint64   `json:"mem_rss,omitempty"`
	CPUPercent *float64 `json:"cpu_percent,omitempty"`
	// BackendUpdatedAt is the last modification time (Unix milliseconds) of the
	// backend program: the JAR, the container service's configuration, or an
	// executable/start script given by an absolute path.
	BackendUpdatedAt int64 `json:"backend_updated_at,omitempty"`
	// FrontendUpdatedAt is the newest modification time (Unix milliseconds)
	// found in any of the web_dirs.
	FrontendUpdatedAt int64 `json:"frontend_updated_at,omitempty"`
	// WebUpdatedAt maps each existing web_dirs entry (as configured) to its own
	// newest modification time in Unix milliseconds.
	WebUpdatedAt map[string]int64 `json:"web_updated_at,omitempty"`
	// Container is set for container services.
	Container *ContainerStatus `json:"container,omitempty"`
}

type ContainerStatus struct {
	Runtime string   `json:"runtime,omitempty"`
	Image   string   `json:"image"`
	ID      string   `json:"id,omitempty"` // short, while it runs
	Ports   []string `json:"ports,omitempty"`
	Network string   `json:"network,omitempty"`
}

// MachineEnvPayload replaces an Agent's machine-wide environment variables;
// Expected is the revision the change was based on (optimistic locking).
type MachineEnvPayload struct {
	Values   map[string]string `json:"values"`
	Expected string            `json:"expected"`
}
