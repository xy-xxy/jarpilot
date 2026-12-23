// Package proto 定义 Agent 与 Server 之间 WebSocket 消息格式
package proto

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"jarpilot/internal/spec"
)

const BackupNoteMaxRunes = 500

func NormalizeBackupNote(note string) (string, error) {
	note = strings.TrimSpace(note)
	if !utf8.ValidString(note) || utf8.RuneCountInString(note) > BackupNoteMaxRunes {
		return "", fmt.Errorf("备份备注最多 %d 个字符，且必须是有效文本", BackupNoteMaxRunes)
	}
	return note, nil
}

const (
	TypeRegister     = "register" // agent -> server，连接后第一条
	TypeStatus       = "status"   // agent -> server，周期性推送服务状态
	TypeReq          = "req"      // server -> agent，远程操作请求
	TypeResp         = "resp"     // agent -> server，操作结果
	TypeFileRequest  = "file_req" // agent -> server，在已有控制连接内按块下载
	TypeFileResponse = "file_resp"
	TypeSecureAck    = "secure_ack"
)

// 远程操作（与 agent 本地 API 语义一致）
const (
	ActionList              = "list"
	ActionPing              = "ping"
	ActionJarPreflight      = "jar_preflight"
	ActionGet               = "get"
	ActionAdd               = "add" // 严格新建：名称或 jar 路径冲突则拒绝
	ActionUpsert            = "upsert"
	ActionRemove            = "remove"
	ActionRemovePlan        = "remove_plan"
	ActionDiskList          = "disk_list"
	ActionDiskDirs          = "disk_dirs"
	ActionDiskMount         = "disk_mount"
	ActionStart             = "start"
	ActionStop              = "stop"
	ActionRestart           = "restart"
	ActionInspectExisting   = "inspect_existing"
	ActionListJavaProcesses = "list_java_processes"
	ActionAddExisting       = "add_existing"
	ActionLogs              = "logs"
	ActionClearLogs         = "clear_logs"
	// 阶段三：jar 分发与回滚
	ActionUpdateJar     = "update_jar"
	ActionBackups       = "list_backups"
	ActionDeleteBackup  = "delete_backup"
	ActionSetBackupNote = "set_backup_note"
	ActionRollback      = "rollback"
	ActionPutFile       = "put_file"
	// 配置文件在线编辑
	ActionListFiles     = "list_files"
	ActionReadFile      = "read_file"
	ActionReadFileChunk = "read_file_chunk"
	ActionWriteFile     = "write_file"
	ActionDeleteFile    = "delete_file"
	ActionRenameFile    = "rename_file"
	ActionCreateDir     = "create_dir"
	ActionMoveFile      = "move_file"
	// 前端目录整体重命名（发版备份用）
	ActionRenameDir   = "web_rename_dir"
	ActionWebBackup   = "web_backup"
	ActionWebBackups  = "web_backups"
	ActionWebRollback = "web_rollback"
	// nginx 管理（节点级）
	ActionNginxGet         = "nginx_get"
	ActionCrestConsoleInfo = "crest_console_info"
	ActionNginxDiscover    = "nginx_discover"
	ActionNginxSet         = "nginx_set"
	ActionNginxFiles       = "nginx_files"
	ActionNginxRead        = "nginx_read"
	ActionNginxReadChunk   = "nginx_read_chunk"
	ActionNginxWrite       = "nginx_write"
	ActionNginxExec        = "nginx_exec"
	// 上传文件到反向代理配置目录
	ActionNginxPutFile    = "nginx_put_file"
	ActionNginxDeleteFile = "nginx_delete_file"
	ActionNginxRenameFile = "nginx_rename_file"
	ActionNginxRenameDir  = "nginx_rename_dir"
	ActionNginxDeleteDir  = "nginx_delete_dir"
	ActionNginxLogList    = "nginx_log_list"
	ActionNginxLogTail    = "nginx_log_tail"
	ActionNginxLogClear   = "nginx_log_clear"
	// 机器实时信息（CPU/内存/磁盘等）
	ActionSysInfo             = "sysinfo"
	ActionMachineReboot       = "machine_reboot"
	ActionMachineRebootStatus = "machine_reboot_status"
	ActionMachineRebootCancel = "machine_reboot_cancel"

	// JDK 管理：上传压缩包解压安装 / 列表 / 删除
	ActionJdkList              = "jdk_list"
	ActionJdkRegister          = "jdk_register"
	ActionJdkUnregister        = "jdk_unregister"
	ActionJdkInstall           = "jdk_install"
	ActionJdkDelete            = "jdk_delete"
	ActionJdkCertImport        = "jdk_cert_import"
	ActionNacosInstall         = "nacos_install"
	ActionTomcatInstall        = "tomcat_install"
	ActionNacosManage          = "nacos_manage"
	ActionNacosDatabase        = "nacos_database"
	ActionBinaryServiceInstall = "binary_service_install"
	ActionMachineEnvGet        = "machine_env_get"
	ActionMachineEnvSet        = "machine_env_set"
	ActionSystemTimeGet        = "system_time_get"
	ActionSystemTimeSet        = "system_time_set"
	ActionContainerInfo        = "container_info"
	ActionContainerDeploy      = "container_deploy"
	ActionContainerUpdate      = "container_update"
	ActionTerminalExec         = "terminal_exec"
	ActionTerminalStart        = "terminal_start"
	ActionTerminalRead         = "terminal_read"
	ActionTerminalStop         = "terminal_stop"
	ActionMachineFiles         = "machine_files"
	ActionMachineFileChunk     = "machine_file_chunk"
	ActionMachinePutFile       = "machine_put_file"
	ActionMachineArchiveCreate = "machine_archive_create"
	ActionMachineArchiveDelete = "machine_archive_delete"
	ActionSystemPkgInfo        = "system_pkg_info"
	ActionSystemPkgPreflight   = "system_pkg_preflight"
	ActionSystemPkgInstall     = "system_pkg_install"
	ActionSystemPkgOutput      = "system_pkg_output"
	ActionSystemPkgCancel      = "system_pkg_cancel"
	ActionResourceTuneGet      = "resource_tune_get"
	ActionResourceTuneSet      = "resource_tune_set"
	// agent 自升级：下发新二进制，换血后自动重启
	ActionAgentUpdate = "agent_update"
	// 导出该节点全部服务定义
	ActionExportSpecs = "export_specs"
	// agent 自身日志
	ActionAgentLog      = "agent_log"
	ActionAgentLogClear = "agent_log_clear"
	// 数据库连接管理（redis/mysql/oracle）
	ActionDBList   = "db_list"
	ActionDBSet    = "db_set"
	ActionDBRename = "db_rename"
	ActionDBRemove = "db_remove"
	ActionDBPing   = "db_ping"
	ActionDBQuery  = "db_query"
	ActionDBBatch  = "db_batch"
	ActionDBData   = "db_data"
	// Agent TCP relay, used by the controller to reach another Agent through this one.
	ActionRelayOpen  = "relay_open"
	ActionRelayRead  = "relay_read"
	ActionRelayWrite = "relay_write"
	ActionRelayClose = "relay_close"
)

type RelayPayload struct {
	ID      string `json:"id"`
	Address string `json:"address,omitempty"`
	Service string `json:"service,omitempty"`
	Data    []byte `json:"data,omitempty"`
	Max     int    `json:"max,omitempty"`
	WaitMS  int    `json:"wait_ms,omitempty"`
	// Seq orders pipelined reads and writes (1, 2, ...) on Agents that report
	// RelayPipeline; zero keeps the legacy one-request-at-a-time behaviour.
	Seq uint64 `json:"seq,omitempty"`
}

// RelayPipelineChunk is the per-request data limit for sequenced relay traffic.
const RelayPipelineChunk = 256 * 1024

type RelayReadResult struct {
	Data []byte `json:"data,omitempty"`
	EOF  bool   `json:"eof,omitempty"`
}

// SystemTimePayload carries the administrator browser's own UTC clock and
// IANA time zone. The controller never substitutes its local clock.
type SystemTimePayload struct {
	ClientUTCMS       int64  `json:"client_utc_ms"`
	TimeZone          string `json:"time_zone"`
	EstimatedOneWayMS int64  `json:"estimated_one_way_ms,omitempty"`
}

type TerminalExecPayload struct {
	Command        string `json:"command"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
}

type TerminalExecResult struct {
	Output     string `json:"output"`
	ExitCode   int    `json:"exit_code"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

type TerminalStartResult struct {
	ID string `json:"id"`
}

// TerminalReadPayload asks for output from Offset on, waiting up to WaitMS.
type TerminalReadPayload struct {
	ID     string `json:"id"`
	Offset int64  `json:"offset"`
	WaitMS int    `json:"wait_ms,omitempty"`
}

// TerminalReadResult: the fields after Offset are final once Done is set.
// Skipped reports that older output was dropped before it was read.
type TerminalReadResult struct {
	Output     string `json:"output"`
	Offset     int64  `json:"offset"`
	Skipped    bool   `json:"skipped,omitempty"`
	Done       bool   `json:"done,omitempty"`
	ExitCode   int    `json:"exit_code"`
	TimedOut   bool   `json:"timed_out,omitempty"`
	Stopped    bool   `json:"stopped,omitempty"`
	Lost       bool   `json:"lost,omitempty"` // the Agent does not know the command (any more)
	DurationMS int64  `json:"duration_ms"`
}

type TerminalStopPayload struct {
	ID string `json:"id"`
}

// NormalizeTerminalStart checks a command whose output is read while it runs;
// it may take much longer than one that answers once at the end.
func NormalizeTerminalStart(p TerminalExecPayload) (TerminalExecPayload, error) {
	timeout := p.TimeoutSeconds
	if timeout == 0 {
		timeout = 600
	}
	if timeout < 1 || timeout > 3600 {
		return TerminalExecPayload{}, fmt.Errorf("命令最长运行须在 1–3600 秒之间")
	}
	p.TimeoutSeconds = 1
	p, err := NormalizeTerminalExec(p)
	p.TimeoutSeconds = timeout
	return p, err
}

func NormalizeTerminalExec(p TerminalExecPayload) (TerminalExecPayload, error) {
	if strings.TrimSpace(p.Command) == "" || len(p.Command) > 4096 || !utf8.ValidString(p.Command) || strings.ContainsRune(p.Command, 0) {
		return TerminalExecPayload{}, fmt.Errorf("命令不能为空，且最多 4096 字节")
	}
	if p.TimeoutSeconds == 0 {
		p.TimeoutSeconds = 30
	}
	if p.TimeoutSeconds < 1 || p.TimeoutSeconds > 120 {
		return TerminalExecPayload{}, fmt.Errorf("命令超时须在 1–120 秒之间")
	}
	return p, nil
}

// DBConn 数据库连接定义
type DBConn struct {
	Name     string `json:"name" yaml:"name"`
	Type     string `json:"type" yaml:"type"` // see NodeInfo.DBTypes
	Host     string `json:"host" yaml:"host"`
	Port     int    `json:"port" yaml:"port"`
	User     string `json:"user,omitempty" yaml:"user,omitempty"`
	Password string `json:"password,omitempty" yaml:"password,omitempty"`
	// DBName redis=库号(0)；mysql/mariadb/postgresql/sqlserver/mongodb=数据库；oracle=service name 或 SID；dm=登录后的默认 Schema；sqlite=本机数据库文件绝对路径；cache=Namespace
	DBName string `json:"db_name,omitempty" yaml:"db_name,omitempty"`
	// PasswordSet 仅用于 set 请求：true=按 Password 字段设置（空=清空）；false 且空=保留原密码。不持久化
	PasswordSet bool   `json:"password_set,omitempty" yaml:"-"`
	Revision    string `json:"revision,omitempty" yaml:"-"`
	CreateOnly  bool   `json:"create_only,omitempty" yaml:"-"`
}

type DBRenamePayload struct {
	OldName string `json:"old_name"`
	Conn    DBConn `json:"conn"`
}

type DBDataFilter struct {
	Column string `json:"column"`
	Op     string `json:"op"`
	Value  string `json:"value,omitempty"`
}

// DBDataPayload describes structured database operations. Values are strings
// or explicit NULLs, keeping large integers out of JavaScript number conversion.
type DBDataPayload struct {
	Name         string             `json:"name"`
	Op           string             `json:"op"`
	Expected     string             `json:"expected,omitempty"`
	Table        string             `json:"table,omitempty"`
	Limit        int                `json:"limit,omitempty"`
	Offset       int                `json:"offset,omitempty"`
	FilterColumn string             `json:"filter_column,omitempty"`
	FilterOp     string             `json:"filter_op,omitempty"`
	FilterValue  string             `json:"filter_value,omitempty"`
	Filters      []DBDataFilter     `json:"filters,omitempty"`
	SortColumn   string             `json:"sort_column,omitempty"`
	SortDesc     bool               `json:"sort_desc,omitempty"`
	Values       map[string]*string `json:"values,omitempty"`
	RowToken     string             `json:"row_token,omitempty"`
	Key          string             `json:"key"`
	Pattern      string             `json:"pattern,omitempty"`
	Cursor       string             `json:"cursor,omitempty"`
	Value        string             `json:"value"`
	KeyType      string             `json:"key_type,omitempty"`
	Entries      []DBRedisEntry     `json:"entries,omitempty"`
	TTL          *int64             `json:"ttl,omitempty"`
}

type DBRedisEntry struct {
	Field string `json:"field"`
	Value string `json:"value"`
	Score string `json:"score,omitempty"`
}

type DBQueryPayload struct {
	Name     string `json:"name"`
	Expected string `json:"expected,omitempty"`
	// Query mysql/oracle=SQL；redis=命令行（空格分隔）
	Query string `json:"query"`
}

type DBNamePayload struct {
	Name     string `json:"name"`
	Expected string `json:"expected,omitempty"`
}

type NodeInfo struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	OS           string `json:"os"`
	Arch         string `json:"arch"`
	Version      string `json:"version"`
	DataDir      string `json:"data_dir"`
	IP           string `json:"ip,omitempty"`
	ControlFiles bool   `json:"control_files,omitempty"`
	// TransferPause: the Agent waits, for as long as it takes, when a file chunk
	// is answered with FileChunk.Paused.
	TransferPause          bool `json:"transfer_pause,omitempty"`
	PreserveUpgrade        bool `json:"preserve_upgrade,omitempty"`
	AgentCompressedUpgrade bool `json:"agent_compressed_upgrade,omitempty"`
	ExistingServices       bool `json:"existing_services,omitempty"`
	ManagedProcesses       bool `json:"managed_processes,omitempty"`
	StartDependencies      bool `json:"start_dependencies,omitempty"`
	WebBackups             bool `json:"web_backups,omitempty"`
	WebDirectorySync       bool `json:"web_directory_sync,omitempty"`
	WebDirNotes            bool `json:"web_dir_notes,omitempty"`
	WebRollback            bool `json:"web_rollback,omitempty"`
	BackupDelete           bool `json:"backup_delete,omitempty"`
	BackupNotes            bool `json:"backup_notes,omitempty"`
	DBData                 bool `json:"db_data,omitempty"`
	DBDataV2               bool `json:"db_data_v2,omitempty"`
	// DBTypes lists the database types connections may use; Agents that do not
	// send it know redis, mysql, oracle and dm.
	DBTypes         []string `json:"db_types,omitempty"`
	SQLBatch        bool     `json:"sql_batch,omitempty"`
	MachineReboot   bool     `json:"machine_reboot,omitempty"`
	RebootControl   bool     `json:"reboot_control,omitempty"`
	FileManage      bool     `json:"file_manage,omitempty"`
	FileDownload    bool     `json:"file_download,omitempty"`
	FrontendOnly    bool     `json:"frontend_only,omitempty"`
	NginxDirManage  bool     `json:"nginx_dir_manage,omitempty"`
	NginxFileRename bool     `json:"nginx_file_rename,omitempty"`
	// NginxInstall: the Agent installs nginx or Crest from a package into a
	// directory (PutFilePayload.Dest "install") and sets the paths itself.
	NginxInstall bool `json:"nginx_install,omitempty"`
	// ProxyAutoRestart: the Agent can start the reverse proxy again when it
	// ended without being stopped (auto_restart in its settings).
	ProxyAutoRestart bool `json:"proxy_auto_restart,omitempty"`
	CrestDiscovery   bool `json:"crest_discovery,omitempty"`
	LatencyProbe     bool `json:"latency_probe,omitempty"`
	JarPreflight     bool `json:"jar_preflight,omitempty"`
	SafeDeploy       bool `json:"safe_deploy,omitempty"`
	NacosInstall     bool `json:"nacos_install,omitempty"`
	// TomcatInstall: the Agent deploys an official Tomcat package (zip or tar.gz).
	TomcatInstall        bool `json:"tomcat_install,omitempty"`
	NacosManage          bool `json:"nacos_manage,omitempty"`
	BinaryServiceInstall bool `json:"binary_service_install,omitempty"`
	BinaryPackages       bool `json:"binary_packages,omitempty"`
	NacosMode            bool `json:"nacos_mode,omitempty"`
	NacosDatabase        bool `json:"nacos_database,omitempty"`
	RemoveFiles          bool `json:"remove_files,omitempty"`
	DiskMount            bool `json:"disk_mount,omitempty"`
	SystemPackages       bool `json:"system_packages,omitempty"`
	ServiceConsole       bool `json:"service_console,omitempty"`
	CrestConsole         bool `json:"crest_console,omitempty"`
	JdkCertImport        bool `json:"jdk_cert_import,omitempty"`
	JdkRegister          bool `json:"jdk_register,omitempty"`
	MachineEnv           bool `json:"machine_env,omitempty"`
	SystemTime           bool `json:"system_time,omitempty"`
	TerminalExec         bool `json:"terminal_exec,omitempty"`
	TerminalStream       bool `json:"terminal_stream,omitempty"`
	Containers           bool `json:"containers,omitempty"`
	MachineFiles         bool `json:"machine_files,omitempty"`
	MachineFileAdvanced  bool `json:"machine_file_advanced,omitempty"`
	MachineFileMkdir     bool `json:"machine_file_mkdir,omitempty"`
	MachineWebProxy      bool `json:"machine_web_proxy,omitempty"`
	RelayPipeline        bool `json:"relay_pipeline,omitempty"`
	EncryptedControl     bool `json:"encrypted_control,omitempty"`
	ResourceTune         bool `json:"resource_tune,omitempty"`
	// ServiceUpdateTimes: service statuses carry backend_updated_at,
	// frontend_updated_at and web_updated_at (Unix milliseconds).
	ServiceUpdateTimes bool `json:"service_update_times,omitempty"`
}

type Message struct {
	Type string `json:"type"`

	// register / status
	Node     *NodeInfo       `json:"node,omitempty"`
	Services json.RawMessage `json:"services,omitempty"`

	// req / resp
	ID      string          `json:"id,omitempty"`
	Action  string          `json:"action,omitempty"`
	Name    string          `json:"name,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	OK      bool            `json:"ok,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
	Error   string          `json:"error,omitempty"`
	Proof   string          `json:"proof,omitempty"`
}

type LogsPayload struct {
	Lines int `json:"lines"`
	// Prev 读取上一轮转档（<name>.log.1）
	Prev bool `json:"prev,omitempty"`
	// Encoding 日志文件编码：空/utf-8 原样返回；gbk 按 GB18030 转成 UTF-8；auto 逐行识别
	Encoding string `json:"encoding,omitempty"`
	// File 查看服务目录下指定日志文件（相对 jar 目录，可含子目录）；设置时忽略 Prev
	File string `json:"file,omitempty"`
}

// UpdateJarPayload server 通知 agent 拉取新 jar 并替换
type UpdateJarPayload struct {
	// FileID server 上的临时文件 ID，agent 通过 GET /api/files/{id} 拉取
	FileID  string `json:"file_id"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	Restart bool   `json:"restart"`
	// SkipHealthWait acknowledges the restart request without waiting for the
	// new process or health check. An absent field retains older behavior.
	SkipHealthWait bool   `json:"skip_health_wait,omitempty"`
	Note           string `json:"note,omitempty"`
	// DownloadBaseURL 可选；正向连接时由控制端提供 HTTP(S) 文件下载基址。
	DownloadBaseURL string `json:"download_base_url,omitempty"`
	TransferID      string `json:"transfer_id,omitempty"`
}

// PutFilePayload 向目标机器推送任意文件（配置文件等）
type PutFilePayload struct {
	FileID string `json:"file_id"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Format string `json:"format,omitempty"` // Agent upgrade only: zip | tgz; empty=raw executable
	// Path 目标路径；相对路径则放到该服务 jar 所在目录（或 workdir）下
	Path    string `json:"path"`
	Replace bool   `json:"replace,omitempty"`
	// Dest 反向代理上传专用："" = 配置目录；"bin" = 程序所在目录
	Dest string `json:"dest,omitempty"`
	// Scope 服务文件操作范围："" = jar 目录；"web" = 前端目录
	Scope string `json:"scope,omitempty"`
	// WebBackupID reuses one verified pre-update snapshot across a multi-file web upload.
	WebBackupID string `json:"web_backup_id,omitempty"`
	Note        string `json:"note,omitempty"`
	// Extract 上传的是 zip 包：解压到目标目录（Path 为子目录，可为空）
	Extract bool `json:"extract,omitempty"`
	// StripTop drops the one folder every entry of the zip sits in, as the
	// official nginx zip has (nginx-1.26.2/…).
	StripTop bool `json:"strip_top,omitempty"`
	// ProxyType and Overwrite are for Dest "install": Path is then the
	// absolute install directory, and a directory that already has files is
	// written into only with Overwrite.
	ProxyType string `json:"proxy_type,omitempty"`
	Overwrite bool   `json:"overwrite,omitempty"`
	// AutoRestart, for Dest "install", is saved in the proxy's settings.
	AutoRestart bool `json:"auto_restart,omitempty"`
	// SyncDirectory replaces one backed-up web root with the uploaded ZIP tree.
	SyncDirectory   bool   `json:"sync_directory,omitempty"`
	DownloadBaseURL string `json:"download_base_url,omitempty"`
	TransferID      string `json:"transfer_id,omitempty"`
}

type RollbackPayload struct {
	// File 备份文件名（list_backups 返回）；留空取最新一份
	File string `json:"file"`
	Note string `json:"note,omitempty"`
}

type BackupNotePayload struct {
	File         string `json:"file"`
	Scope        string `json:"scope,omitempty"`
	ExpectedPath string `json:"expected_path,omitempty"`
	Note         string `json:"note"`
}

// DeleteBackupPayload identifies a single managed archive, never an arbitrary path.
type DeleteBackupPayload struct {
	File         string `json:"file"`
	Scope        string `json:"scope,omitempty"`
	ExpectedPath string `json:"expected_path,omitempty"`
}

// WebRollbackPayload selects one managed ZIP in the service's configured web root.
type WebRollbackPayload struct {
	Scope        string `json:"scope"`
	File         string `json:"file"`
	ExpectedPath string `json:"expected_path,omitempty"`
	Note         string `json:"note,omitempty"`
}

// NginxExecPayload op: test(-t) | reload(-s reload) | version(-v)
type NginxExecPayload struct {
	Op string `json:"op"`
}

type FilePathPayload struct {
	Path string `json:"path"`
	Note string `json:"note,omitempty"`
	// Scope ""=jar 目录；"web:N"=服务的第 N 个前端目录
	Scope  string `json:"scope,omitempty"`
	Tree   bool   `json:"tree,omitempty"`
	Offset int    `json:"offset,omitempty"`
}

// MachineFilePayload operates on an absolute path on the target machine.
type MachineFilePayload struct {
	Op          string `json:"op"`
	Path        string `json:"path"`
	NewName     string `json:"new_name,omitempty"`
	Destination string `json:"destination,omitempty"`
	ConfirmPath string `json:"confirm_path,omitempty"`
	Content     string `json:"content,omitempty"`
	Offset      int    `json:"offset,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

const MaxFileDownloadChunk = 256 << 10

type FileChunkPayload struct {
	Path     string `json:"path"`
	Scope    string `json:"scope,omitempty"`
	Offset   int64  `json:"offset"`
	Limit    int    `json:"limit"`
	Revision string `json:"revision,omitempty"`
}

type FileChunkResult struct {
	Data     []byte `json:"data"`
	Size     int64  `json:"size"`
	Revision string `json:"revision"`
}

// RenameDirPayload 整体重命名服务的某个前端目录（发版备份用）
type RenameDirPayload struct {
	Scope   string `json:"scope"`
	NewName string `json:"new_name"`
}

type RenameFilePayload struct {
	Path    string `json:"path"`
	NewName string `json:"new_name"`
	Scope   string `json:"scope,omitempty"`
}

type MoveFilePayload struct {
	Path        string `json:"path"`
	Destination string `json:"destination"`
}

type WriteFilePayload struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Scope   string `json:"scope,omitempty"`
}

type JdkInstallPayload struct {
	FileID string `json:"file_id"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	// Name 安装名称（jdk/<name>/ 目录名）；已存在则整体替换
	Name string `json:"name"`
	// Format 压缩格式：zip | tgz
	Format          string `json:"format"`
	DownloadBaseURL string `json:"download_base_url,omitempty"`
	TransferID      string `json:"transfer_id,omitempty"`
}

type JdkCertImportPayload struct {
	FileID          string `json:"file_id"`
	SHA256          string `json:"sha256"`
	Size            int64  `json:"size"`
	Name            string `json:"name"`
	Alias           string `json:"alias"`
	StorePassword   string `json:"store_password"`
	DownloadBaseURL string `json:"download_base_url,omitempty"`
	TransferID      string `json:"transfer_id,omitempty"`
}

type NacosInstallPayload struct {
	FileID         string `json:"file_id"`
	SHA256         string `json:"sha256"`
	Size           int64  `json:"size"`
	Name           string `json:"name"`
	Major          int    `json:"major"`
	Format         string `json:"format"`
	JavaHome       string `json:"java_home,omitempty"`
	Port           int    `json:"port"`
	MemoryMB       int    `json:"memory_mb"`
	AutoStart      bool   `json:"auto_start"`
	Start          bool   `json:"start"`
	AuthConfigured bool   `json:"auth_configured,omitempty"`
	AuthEnabled    bool   `json:"auth_enabled,omitempty"`
	TokenSecret    string `json:"token_secret,omitempty"`
	IdentityKey    string `json:"identity_key,omitempty"`
	IdentityValue  string `json:"identity_value,omitempty"`
	// Mode is written as the default MODE of the startup scripts; empty keeps
	// the package's own default ("cluster" in official packages).
	Mode string `json:"mode,omitempty"`
	// DB is the external datasource; nil keeps the package's configuration.
	DB *NacosDatabase `json:"db,omitempty"`
	// Members become conf/cluster.conf.
	Members         []string `json:"members,omitempty"`
	DownloadBaseURL string   `json:"download_base_url,omitempty"`
	TransferID      string   `json:"transfer_id,omitempty"`
}

// TomcatInstallPayload deploys an official Apache Tomcat package into
// apps/<name>/tomcat and registers "catalina run" as a supervised service.
type TomcatInstallPayload struct {
	FileID   string `json:"file_id"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	Name     string `json:"name"`
	Format   string `json:"format"` // zip | tgz
	JavaHome string `json:"java_home,omitempty"`
	Port     int    `json:"port"`
	// JvmOpts becomes CATALINA_OPTS.
	JvmOpts string `json:"jvm_opts,omitempty"`
	// RemoveSamples removes the docs, examples, host-manager and manager
	// web applications the package ships.
	RemoveSamples   bool   `json:"remove_samples,omitempty"`
	AutoStart       bool   `json:"auto_start"`
	Start           bool   `json:"start"`
	DownloadBaseURL string `json:"download_base_url,omitempty"`
	TransferID      string `json:"transfer_id,omitempty"`
}

// NacosDatabase is the datasource of a Nacos service. An empty Type stands for
// the embedded database; the others are mysql, postgresql, oracle, sqlserver, dm.
type NacosDatabase struct {
	Type string `json:"type"`
	Host string `json:"host,omitempty"`
	Port int    `json:"port,omitempty"`
	Name string `json:"name,omitempty"` // database, Oracle service name or DM schema
	User string `json:"user,omitempty"`
	// Password is only sent to the Agent; KeepPassword reuses the stored one.
	Password     string `json:"password,omitempty"`
	KeepPassword bool   `json:"keep_password,omitempty"`
	// URL is a complete JDBC URL replacing Host, Port and Name.
	URL string `json:"url,omitempty"`
}

// NacosDatabasePayload: Op is get, test, set or init (create the tables).
// Without a service name only test is possible.
type NacosDatabasePayload struct {
	Op string        `json:"op"`
	DB NacosDatabase `json:"db"`
	// Revision is the configuration the change is based on.
	Revision string `json:"revision,omitempty"`
	// Force saves although a driver or plugin was not found.
	Force bool `json:"force,omitempty"`
}

// NacosDatabaseInfo answers get and set.
type NacosDatabaseInfo struct {
	DB          NacosDatabase `json:"db"`
	PasswordSet bool          `json:"password_set"`
	Mode        string        `json:"mode,omitempty"`
	Revision    string        `json:"revision"`
	// ReadOnly explains why the form cannot represent the configuration.
	ReadOnly string   `json:"read_only,omitempty"`
	Missing  []string `json:"missing,omitempty"`
}

// NacosDatabaseTest answers test and init. Tables is ready, none or partial.
type NacosDatabaseTest struct {
	OK        bool     `json:"ok"`
	Error     string   `json:"error,omitempty"`
	Version   string   `json:"version,omitempty"`
	LatencyMs int64    `json:"latency_ms,omitempty"`
	Tables    string   `json:"tables,omitempty"`
	Script    string   `json:"script,omitempty"`
	Created   int      `json:"created,omitempty"`
	Missing   []string `json:"missing,omitempty"`
}

// DiskVolume is a disk, partition or mapped device of a Linux machine.
type DiskVolume struct {
	Name       string `json:"name"`
	Device     string `json:"device"`
	Parent     string `json:"parent,omitempty"`
	Type       string `json:"type"`
	Size       uint64 `json:"size"`
	Model      string `json:"model,omitempty"`
	FSType     string `json:"fstype,omitempty"`
	Label      string `json:"label,omitempty"`
	UUID       string `json:"uuid,omitempty"`
	MountPoint string `json:"mount_point,omitempty"`
	Used       uint64 `json:"used,omitempty"`
	Available  uint64 `json:"available,omitempty"`
	// Persistent: an fstab entry mounts it at boot, at ConfiguredPoint.
	Persistent      bool   `json:"persistent,omitempty"`
	ConfiguredPoint string `json:"configured_point,omitempty"`
	// Action the Agent offers: "mount", "format" (blank device), "persist"
	// (mounted, no fstab entry) or none. Kept unchanged so older Servers never
	// mistake a mounted volume for an unmounted one.
	Action string `json:"action,omitempty"`
	// Actions lists operations newer Agents support on a mounted data volume:
	// "remount", "unmount", "reformat", and (when unpersisted) "persist".
	Actions       []string `json:"actions,omitempty"`
	MountReadOnly bool     `json:"mount_read_only,omitempty"`
	Blocked       string   `json:"blocked,omitempty"`
}

type DiskListResult struct {
	Supported   bool         `json:"supported"`
	Reason      string       `json:"reason,omitempty"`
	Volumes     []DiskVolume `json:"volumes"`
	Filesystems []string     `json:"filesystems,omitempty"`
	Suggested   []string     `json:"suggested,omitempty"`
}

type DiskDirsPayload struct {
	Path string `json:"path"`
}

type DiskDir struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Usable  bool   `json:"usable,omitempty"`
	Mounted bool   `json:"mounted,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

type DiskDirsResult struct {
	Path      string    `json:"path"`
	Usable    bool      `json:"usable,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	Dirs      []DiskDir `json:"dirs"`
	Truncated bool      `json:"truncated,omitempty"`
}

// DiskMountPayload repeats Size and UUID from the list, so that a volume that
// changed in between is refused.
type DiskMountPayload struct {
	Device     string `json:"device"`
	Size       uint64 `json:"size"`
	UUID       string `json:"uuid,omitempty"`
	Action     string `json:"action"`
	MountPoint string `json:"mount_point,omitempty"`
	FSType     string `json:"fstype,omitempty"`
	// Confirm is the device name typed by the operator, required to format.
	Confirm    string `json:"confirm,omitempty"`
	Persistent bool   `json:"persistent,omitempty"`
}

type DiskMountResult struct {
	Device        string `json:"device"`
	MountPoint    string `json:"mount_point"`
	PreviousPoint string `json:"previous_point,omitempty"`
	FSType        string `json:"fstype"`
	UUID          string `json:"uuid"`
	Formatted     bool   `json:"formatted,omitempty"`
	Unmounted     bool   `json:"unmounted,omitempty"`
	Persistent    bool   `json:"persistent,omitempty"`
	Warning       string `json:"warning,omitempty"`
}

// RemoveItem is something on disk that belongs to a service.
type RemoveItem struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Path  string `json:"path"`
	Files int    `json:"files,omitempty"`
	Bytes int64  `json:"bytes,omitempty"`
	// Partial marks Files and Bytes as lower bounds of a large tree.
	Partial bool `json:"partial,omitempty"`
	// Data marks items holding the service's data, which are never preselected.
	Data bool `json:"data,omitempty"`
	// Blocked explains why the Agent will not delete it.
	Blocked string `json:"blocked,omitempty"`
}

type RemovePlan struct {
	Items []RemoveItem `json:"items"`
	// Revision identifies the listed paths; a removal must quote it.
	Revision string `json:"revision"`
}

// RemovePayload selects plan items to delete with the service. Empty Items
// removes only the definition, as Agents without RemoveFiles always do.
type RemovePayload struct {
	Items    []string `json:"items,omitempty"`
	Revision string   `json:"revision,omitempty"`
}

type NacosManagePayload struct {
	Op            string `json:"op"`
	Major         int    `json:"major"`
	Port          int    `json:"port"`
	Username      string `json:"username"`
	Password      string `json:"password"`
	NewPassword   string `json:"new_password,omitempty"`
	NamespaceID   string `json:"namespace_id,omitempty"`
	NamespaceName string `json:"namespace_name,omitempty"`
	NamespaceDesc string `json:"namespace_desc,omitempty"`
	Group         string `json:"group,omitempty"`
	DataID        string `json:"data_id,omitempty"`
	Content       string `json:"content,omitempty"`
	ConfigType    string `json:"config_type,omitempty"`
	ExpectedMD5   string `json:"expected_md5,omitempty"`
	PageNo        int    `json:"page_no,omitempty"`
	PageSize      int    `json:"page_size,omitempty"`
}

type BinaryServiceInstallPayload struct {
	FileID          string `json:"file_id"`
	SHA256          string `json:"sha256"`
	Size            int64  `json:"size"`
	Name            string `json:"name"`
	Kind            string `json:"kind"` // redis | cdm | minio | rustfs
	Bind            string `json:"bind"`
	Port            int    `json:"port"`
	ConsolePort     int    `json:"console_port,omitempty"`
	DataDir         string `json:"data_dir,omitempty"`
	Username        string `json:"username,omitempty"`
	Password        string `json:"password,omitempty"`
	License         []byte `json:"license,omitempty"` // cdm only: cdm_server.key
	AutoStart       bool   `json:"auto_start"`
	Start           bool   `json:"start"`
	DownloadBaseURL string `json:"download_base_url,omitempty"`
	TransferID      string `json:"transfer_id,omitempty"`
}

// ContainerSource says where the image of a container service comes from.
type ContainerSource struct {
	// Type: upload (an archive sent along), path (an archive on the machine),
	// local (an image already there) or pull (from a registry).
	Type            string `json:"type"`
	FileID          string `json:"file_id,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	Size            int64  `json:"size,omitempty"`
	DownloadBaseURL string `json:"download_base_url,omitempty"`
	TransferID      string `json:"transfer_id,omitempty"`
	Path            string `json:"path,omitempty"`
	// Username and Password sign in to the registry once; they are not kept.
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
}

type ContainerDeployPayload struct {
	ContainerSource
	Spec    spec.ServiceSpec `json:"spec"`
	Start   bool             `json:"start"`
	Replace bool             `json:"replace,omitempty"` // a container left by a removed service
}

// ContainerUpdatePayload changes the image: a new one, or with HistoryID one
// that ran before.
type ContainerUpdatePayload struct {
	ContainerSource
	Image     string `json:"image,omitempty"`
	HistoryID string `json:"history_id,omitempty"`
}

type ContainerInfoPayload struct {
	Image string `json:"image,omitempty"` // describe this one
}

type ContainerInfo struct {
	Available  bool                  `json:"available"`
	Reason     string                `json:"reason,omitempty"`
	Runtime    string                `json:"runtime,omitempty"`
	Version    string                `json:"version,omitempty"`
	OS         string                `json:"os,omitempty"`
	Arch       string                `json:"arch,omitempty"`
	Images     []ContainerImageInfo  `json:"images"`
	Networks   []string              `json:"networks"`
	Containers []ContainerSummary    `json:"containers"`
	Detail     *ContainerImageDetail `json:"detail,omitempty"`
}

type ContainerImageInfo struct {
	Image   string `json:"image,omitempty"`
	ImageID string `json:"image_id"`
	Size    string `json:"size,omitempty"`
}

type ContainerImageDetail struct {
	Image   string   `json:"image"`
	ImageID string   `json:"image_id"`
	Size    int64    `json:"size,omitempty"`
	Arch    string   `json:"arch,omitempty"`
	Ports   []string `json:"ports"`
	Volumes []string `json:"volumes"`
}

type ContainerSummary struct {
	Name   string `json:"name"`
	Orphan bool   `json:"orphan,omitempty"` // left when its service was removed
}

type JdkNamePayload struct {
	Name string `json:"name"`
}

type JdkRegisterPayload struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type JdkInfo struct {
	Name          string        `json:"name"`
	Path          string        `json:"path"`
	HasJava       bool          `json:"has_java"`
	External      bool          `json:"external,omitempty"`
	ModTime       string        `json:"mod_time"`
	ImportedCerts []JdkCertInfo `json:"imported_certs,omitempty"`
	CertError     string        `json:"cert_error,omitempty"`
}

type JdkCertInfo struct {
	Alias      string `json:"alias"`
	Subject    string `json:"subject"`
	Issuer     string `json:"issuer"`
	SHA256     string `json:"sha256"`
	NotBefore  string `json:"not_before"`
	NotAfter   string `json:"not_after"`
	ImportedAt string `json:"imported_at"`
}

type FileInfo struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	ModTime   string `json:"mod_time"`
	IsDir     bool   `json:"is_dir,omitempty"`
	IsLink    bool   `json:"is_link,omitempty"`
	IsRegular bool   `json:"is_regular,omitempty"`
	// Editable 文本文件且 ≤1MB
	Editable bool `json:"editable"`
}

type BackupInfo struct {
	File    string `json:"file"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time"`
	Note    string `json:"note,omitempty"`
}

type SystemPkgPreflightPayload struct {
	Filename        string `json:"filename"`
	Size            int64  `json:"size"`
	FileID          string `json:"file_id,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	DownloadBaseURL string `json:"download_base_url,omitempty"`
	TransferID      string `json:"transfer_id,omitempty"`
}

type SystemPkgInstallPayload struct {
	BatchID string `json:"batch_id"`
}

type SystemPkgCancelPayload struct {
	BatchID string `json:"batch_id,omitempty"`
}

type SystemPkgOutputPayload struct {
	BatchID string `json:"batch_id"`
	Offset  int64  `json:"offset"`
	WaitMS  int    `json:"wait_ms,omitempty"`
}

type SystemPkgItem struct {
	Name           string `json:"name"`
	Version        string `json:"version"`
	Arch           string `json:"arch,omitempty"`
	CurrentVersion string `json:"current_version,omitempty"`
	File           string `json:"file,omitempty"`
	Core           bool   `json:"core,omitempty"`
}

type SystemPkgBatchView struct {
	BatchID         string          `json:"batch_id"`
	State           string          `json:"state"` // "preflight_ready" | "installing" | "succeeded" | "failed"
	ArchiveName     string          `json:"archive_name,omitempty"`
	Format          string          `json:"format,omitempty"` // "rpm" | "deb"
	Tool            string          `json:"tool,omitempty"`   // "dnf" | "yum" | "rpm" | "apt-get" | "dpkg"
	TotalPackages   int             `json:"total_packages"`
	NewPackages     []SystemPkgItem `json:"new_packages,omitempty"`
	UpgradePackages []SystemPkgItem `json:"upgrade_packages,omitempty"`
	CoreWarnings    []string        `json:"core_warnings,omitempty"`
	PreflightOutput string          `json:"preflight_output,omitempty"`
	ChangedPackages []SystemPkgItem `json:"changed_packages,omitempty"`
	Executables     []string        `json:"executables,omitempty"`
	Error           string          `json:"error,omitempty"`
	StartedAt       string          `json:"started_at,omitempty"`
	FinishedAt      string          `json:"finished_at,omitempty"`
	ExpiresAt       string          `json:"expires_at,omitempty"`
	OutputOffset    int64           `json:"output_offset,omitempty"`
}

type SystemPkgInfoResult struct {
	Supported     bool                `json:"supported"`
	Reason        string              `json:"reason,omitempty"`
	OS            string              `json:"os"`
	Arch          string              `json:"arch"`
	MachineArch   string              `json:"machine_arch,omitempty"` // 如 x86_64 / aarch64
	OSName        string              `json:"os_name,omitempty"`
	OSVersion     string              `json:"os_version,omitempty"`
	KernelVersion string              `json:"kernel_version,omitempty"`
	PackageFamily string              `json:"package_family,omitempty"` // "rpm" | "deb"
	Managers      []string            `json:"managers,omitempty"`
	Batch         *SystemPkgBatchView `json:"batch,omitempty"`
}

type SystemPkgOutputResult struct {
	BatchID   string              `json:"batch_id"`
	State     string              `json:"state"`
	Data      string              `json:"data"`
	Offset    int64               `json:"offset"`
	Truncated bool                `json:"truncated,omitempty"`
	Done      bool                `json:"done"`
	ExitCode  int                 `json:"exit_code"`
	Error     string              `json:"error,omitempty"`
	Batch     *SystemPkgBatchView `json:"batch,omitempty"`
}
