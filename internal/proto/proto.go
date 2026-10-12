// Package proto 定义 Agent 与 Server 之间 WebSocket 消息格式
package proto

import "encoding/json"

const (
	TypeRegister     = "register" // agent -> server，连接后第一条
	TypeStatus       = "status"   // agent -> server，周期性推送服务状态
	TypeReq          = "req"      // server -> agent，远程操作请求
	TypeResp         = "resp"     // agent -> server，操作结果
	TypeFileRequest  = "file_req" // agent -> server，在已有控制连接内按块下载
	TypeFileResponse = "file_resp"
)

// 远程操作（与 agent 本地 API 语义一致）
const (
	ActionList            = "list"
	ActionGet             = "get"
	ActionAdd             = "add" // 严格新建：名称或 jar 路径冲突则拒绝
	ActionUpsert          = "upsert"
	ActionRemove          = "remove"
	ActionStart           = "start"
	ActionStop            = "stop"
	ActionRestart         = "restart"
	ActionInspectExisting = "inspect_existing"
	ActionAddExisting     = "add_existing"
	ActionLogs            = "logs"
	ActionClearLogs       = "clear_logs"
	// 阶段三：jar 分发与回滚
	ActionUpdateJar    = "update_jar"
	ActionBackups      = "list_backups"
	ActionDeleteBackup = "delete_backup"
	ActionRollback     = "rollback"
	ActionPutFile      = "put_file"
	// 配置文件在线编辑
	ActionListFiles  = "list_files"
	ActionReadFile   = "read_file"
	ActionWriteFile  = "write_file"
	ActionDeleteFile = "delete_file"
	ActionRenameFile = "rename_file"
	// 前端目录整体重命名（发版备份用）
	ActionRenameDir  = "web_rename_dir"
	ActionWebBackup  = "web_backup"
	ActionWebBackups = "web_backups"
	// nginx 管理（节点级）
	ActionNginxGet   = "nginx_get"
	ActionNginxSet   = "nginx_set"
	ActionNginxFiles = "nginx_files"
	ActionNginxRead  = "nginx_read"
	ActionNginxWrite = "nginx_write"
	ActionNginxExec  = "nginx_exec"
	// 上传文件到反向代理配置目录
	ActionNginxPutFile    = "nginx_put_file"
	ActionNginxDeleteFile = "nginx_delete_file"
	ActionNginxLogList    = "nginx_log_list"
	ActionNginxLogTail    = "nginx_log_tail"
	ActionNginxLogClear   = "nginx_log_clear"
	// 机器实时信息（CPU/内存/磁盘等）
	ActionSysInfo = "sysinfo"
	// JDK 管理：上传压缩包解压安装 / 列表 / 删除
	ActionJdkList    = "jdk_list"
	ActionJdkInstall = "jdk_install"
	ActionJdkDelete  = "jdk_delete"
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
	ActionDBRemove = "db_remove"
	ActionDBPing   = "db_ping"
	ActionDBQuery  = "db_query"
)

// DBConn 数据库连接定义
type DBConn struct {
	Name     string `json:"name" yaml:"name"`
	Type     string `json:"type" yaml:"type"` // redis | mysql | oracle
	Host     string `json:"host" yaml:"host"`
	Port     int    `json:"port" yaml:"port"`
	User     string `json:"user,omitempty" yaml:"user,omitempty"`
	Password string `json:"password,omitempty" yaml:"password,omitempty"`
	// DBName redis=库号(0)；mysql=schema；oracle=service name 或 SID
	DBName string `json:"db_name,omitempty" yaml:"db_name,omitempty"`
	// PasswordSet 仅用于 set 请求：true=按 Password 字段设置（空=清空）；false 且空=保留原密码。不持久化
	PasswordSet bool `json:"password_set,omitempty" yaml:"-"`
}

type DBQueryPayload struct {
	Name string `json:"name"`
	// Query mysql/oracle=SQL；redis=命令行（空格分隔）
	Query string `json:"query"`
}

type DBNamePayload struct {
	Name string `json:"name"`
}

type NodeInfo struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	OS               string `json:"os"`
	Arch             string `json:"arch"`
	Version          string `json:"version"`
	DataDir          string `json:"data_dir"`
	IP               string `json:"ip,omitempty"`
	ControlFiles     bool   `json:"control_files,omitempty"`
	PreserveUpgrade  bool   `json:"preserve_upgrade,omitempty"`
	ExistingServices bool   `json:"existing_services,omitempty"`
	WebBackups       bool   `json:"web_backups,omitempty"`
	BackupDelete     bool   `json:"backup_delete,omitempty"`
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
	// DownloadBaseURL 可选；正向连接时由控制端提供 HTTP(S) 文件下载基址。
	DownloadBaseURL string `json:"download_base_url,omitempty"`
	TransferID      string `json:"transfer_id,omitempty"`
}

// PutFilePayload 向目标机器推送任意文件（配置文件等）
type PutFilePayload struct {
	FileID string `json:"file_id"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	// Path 目标路径；相对路径则放到该服务 jar 所在目录（或 workdir）下
	Path string `json:"path"`
	// Dest 反向代理上传专用："" = 配置目录；"bin" = 程序所在目录
	Dest string `json:"dest,omitempty"`
	// Scope 服务文件操作范围："" = jar 目录；"web" = 前端目录
	Scope string `json:"scope,omitempty"`
	// WebBackupID reuses one verified pre-update snapshot across a multi-file web upload.
	WebBackupID string `json:"web_backup_id,omitempty"`
	// Extract 上传的是 zip 包：解压到目标目录（Path 为子目录，可为空）
	Extract         bool   `json:"extract,omitempty"`
	DownloadBaseURL string `json:"download_base_url,omitempty"`
	TransferID      string `json:"transfer_id,omitempty"`
}

type RollbackPayload struct {
	// File 备份文件名（list_backups 返回）；留空取最新一份
	File string `json:"file"`
}

// DeleteBackupPayload identifies a single managed archive, never an arbitrary path.
type DeleteBackupPayload struct {
	File         string `json:"file"`
	Scope        string `json:"scope,omitempty"`
	ExpectedPath string `json:"expected_path,omitempty"`
}

// NginxExecPayload op: test(-t) | reload(-s reload) | version(-v)
type NginxExecPayload struct {
	Op string `json:"op"`
}

type FilePathPayload struct {
	Path string `json:"path"`
	// Scope ""=jar 目录；"web:N"=服务的第 N 个前端目录
	Scope  string `json:"scope,omitempty"`
	Tree   bool   `json:"tree,omitempty"`
	Offset int    `json:"offset,omitempty"`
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

type JdkNamePayload struct {
	Name string `json:"name"`
}

type JdkInfo struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	HasJava bool   `json:"has_java"`
	ModTime string `json:"mod_time"`
}

type FileInfo struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time"`
	IsDir   bool   `json:"is_dir,omitempty"`
	IsLink  bool   `json:"is_link,omitempty"`
	// Editable 文本文件且 ≤1MB
	Editable bool `json:"editable"`
}

type BackupInfo struct {
	File    string `json:"file"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time"`
}
