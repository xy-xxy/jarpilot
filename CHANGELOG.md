# JarPilot 变更记录 (CHANGELOG)

> jar 服务部署运维平台。控制端(jarpilot-server)统一管理各机器上的 agent(jarpilot-agent)。
> 面向**完全离线 + Windows 7** 环境:纯 Go、无 cgo、单文件、必须用 **Go 1.20.x** 编译(Go ≥1.21 产物不支持 Win7)。
> 当前发布版本 **0.21.0**。构建 `./build.sh`，离线包 `VERSION=0.21.0 ./package.sh`，测试 `go1.20.14 test ./...` + `./scripts/e2e.sh`。

---

## 交接速览(给第一次接手的同事)

- **两个二进制**:`jarpilot-server`(控制端,Web 面板内嵌) + `jarpilot-agent`(每台目标机器一个,注册为系统服务)。
- **控制通道两种方向**(0.17.0 起):
  - 反向(默认):agent 用 WebSocket 主动连控制端。
  - 正向:控制端按 IP 主动拨号连 agent；0.19.0 增加可选 TLS，无需 Agent 建立 WebSocket 回连。
- **文件分发**:0.19.0 起，正向节点复用现有 TCP 控制会话分块传输，无需 Agent 建立 HTTP 回连；反向节点继续通过 HTTP(S) 拉取。两种模式均校验 SHA-256。
- **数据库/反代连接由 agent 本地发起**:填 `127.0.0.1` 也能连只允许 localhost 的库。
- **升级**:0.21.0 起支持交接协议的 Agent 可保留业务进程/PID升级（单台/批量）；旧 Agent 首次迁移需维护。0.20.0 起主页支持控制端在线升级，保留手动升级方式。
- **红线**:改代码保持 Go 1.20 语言兼容(不用 `slices`/`maps`/1.22 ServeMux 方法路由等);不引 cgo 依赖;三方依赖需能离线拉到本地。依赖已钉死兼容版本(见文末)。

---

## 版本历史

### 0.21.0 — Agent 进程交接、已有服务与日志管理

- Agent 自升级改为保存进程身份、暂停监管变更、由独立 helper 重启 Agent，再由新版核验并接管存活进程；保留原 PID、日志输出及本次交接前的手动运行/停止状态，不会仅按 `auto_start` 重新拉起所有服务。
- 当前 Agent 和目标二进制须支持进程交接协议 1；校验 Go 产品/平台、文件校验值及 `_agent-upgrade-probe`。旧 Agent 的单台和批量升级由控制端明确拒绝，首次迁移到 0.21.0 需安排维护，不承诺首次无停机。普通手动 stop/restart/卸载仍会停止业务。
- Linux systemd 使用并复查 `KillMode=process`，必要时添加专用 drop-in；macOS 仅接受实际加载 `AbandonProcessGroup=true` 的 launchd 服务，旧服务需维护重注册；Windows 拒绝 Job Object 绑定。无法确认子进程安全时拒绝升级，独立 helper 不会停止业务来兜底。
- 新增本机 `run/` 进程身份记录和交接清单，拒绝 PID 复用/记录矛盾导致的误接管或重复启动；每个数据目录使用 `.agent.lock` 只允许运行一个 Agent。运行记录不能作为跨机器迁移资料，故障处理前需核实实际 PID。
- 节点页新增管理员“添加已有服务”：已有 JAR 文件模式只登记、不立即启动；运行进程模式先通过 POST inspect 读取 PID/JAR/参数和身份，再确认接管原进程。保存时复核真实 JAR 与进程身份，拒绝重复 PID、旧能力节点与只读用户。
- 外部进程接管不改 stdout/stderr 或原日志位置，不自动复制完整环境变量；后续重启采用登记配置，需核对 JDK/参数/工作目录并避免原管理器再次拉起。Windows 无法取得工作目录时拒绝相对 `-jar` 接管，绝对 JAR 也需填实际工作目录。
- 增加进程交接、系统服务保护、单实例与已有服务回归测试，以及 `scripts/test-existing-service-ui.js` 浏览器验证。升级返回只表示开始交接；新版启动失败可能暂时失去监管，需检查 `logs/agent-upgrade.log`、业务状态与旧二进制备份。
- 日志抽屉新增管理员“清空日志”：支持服务当前/轮转日志、自定义 `.log/.out/.err` 及轮转、Agent 运行/升级日志、反代所选日志、控制端运行/升级日志；主页增加控制端日志入口。清空整个选中文件，不受显示行数或筛选条件影响，保留文件和已打开句柄供运行进程继续写入。
- 操作记录新增“清空审计记录”，同时清空当前及轮转文件，随后仍记录本次清空动作。所有清空均需管理员 POST 和确认，保留来源校验、审计、路径/类型保护，拒绝符号链接和非普通文件；日志请求绑定原节点与选择，避免切换节点后误清。
- 补充 `scripts/test-agent-preserve-upgrade.py` 真实 JAR/纯正向 Agent 升级验证、`scripts/test-log-clear-ui.js` 浏览器清空回归及 `scripts/test-data-dirs.py --go` 目录规则验证，测试隔离于系统服务。
- 所有平台的新默认数据目录统一为真实可执行文件所在目录下的 `jarpilot-server/` 或 `jarpilot-agent/`；解析符号链接后的程序位置生效，不依赖启动工作目录。Windows 例如 `D:\JarPilot\jarpilot-server.exe` 对应 `D:\JarPilot\jarpilot-server`。
- 保留显式 `--data-dir` 优先于 `JARPILOT_SERVER_HOME` / `JARPILOT_HOME` 环境变量、再优先于程序旁默认目录的规则；CLI 将选中目录转为绝对路径，系统服务安装把该路径写入启动参数。
- Linux/macOS 无扩展名的程序若与默认目录同名，明确报文件/目录冲突，不自动改名或覆盖；首次手动部署应保留发行文件名或使用 `.bin`，也可显式指定其他数据目录。
- Linux 离线安装改为 `/opt/jarpilot/jarpilot-agent.bin`，数据目录 `/opt/jarpilot/jarpilot-agent`，保留 `/usr/local/bin/jarpilot-agent` 符号链接；Windows 程序仍为 `C:\jarpilot\jarpilot-agent.exe`，数据改为 `C:\jarpilot\jarpilot-agent`。可选 JDK 放到各自数据目录的 `jdk/`。
- 离线脚本显式传递数据目录，首次安装遇已有服务、配置或冲突的旧入口时停止提示；不自动迁移旧数据或覆盖旧 JDK。卸载继续只移除系统服务，保留程序和数据。
- README 补充 Windows 程序/数据目录结构和首次服务命令，修正旧系统默认目录及 JDK 示例。旧服务已记录的 `--data-dir` 和在线升级的原数据目录保持不变。

**兼容说明**：本轮数据目录调整与上述能力一并在 0.21.0 发布，不迁移、合并或删除旧目录。管理旧安装的 CLI 命令、或手动启动升级后的旧实例时，应显式传入原 `--data-dir`；否则新的默认规则可能创建另一套配置。需要迁移时先备份，再按目标绝对路径调整服务配置。Agent 保留业务升级不是业务健康保证，也不等同于普通系统服务重启。

### 0.20.0 — 控制端在线升级

- 主页控制端信息区增加管理员专用“升级控制端”入口，浏览器上传同 OS/架构的裸 `jarpilot-server` 二进制，无需控制端联网下载；viewer 不显示入口，也不能访问升级/状态 API。
- 新增 `POST /api/server/upgrade`（multipart 字段 `file`）和 `GET /api/server/upgrade/status`，沿用认证、变更请求来源校验、上传限制与审计；一次只允许一个升级任务。
- 检查 Go BuildInfo 产品路径与平台、`--version`、`_upgrade-probe` 协议 1、大小和 SHA-256；在程序所在目录暂存新二进制，由独立辅助程序停止、替换并重新启动控制端。
- HTTP `202` 仅代表任务受理。面板跟踪本次任务 ID，容忍重启期间断连；新版成功监听 HTTP/TLS 并确认就绪后才报告成功并刷新页面，2 分钟等待超时显示结果未确认。
- 支持正式二进制前台运行、Windows 服务、具备 `systemd-run` 的 Linux systemd 服务、具备 `launchctl` 的 macOS launchd 服务；`go run` 临时程序及不支持的管理方式会被拒绝。前台升级后新版由辅助进程后台启动，原前台命令结束，保持原数据目录。
- 升级记录保存在数据目录 `server-upgrade.json`，日志为 `logs/server-upgrade.log`；旧程序保留为 `<exe>.old-<任务 ID>`。启动失败会尝试恢复旧二进制；程序回滚不承诺撤销数据/配置迁移。
- 控制端重启不会停止 Agent 或其业务进程，节点自动重连；进行中的管理请求和文件传输可能中断。版本更新至 0.20.0，发布仍提供 12 个二进制及 4 个 Agent 离线安装包。

**首次升级**：0.19.0 及更旧控制端需先手动更新到 0.20.0，之后才能使用该入口。在线上传目标必须支持 0.20.0 引入的升级协议，不能在线降级到缺少协议的旧版；上传前备份配置和数据，并保存未提交的页面编辑。

### 0.19.0 — 连接、文件分发与安全加固
- 修复“主动连接节点”输入框被每 5 秒刷新清空的问题；保留输入、焦点、光标与选区，忽略过期异步响应；添加失败保留草稿，成功只清除本次提交内容。新增 `scripts/test-dial-ui.js` 真实 Chrome 自动刷新回归脚本。
- 修复 WebSocket 来源校验引用错误导致的控制端编译失败；各 Hub 独立保存来源白名单，并让 `server.yaml` 的 `allowed_origins` 在启动时生效，保留 Agent token 认证。
- 修复 Redis 连接地址拼接，支持 `::1` 等 IPv6 地址。
- 控制端支持 HTTPS/WSS，Agent 可通过 `tls_ca_file` 信任私有 CA；正向连接增加 `dial_tls`、`dial_tls_ca_file` 和 Agent 的 `control_tls_cert_file` / `control_tls_key_file`，最低 TLS 1.2，验证证书链及目标主机名，不自动退回明文。
- 正向 TCP 的 token 和 JSON 消息读取设置长度上限，拒绝空 token；控制端增加 HTTP 请求头及空闲连接超时。
- 增加浏览器 API 变更请求的来源校验，复用 `allowed_origins`；普通 API 请求体限制为 4 MiB，上传请求限制为 2 GiB，加入响应安全头。
- Agent 本地 API 在配置 token 时要求 `X-JarPilot-Token` 认证，新版 CLI 自动发送；拒绝带浏览器来源头的请求。未配置 token 时只允许回环来源及 `localhost`/回环 Host，保留独立本机 CLI 并限制 DNS rebinding 风险，默认监听仍为 `127.0.0.1:7717`。
- 敏感配置共用权限读写工具：Unix 上加载和保存 `agent.yaml`、服务定义、`dbconns.yaml`、`server.yaml` 时设为 `0600`，修复旧 `0644` 文件仅传写入 mode 仍不收紧的问题。Windows 仍由 ACL 保护。移除控制端日常启动日志中的明文 token，保留显式 `token`/安装命令输出。
- 修复纯正向节点 `server_url` 为空时无法接收上传文件的问题：新增能力协商和任务级文件授权，通过已有正向 TCP 连接按 256 KiB 分块传输，校验总大小和 SHA-256，不需要 Agent → 控制端 HTTP 回连；开启正向 TLS 后文件块同样加密。
- JAR、普通文件/目录、JDK、反代文件、单台和批量 Agent 升级统一支持 TCP 文件传输。旧正向 Agent 会明确收到需要本地升级的错误；传输失败不回退 HTTP，不支持断点续传，重连后需重新上传。
- 反向连接继续使用 HTTP(S) 文件下载。新增 `server.yaml` 的 `public_url` 可覆盖下载基址，适用于代理/多网卡；未设置时沿用 Agent 的 `server_url`。下载基址拒绝 URL 内账号、查询参数和片段，HTTP 下载拒绝重定向，避免向跳转目标转交 token。
- 加固服务相对路径、压缩包成员路径和符号链接边界校验，保留服务根作用域的显式绝对路径能力；补充配置权限、TLS、来源校验、文件路径和下载行为的回归测试。
- 完善 README：补齐平台数据目录、安装/CLI、HTTPS 与正向 TLS、正向文件链路、权限、备份恢复和排障；明确 JAR 替换不是原子事务，替换或启动失败需检查备份并执行恢复。
- 端到端测试改为一个反向及一个纯正向 Agent，覆盖 1 MiB TCP 多块上传、JAR/前端/JDK 分发；`E2E_TLS=1` 可生成临时证书验证正向 TLS，需要支持 `-addext` 的 OpenSSL。

**升级要求**：新的正向 TCP 文件分发需要控制端和 Agent 均为 0.19.0 或更新版本。旧正向 Agent 需先在目标机器升级一次，此后可在面板远程升级；新控制端不会向旧正向 Agent 自动回退 HTTP。反向节点继续支持 HTTP(S) 机制，反代或多网卡可设置 `public_url`。启用正向 TLS 时须协调两端配置。详见 [README](README.md)。

### 0.18.0 — 安全加固(第一批)
- **配置文件权限收紧**:`agent.yaml`、服务配置(可能含 env 敏感值)写盘由 0644 改 **0600**(仅属主可读,防同机其他用户读到令牌)。
- **正向监听来源 IP 白名单**:`control_allow`(支持精确 IP 与 CIDR,如 `192.168.1.0/24`);非空时**未读 token 前**就拒绝非白名单来源。CLI:`listen <addr> --token xx --allow 192.168.1.10`;未设白名单会打印安全提示。空=不限(兼容旧行为)。
- **失败认证记入日志**:反向 WS 接入、正向 TCP 拨号、文件拉取三处 token 校验失败,现在都打印来源 IP(便于发现探测/爆破)。
- 新增 `ipAllowed` 纯函数 + 单测(精确/CIDR/拒绝/空白名单)。
- **当时的范围**:该批未加入传输加密；后续 HTTPS/WSS 与正向 TLS 支持见 0.19.0。管理面板应设置密码、限制可达网络；正向监听建议配置 `control_allow`。

### 0.17.0 — 控制端正向连接(TCP)
- **正向连接**:除 agent 反向连控制端外,新增控制端按 IP 主动拨号连 agent(裸 TCP + 换行分隔 JSON,断线指数退避重连)。控制操作复用同一协议；文件仍另行通过 HTTP(S) 下载，纯正向无 `server_url` 的下载问题由后续 0.19.0 修复。
- agent:`control_listen` 配置 + `jarpilot-agent listen 0.0.0.0:7720 --token xx`(纯正向)或 `join ... --control-listen`。
- 控制端:`server.yaml` 的 `dial_agents` 预置,或主页**"主动连接节点"**卡片动态增删(持久化 `dial_agents.json`);`/api/dial`、`/api/dial/remove`。
- 内部:`agentConn` 抽象为函数式读写,`hub.registerConn`/`dispatchLoop` 被 WS accept 与 TCP dial 共用。

### 0.16.1 — 修复
- 数据库连接**密码可设为空**(编辑时默认保留旧密码,勾选"修改密码"后可清空;新建留空即无密码)。
- 修复整页多余滚动条(布局改弹性列,头部固定、主区内部滚动)。

### 0.16.0 — Tomcat 管理
- 节点页"＋ 添加 Tomcat":填 CATALINA_HOME/JDK/端口/JVM 参数,按节点 OS 生成 `catalina run` 受管服务(注入 CATALINA_HOME/JAVA_HOME/CATALINA_OPTS,webapps 作为前端目录供 war 上传)。加入后即普通受管服务,享全套启停/崩溃拉起/日志/健康检查。

### 0.15.0 — 数据库管理(Redis/MySQL/Oracle)+ 图标
- 节点页"数据库连接"区块(**配了才显示**,每类可多条):添加连接、探活(连通/延迟/版本)、查询控制台(redis 命令行;mysql/oracle SQL,SELECT/SHOW 出表格、其它出影响行数,截 500 行)。
- **连接由该节点的 agent 本地发起**,只允许 localhost 的库也能连。
- 驱动纯 Go:mysql=go-sql-driver,oracle=go-ora(不需 Instant Client);redis=手写 RESP 零依赖。
- 面板 favicon + 标题图标。

### 0.14.0 — 反代运行状态 / 节点 IP / 文案
- 反向代理行显示 **running/stopped + PID + 监听端口**(crest 用 `-s status` 控制通道判活,nginx 读 pid 文件)。
- 节点列表与标题显示 **IP**(优先控制端观察到的来源 IP,即对方真实局域网 IP;agent 自报私网 IP 兜底)。
- 反代提示文案按类型(crest/nginx)动态化。

### 0.13.x — 反代增强 + Tab + 图标基础
- 反代行加**启动/停止**(crest/nginx `-s stop`、后台拉起)、**日志**按钮(crest `log/`、nginx `logs/`)。
- 反代配置编辑视图内直接**检测/保存并重载**。
- 代码编辑器 Tab 键插入缩进(不再跳出输入框)。
- 反代配置目录文件**删除**;修复"清空配置文件路径仍显旧值"(返回原始未补全配置回填表单)。

### 0.12.0 — 启动顺序 / 定时重启
- 服务可配**启动顺序**(小的先)+ **启动后延迟 N 秒**(注册中心先起、业务后起)。
- 服务可配**每天 HH:MM 自动重启**。

### 0.11.0 — 批量升级 / 排序 / 审计过滤
- **批量升级 Agent**(主页勾选多台一次下发,按平台分组)。
- 服务表格点列头排序;操作审计关键字过滤。
- 安全加固:token 常量时间比较、WS 读上限、启动清理临时文件。
- 侧栏机器搜索 + 服务过滤;查看 **Agent 自身日志**。

### 0.10.0 — 内存 / 任意日志 / 导入 / ESC
- 服务列**内存占用**(三平台原生采集)。
- 查看服务目录任意日志文件(logback 滚动大文件也能 tail)。
- 配置**导入**(与导出闭环,迁移用);ESC 关抽屉。

### 0.9.0 — Agent 远程升级 / 并发 / 批量操作 / 加固
- **Agent 远程升级**(上传新二进制,校验→换血→自动重启,防变砖回滚)+ 配置导出。
- 修复数据竞争(`-race` 全过);**全部启动/停止/重启** + 按钮防双击;Windows agent 崩溃自恢复(sc failure)。

### 0.8.0 — 健康自动重启 / 审计 / 批量分发 / 日志过滤
- 健康检查**连续失败 N 次自动重启服务**;侧栏异常节点红点。
- **操作审计**(谁/何时/从哪个 IP/做了什么/结果,`audit.log` 10MB 轮转,主页可查,只读账号看不了)。
- **批量 jar 分发**(一次上传部署到多台同名服务)。
- 日志关键字**过滤 + 高亮**。
- 补齐单测 + `scripts/e2e.sh` 一键联调。

### 0.1 ~ 0.7 — 基础平台(初始迭代)
- **阶段一**:Agent 核心——系统服务注册(Windows 服务/systemd/launchd)、jar 进程托管、崩溃拉起、健康检查、本地 CLI。
- **阶段二**:控制端 Server + Web 面板——Agent 反向 WS 长连接(token 认证/断线重连)、机器与服务总览、远程增删启停/日志/删除。
- **阶段三**:jar 上传分发(暂存→agent 拉取→备份→替换→重启)+ 历史版本回滚;配置文件在线编辑;前端目录(可多个)上传/浏览/整目录重命名;文件压缩上传(浏览器打包 zip,agent 解压)。
- **反向代理**:nginx / crest(用户自研单文件 nginx 兼容反代)配置管理——文件编辑/上传、检测(-t)/重载、程序本体上传。
- **JDK 管理**:上传 zip/tar.gz 绿色版 JDK,多版本共存,添加/修改服务时下拉选用。
- **机器信息**:CPU/内存/磁盘/开机时长(纯系统调用采集,Win7 兼容),控制端信息主页展示。
- **权限**:管理密码 / 只读密码;节点持久化 + 中文名;日志实时刷新 + 编码(UTF-8/GBK 自动)+ 下载。
- **离线安装包**:`./package.sh` 出各平台压缩包(agent + install 脚本 + 可预置控制端信息 + 绿色 JDK 目录),Windows 脚本 GBK+CRLF 适配 Win7。

---

## 部署与升级

- **控制端**:`jarpilot-server install` → 配置密码/TLS → `jarpilot-server start`；`jarpilot-server token` 查看接入令牌。自定义数据目录时所有命令使用相同的 `--data-dir`。
- **目标机器**:离线包解压 → 右键 `install.bat`(管理员)/ `sudo ./install.sh`;或手动 `install` → `join ws://IP:7700 --token xx` → `start`。
- **升级 Agent**：0.21.0 及后续具备交接能力的节点使用单台/批量入口保留进程升级；旧 Agent 先在维护窗口迁移。运行记录异常时先核实 PID，不要删除记录后直接启动另一份业务。
- **升级控制端**：0.19.0 及更旧版本首次手动升级到 0.20.0 或更新构建，保留原数据目录；此后管理员可在主页上传可信的同平台控制端二进制。等待任务成功确认，不能把上传受理当作完成。详情与失败恢复见 README。
- **备份**：保存两端配置与应用/JDK/反代/TLS 文件；服务配置导出不包含应用文件、数据库连接或私钥。恢复同一节点保留 `node_id`，克隆为新节点时生成新 ID，不复制本机 `run/` 进程记录。普通停止/重启 Agent 会中断受管服务；0.21.0 进程交接升级按专用流程保留业务，旧版首次迁移仍需维护窗口。

## 依赖(均纯 Go / 无 cgo,已钉死 Go1.20 兼容版本)

| 依赖 | 版本 | 用途 |
|---|---|---|
| gorilla/websocket | v1.5.1 | 反向控制通道 |
| kardianos/service | v1.2.2 | 跨平台系统服务注册 |
| spf13/cobra | v1.8.0 | agent CLI |
| gopkg.in/yaml.v3 | v3.0.1 | 配置文件 |
| go-sql-driver/mysql | v1.8.1 | MySQL 查询(**勿升 ≥1.9,要 Go1.21+**) |
| sijms/go-ora/v2 | v2.8.24 | Oracle 查询(纯 Go,免 Instant Client;**勿升 ≥2.9**) |

> 正向 TCP 连接不用第三方库(标准库)。redis 客户端为手写 RESP,零依赖。
