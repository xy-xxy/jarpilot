# JarPilot

Java jar 服务的部署与运维平台，面向**无互联网的局域网**多机环境。每台目标机器装一个 Agent，浏览器打开控制端 Web 面板即可完成服务注册与启停、已有 JAR 登记与进程接管、jar 更新与回滚、配置文件在线编辑、前端静态资源发版、JDK 分发、反向代理（nginx / crest）管理、机器资源监控与操作审计。0.21.0 起，支持交接协议的 Agent 可在升级时保留业务进程，由新版继续监管。

控制端和 Agent 都是单文件 Go 程序，无需安装 Go 或数据库客户端；运行 Java 服务仍需对应版本的 JDK，管理 Tomcat、nginx 或 crest 需准备对应程序。发布构建支持 **Windows 7**+/Linux/macOS；离线安装脚本提供 Windows 和 Linux 版本。

## 架构

```
┌── 控制端 jarpilot-server（局域网任一台机器，Web 面板内嵌于二进制）
│     节点注册表(nodes.json) · 上传暂存(uploads/) · 操作审计(audit.log)
└──┬─  控制通道两种方向（token 认证，断线自动重连）：
│      · 反向（默认）：Agent 主动 WebSocket 连控制端（目标机器不开端口）——适合 agent 能访问控制端 IP
│      · 正向（可选）：控制端按 IP 主动拨号连 Agent（TCP，可选 TLS）——无需 Agent 建立 WebSocket 回连
┌──┴── 每台目标机器 jarpilot-agent（注册为系统服务：Windows 服务/systemd/launchd）
│  · jar 服务托管：子进程方式启动/停止/崩溃拉起（指数退避）/开机自启
│  · 健康检查：TCP/HTTP 每 15s；可配连续失败 N 次自动重启
│  · 文件分发：正向节点复用 TCP 控制连接；反向节点使用 HTTP(S) 拉取；校验 SHA-256
└  · 数据目录：services/ apps/ logs/ backups/(每服务留5份 JAR) jdk/ run/(进程身份与交接记录)
```

## 安装

将对应操作系统和 CPU 架构的二进制放到固定位置。Windows 可命名为 `jarpilot-server.exe` / `jarpilot-agent.exe`；Linux/macOS 请保留发行文件名（如 `jarpilot-server-linux-amd64`）或使用 `jarpilot-server.bin` / `jarpilot-agent.bin`，并赋予执行权限。系统服务记录当前可执行文件路径，安装后不要随意移动。

下面未写完整路径的 `jarpilot-server` / `jarpilot-agent` 指 PATH 中的命令入口；Unix 可以在另一个 PATH 目录（如 `/usr/local/bin`）建立指向上述真实程序的符号链接，或直接用真实程序完整路径替换命令名。不要在程序所在目录放置与默认数据目录同名的无后缀程序或符号链接。Windows 服务安装和管理请使用管理员终端，Unix 使用合适的服务账户及 `sudo`。

### 数据目录与网络

从 **0.21.0** 起，所有平台都默认把数据放在**真实可执行文件旁边的独立子目录**：控制端为 `jarpilot-server/`，Agent 为 `jarpilot-agent/`。目录根据解析符号链接后的真实程序位置确定，与启动命令所在的工作目录、快捷方式或符号链接位置无关。

| 真实程序位置示例 | 默认数据目录 |
|---|---|
| `D:\JarPilot\jarpilot-server.exe` | `D:\JarPilot\jarpilot-server` |
| `D:\JarPilot\jarpilot-agent.exe` | `D:\JarPilot\jarpilot-agent` |
| `/opt/JarPilot/jarpilot-server-linux-amd64` | `/opt/JarPilot/jarpilot-server` |
| `/opt/JarPilot/jarpilot-agent.bin` | `/opt/JarPilot/jarpilot-agent` |
| `/Users/ops/JarPilot/jarpilot-server-darwin-arm64` | `/Users/ops/JarPilot/jarpilot-server` |

目录选择优先级为：**显式 `--data-dir` → 环境变量 → 程序旁默认目录**。控制端环境变量为 `JARPILOT_SERVER_HOME`，Agent 为 `JARPILOT_HOME`。CLI 会将选中的目录转为绝对路径；如果传入相对路径，则以执行命令时的工作目录解析。安装系统服务时，绝对路径会写入服务启动参数，后续启动不会因工作目录变化而改用别处。

Linux/macOS 的真实程序若名为 `/opt/JarPilot/jarpilot-server`，就会与默认目录 `/opt/JarPilot/jarpilot-server` 冲突。程序会明确报错，不会自动改名或覆盖文件；请在安装前将程序命名为 `.bin`/发行文件名，或显式选择其他 `--data-dir`。程序目录需对运行账户可写，否则应指定可写的数据目录。

**旧安装不会自动迁移。** 已安装服务中原有的 `--data-dir` 继续生效，在线升级也保留原数据目录；旧版使用的 `%ProgramData%`、`/opt/jarpilot`、`/usr/local/jarpilot` 等目录不会被移动或删除。管理旧安装时，`token`、`join`、`svc` 等命令也应显式传原来的 `--data-dir`，避免无参数 CLI 按新默认值创建另一套配置。需要迁移时，先备份并停止相应进程，再按新的绝对路径调整服务启动参数及配置中的应用/JDK路径。

同一个数据目录只允许一个 Agent 运行，通过 `.agent.lock` 文件锁防止重复接管。锁文件存在本身不代表进程仍在运行；若提示目录已被占用，应核实旧实例，不要删除锁文件或另开 Agent 绕过检查。

| 用途 | 连接方向 | 默认端口 |
|---|---|---|
| Web 面板与 API | 浏览器 → 控制端 | TCP 7700，可配置 HTTP 或 HTTPS |
| 反向控制与文件下载 | Agent → 控制端 | 同一 HTTP(S) 端口；控制使用 WS/WSS |
| 正向控制与文件传输 | 控制端 → Agent 建立连接 | 示例 TCP 7720，配置 `control_listen` 后才启用；文件复用此连接 |
| 本机 CLI | CLI → 本机 Agent | `127.0.0.1:7717` |

从 0.19.0 起，两端均为新版时，正向节点的控制命令和文件分发共用同一条 TCP 连接。只需允许控制端主动连接 Agent，无需再开放 Agent 到控制端的 HTTP 回连；浏览器仍需访问控制端 Web 服务。反向模式继续通过 HTTP(S) 拉取文件。项目没有内置 SSH 文件传输功能。

### 控制端

```bash
jarpilot-server install         # 注册系统服务并初始化 server.yaml（需管理员/sudo）
# 先编辑 server.yaml，设置 ui_password 和所需 TLS 配置
jarpilot-server token           # 查看 Agent 接入令牌
jarpilot-server start
# 浏览器打开 http://<server-IP>:7700
```

调试可用 `jarpilot-server run` 前台运行。配置 `server.yaml` 位于数据目录下，修改后需重启控制端：

```yaml
listen_addr: 0.0.0.0:7700
token: <agent 接入令牌，首次启动自动生成>
ui_password: 管理密码        # 可选；设置后面板需登录，可执行全部操作
viewer_password: 只读密码    # 可选；只能查看状态/日志，任何变更被拒（403）
# 生产环境启用 HTTPS；Agent 使用 wss:// 连接，证书和私钥需同时配置
tls_cert_file: /etc/jarpilot/server.crt
tls_key_file: /etc/jarpilot/server.key
# 反向节点下载文件时可选的 HTTP(S) 基址（代理或多网卡场景）
public_url: https://jarpilot.example.com:7700
# 浏览器 WebSocket 和 API 变更请求的来源校验；代理后可列出外部来源
allowed_origins: [https://jarpilot.example.com]
```

连接安全：生产环境应使用 HTTPS/WSS，避免通过明文 HTTP/WS 传输管理密码、令牌和部署文件。Agent 配置 `tls_ca_file` 指向私有 CA 时会校验证书；未配置时使用系统 CA。正向 TCP 控制监听应仅绑定管理网卡并设置 `control_allow` 白名单，避免直接暴露到公网。正向连接也可以启用 TLS，配置方法见下文。

### Windows 首次安装示例

例如把对应平台的两个程序放入 `D:\JarPilot`。配置和日志会分别位于各自的数据目录中：

```text
D:\JarPilot\
├─ jarpilot-server.exe
├─ jarpilot-agent.exe
├─ jarpilot-server\
│  ├─ server.yaml
│  ├─ logs\
│  └─ uploads\
└─ jarpilot-agent\
   ├─ agent.yaml
   ├─ services\
   ├─ apps\
   ├─ backups\
   └─ logs\
```

在控制端机器的**管理员命令提示符（cmd）**运行：

```bat
"D:\JarPilot\jarpilot-server.exe" install --data-dir "D:\JarPilot\jarpilot-server"
rem 编辑 D:\JarPilot\jarpilot-server\server.yaml，设置管理密码及所需 TLS 配置
"D:\JarPilot\jarpilot-server.exe" token --data-dir "D:\JarPilot\jarpilot-server"
"D:\JarPilot\jarpilot-server.exe" start --data-dir "D:\JarPilot\jarpilot-server"
```

在目标机器的管理员 cmd 运行以下命令，并替换控制端地址、令牌和 CA 文件位置。只安装 Agent 时不需要复制控制端程序：

```bat
"D:\JarPilot\jarpilot-agent.exe" install --data-dir "D:\JarPilot\jarpilot-agent"
"D:\JarPilot\jarpilot-agent.exe" join wss://jarpilot.example.com:7700 --token "替换为接入令牌" --tls-ca-file "D:\JarPilot\server-ca.crt" --data-dir "D:\JarPilot\jarpilot-agent"
"D:\JarPilot\jarpilot-agent.exe" start --data-dir "D:\JarPilot\jarpilot-agent"
```

示例显式传递数据目录以方便核对；没有环境变量覆盖时，省略该参数会选择相同目录。系统已信任证书时可以省略 `--tls-ca-file`。安装只注册系统服务，配置完成后才执行 `start`。

### 最小可用配置

下面使用 Linux/macOS 的临时目录，在同一台机器上验证反向连接。它不安装系统服务，也不要求写入系统目录。先在一个终端初始化并启动控制端：

```bash
# 初始化配置并显示令牌；把令牌填入后续 join 命令
jarpilot-server token --data-dir /tmp/jarpilot-demo-server
# 编辑 /tmp/jarpilot-demo-server/server.yaml，将 listen_addr 改为 127.0.0.1:7700
jarpilot-server run --data-dir /tmp/jarpilot-demo-server
```

另开一个终端：

```bash
jarpilot-agent join ws://127.0.0.1:7700 --token '<上一步令牌>' --data-dir /tmp/jarpilot-demo-agent
jarpilot-agent run --data-dir /tmp/jarpilot-demo-agent
```

浏览器打开 `http://127.0.0.1:7700` 查看节点。`join` 会创建数据目录并写入 `agent.yaml`；不需要提前手工建文件。跨机器部署时将回环地址替换为控制端可达地址，并设置管理密码和 HTTPS/WSS。

`agent.yaml` 的最小内容如下。`server_url` 可以写 `host:port`，程序会补成 `ws://host:port/ws/agent`；也接受 `http://` / `https://` 并转换为 WS/WSS。

```yaml
server_url: ws://192.168.1.10:7700
token: <server.yaml 中的 token>
node_name: order-01
```

控制端日志写入 `logs/server.log`，Agent 日志写入 `logs/agent.log`。服务定义位于 Agent 数据目录的 `services/`，上传暂存位于控制端的 `uploads/`；控制端启动时清理上传遗留文件。启动日志不再输出接入令牌，使用 `jarpilot-server token` 查看；`install` 和 `token` 命令的终端输出包含令牌，请妥善保管。

### 配置项参考

控制端 `server.yaml`：

| 配置项 | 说明 |
|---|---|
| `listen_addr` | Web/API 监听地址，默认 `0.0.0.0:7700`。只在本机使用时建议填 `127.0.0.1:7700`。 |
| `public_url` | 反向节点 HTTP(S) 文件下载的可选基址，例如 `https://jarpilot.example.com:7700`；留空从 Agent 的 `server_url` 推导。可带代理路径前缀，不含账号、查询参数或片段。正向 TCP 文件分发不使用此项。 |
| `token` | Agent 控制通道令牌。留空会自动生成；不要写进脚本仓库或聊天记录。 |
| `ui_password` | 管理密码。设置后使用 HTTP Basic Auth 登录，用户名不参与角色判断。 |
| `viewer_password` | 只读密码，只允许 GET 请求；变更请求返回 403。 |
| `tls_cert_file` / `tls_key_file` | 同时设置后启用 HTTPS/WSS，最低协议版本为 TLS 1.2；只配置一项会导致控制端启动失败。 |
| `allowed_origins` | 浏览器 WebSocket 与 API 变更请求的额外来源白名单。空值只接受同源浏览器来源；代理后填外部完整来源，例如 `https://console.example.com`，不含路径或末尾 `/`。 |
| `dial_agents` | 正向连接地址列表，例如 `192.168.1.20:7720`。 |
| `dial_tls` | 为正向连接启用 TLS；启用后 Agent 必须配置服务端证书。 |
| `dial_tls_ca_file` | 正向 TLS 的 CA 文件。自签名证书必须填对应 CA；该项不能单独使用。 |

Agent `agent.yaml`：

| 配置项 | 说明 |
|---|---|
| `server_url` / `token` | 反向 WebSocket 地址和控制端令牌。使用 HTTPS 时把地址写成 `wss://...`。仅正向控制时 `server_url` 可留空，仍必须填写非空 `token`。 |
| `node_name` | 面板显示的机器名，默认使用操作系统主机名。 |
| `listen_addr` | Agent 本地 API 地址，默认 `127.0.0.1:7717`；除非有明确需求，不要绑定到 `0.0.0.0`。 |
| `control_listen` | 开启正向控制监听，例如 `192.168.1.20:7720`；留空关闭。 |
| `control_allow` | 正向连接来源白名单，支持单个 IP 和 CIDR，例如 `[192.168.1.10, 192.168.1.0/24]`。 |
| `control_tls_cert_file` / `control_tls_key_file` | 正向 TLS 服务端证书和私钥；必须同时设置。 |
| `tls_ca_file` | Agent 连接 HTTPS/WSS 控制端时使用的额外 CA；留空使用系统 CA。 |
| `java_home` | 所有服务的默认 JDK；服务级 `java_home` 优先。 |
| `nginx` | 反代配置对象：`type`（`nginx` / `crest`）、`bin`、`prefix`、`conf_dir`、`conf_file`，也可在面板中设置。 |

`agent.yaml`、`server.yaml`、服务定义和 `dbconns.yaml` 可能包含令牌、数据库密码或环境变量。Unix 上保存和加载时会将文件权限设为 `0600`（仅属主可读写），包括旧版本已存在的 `0644` 文件；执行账户需要有修改文件权限的能力。Windows 的实际保护依赖目录 ACL，请把数据目录限制给运行账户和管理员。TLS 私钥由运维人员另外保护，程序不会替你设置私钥权限。

### 正向连接与 TLS

正向模式下，Agent 监听端口，控制端主动拨号。先在 Agent 上准备服务端证书，再在 `agent.yaml` 中配置：

```yaml
control_listen: 192.168.1.20:7720
token: <与控制端一致的令牌>
control_allow: [192.168.1.10]
control_tls_cert_file: /etc/jarpilot/agent.crt
control_tls_key_file: /etc/jarpilot/agent.key
```

控制端配置：

```yaml
dial_agents: [192.168.1.20:7720]
dial_tls: true
dial_tls_ca_file: /etc/jarpilot/agent-ca.crt
```

正向 TLS 会校验证书链和地址主机名，不会在证书验证失败时退回明文。若使用 IP 连接，证书的 SAN 必须包含该 IP。`dial_tls` 对此控制端的所有正向拨号生效，不能逐节点混用明文和 TLS。`dial_tls_ca_file` 是控制端验证 Agent 证书的 CA；`tls_ca_file` 是 Agent 验证控制端 HTTPS/WSS 证书的 CA，两者用途不同。

修改配置后重启两端；在 Agent 日志看到“控制端已连入（正向）”且面板显示节点在线后再执行操作。`jarpilot-agent listen ...` 只写监听地址、令牌和来源白名单，不提供 TLS 证书选项，纯正向部署请直接编辑上述 YAML。若原先配置了 `server_url`，`listen` 不会清空它；希望仅正向连接时需手动清空并重启。

### 文件传输、HTTP 地址与版本兼容

**正向 TCP 模式（两端 0.19.0 或更新版本）**：Agent 上报控制连接文件传输能力，控制端为每个任务授权文件传输，Agent 通过现有 TCP 会话分块读取上传暂存文件，每块最多 256 KiB，并检查总大小与 SHA-256。JAR、普通文件/压缩目录、JDK、反代文件及单台/批量 Agent 升级均使用此链路。`server_url` 可留空，不需要 `public_url` 或 Agent → 控制端 HTTP 回连；开启正向 TLS 后，同一连接中的文件块也会加密。

传输中连接断开会使本次任务失败，不会退回 HTTP，也不提供断点续传。节点重新上线后需重新上传并检查部署结果。这里的“正向”指由控制端建立连接；TCP 会话本身仍支持双向传输。

**反向 WS/WSS 模式**：文件继续由 Agent 通过 HTTP(S) 拉取。配置 `public_url` 时优先使用该地址；否则从 Agent 的 `server_url` 把 WS/WSS 转为 HTTP/HTTPS。地址不使用浏览器的 `Host` 或代理转发头。经过反向代理、多网卡或外部域名访问时，可把 `public_url` 设置为 Agent 实际可达的基址。

若代理使用路径前缀，例如 `https://ops.example.com/jarpilot`，需把 `/jarpilot/api/files/...` 正确转发到控制端的 `/api/files/...`。HTTPS 证书必须匹配下载地址；私有 CA 配在 Agent 的 `tls_ca_file` 中。HTTP 下载携带接入 token 并拒绝重定向，请直接填写最终地址；仅配置 HTTP→HTTPS 跳转会使下载失败。

**版本要求**：普通正向文件传输要求 Agent 具备 0.19.0 引入的 TCP 文件能力；旧正向节点不会自动改用 HTTP。Agent 自身在线升级另要求 0.21.0 的进程交接能力：旧 Agent 首次需在维护窗口更新到 0.21.0，不能把“支持 TCP 上传”当作“支持保留进程升级”。反向节点保留原 HTTP(S) 传输机制；如需使用 `public_url`，两端都应使用支持该字段的版本。

### 面板登录、来源和权限

- 未设置 `ui_password` 与 `viewer_password` 时面板免密，适合隔离的临时测试网；生产环境必须至少设置管理密码。
- 管理密码和只读密码通过 HTTP Basic Auth 传输，必须配合 HTTPS 使用。用户名不参与授权判断，密码决定角色。
- `allowed_origins` 同时用于浏览器 WebSocket 和 API 变更请求的来源校验，后者结合 `Origin`、`Referer`、`Sec-Fetch-Site` 拒绝跨站请求。普通 CLI 未发送这些浏览器头时仍可使用相应认证；Web API 使用 UI 密码，Agent 控制通道和文件下载使用 token。
- 若仅设置 `viewer_password`，面板没有可用的管理身份；两种密码应不同。只读身份也不能读取审计记录，部分通过 POST 实现的读取操作同样不可用。
- 修改、删除、上传、启动、停止、重启、数据库查询等操作会写入 `audit.log`；审计记录包含角色、来源 IP、请求路径和结果。
- 普通控制端 API 请求体上限为 4 MiB；上传请求总大小上限为 2 GiB（含 multipart 开销）。暂存文件位于控制端 `uploads/`，请求处理结束后清理。磁盘需同时容纳暂存文件、解压结果和目标端备份。

### 文件和压缩包操作规则

服务文件的相对路径以服务工作目录（没有工作目录时为 JAR 所在目录）为根；`web:N` 作用域以 `web_dirs` 中从 0 开始的第 N 项为根。Web 目录和反代配置操作要求相对路径并拒绝含 `..` 的路径；服务根作用域保留显式绝对路径能力，便于管理员操作已有部署目录，因此管理权限相当于获得 Agent 运行账户可访问的文件操作能力。服务相对路径与压缩包成员还会检查符号链接是否越出根目录。相对路径使用 `/` 分隔；路径校验会拒绝 Windows 设备名、驱动器相对路径等危险名称。在线编辑限制为 1 MiB，较大的日志请使用日志尾部查看。

JAR 更新流程是“下载并校验 SHA-256 → 停止正在运行的服务 → 复制旧 JAR 为备份 → 删除旧目标并重命名新文件 → 恢复原运行状态或按选项启动”。每个服务保留最近 5 份 JAR 备份。替换不是原子操作：删除之后的重命名失败可能使目标 JAR 暂时不存在，启动失败也不会自动恢复旧版。此时根据错误信息检查目标、临时文件和备份，再使用“历史版本”回滚或手工恢复；首次部署没有旧 JAR 可回滚。

普通文件覆盖通常生成同名 `.bak`，目录压缩上传则直接解压覆盖同名文件，不逐个生成备份，也不保证失败时整目录恢复。需要完整回退时，发版前先备份目标目录。JDK 支持 zip/tar.gz，多版本分别命名；压缩包入口会检查相对路径，ZIP 中的符号链接会被跳过。

### 目标机器（离线安装包，推荐）

`VERSION=0.21.0 ./package.sh` 先编译再生成 `dist/packages/` 下 Windows amd64/386 和 Linux amd64/arm64 的 Agent 安装包；不会生成控制端安装包或 macOS 安装脚本。可预置控制端信息：`VERSION=0.21.0 SERVER_URL=ws://IP:7700 TOKEN=xx ./package.sh`。这种包包含令牌，应按敏感资料传递。将包完整解压到目标机器：

1. （可选）编辑 `install.conf` 预填控制端地址与令牌
2. （可选）把绿色版 JDK 解压进包内 `jdk/` 目录（安装时自动配置）
3. Windows 右键 `install.bat` 管理员运行；Linux `sudo ./install.sh`

包内 JDK 目录应直接包含 `jdk/bin/java`（Windows 为 `jdk\bin\java.exe`），不要再多套一层版本目录。0.21.0 安装脚本使用以下路径，并在每次 CLI 调用时显式传递对应数据目录：

| 平台 | 真实程序 | 数据目录 | CLI 入口 |
|---|---|---|---|
| Linux | `/opt/jarpilot/jarpilot-agent.bin` | `/opt/jarpilot/jarpilot-agent` | `/usr/local/bin/jarpilot-agent` 符号链接 |
| Windows | `C:\jarpilot\jarpilot-agent.exe` | `C:\jarpilot\jarpilot-agent` | 直接运行该 `.exe` |

可选 JDK 复制到该数据目录的 `jdk/`，例如 Linux 的 `/opt/jarpilot/jarpilot-agent/jdk`、Windows 的 `C:\jarpilot\jarpilot-agent\jdk`。安装脚本面向首次安装；检测到已有服务、配置或会冲突的旧入口时会停止并提示处理，不会自动迁移旧数据或覆盖旧 JDK。已有安装优先采用对应升级流程；继续使用旧数据目录时显式传入原 `--data-dir`。

网络和认证正确后，启动的机器会出现在面板。安装脚本只配置控制端地址、token 和可选 JDK；私有 CA、正向 TLS、自定义数据目录请使用手动安装流程，先配置再启动：`install` → `join wss://IP:7700 --token xx --tls-ca-file CA.pem [--java-home 目录]` → `start`。CA 和证书需提前复制到运行账户可读的固定位置。macOS 使用对应二进制手动安装为 launchd 服务。

卸载使用 `jarpilot-agent uninstall` 或包内卸载脚本；它会停止受管服务并移除 Agent 系统服务，保留数据目录。`jarpilot-server uninstall` 同样保留控制端数据。

## 面板功能

**主页**（点左上角标题返回）：控制端所在机器的 CPU/内存/磁盘/运行时长（阈值变色计量条，采集频率可调默认 3s）+ 服务端信息，可打开**控制端日志**查看运行/升级日志；管理身份可使用**升级控制端**，并展开**操作记录**（谁、何时、从哪个 IP、做了什么、结果，支持关键字过滤；完整记录在 `audit.log`，10MB 轮转）；有 agent 版本不一致的在线机器时显示**批量升级 Agent** 卡片（勾选多台、一次上传、逐台下发，混合平台需分批）。

**节点页**（左侧选机器；异常服务时节点名旁显示 ⚠）：

- 机器信息栏：CPU/内存/磁盘计量条 + 系统运行时长（Windows/Linux 有 CPU%，采集频率可调）
- **JDK 管理**：上传 zip/tar.gz 绿色版 JDK（自动剥顶层目录解压、多版本共存、同名替换即更新、被引用时拒删）
- **导出/导入配置**：一键下载该机器全部服务定义（JSON）；在新机器"导入配置"批量恢复（同名覆盖），迁移闭环
- **Agent 远程升级**：上传同平台、支持交接协议的新版 Agent，保存进程身份与运行状态，再重启 Agent 并接管仍在运行的原 PID。旧版 Agent 会提示首次迁移需维护；运行环境不能保证子进程存活时拒绝升级。详见“Agent 升级与业务进程交接”。
- **添加已有服务**：可只登记目标机器已有的 JAR 文件，也可先读取 PID、确认身份后接管正在运行的 `java -jar` 进程；两种模式都不会在保存时另启一个业务进程。
- 服务表格上方**全部启动 / 全部停止 / 全部重启**批量按钮（逐个执行、汇总结果）；表格可按服务名/状态/内存/时长/重启次数**点列头排序**；所有操作按钮带防双击保护
- 节点中文名（✎）、离线节点保留与移除（✕）、服务状态刷新频率（右上角）

**数据库连接**（节点页，配了才显示，每类可多条）：Redis / MySQL / Oracle 连接管理——添加连接、探活（连通/延迟/版本）、查询控制台（redis 命令行；mysql/oracle SQL，SELECT/SHOW 出表格、其它出影响行数）。**连接由该节点的 agent 本地发起**，只允许 localhost 访问的库也能连；驱动纯 Go 无 cgo。

**Tomcat**（节点页"＋ 添加 Tomcat"）：填 CATALINA_HOME/JDK/端口/JVM 参数，一键生成用 catalina run 托管的受管服务，进服务列表后有全套启停/崩溃拉起/日志/健康检查；war 包经该服务"修改→前端文件"上传到 webapps。

**服务列表**：状态/PID/**内存占用**/运行时长/重启次数/健康(含检查目标)/JAR/前端目录；启动·停止(确认)·重启(确认)·日志·修改·删除；按钮随状态置灰。**添加服务**：可直接上传 jar 与多个配置文件、下拉选择已上传 JDK、健康检查与自动重启策略（含"健康连续失败 N 次自动重启"）。

**日志抽屉**：实时刷新（频率可选默认 3s，停在底部自动跟随）、行号、ERROR 红/WARN 黄、**关键字过滤高亮**、行数 200~3000、当前/轮转文件切换、编码自动识别（UTF-8/GBK 混排不乱码）、下载（带 BOM），管理员可确认后**清空日志**。抽屉可拖拽调宽。

### 清空日志

管理员打开对应日志抽屉，选择文件及当前/轮转版本，再点击“清空日志”并确认。支持范围如下：

| 日志来源 | 清空范围 |
|---|---|
| 受管服务 | 当前 `<服务名>.log` 或轮转 `.log.1`；从服务文件列表打开的 `.log`、`.out`、`.err` 及其轮转日志也可清空。 |
| Agent | `agent.log`、`agent-upgrade.log`，以及选中的 `.1` 轮转文件。 |
| nginx / crest | 反向代理日志列表中选中的日志文件。 |
| 控制端 | 主页“控制端日志”中的 `server.log`、`server-upgrade.log`，以及选中的 `.1` 轮转文件。 |
| 操作审计 | 主页操作记录中的“清空审计记录”同时清空 `audit.log` 和 `audit.log.1`；随后仍会记录本次清空操作。 |

**清空针对整个所选文件，不受关键字过滤、显示行数或当前滚动位置限制。** 历史内容无法恢复，需要保留时先下载或备份。操作在原文件上截断内容，不删除、重建文件，也不要求重启服务；运行进程已打开的文件句柄保留，之后仍可继续写日志，因此清空后马上出现新日志是正常现象。

文件日志只清空所选文件，审计清空则固定包含当前与轮转记录。操作绑定日志抽屉打开时的节点及所选文件，切换主页面节点不会让原抽屉的请求改指另一台机器。清空请求均为管理员 POST，受浏览器来源校验和操作审计保护；viewer 没有清空权限。后端限制日志路径和文件类型，拒绝符号链接、多硬链接、非普通文件及日志范围外的目标，保护 JAR 和常见配置文件。

**修改抽屉**（一个抽屉完成整套发版）：

| 区块 | 能力 |
|---|---|
| 服务配置 | 中文名/JVM 参数/程序参数/JDK/健康检查/自启策略等，保存后重启生效 |
| jar 包 | 上传新版自动「停 → 备份 → 换 → 起」；**可勾选同时部署到其它机器的同名服务**（逐台结果）；历史版本一键回滚 |
| 文件（jar 同目录） | 上传/在线编辑(.bak)/重命名/删除；任意文件（含超 1MB 的 logback 滚动日志）可"查看"= tail 到日志抽屉（支持实时/过滤/编码） |
| 前端文件 | 目录可多个、可在此添加/移除；**上传文件夹**（压缩上传=打包一次传输解压，或逐个上传）；整目录重命名（发版备份旧版）；文件列表可收起、可编辑/删除 |
| 反向代理 | 就地编辑代理配置 → 检测 → 重载 |

**反向代理**（服务列表独立一行，类型 nginx / crest）：路径设置（含程序本体上传，首次部署可整个 nginx 文件夹传上去）；配置目录文件列表/编辑/上传（支持文件夹与子目录）；检测(-t)/重载/版本，crest 另有运行状态。只执行配置好的程序的固定动作，不开放任意命令。

## 添加已有 JAR 服务（0.21.0 起）

管理员选择在线节点后点击**添加已有服务**。节点需上报已有服务能力；旧 Agent 会显示升级提示，viewer 无权读取进程或登记服务。

| 方式 | 操作与结果 |
|---|---|
| 已有 JAR 文件（只登记） | 填写目标机器上已存在的 JAR 绝对路径、服务名、JDK、参数和工作目录，然后“只登记，不启动”。不上传文件、不查找或接管现存进程；日后点击启动才由 Agent 创建进程。即使勾选以后自动启动，本次保存也不会立即启动。 |
| 接管运行中的 JAR | 填写 PID，点击“读取进程”，核对回填信息和实际环境后“确认接管并保存”。仅支持明确通过 `java/javaw -jar` 启动的进程，接管保留当前 PID，不重启或复制该进程。 |

读取进程使用管理员 `POST /api/nodes/<id>/existing-service/inspect`，只查询元数据，返回 PID、进程身份、JAR、JDK、工作目录和参数；保存使用 `POST /api/nodes/<id>/existing-service`。提交时再次核验进程身份和真实 JAR 文件，PID 被复用、程序变化、无法读取完整信息或同一进程已由其他服务接管时会拒绝操作，需要重新读取确认。进程身份不只是一串 PID，因此不能把以前的查询结果长期复用。

接管前需注意：

- 环境变量不会从原进程自动完整复制，请按原启动方式核对并填写；JVM 参数和程序参数按每行一个参数编辑，参数内部空格保留。填入的 JDK、工作目录、环境与参数用于之后由 Agent 启动/重启，不会修改当前运行中的 JVM。
- 接管不会更改原进程的 stdout/stderr 文件描述符，也不会把已有日志输出转移到 Agent 默认日志文件。请继续从原日志位置查看；若输出仍指向原控制台或启动器，该外部依赖仍存在。
- Windows 通过系统接口及 PowerShell/WMI 读取命令行，通常无法取得原工作目录。使用相对 `-jar app.jar` 且工作目录无法核实时会拒绝接管，不能仅靠猜测填写目录绕过。使用绝对 JAR 路径时，也必须填写实际的绝对工作目录并核对配置。
- 原 systemd/Windows 服务、脚本或其他守护程序可能仍认为该进程归它管理。交接前应安排好原管理器的自动拉起与停止行为，避免两边同时重启出第二个进程；不要为了取消旧管理器而直接杀掉待接管的业务。无法安全解除原管理关系时，应安排维护迁移。

“只登记”不负责发现相同 JAR 是否已被外部脚本启动；若业务本来就在运行，应使用 PID 接管，或确认原进程已停止后再点击 Agent 的启动按钮。

## Agent 升级与业务进程交接（0.21.0 起）

通过节点“升级 Agent”或主页批量入口上传可信的同 OS/架构 Agent 二进制。**当前 Agent 与目标二进制都必须支持进程交接协议 1**；控制端检查节点能力，Agent 检查文件 SHA-256、Go 构建产品/平台和 `_agent-upgrade-probe` 返回的协议。不能通过这个流程降级到不支持交接的旧版。

确认后，Agent 暂停监管变更并保存当前进程身份与状态，独立辅助程序等待旧 Agent 退出，再以同一个数据目录启动新版。仍存活的业务进程保持 PID 和既有日志输出，由新版验证身份后重新监管；本次升级前手动启动的服务即使 `auto_start=false` 也会继续被接管，手动停止的服务即使 `auto_start=true` 也不会因这次升级被额外拉起。服务正处于启动、退避或停止过程、身份无法核实、记录无法可靠保存时会拒绝升级，等待状态稳定后重试。

这是 Agent 自升级专用交接。**普通 `jarpilot-agent stop`、`restart`、卸载及单服务停止/重启仍会停止相应业务**；修改 Agent 配置后执行的常规重启也不是保留进程升级。

### 运行环境要求

| 运行方式 | 保留业务的要求 |
|---|---|
| 直接运行正式 Agent 二进制 | 支持；新版由辅助进程脱离原控制台启动，使用原数据目录。Windows 还需满足下方 Job Object 检查。 |
| Linux systemd 系统服务 | 需 root、`systemctl`、`systemd-run`，并确认当前 PID 属于 `jarpilot-agent.service`。必须生效 `KillMode=process`；现有服务单元未配置时会写入专用 `99-jarpilot-preserve-children.conf` drop-in、执行 `daemon-reload` 并重新核验，不能确认则拒绝升级，不退回停止 JAR 的旧流程。 |
| macOS launchd 系统服务 | 需 root 和 `launchctl`，磁盘配置与当前已加载的 `system/jarpilot-agent` 都须启用 `AbandonProcessGroup=true`，且 PID 对应当前 Agent。旧配置不满足时拒绝升级；首次需在维护窗口停止业务、用新版重新注册/加载服务。仅编辑 plist 不会立即改变已加载配置。 |
| Windows 标准系统服务 | 当前 Agent 不能受 Job Object 绑定；无法确认或检测到 Job Object 时拒绝升级，避免父进程退出牵连业务。使用标准 SCM 服务并具备启动服务和替换文件权限。 |

不支持的系统服务管理方式、非 root 的 systemd/launchd 用户服务，以及无法确认子进程存活条件的环境，应使用维护升级。独立 helper 不会停止业务进程；系统服务模式下 Linux 使用独立 systemd 任务、macOS 使用独立 launchd 任务，Windows 使用独立进程组。

### 首次迁移、运行记录与故障处理

**旧 Agent 首次升级到 0.21.0 需要维护迁移，不能承诺首次无停机。** 旧版本没有完整进程记录和交接能力，新控制端会拒绝其单台/批量在线升级。先备份配置与数据，按原方式停止旧 Agent，在目标机替换匹配平台的二进制，保留原 `--data-dir`，核对系统服务保护配置后启动；若要纳入原本由其他方式启动的 JAR，再使用“添加已有服务”。此后才可使用保留进程升级。

`run/<服务名>.json` 保存本机 PID、启动身份等运行记录，`run/.agent-handoff.json` 保存本次交接清单。它们用于**同一机器上的恢复**，不是可移植的服务定义，不能随配置导出克隆到另一台机器。恢复时发现记录损坏、身份不匹配或 PID 被复用，会阻止接管和重复启动。不要删除 `run/` 记录后直接点击启动，也不要通过删除 `.agent.lock` 绕过实例保护；先核实真实 PID、JAR 与运行状态，再处理恢复记录。

升级 helper 日志位于 `logs/agent-upgrade.log`，Agent 本身日志为 `logs/agent.log`；旧二进制保留在 `<Agent程序路径>.old-<任务ID>`。辅助程序启动失败时会尝试恢复旧程序与监管，不会通过停止业务来兜底。新版 Agent 自身无法启动时，业务可能仍在运行但暂时失去监管，应核实实际进程、查看日志和旧版备份，再恢复具备交接能力的 Agent 与原数据目录。不要把“升级已受理”“原 PID 还在”或“节点重新上线”当作业务健康保证；最终还需检查版本、服务状态、日志和健康检查。

## 控制端在线升级（0.20.0 起）

管理员在主页的控制端信息区点击**升级控制端**，选择匹配当前控制端操作系统和 CPU 架构的 `jarpilot-server` 原始二进制，再确认升级。例如 Linux amd64 控制端上传 `dist/jarpilot-server-linux-amd64`；Windows 上传对应 `.exe`。不要选择 Agent 二进制、zip 或 tar.gz 安装包。文件由浏览器上传到当前控制端，不需要控制端访问互联网或在线下载站点。

开始前保存页面中尚未提交的配置，等正在执行的部署/上传任务结束，并备份控制端数据。控制端会检查文件的 Go 构建信息、产品路径、OS/架构、`--version`、升级探针协议（`_upgrade-probe` 协议 1）以及复制时的大小和 SHA-256，再由辅助进程完成替换。校验可发现文件损坏、平台或程序选错，不能代替发行签名验证，请使用可信构建。

上传完成后显示“已受理”只表示升级任务已创建，HTTP `202` **不代表升级成功**。面板按本次任务 ID 查询状态，控制端重启期间会短暂无法连接；新版成功监听 HTTP/TLS 并通过就绪确认后，页面才显示成功并自动刷新。等待超过 2 分钟只表示尚未确认结果，应刷新检查状态或查看日志，不要反复提交同一升级。一次只允许一个控制端升级任务。

**此次仅重启控制端**：Agent 及其正在运行的业务服务继续运行，控制连接会断开并自动重连；正在进行的管理操作或文件传输可能失败，需上线后检查结果。控制端沿用原数据目录和配置，不需要重新加入节点。即使升级到 0.21.0 改变了新安装的默认目录，在线升级仍使用原 `DataDir`，不会迁移到二进制旁边。

### 支持的运行方式与首次升级

| 当前控制端运行方式 | 在线升级要求 |
|---|---|
| 直接执行已构建的 `jarpilot-server run` | 支持；运行账户需能写二进制所在目录和数据目录。升级后新版由辅助进程在后台启动，原前台命令结束，不再依附原控制台会话，保留数据目录与工作目录（包括相对路径证书的解析位置）。 |
| Windows 系统服务 | 支持；服务运行账户需具有停止/启动服务及替换程序的权限。 |
| Linux systemd 服务 | 支持 root 运行的系统服务；需要可用的 `systemd-run` 和 `systemctl`。辅助进程在独立服务中运行，不支持 systemd 用户服务。 |
| macOS launchd 服务 | 支持 root 运行的系统服务；需要可用的 `launchctl`，不支持用户级 LaunchAgent。 |
| `go run` 临时程序或其他未支持的服务管理方式 | 不支持；页面会显示原因。先部署正式二进制或使用手动升级。 |

这里的系统服务指通过 `jarpilot-server install` 注册的 `jarpilot-server` 服务；使用自定义服务名或其它进程管理器时，请采用对应管理器的手动升级流程。

0.19.0 及更旧控制端没有这个入口，**首次需手动升级到 0.20.0 或更新版本（当前为 0.21.0）**：停止控制端、保留并备份数据目录、用匹配平台的新二进制覆盖原程序位置，再以原系统服务或显式指定原 `--data-dir` 启动；不必卸载/重装服务，也不需重启 Agent。不要让原本依赖旧默认目录的前台进程直接省略 `--data-dir`，否则会按新版规则选择另一目录。之后可通过面板上传支持升级协议的 0.20.0 或更新构建。缺少该协议的旧版本不能作为在线升级目标，因此不能用这个入口降级到 0.19.0。

### 升级状态、备份与失败恢复

- 私有升级记录位于控制端数据目录的 `server-upgrade.json`，包含任务状态及程序、暂存、备份路径；升级日志为 `logs/server-upgrade.log`，日常启动错误还可查看 `logs/server.log`。
- 新文件和辅助程序暂存在当前二进制所在目录。旧二进制备份名为 `<当前二进制路径>.old-<32 位十六进制任务 ID>`，例如 `/opt/bin/jarpilot-server.old-...`；成功升级后保留旧版供恢复。它不在 Agent 的 `backups/` 中，也不替代配置备份。
- 新版无法完成启动/就绪确认时，辅助进程会尝试恢复旧二进制并重新启动；面板区分“已回滚”和“升级失败”。**二进制回滚不保证撤销新版可能做过的数据或配置迁移**。
- 若自动恢复仍失败，先查看升级记录与日志，确认辅助进程已结束，停止控制端服务或对应前台进程。按记录中的 `target` / `backup` 路径恢复保留的旧程序，并使用原数据目录重新启动。若记录为“已回滚”，先确认正式路径已恢复，不要盲目再次覆盖。数据恢复使用升级前的备份。

管理员也可通过 `GET /api/server/upgrade/status` 查询结果；`POST /api/server/upgrade` 接收 multipart 字段 `file`。两者沿用控制端认证，升级 POST 受浏览器来源校验与审计保护，viewer 无权操作或查询。状态响应不公开内部二进制路径。日志、私有记录和旧版备份应由运维账户管理。

## Agent CLI（目标机器本地）

```
jarpilot-agent install|uninstall|start|stop|restart|status   # 自身系统服务
jarpilot-agent join <ws://IP:7700> --token xx [--java-home 目录] [--control-listen 0.0.0.0:7720]
                 [--tls-ca-file CA.pem] [--control-tls-cert-file cert.pem --control-tls-key-file key.pem]
jarpilot-agent listen <192.168.1.20:7720> --token xx --allow 192.168.1.10
jarpilot-agent svc add <名称> --jar <路径> [--label 中文名] [--jvm-opts "..."] [--args "..."]
                 [--env K=V] [--check 8080|http://...] [--max-retries N] [--start]
jarpilot-agent svc list
jarpilot-agent svc status|start|stop|restart|rm <名称>
jarpilot-agent svc logs <名称> [-n 行数]
jarpilot-agent svc apply -f spec.yaml
```

常用命令示例：

```bash
# 写入连接参数，然后安装并启动系统服务（安装/启动需管理员权限）
jarpilot-agent join wss://192.168.1.10:7700 --token '<控制端令牌>' --tls-ca-file /etc/jarpilot/ca.crt
jarpilot-agent install
jarpilot-agent start

# 添加一个受管 JAR 服务
jarpilot-agent svc add order-api --jar /opt/apps/order-api.jar \
  --java-home /opt/jdk17 --check http://127.0.0.1:8080/health --start

# 查看服务日志和当前状态
jarpilot-agent svc logs order-api -n 200
jarpilot-agent svc status order-api

# 使用 YAML 精确指定参数数组（尤其是单个参数内部含空格的情况）
jarpilot-agent svc apply -f /opt/apps/specs/order-api.yaml
jarpilot-agent svc restart order-api
```

`join` 会把控制端地址、令牌和可选 TLS CA 写入 `agent.yaml`；令牌中包含 shell 特殊字符时请使用引号。运行中的 Agent 不会自动重载该文件，需执行 `restart`。`listen` 不会自动添加控制端拨号地址；仍需在 `server.yaml` 的 `dial_agents` 中配置，或在面板的“主动连接节点”卡片添加。`svc` 命令通过本机 API 执行，因此 Agent 必须已经运行；服务定义修改在下次启动/重启时生效。

Agent 本地 API 供 CLI 和调试使用，默认只监听 `127.0.0.1:7717`。配置非空 `token` 后，本地 API 要求请求携带匹配的 `X-JarPilot-Token`；新版 CLI 会从 `agent.yaml` 自动读取并发送，无需手工添加。未配置 token 时只接受回环来源，且 HTTP `Host` 必须为 `localhost` 或回环 IP，保留本机独立运行方式。

本地 API 拒绝带 `Origin`、`Referer` 或 `Sec-Fetch-Site` 浏览器请求头的请求，不用于直接给网页调用。应保持回环监听；这条本地 API 是 HTTP，token 认证不会为其提供加密。控制端的 UI 密码不用于本地 API。

### HTTP API 速查

控制端 Web API 默认在 `http(s)://<listen_addr>` 提供。设置密码后，示例中的请求需要附带 Basic Auth：

```bash
curl --cacert /etc/jarpilot/server-ca.crt -u 'admin:<ui_password>' 'https://jarpilot.example.com:7700/api/nodes'
curl --cacert /etc/jarpilot/server-ca.crt -u 'admin:<ui_password>' -X POST 'https://jarpilot.example.com:7700/api/nodes/<node-id>/services/<name>/start'
curl --cacert /etc/jarpilot/server-ca.crt -u 'viewer:<viewer_password>' 'https://jarpilot.example.com:7700/api/nodes/<node-id>/services'
```

将 URL 中的节点 ID、服务名、域名和密码占位符替换为实际值；服务证书必须匹配 URL 的主机名。使用系统已信任的 CA 时可省略 `--cacert`。只读账号可以读取节点、服务和日志，但不能上传文件、修改配置、执行数据库查询或启停服务。Agent 拉取控制端暂存文件使用独立的 `X-JarPilot-Token` 请求头，不使用 UI 密码。

### 排障顺序

1. **节点不在线**：核对 `agent.yaml` 的 `server_url`、token 与 `jarpilot-server token` 输出，使用实际服务的 `--data-dir`。日志可查看连接或认证失败，但不会打印 token。HTTPS/WSS 场景检查证书 SAN、CA 文件和系统时间。
2. **正向连接失败**：确认 Agent 的 `control_listen` 绑定了控制端可达的管理网卡，防火墙放行端口，`control_allow` 包含控制端 IP；启用 TLS 时确认两端的 TLS 配置成对出现。
3. **节点在线但上传失败**：正向模式先确认两端为 0.19.0 或更新版本、Agent 支持 TCP 文件能力，并检查控制连接是否中断；重连后需重新上传。反向模式检查 Agent 能否访问 `public_url` 或 `server_url` 对应的 HTTP(S) 地址，以及 CA、证书 SAN、端口；HTTP 301/302 表示应填写跳转后的最终地址。两种模式都应检查控制端 `uploads/` 与目标磁盘空间、SHA-256 校验、备份/替换/启动错误。
4. **服务启动后反复重启**：先执行 `svc logs` 查看真实启动错误，再检查 `java_home`、`workdir`、环境变量、健康检查目标和 `restart_after_fails`。
5. **面板返回 401/403**：401 表示没有提供正确的 Basic Auth；403 通常表示使用了只读密码执行变更，或浏览器来源不在 `allowed_origins`。
6. **Agent 升级或恢复被拒绝**：查看节点能力、系统服务保护配置和 `logs/agent-upgrade.log` / `logs/agent.log`。涉及 PID 或 `run/` 记录错误时先核实业务仍在哪个进程运行，不要删除记录后盲目重启。

### 数据备份与迁移

停止两端后做一致性备份；停止 Agent 会停止该机的受管服务，请安排维护窗口。至少保留以下内容：

| 位置 | 应备份的内容 |
|---|---|
| 控制端数据目录 | `server.yaml`、`nodes.json`、`dial_agents.json`、`audit.log` 及轮转记录；按需保留 `logs/` 和 `server-upgrade.json` 升级记录。`uploads/` 是可清理的暂存区。 |
| Agent 数据目录 | `agent.yaml`、`node_id`、`dbconns.yaml`、`services/`、`apps/`、`backups/`、`jdk/`；按需保留 `logs/`。 |
| 数据目录之外 | 服务定义指向的 JAR、工作目录、配置文件、`web_dirs`、外部 JDK、Tomcat/反代程序与配置，以及 TLS 证书/私钥和 CA 文件。 |

导出/导入配置只迁移服务定义 JSON，不包含应用文件、JDK、数据库连接或证书。新机器需要另行复制这些文件并调整绝对路径、运行账户权限及端口。恢复同一节点时保留 `node_id`；克隆为独立新节点时不要复制 `node_id`，让新 Agent 生成唯一 ID，避免两个进程争用同一节点身份。

`run/` 和 `.agent.lock` 是本机运行恢复资料，不属于跨机器迁移内容。对仍有业务 PID 存活的原机器做恢复时，应保留并核验对应运行记录；不要用旧备份中的 PID 记录覆盖当前状态，也不要把这些记录移到新机器让 Agent 尝试接管。

JAR 的 5 份历史版本不是完整灾备；数据库数据需使用对应数据库的备份工具。备份中可能包含 token、数据库密码、服务环境变量和私钥，需限制访问并保留安全副本。恢复后先检查配置与证书，再启动 Agent，验证节点上线、服务日志、健康检查和文件分发。

服务定义 yaml（`services/<名称>.yaml`，`exec` 字段可托管任意非 jar 进程，如把 crest 注册为受管服务）：

```yaml
name: order-api
label: 订单服务
jar: D:\apps\order-api.jar
java_home: D:\JarPilot\jarpilot-agent\jdk\jdk8 # 留空: agent 默认 → JAVA_HOME → PATH
workdir: D:\apps                              # 省略时使用 JAR 所在目录
jvm_opts: ["-Xms256m", "-Xmx1g"]
args: ["--spring.profiles.active=prod"]
env: { TZ: Asia/Shanghai }
web_dirs: [D:\web\order-ui\dist]               # 前端目录（可多个）
auto_start: true
restart: { enabled: true, max_retries: 10, backoff_seconds: 3 }   # 稳定运行5分钟后计数清零
start_order: 1               # 自动启动顺序（小的先），start_delay_seconds: 10 = 启动后等10秒再起下一个
daily_restart: "03:30"       # 每天 03:30 自动重启（留空关闭）
health_check:
  type: tcp            # tcp | http
  target: "8080"       # 端口或完整 URL
  startup_grace_seconds: 15
  restart_after_fails: 3   # 健康连续失败 3 次自动重启；0=关闭
```

## 构建 / 测试 / 发布

必须用 **Go 1.20.x**（Go ≥1.21 产物不支持 Windows 7）；代码保持 Go 1.20 语言兼容：

```bash
go install golang.org/dl/go1.20.14@latest && go1.20.14 download
./build.sh          # dist/ 12 个平台二进制（agent+server × win amd64/386, linux amd64/arm64, mac）
VERSION=0.21.0 ./package.sh  # 4 个 Agent 离线安装包（bat 转 GBK+CRLF；版本同时用于二进制和包名）
go1.20.14 test ./...   # 单元测试
go1.20.14 test -race ./internal/agent ./internal/server  # 支持 race 的开发主机上执行
GO=go1.20.14 ./scripts/e2e.sh  # 1 个反向、1 个纯正向 Agent；需要 Bash、curl、Python 3
GO=go1.20.14 E2E_TLS=1 ./scripts/e2e.sh  # 正向 TLS 联调，另需支持 -addext 的 openssl
node scripts/test-dial-ui.js  # 拨号输入框真实浏览器回归，需要本机 Chrome/Chromium
node scripts/test-server-update-ui.js  # 控制端升级入口、状态轮询与回滚显示的浏览器回归
node scripts/test-existing-service-ui.js  # 已有JAR登记/进程接管、参数回填与刷新保护
node scripts/test-log-clear-ui.js  # 日志清空确认、权限、文件选择与切换节点保护
python3 scripts/test-data-dirs.py --go /绝对路径/go1.20.14  # 隔离验证默认目录、环境变量/参数优先级与同名冲突
GO=go1.20.14 python3 scripts/test-agent-preserve-upgrade.py  # 真实JAR接管与保留PID升级；macOS/Linux，需本机JDK
GO=go1.20.14 python3 scripts/test-server-upgrade.py  # 隔离进程中的真实替换/重启/回滚（macOS/Linux）
GO=go1.20.14 E2E_TLS=1 python3 scripts/test-server-upgrade.py  # 同时验证 HTTPS/WSS，另需 openssl
```

端到端脚本启动一个反向 Agent 和一个 `server_url` 为空的纯正向 Agent，覆盖 1 MiB 文件的 TCP 多块传输、批量 JAR 更新、前端压缩目录和 JDK 分发；`E2E_TLS=1` 临时生成证书并通过正向 TLS 执行。拨号输入框回归脚本需要 Node.js 和 Chrome/Chromium，无需安装 npm 包；浏览器不在默认位置时设置 `BROWSER_BIN`。脚本使用真实 5 秒刷新验证草稿、焦点、光标与选区保留，以及异步响应和重复提交行为。

`test-agent-preserve-upgrade.py` 在隔离目录启动真实 JAR、Agent 和控制端，验证已有 JAR 接管以及纯正向 TCP 下的保留 PID 升级，不注册或操作本机系统服务；缺少可用 JDK 时报告跳过。日志清空、已有服务和控制端升级的 UI 脚本同样使用本机 Chrome/Chromium，分别检查确认/权限、文件及节点选择、表单和状态刷新行为。

构建机器首次准备 Go 工具链与模块依赖需要联网或导入已有缓存；运行环境不需要连接互联网。离线构建前先在准备机下载匹配的工具链和 `go mod download` 所需依赖。构建脚本支持 `GO=/绝对路径/go1.20.14` 和 `VERSION=<版本>`；本次发布版本为 `0.21.0`，构建共 12 个二进制（Agent/Server 各 6 个平台目标）和 4 个 Agent 安装包，打包时可显式传 `VERSION` 保持包名与二进制一致。`package.sh` 会清空并重建 `dist/packages/`。

发布前完成相应测试，再使用 Go 1.20.14 执行 `./package.sh` 重建全部平台二进制和离线包。两端优先使用同一构建版本；Agent 自升级、旧版首次迁移与控制端升级的兼容要求分别见上文，不能只根据版本不一致提示直接替换文件。
