# 🛠️ JarPilot

**离线局域网中的 Java 服务部署与运维平台**

📌 当前版本 **0.22.0** · 🪟 Windows 7+ · 🐧 Linux · 🍎 macOS · 📦 单文件程序 · ☕ 多版本 JDK

在一台机器部署控制端，每台目标机器运行一个 Agent。通过浏览器即可管理 JAR、查看日志、分发文件、接管已有 Java 进程和升级程序，无需逐台登录操作。

“离线”指运行环境不需要访问互联网，浏览器、控制端和 Agent 之间仍需具备相应的局域网连通性。JarPilot 本身不依赖外部数据库；运行 Java 服务需要准备 JDK，管理 Tomcat、nginx 或 crest 需要准备对应程序。

## 🧭 文档导航

| 开始使用 | 日常运维 | 管理与开发 |
|---|---|---|
| [功能与架构](#overview) | [服务配置与已有进程接管](#services) | [在线升级与版本兼容](#upgrades) |
| [平台、文件与数据目录](#layout) | [JAR、文件和前端发布](#deployments) | [账号权限与安全](#security) |
| [本机快速体验](#quickstart) | [JDK、Tomcat、反代与数据库](#extensions) | [CLI 与 API 速查](#commands) |
| [安装为系统服务](#installation) | [日志、清空与审计](#logs) | [备份、恢复与迁移](#backup) |
| [连接方式与 TLS](#connections) | [配置项参考](#configuration) | [故障排查](#troubleshooting) · [构建与测试](#development) |

<a id="overview"></a>

## ✨ 功能与架构

| 模块 | 提供的功能 |
|---|---|
| 🖥️ 节点 | 在线状态、中文备注、搜索、机器资源、离线节点保留与移除 |
| ☕ 服务 | 注册 JAR、批量启停、崩溃拉起、健康检查、启动顺序、每日定时重启 |
| 🧩 已有服务 | 登记目标机器上的 JAR 文件，或按 PID 接管已经运行的 `java -jar` 进程 |
| 📦 发布 | JAR 上传、批量分发、历史版本回滚、配置编辑、前端目录上传 |
| 🧰 环境 | JDK 分发、多 JDK 选择、Tomcat 注册、nginx / crest 管理 |
| 🗄️ 数据库 | Agent 本地连接 Redis、MySQL、Oracle，探活及执行查询/命令 |
| 📝 日志 | 尾部查看、刷新、筛选、编码转换、下载、按文件清空、操作审计 |
| 🔄 升级 | 控制端在线升级与启动失败回滚；新版 Agent 保留业务进程的交接升级 |
| 🔐 访问控制 | 管理/只读密码、Agent Token、TLS、来源校验、路径边界和进程身份校验 |

```text
浏览器 ── HTTP / HTTPS ──▶ 控制端 jarpilot-server
                              │
                              ├─ 内嵌 Web 面板、API、上传暂存、节点记录、审计
                              │
                 控制连接二选一：
                 反向：Agent ── WS / WSS ──▶ Server
                 正向：Server ── TCP / TLS ──▶ Agent
                              │
                         目标机器 Agent
                              ├─ Java 服务监管与进程接管
                              ├─ 文件、JDK、反代管理
                              └─ 本机数据库连接与日志
```

控制端和 Agent 是两个独立程序。一台机器可以同时运行两者，也可以只运行其中一个。服务路径、JDK 路径、PID 和数据库的 `127.0.0.1` 都以**所选 Agent 所在机器**为准。

<a id="layout"></a>

## 📁 平台、文件与数据目录

### 选择正确的发布文件

每个目标平台分别提供 `jarpilot-server` 和 `jarpilot-agent`：

| 操作系统 | 架构 | 文件后缀示例 |
|---|---|---|
| Windows 7 及以上 | amd64 / 386 | `jarpilot-agent-windows-amd64.exe` |
| Linux | amd64 / arm64 | `jarpilot-server-linux-amd64` |
| macOS | amd64 / arm64 | `jarpilot-server-darwin-arm64` |

`amd64` 对应常见 x86 64 位机器，`386` 对应 Windows 32 位机器，`arm64` 对应 ARM 64 位机器。JDK 也需匹配业务要求、操作系统和架构；Agent 支持 Windows 7 不代表任意版本 JDK 都支持 Windows 7。

Windows 可将程序改名为 `jarpilot-server.exe` / `jarpilot-agent.exe`。Linux/macOS 请保留平台发行文件名，或改名为 `jarpilot-server.bin` / `jarpilot-agent.bin`，并赋予执行权限。

### 默认目录规则

从 0.21.0 起，默认数据目录位于**解析符号链接后的真实可执行文件所在目录**：

| 真实程序位置 | 默认数据目录 |
|---|---|
| `D:\JarPilot\jarpilot-server.exe` | `D:\JarPilot\jarpilot-server` |
| `D:\JarPilot\jarpilot-agent.exe` | `D:\JarPilot\jarpilot-agent` |
| `/opt/JarPilot/jarpilot-server.bin` | `/opt/JarPilot/jarpilot-server` |
| `/opt/JarPilot/jarpilot-agent-linux-amd64` | `/opt/JarPilot/jarpilot-agent` |

目录选择顺序：**`--data-dir` → 环境变量 → 程序旁默认目录**。

- 控制端环境变量：`JARPILOT_SERVER_HOME`。
- Agent 环境变量：`JARPILOT_HOME`。
- CLI 将选中的目录转为绝对路径；显式传入的相对路径按当前工作目录解析。
- 安装系统服务时会保存绝对 `--data-dir`；重启和在线升级继续使用该目录。

> 💡 Unix 下的无后缀程序 `jarpilot-server` 会与同级数据文件夹 `jarpilot-server/` 同名。请使用 `.bin` 或发行文件名。PATH 中的命令可以是在**另一个目录**建立的符号链接。

旧服务和旧数据目录不会自动迁移。旧版注册的 `--data-dir` 继续有效；使用 CLI 管理旧安装时，也应显式传旧目录，避免意外初始化另一套配置。

### 目录结构

```text
D:\JarPilot\
├─ jarpilot-server.exe
├─ jarpilot-server\
│  ├─ server.yaml               控制端配置与密码
│  ├─ nodes.json                历史节点及备注
│  ├─ node_groups.json          自定义机器分组、归属及手动排序
│  ├─ dial_agents.json          面板添加的正向拨号地址
│  ├─ uploads\                  上传暂存
│  ├─ logs\                     运行日志、升级日志
│  ├─ audit.log                 操作审计；可能有 audit.log.1
│  └─ server-upgrade.json       控制端升级状态及恢复路径
├─ jarpilot-agent.exe
└─ jarpilot-agent\
   ├─ agent.yaml                Agent 配置
   ├─ node_id                   节点身份
   ├─ dbconns.yaml              数据库连接（配置后生成）
   ├─ services\                 服务 YAML 定义
   ├─ apps\                     面板默认部署目录
   ├─ backups\                  各服务的 JAR 备份
   ├─ jdk\                      分发的 JDK（按需创建）
   ├─ logs\                     Agent、服务和升级日志
   ├─ run\                      进程身份与升级交接记录
   └─ .agent.lock               同数据目录单实例锁
```

程序和数据目录都应放在固定、可写的位置。系统服务记录安装时的程序路径，安装后不要直接移动二进制。

<a id="quickstart"></a>

## 🚀 本机快速体验

下面以 Linux amd64 发布文件为例，不注册系统服务；macOS 替换为对应 `darwin-*` 文件。所有命令都从项目目录执行，使用两个终端。

**终端一：初始化控制端。**

```bash
chmod +x ./dist/jarpilot-server-linux-amd64 ./dist/jarpilot-agent-linux-amd64
./dist/jarpilot-server-linux-amd64 token --data-dir /tmp/jarpilot-demo-server
```

记录输出的 Token，编辑 `/tmp/jarpilot-demo-server/server.yaml`，把 `listen_addr` 改为 `127.0.0.1:7700`，保留生成的 Token，然后启动：

```bash
./dist/jarpilot-server-linux-amd64 run --data-dir /tmp/jarpilot-demo-server
```

**终端二：配置并运行 Agent。**

```bash
./dist/jarpilot-agent-linux-amd64 join ws://127.0.0.1:7700 \
  --token '替换为上一步的Token' --data-dir /tmp/jarpilot-demo-agent

./dist/jarpilot-agent-linux-amd64 run --data-dir /tmp/jarpilot-demo-agent
```

浏览器打开 [本机面板](http://127.0.0.1:7700)，确认左侧出现节点。首次安装不要求有 JDK；启动 JAR 之前再配置 JDK 即可。

这组示例使用本机 HTTP。部署到其他机器时，按后文设置访问密码、连接方向及所需 TLS。

<a id="installation"></a>

## 📥 安装为系统服务

安装只注册服务；先完成配置，再执行 `start`。Windows 使用管理员终端，Unix 使用有权限的账户或 `sudo`。控制端服务名为 `jarpilot-server`，Agent 服务名为 `jarpilot-agent`。

### 🪟 Windows 手动安装

将匹配架构的程序放到 `D:\JarPilot`。在控制端机器的管理员 **cmd** 中执行：

```bat
"D:\JarPilot\jarpilot-server.exe" install --data-dir "D:\JarPilot\jarpilot-server"
rem 编辑 D:\JarPilot\jarpilot-server\server.yaml，设置 ui_password 和所需 TLS 配置
"D:\JarPilot\jarpilot-server.exe" token --data-dir "D:\JarPilot\jarpilot-server"
"D:\JarPilot\jarpilot-server.exe" start --data-dir "D:\JarPilot\jarpilot-server"
```

在目标机器的管理员 cmd 中执行。下面假设控制端已启用 HTTPS，证书由 `server-ca.crt` 对应 CA 签发：

```bat
"D:\JarPilot\jarpilot-agent.exe" install --data-dir "D:\JarPilot\jarpilot-agent"
"D:\JarPilot\jarpilot-agent.exe" join wss://jarpilot.example.com:7700 --token "替换为Token" --tls-ca-file "D:\JarPilot\server-ca.crt" --data-dir "D:\JarPilot\jarpilot-agent"
"D:\JarPilot\jarpilot-agent.exe" start --data-dir "D:\JarPilot\jarpilot-agent"
```

系统已信任该 CA 时可省略 `--tls-ca-file`；使用明文测试环境时地址改为 `ws://...` 并去掉 CA 参数。只安装 Agent 的机器无需放置控制端程序。

### 🐧 Linux / 🍎 macOS 手动安装

例如将程序固定放在 `/opt/JarPilot`，命名为 `.bin`。macOS 可换成 `/usr/local/JarPilot` 等固定位置：

```bash
chmod +x /opt/JarPilot/jarpilot-server.bin /opt/JarPilot/jarpilot-agent.bin

sudo /opt/JarPilot/jarpilot-server.bin install --data-dir /opt/JarPilot/jarpilot-server
# 编辑 server.yaml，设置密码和 TLS
sudo /opt/JarPilot/jarpilot-server.bin token --data-dir /opt/JarPilot/jarpilot-server
sudo /opt/JarPilot/jarpilot-server.bin start --data-dir /opt/JarPilot/jarpilot-server
```

目标机器安装 Agent：

```bash
sudo /opt/JarPilot/jarpilot-agent.bin install --data-dir /opt/JarPilot/jarpilot-agent
sudo /opt/JarPilot/jarpilot-agent.bin join wss://jarpilot.example.com:7700 \
  --token '替换为Token' --tls-ca-file /etc/jarpilot/server-ca.crt \
  --data-dir /opt/JarPilot/jarpilot-agent
sudo /opt/JarPilot/jarpilot-agent.bin start --data-dir /opt/JarPilot/jarpilot-agent
```

后文简写的 `jarpilot-server` / `jarpilot-agent` 代表 PATH 中的命令入口；也可以换成上述真实程序的完整路径。

### 📦 Agent 离线安装包

`dist/packages/` 提供 Windows amd64/386、Linux amd64/arm64 四个 Agent 安装包。解压后：

1. 可在 `install.conf` 填写 `SERVER_URL` 和 `TOKEN`；留空时脚本会提示输入。
2. 可把绿色 JDK 解压到包内 `jdk/`，确保直接存在 `jdk/bin/java` 或 `jdk\bin\java.exe`。
3. Windows 右键 `install.bat`，以管理员身份运行；Linux 执行 `sudo ./install.sh`。

| 平台 | 实际程序 | 数据目录 | 命令入口 |
|---|---|---|---|
| Windows | `C:\jarpilot\jarpilot-agent.exe` | `C:\jarpilot\jarpilot-agent` | 程序完整路径 |
| Linux | `/opt/jarpilot/jarpilot-agent.bin` | `/opt/jarpilot/jarpilot-agent` | `/usr/local/bin/jarpilot-agent` 符号链接 |

脚本用于首次安装，遇到已有服务、配置、冲突入口或 JDK 时会停止提示，不自动迁移旧数据。脚本支持地址、Token 和可选 JDK；私有 CA、纯正向连接及自定义目录建议按手动安装流程配置。

控制端和 macOS 使用二进制手动安装；当前没有它们的离线安装脚本包。包内说明：[Linux](deploy/README-linux.txt)、[Windows](deploy/README-windows.txt)。

### 🧹 卸载

```bash
jarpilot-agent uninstall --data-dir /实际Agent数据目录
jarpilot-server uninstall --data-dir /实际Server数据目录
```

也可运行 Agent 包内的卸载脚本。卸载移除系统服务，保留程序和数据。**正常停止、重启或卸载 Agent 会停止受管业务**，与专用的“保留进程升级”不同。

<a id="connections"></a>

## 🔌 连接方式与 TLS

### 选择连接方向

| 对比 | 反向 WS/WSS | 正向 TCP/TLS |
|---|---|---|
| 谁建立连接 | Agent → Server | Server → Agent |
| 适用网络 | Agent 能访问控制端 | 控制端能访问 Agent，Agent 无法主动回连 |
| 控制端入口 | HTTP(S) 服务上的 `/ws/agent` | 面板“主动连接节点”或 `dial_agents` |
| Agent 配置 | `server_url`、`token` | `control_listen`、`token`，建议 `control_allow` |
| 文件传输 | Agent 经 HTTP(S) 下载 | 复用同一条 TCP 连接分块传输 |
| TLS | WSS + HTTPS | Agent 证书 + 控制端 `dial_tls` |

默认端口：控制端 `7700`；Agent 本机 API `127.0.0.1:7717`；正向监听端口由用户指定，文档用 `7720`。

### 反向连接

```yaml
# agent.yaml
node_name: order-01
server_url: wss://jarpilot.example.com:7700
token: "替换为控制端Token"
tls_ca_file: /etc/jarpilot/server-ca.crt
```

控制端启用 HTTPS/WSS：

```yaml
# server.yaml，合并到现有配置中，保留原 token
tls_cert_file: /etc/jarpilot/server.crt
tls_key_file: /etc/jarpilot/server.key
```

HTTP/WS 环境使用 `ws://...`，不设置证书。Agent 的 `server_url` 也接受 `host:port`、`http://`、`https://`，会补齐 WS/WSS 地址及 `/ws/agent` 路径。

### 正向连接

目标 Agent：

```yaml
# agent.yaml
node_name: order-01
server_url: ""
token: "替换为控制端Token"
control_listen: 192.168.1.20:7720
control_allow:
  - 192.168.1.10
```

控制端：

```yaml
# server.yaml，保留原有其它配置
dial_agents:
  - 192.168.1.20:7720
```

也可在主页展开“主动连接节点”并添加地址。输入内容不会被页面周期刷新清空。Agent 端可通过 CLI 写入监听配置：

```bash
jarpilot-agent listen 192.168.1.20:7720 --token '替换为Token' \
  --allow 192.168.1.10 --data-dir /实际Agent数据目录
```

`listen` 不会清空已有 `server_url`。希望只使用正向连接时，应手动清空该项并重启 Agent。`control_allow` 支持 IP 和 CIDR，空白名单表示不按来源 IP 限制，但仍需 Token。

### 正向 TLS

在上述正向配置中加入：

```yaml
# agent.yaml
control_tls_cert_file: /etc/jarpilot/agent.crt
control_tls_key_file: /etc/jarpilot/agent.key
```

```yaml
# server.yaml
dial_tls: true
dial_tls_ca_file: /etc/jarpilot/agent-ca.crt
```

HTTPS/WSS 和正向 TLS 均要求 TLS 1.2 或更新协议，验证证书链和目标主机名，不在失败时退回明文。使用 IP 连接时，证书 SAN 必须包含该 IP。

`dial_tls` 对该控制端的**所有正向拨号**生效，不能逐节点混用明文/TLS。证书路径修改后需重启对应程序。`tls_ca_file` 是 Agent 验证 Server 的 CA；`dial_tls_ca_file` 是 Server 验证 Agent 的 CA，二者用途不同。

### 文件传输与反向代理

正向文件传输每块最多 256 KiB，按连接和任务授权，验证总大小和 SHA-256；无需 Agent → Server HTTP 回连。断线会使本次传输失败，不自动改用 HTTP，也不支持断点续传。

反向文件下载默认从 `server_url` 推导 HTTP(S) 基址，控制端可用以下配置覆盖：

```yaml
public_url: https://ops.example.com/jarpilot
allowed_origins:
  - https://ops.example.com
```

`public_url` 必须是 Agent 可达的最终地址，不含账号、查询参数或片段。若带 `/jarpilot` 前缀，代理需将文件请求正确转发到控制端 `/api/files/...`。HTTP 文件下载拒绝重定向，不能只依赖 HTTP → HTTPS 跳转。

TLS 在代理上终止时，将外部浏览器来源加入 `allowed_origins`。这不是启用跨域 API 的 CORS 配置；它用于 WebSocket 和变更请求的来源校验。代理还需正确转发 WebSocket、上传请求，并允许足够的上传大小和处理时间。

<a id="configuration"></a>

## ⚙️ 配置项参考

配置中涉及的路径位于**配置所属机器**。`server.yaml`、`agent.yaml` 的手工修改通常需要重启对应程序；面板保存的服务定义主要影响下一次业务启动。

### Server：`server.yaml`

| 字段 | 默认/含义 |
|---|---|
| `listen_addr` | `0.0.0.0:7700`；Web、API、反向 WS 和文件下载入口 |
| `token` | 首次为空时自动生成；Agent 接入及反向文件下载的共享令牌 |
| `ui_password` | 管理密码；与只读密码都为空时面板免密 |
| `viewer_password` | 只读密码；不能执行变更、查询审计或控制端升级状态 |
| `tls_cert_file` / `tls_key_file` | 同时配置启用 HTTPS/WSS |
| `public_url` | 反向文件下载可选基址；正向 TCP 文件传输不使用 |
| `allowed_origins` | 额外可信浏览器来源，完整来源不带路径/尾部 `/` |
| `dial_agents` | 预置的正向拨号 `host:port` 列表 |
| `dial_tls` | 正向拨号统一使用 TLS，默认关闭 |
| `dial_tls_ca_file` | 额外 CA 文件；需要同时启用 `dial_tls` |

查看 Token：`jarpilot-server token --data-dir /实际Server数据目录`。日常启动日志不输出 Token；安装和 `token` 命令的终端输出会包含 Token。

### Agent：`agent.yaml`

| 字段 | 默认/含义 |
|---|---|
| `node_name` | 默认机器主机名 |
| `listen_addr` | 本机 API 默认 `127.0.0.1:7717` |
| `server_url` | 反向控制端地址；纯正向可留空 |
| `token` | 与控制端一致；连接控制端或开放正向控制时应非空 |
| `control_listen` | 正向控制监听地址；空则关闭 |
| `control_allow` | 正向来源 IP/CIDR 白名单 |
| `control_tls_cert_file` / `control_tls_key_file` | 正向监听的 TLS 证书和私钥，必须成对 |
| `tls_ca_file` | 连接 HTTPS/WSS 控制端时的额外 CA，空则用系统 CA |
| `java_home` | Agent 默认 JDK，可由服务级设置覆盖 |
| `nginx` | 反代对象：`type`、`bin`、`prefix`、`conf_dir`、`conf_file` |

JDK 查找顺序：**服务 `java_home` → Agent `java_home` → `JAVA_HOME` → PATH 中的 java**。

<a id="services"></a>

## ☕ 服务配置与已有进程接管

### 🗂️ 左侧机器分组与排序

未分组的 Agent 显示在左侧“根目录”。管理员可点击“新建分组”创建自定义分组，通过组名旁按钮重命名或删除；点击机器旁“分组”，在下拉框中选择目标组或“未分组（根目录）”。在线和离线机器都可以调整分组。

点击分组标题可展开或折叠。搜索支持机器名称、备注、IP 和分组名称，匹配结果会临时展开；清除搜索后恢复原折叠状态。只读账号可查看、搜索和折叠分组，分组变更需要管理员权限。

管理员可拖动机器旁的排序把手，调整**同一分组内**的位置，根目录也支持。聚焦把手后按 **Alt + ↑ / ↓** 可逐项移动；组名旁的“恢复默认”恢复按机器名称排序。在线、离线机器均可排序，自动刷新不会打断拖动；搜索期间暂停排序，清除搜索后即可继续。跨组移动仍使用机器旁的“分组”按钮。

自定义分组也可拖动组名旁的把手排序，或聚焦把手后按 **Alt + ↑ / ↓**。**根目录固定在顶部**；“恢复分组顺序”恢复按分组名称排序，不改变组内机器顺序。手动排序后，新建分组追加在最后，重命名保留位置；分组顺序同样由控制端保存并在所有浏览器中共享。

手动顺序按分组保存，新增或移入的机器显示在已排序机器之后；未设置手动顺序的分组使用机器名称排序。若拖动期间分组成员发生变化，页面会提示重新排序，不会把其他组的机器移过来。这只调整控制台的显示顺序，不改变 Agent 连接或服务启动顺序。

删除分组会将成员移回根目录，机器与服务继续保留。分组名称、归属、分组顺序和机器顺序保存在控制端 `node_groups.json`，所有浏览器共享，控制端重启和 Agent 重连后仍保留；折叠偏好保存在当前浏览器。移除离线节点后，其原分组归属及已保存的排序位置仍保留，同一节点 ID 再次接入时恢复；删除该分组会同时清理这类历史归属。迁移控制端时请一并备份此文件。

机器和分组排序只需更新控制端，Agent 无需升级。新版可读取旧的分组文件，首次保存后写入包含排序的新版格式；若要回退到不支持排序的旧控制端，应同时恢复升级前备份的 `node_groups.json`。

### 添加和管理受管服务

右侧添加抽屉的“新建 JAR 服务”标签支持上传新 JAR，也能填写已有 JAR 路径。可以选择只添加或添加并启动。服务名仅允许字母、数字、`_`、`.`、`-`，并以字母或数字开头；中文名称填写在备注中。

节点顶部“添加服务”打开右侧添加抽屉，用于登记目标机器上的 JAR 文件或接管运行进程；抽屉内还可切换到“新建 JAR 服务”和“添加 Tomcat”标签。抽屉支持调整宽度、关闭按钮、遮罩和 Esc 关闭；自动状态刷新保留正在填写的内容。切换节点或返回主页时关闭抽屉，后续操作始终绑定打开抽屉时的目标节点。

较旧 Agent 尚不支持登记或接管时，该入口默认打开“新建 JAR 服务”，仍可新建服务和添加 Tomcat；登记与接管标签需升级 Agent 后使用。

服务表展示状态、PID、内存、运行时长、重启次数、健康检查和部署路径，支持排序、筛选、批量启停。删除服务会先停止进程，保留日志；不是“不停机解除接管”。

勾选服务行前的复选框，可使用“启动所选”“停止所选”“重启所选”；操作前会列出目标节点和实际要执行的服务名单。启动跳过正在运行、启动中或等待重试的服务，停止和重启只处理这些活动状态。原“全部启动/停止/重启”仍针对该节点全部受管服务。

表头复选框只全选或取消**当前筛选结果**，部分选中时显示半选状态。筛选隐藏的勾选项仍计入已选数量和所选操作范围，页面会显示其数量；“清空选择”取消当前节点所有勾选。反向代理不参与服务多选。

勾选按节点保留在当前打开的页面中，自动状态刷新、排序、拖拽和切换节点不会清空；已删除服务会移出选择，新服务不会自动选中。重新加载页面后选择清空。批量操作执行期间重复提交会被阻止，切换节点不会改变已确认的操作目标。

### 🖥️ 分辨率、缩放与服务显示顺序

- 控制台随窗口大小和浏览器缩放调整布局：工具栏自动换行，窄屏表单改为单列；窄屏通过页头“☰ 节点”展开机器列表。
- 服务表、审计和文件等宽表格在各自区域横向滚动，保留完整列；日志、修改等抽屉会在窗口缩小或放大页面后重新限制宽度。
- 点击服务、状态、PID、内存、运行时长、重启次数列头，依次切换升序、降序、手动顺序；列头也支持 Enter 或空格操作。
- 拖动表头右侧分隔线可调整该列宽度，聚焦分隔线后也可按左右方向键调整；“恢复列宽”回到默认自适应宽度。自定义列宽保存在当前浏览器，所有节点共用，刷新或切换节点后保留；内容过宽时在表格内横向滚动。
- 在“手动顺序”下，用鼠标拖动服务名前的 `⋮⋮`，按蓝色落点线调整位置；也可聚焦手柄后按 `Alt + ↑ / ↓` 上下移动。“恢复默认”回到按服务名排列。
- 列排序和拖动顺序按节点保存在当前浏览器，刷新页面或切换节点后仍保留；未保存过位置的新服务追加到手动列表末尾。自动状态刷新不会中断正在进行的拖动。
- 筛选期间先清空筛选、列排序期间先点“手动顺序”，再调整位置，避免隐藏行或自动排序造成位置歧义。反向代理固定在服务列表末尾。

这里调整的是显示顺序。自动启动顺序仍由服务配置中的 `start_order` 决定；不同浏览器的显示设置独立。

| 状态 | 含义 |
|---|---|
| `stopped` | 已停止 |
| `starting` | 正在启动 |
| `running` | 业务进程运行中；不等同于健康检查一定成功 |
| `backoff` | 进程退出后等待再次启动 |
| `failed` | 无重启策略或达到失败次数限制 |

### 完整服务定义示例

服务定义保存在 Agent 的 `services/<名称>.yaml`：

```yaml
name: order-api
label: 订单服务
jar: /opt/apps/order/order-api.jar
java_home: /opt/jdk17
workdir: /opt/apps/order
jvm_opts: ["-Xms256m", "-Xmx1g"]
args: ["--spring.profiles.active=prod"]
env:
  TZ: Asia/Shanghai
web_dirs:
  - /opt/web/order-ui/dist
auto_start: true
start_order: 1
start_delay_seconds: 10
daily_restart: "03:30"
restart:
  enabled: true
  max_retries: 10
  backoff_seconds: 3
health_check:
  type: http
  target: http://127.0.0.1:8080/actuator/health
  timeout_seconds: 3
  startup_grace_seconds: 15
  restart_after_fails: 3
```

Windows 路径示例：`jar: 'D:\apps\order-api.jar'`、`java_home: 'D:\jdk17'`。JAR 和前端目录应填写绝对路径。`exec: [程序, 参数...]` 可以替代 `java -jar` 托管其它程序，只有可信管理员应使用。

- `auto_start` 决定普通 Agent 启动时是否自动拉起；不代表每次保存后立即启动。
- `start_order` 越小越先启动；`start_delay_seconds` 是启动后的等待，不是依赖健康就绪检查。
- `daily_restart` 按 Agent 本机时间触发。
- 健康检查支持 TCP 和 HTTP，正常检查间隔约 15 秒；`restart_after_fails: 0` 关闭健康失败自动重启。
- `max_retries: 0` 表示不限重试；稳定运行后会重置连续失败计数。

### 🧩 添加服务：登记文件

节点顶部点击“添加服务”，选择“已有 JAR 文件（只登记）”：

1. 填目标机上的绝对 JAR 路径和唯一服务名。
2. 核对 JDK、工作目录、JVM 参数、应用参数与环境变量。
3. 保存后状态为 `stopped`，不会自动启动；需要时再点“启动”。

该入口默认不开启自动启动和崩溃重启。即使勾选开机自启，本次“登记”操作也不会启动程序。若 JAR 已在运行，应使用下一种模式，避免重复启动。

### 🔗 添加服务：接管运行进程

1. 从节点顶部“添加服务”进入，选择“接管运行中的 JAR”，输入目标机 Java PID，点击“读取进程”或在 PID 输入框按回车；读取期间不会重复提交。
2. Agent 核对真实 Java/Javaw 程序、启动身份和启动器的 `-jar` 参数。
3. 核对读取到的 JAR、工作目录、JDK 和参数；补齐需要的环境变量。
4. 确认接管。保存时再次校验身份与 JAR 文件，避免 PID 复用或对象变化。

接管保留当前 PID 和原有日志输出，不会重启业务或把原 stdout/stderr 重定向到 Agent 日志。原进程不是使用明确 `-jar` 启动、权限不足或无法核实时，会拒绝接管。

已有服务表单的 JVM/应用参数按**每行一个参数**填写，包含空格的参数无需拆开。原环境变量不会完整自动恢复，需要核对；下次通过 Agent 启动时使用保存的配置。

Windows 无法读取原进程工作目录时，需要填写实际绝对工作目录；原始 `-jar` 是相对路径且无法核实目录时，不能接管。外部进程的停止不会假定其进程组由 Agent 创建，避免连带终止原 shell。

保存前必须填写服务名；接管模式还需成功读取当前 PID，并核对原进程工作目录。缺少信息时，页面会弹出具体原因、定位到需要补填的字段，并在保存按钮上方保留错误提示；读取或保存期间按钮会暂时禁用。取消接管确认不会保存，也不会停止原进程。

Windows 系统服务启动的 JAR，请填写实际 `java.exe` / `javaw.exe` 子进程的 PID，而非服务启动器的 PID。例如 `yx-sso.exe` 拉起 `java.exe -jar D:\Project\sso\yx-sso.jar` 时，应选择后者。读取进程不会自动填写服务名，也不会把 JAR 所在目录当作原工作目录。

> 🔎 若原程序还有系统服务、守护程序或定时脚本负责自动拉起，请先协调原管理机制，避免两个管理器重复启动。停用外部管理器时也要确认它是否会同时停止业务进程。

<a id="deployments"></a>

## 📦 JAR、文件和前端发布

### JAR 更新与回滚

在服务“修改”抽屉上传新 JAR，可勾选其它节点的同名服务进行批量分发。每个节点分别报告结果，不是跨节点事务。

```text
接收文件 → 校验 SHA-256 → 停止原运行服务 → 备份旧 JAR
         → 替换 JAR → 原先运行则恢复启动，或按启动选项启动
```

每个服务保留最近 5 份 JAR 备份。历史版本回滚会备份当前 JAR、恢复选中版本，随后启动服务；原先停止的服务也会被启动。

管理员可在“修改 → 历史版本”中对单条 JAR 备份点击“删除备份”。确认框会列出目标节点、服务和文件；删除后该文件不再可用于回滚，操作本身不会停止或重启服务。当前配置仍引用的 JAR 文件不允许按备份删除。

替换采用删除旧目标再重命名，**不是原子事务**。替换或启动失败时不会自动完成业务回滚；检查错误、临时文件、备份和业务状态后，选择历史版本或手工恢复。首次部署没有旧 JAR 备份。

### 配置文件与前端目录

| 操作 | 行为 |
|---|---|
| 单文件上传/在线编辑 | 通常先生成同名 `.bak`，再覆盖 |
| 前端文件/文件夹上传 | 更新前自动将整个旧前端目录压缩为 ZIP；可压缩传输或逐文件上传，同次更新共用一份备份 |
| 压缩目录上传 | 前端范围先完成整目录备份，再解压覆盖同名文件；解压本身不逐个创建 `.bak` |
| 重命名前端目录 | 可将 `dist` 改为备份名；服务定义中的目录配置不会自动修改 |
| 查看大文件 | 日志抽屉读取尾部；在线读取编辑限制为 1 MiB |

服务文件相对路径以 `workdir` 为根，未配置则用 JAR 所在目录。`web:0`、`web:1` 对应 `web_dirs` 的第 1、2 个目录。相对路径使用 `/`，拒绝路径穿越、危险设备名及越界符号链接；Web 和反代文件接口限定在配置的操作目录内。

前端“文件列表”按文件夹树形展示，点击目录展开或折叠，可查看空目录与深层子目录。目录按需读取，每页最多 1000 项，更多内容通过“加载更多”继续读取；自动刷新保留展开状态，并重新加载已展开目录的第一页。文件保留编辑、删除入口，操作使用完整相对路径；目录和符号链接不提供文件删除入口。不同节点、服务和前端目录的展开状态相互独立。

树形浏览需要新版 Agent。旧 Agent 返回的已知文件仍会折成树显示，并提示升级；空目录和原接口未返回的深层文件需要升级后查看。API 使用 `GET .../files?scope=web:0&tree=1&path=assets&offset=0` 单层读取目录，响应中的 `next_offset` 用于加载下一页。

### 🗜️ 前端更新自动压缩备份

在“修改 → 前端文件”上传文件或文件夹时，先备份当前所选前端目录的全部旧内容，备份成功后才开始覆盖。ZIP 上传和逐文件上传均适用，同一次更新只生成一份完整快照。首次部署时目标目录不存在或为空，会说明无需备份；备份失败则停止本次更新。

备份存放在目标 Agent 数据目录的 `backups/<服务名>/web/<目录标识>/`，采用唯一时间戳 ZIP 文件名，按服务和实际前端目录分别保留最近 **5 份**。备份不会写入正在发布的前端目录；面板显示历史备份的时间、大小和完整路径，上传失败后也保留已生成备份的位置。ZIP 内从前端目录根开始保留相对路径，可在目标机器上手工解压恢复。

“最近前端备份”列表中的“删除备份”可删除指定 ZIP，需管理员确认具体目录和文件，前端更新期间按钮禁用。删除成功后列表刷新；与该 ZIP 关联的上传凭据随即失效，不能再凭已删除的备份继续覆盖文件。JAR 与 ZIP 删除均只处理各自备份目录下的单个备份文件，拒绝路径穿越、符号链接和目录；旧 Agent 需升级后才能使用删除功能。

请同时更新控制端和目标 Agent。旧 Agent 不支持此功能时，面板会提示升级并阻止无备份覆盖；支持保留进程升级的节点可使用旁边的“升级 Agent”入口。原有目录重命名、在线编辑和文件删除功能仍独立使用；自动整目录备份针对上传更新，不为普通编辑或删除创建快照。

前端上传仍按文件覆盖：不会自动删除新版本中不存在的旧文件，也不保证整批上传原子完成。上传失败可能留下部分新版文件，需根据面板保留的 ZIP 路径检查并手工恢复。备份读取到符号链接、特殊文件、文件变动或不安全的目录关系时会拒绝继续，避免生成不完整或越界备份。

API 批量客户端可先 `POST /api/nodes/{节点}/services/{服务}/webdir/backup`，请求体为 `{"scope":"web:0"}`，取得 `backup_id` 后，在同次所有 `/file` 上传的 multipart 中传 `web_backup_id`。凭据限当前服务和实际目录，一小时有效，Agent 重启或备份被清理后需重新准备；未传凭据的单次前端上传也会自动备份，错误或失效凭据会阻止上传。`GET .../webdir/backups?scope=web:0` 可列出历史备份。

删除接口均为管理员 POST：`.../backups/delete` 使用 `{"file":"备份.jar"}`；`.../webdir/backups/delete` 使用 `{"scope":"web:0","file":"备份.zip","expected_path":"列表返回的完整路径"}`。文件名必须取自对应备份列表；前端 `expected_path` 用于校验目录未改变，不是任意文件删除路径。

服务根作用域保留管理员显式绝对路径读写能力，因此管理权限不是仅限于一个应用目录的沙箱。配置文件和非前端范围的更新仍需按需要自行备份。

<a id="extensions"></a>

## 🧰 JDK、Tomcat、反代与数据库

### ☕ JDK 管理

节点页上传绿色 JDK 的 `.zip`、`.tar.gz` 或 `.tgz`，填写名称，如 `jdk8`、`jdk17`。程序会剥离共同顶层目录，并安装到 Agent 数据目录 `jdk/<名称>/`。

服务可在面板选择已安装 JDK，也可填写机器上现成的 JDK 路径。删除被 Agent 默认配置或服务 `java_home` 引用的 JDK 会被拒绝。**同名安装会替换原目录，不同于受保护的删除操作**；更新正在使用的 JDK 前，应先停止相关业务或用新名称安装并切换。

### 🐈 Tomcat

“添加 Tomcat”填写目标机上的 `CATALINA_HOME`、JDK、端口和 JVM 参数。面板创建使用 `catalina run` 的受管服务，并把 `webapps` 配为前端目录，便于上传 WAR。Tomcat 本体需提前放到目标机。

### 🌐 nginx / crest

节点的反向代理管理支持配置路径、配置文件编辑/上传、程序上传、检测、重载、启停和日志。`type: nginx` 使用 `prefix` 和默认 `conf/`；`type: crest` 使用 `conf_file`，配置目录默认取该文件所在目录。

“配置目录文件”使用目录树展示，点击文件夹可展开、折叠，支持空目录、深层配置和“加载更多”（每次最多 1000 项）。目录按需加载，刷新保留展开状态；nginx 和 crest 均以当前配置目录为根，文件编辑、删除使用完整相对路径。目录和符号链接只显示，不作为普通文件删除。

树形浏览需要新版 Agent；旧 Agent 的已知文件会折成兼容树并显示升级提示。节点或配置切换后，过期读取结果不会覆盖新页面；正在进行的文件操作与保存、检测、重载绑定原目标节点。API 为 `GET /api/nodes/{节点}/nginx/files?tree=1&path=conf.d&offset=0`，不带 `tree=1` 时保留原文件列表接口。

文件保存后应先检测，再重载。反代操作只执行配置程序的固定动作；单独通过反代“启动”拉起的程序，不自动获得普通受管服务的崩溃重启策略。需要完整监管时，应另行注册为受管进程。

### 🗄️ Redis / MySQL / Oracle

在节点页添加连接，再进行探活或查询。数据库连接由该节点 Agent 发起，所以 `127.0.0.1` 指 Agent 本机，可访问只允许本机连接的数据库。

MySQL/Oracle 支持 SQL 查询及影响行数反馈，查询结果最多返回 500 行；Redis 支持命令输入。查询不局限于只读操作，实际权限由配置的数据库账号决定。编辑连接时留空密码默认保留原值；勾选“修改密码”后留空才表示清空。

### 📤 配置导入/导出

节点页可以导出全部服务定义 JSON，再导入另一节点；同名定义会覆盖。它不打包 JAR、JDK、数据库连接、环境外的文件或 TLS 私钥。导入后应逐一核对新机器路径；更新运行中服务的定义不会立即重启当前进程。

<a id="logs"></a>

## 📝 日志、清空与审计

日志抽屉支持自动刷新、关键字筛选、高亮、当前/轮转切换、UTF-8/GBK 编码选择，以及下载尾部最多 10000 行。下载是所选文件的尾部快照，不是完整历史备份。

| 来源与入口 | 可选文件/清空范围 |
|---|---|
| 服务行“日志” | Agent `logs/<服务名>.log`、`.log.1` |
| 服务文件列表“查看” | 服务目录中的文件尾部；清空仅允许 `.log/.out/.err` 及允许的轮转名称 |
| 节点“Agent 日志” | `agent.log`、`agent-upgrade.log` 及所选 `.1` |
| 反向代理日志 | 反代日志目录中所选文件；清空限制为可识别的日志名称 |
| 主页“控制端日志” | `server.log`、`server-upgrade.log` 及所选 `.1` |
| 主页“操作记录” | 审计最近记录；清空同时处理 `audit.log` 与 `audit.log.1` |

管理员点击“清空日志”并确认后，清空**整个选中文件**，不受筛选词、显示行数或滚动位置影响。操作截断原文件，不删除重建，保留打开的文件句柄；业务可以继续写日志，所以清空后立即出现新内容是正常的。

清空拒绝非普通文件、符号链接、多硬链接，以及 JAR、常见配置/程序文件等不允许的目标。缺失日志不会被清空操作创建。清空审计后，仍会记录本次清空动作。

服务 stdout/stderr 日志在**下一次打开启动日志文件时**检查 50 MiB 阈值并轮转为 `.1`；不是所有日志都实时按 50 MiB 滚动。审计在追加时按 10 MiB 阈值轮转。Agent/Server 自身及升级日志没有相同的自动轮转保证，需定期检查磁盘。

接管外部 JAR 后，输出仍在它原来的日志位置；不会自动出现在新的 `<服务名>.log` 中。可通过服务目录日志查看，或按原日志系统管理。

<a id="upgrades"></a>

## 🔄 在线升级与版本兼容

在线升级指**从浏览器上传匹配平台的可信二进制**，不需要机器联网下载。完整性、平台及程序探针校验不能替代发行签名验证。升级前保存页面编辑、备份配置，并等待正在执行的发布任务结束。

### 升级控制端

入口：主页 → 控制端信息 → **升级控制端**。

1. 上传当前 OS/架构的 `jarpilot-server` 裸二进制，不选 Agent 或压缩包。
2. 校验产品、平台、版本、升级协议、大小和 SHA-256。
3. 独立辅助进程停止旧控制端、备份、替换并启动新版。
4. 新版成功监听 HTTP/TLS 并完成就绪确认后，页面报告成功并刷新。

HTTP `202` 仅表示已受理。页面按任务 ID 查询，重启期间允许短暂断连；等待 2 分钟仍未确认时，应查看状态和日志。新版启动失败会尝试自动恢复旧二进制并重新启动；二进制回滚不保证撤销新版的数据迁移。

**控制端升级不重启 Agent 和 JAR**，节点会自动重连；正在进行的管理请求或文件传输可能失败，需要检查结果。

| 运行方式 | 支持条件 |
|---|---|
| 正式二进制 `run` | 可写程序与数据目录；新版改由 helper 后台启动，保留数据目录和工作目录 |
| Windows 系统服务 | 可停止/启动已注册的 `jarpilot-server` 服务并替换程序 |
| Linux systemd | root 系统服务，需要 `systemd-run`、`systemctl`；helper 在独立 unit 中运行 |
| macOS launchd | root 系统服务，需要 `launchctl`；helper 独立运行 |
| `go run`、未支持的管理方式 | 不支持，页面显示原因 |

系统服务是通过 `jarpilot-server install` 注册的服务；自定义服务名或其它进程管理器应按相应方式手动升级。

升级后实际启动方式：

```text
前台模式：<原程序路径> run --data-dir <原数据目录>（后台运行）
服务模式：helper 执行 start --data-dir <原数据目录>，由服务管理器按原配置拉起
```

状态文件：`server-upgrade.json`；日志：`logs/server-upgrade.log`；旧版备份：`<原程序路径>.old-<任务ID>`。若自动恢复失败，按状态文件记录的目标/备份路径处理，先确认辅助程序和服务状态，避免同时运行两个实例。

### 升级 Agent，保留 JAR 运行

入口：节点“升级 Agent”，或主页“批量升级 Agent”。当前 Agent 和上传目标必须支持 **0.21.0 引入的进程交接协议**。

```text
校验新 Agent 和运行环境 → 记录进程身份、状态 → 暂停旧监管
→ 保留业务进程并退出旧 Agent → 新 Agent 按 PID＋创建身份恢复监管
```

升级保留运行中的 PID、日志句柄及手动启停状态：手动启动的非自启服务继续运行，手动停止的自启服务不会因这次升级被拉起。交接期间暂不能执行业务变更操作。业务自身崩溃或健康失败仍可能导致退出/重启，保留进程升级不是业务健康保证。

| 环境 | 保留进程升级要求 |
|---|---|
| 前台正式程序 | 由独立 helper 后台启动新版，沿用原数据目录 |
| Linux 服务 | root systemd 的实际 `jarpilot-agent.service`；确认 `KillMode=process` 生效，必要时建立专用 drop-in 并重载 |
| macOS 服务 | 磁盘和已加载 launchd 配置均具备 `AbandonProcessGroup=true`；仅改文件未重载不算生效 |
| Windows | 不受会随父进程退出影响业务的 Job Object 绑定；无法确认时拒绝 |

普通 `stop`、`restart` 和卸载 Agent **仍会停止业务**。新安装的系统服务带相应保护配置；旧安装首次迁移需要维护窗口，不能承诺旧版首次升级也保持 PID。

Agent 新程序未能重新上线时，业务可能仍在运行但暂时失去监管。检查 `logs/agent-upgrade.log`、运行日志和 `.old-*` 备份，核实进程身份后恢复 Agent；不要直接删除 `run/` 或锁文件并启动第二套业务。Agent 升级不提供与控制端完全相同的启动失败自动回滚保证。

### 旧版本迁移

| 当前情况 | 处理方式 |
|---|---|
| 控制端低于 0.20.0 | 首次手动换到当前版，之后才有在线升级入口 |
| 已支持控制端在线升级 | 上传当前平台 Server；原 `--data-dir` 保留 |
| Agent 尚无 0.21.0 交接能力 | 控制端拒绝单台/批量在线升级；安排维护，停止旧 Agent 后替换并恢复原数据目录 |
| 正向 Agent 尚无 TCP 文件能力 | 先升级 Agent；不会自动回退 HTTP |
| 旧系统默认数据目录 | 原服务参数继续有效，手工 CLI 也显式传旧 `--data-dir` |

升级协议依赖实际能力，不应只根据文件名判断。控制端在线升级不能上传缺少升级协议的旧构建；Agent 保留进程升级同样拒绝缺少交接协议的新文件。

<a id="security"></a>

## 🔐 账号权限与安全

| 身份/通道 | 认证与权限 |
|---|---|
| 管理面板 | HTTP Basic Auth，密码匹配 `ui_password`；用户名不决定角色 |
| 只读面板 | 密码匹配 `viewer_password`；只允许 GET，审计和控制端升级状态另限管理员 |
| Agent 控制连接 | Token；正向还可限制来源 IP/CIDR |
| 反向文件下载 | `X-JarPilot-Token` 请求头 |
| Agent 本机 API | 有 Token 时要求相同请求头；CLI 自动从配置读取并发送 |

两个面板密码都为空时为免密管理模式；仅设置只读密码则没有可用的管理身份。管理与只读密码应不同。部分“读取”操作使用 POST，因此只读账号也不能执行，例如在线编辑读文件、读取待接管进程、数据库探活/查询。

浏览器变更请求检查 `Origin`、`Referer`、`Sec-Fetch-Site`；Agent 本机 API 拒绝这些浏览器来源头。未配置本机 API Token 时，仅允许回环来源和 `localhost`/回环 Host。默认保留 `127.0.0.1:7717`，不要把本机接口当作公网管理入口。

管理密码和 Token 在明文 HTTP/WS/TCP 上不具备传输保密性。跨机器部署应按网络边界设置 HTTPS/WSS、正向 TLS、防火墙及白名单。持有管理权限可以配置可执行程序、数据库连接和文件路径，权限相当于 Agent 运行账户能够执行的操作。

Unix 加载/保存敏感配置会收紧为 `0600`，运行账户需要有修改权限；Windows 仍依赖目录 ACL。TLS 私钥的权限由部署者管理。上传普通 API 请求体上限为 4 MiB，multipart 上传总请求上限为 2 GiB（含表单开销）。

<a id="commands"></a>

## 🧭 CLI 与 API 速查

### CLI

以下省略程序完整路径；旧安装或自定义目录请在每条命令中加 `--data-dir`。

| 对象 | 命令 |
|---|---|
| 控制端自身 | `install`、`uninstall`、`start`、`stop`、`restart`、`run`、`token` |
| Agent 自身 | `install`、`uninstall`、`start`、`stop`、`restart`、`status`、`run` |
| Agent 接入 | `join <地址> --token ...`、`listen <地址> --token ... --allow ...` |
| 受管服务 | `svc add`、`list`、`status`、`start`、`stop`、`restart`、`rm`、`logs`、`apply` |

```bash
# Agent 必须已运行，svc 命令经本机 API 管理服务
jarpilot-agent svc add order-api --jar /opt/apps/order/order-api.jar \
  --java-home /opt/jdk17 --jvm-opts '-Xms256m -Xmx1g' \
  --check http://127.0.0.1:8080/health --start
jarpilot-agent svc list
jarpilot-agent svc status order-api
jarpilot-agent svc logs order-api -n 200
jarpilot-agent svc restart order-api
jarpilot-agent svc apply -f /opt/configs/order-api.yaml
```

`svc apply` 创建或更新定义；`svc rm` 先停止再删除定义。`svc add --jvm-opts` / `--args` 使用空白拆分，包含空格或空参数的复杂配置请用 YAML 数组或已有服务表单的逐行参数。完整选项用 `--help` 查询。

### 控制端 API

`{node}` 为节点 ID，`{name}` 为服务名，动态路径段应 URL 编码。常用接口：

| 方法 | 路径 | 用途 |
|---|---|---|
| GET | `/api/me`、`/api/nodes`、`/api/server/info` | 身份、节点、控制端信息 |
| GET / POST | `/api/nodes/{node}/services` | 列表 / 添加定义 |
| GET / PUT / DELETE | `/api/nodes/{node}/services/{name}` | 查看 / 更新 / 删除服务 |
| POST | `/api/nodes/{node}/services/{name}/start`、`stop`、`restart` | 业务启停 |
| POST | `/api/nodes/{node}/existing-service/inspect` | `{"pid":1234}`，检查现有 Java 进程 |
| POST | `/api/nodes/{node}/existing-service` | `{"spec":{...},"pid":1234,"identity":"读取返回值"}`；登记文件用 PID 0 |
| POST | `/api/nodes/{node}/services/{name}/jar`、`file` | multipart JAR / 文件上传 |
| GET / POST | `/api/nodes/{node}/services/{name}/backups` / `rollback` | 备份列表 / 回滚 |
| GET | `/api/nodes/{node}/services/{name}/logs` | 服务日志，支持 `lines`、`prev`、`file`、`encoding` |
| POST | `/api/nodes/{node}/services/{name}/logs/clear` | 清所选日志，JSON `file`、`prev` |
| GET / POST | `/api/server/logs` / `/api/server/logs/clear` | 控制端日志读取 / 清空 |
| GET / POST | `/api/audit` / `/api/audit/clear` | 管理员审计读取 / 清空 |
| POST | `/api/nodes/{node}/agent`、`/api/agents/upgrade` | Agent 单台 / 批量升级 |
| POST / GET | `/api/server/upgrade` / `/api/server/upgrade/status` | 控制端升级 / 查询结果 |
| GET / POST | `/api/dial` | 列出 / 添加正向拨号 |
| POST | `/api/dial/remove` | 移除拨号，JSON `endpoint` |

读节点示例，curl 会提示输入管理密码：

```bash
curl --user admin --cacert /etc/jarpilot/server-ca.crt \
  'https://jarpilot.example.com:7700/api/nodes'
```

上传 JAR 示例（替换节点 ID、服务名和本机文件路径）：

```bash
curl --user admin --cacert /etc/jarpilot/server-ca.crt \
  -F 'targets=另一个节点ID' -F 'file=@/tmp/order-api.jar' \
  'https://jarpilot.example.com:7700/api/nodes/节点ID/services/order-api/jar?restart=1'
```

上传为流式 multipart，**`path`、`scope`、`targets`、`name` 等字段应放在 `file` 之前**。批量结果要检查每项 `ok/error`，不能仅依据 HTTP 状态认定全部节点成功。

<a id="backup"></a>

## 💾 备份、恢复与迁移

| 对象 | 需要备份的内容 |
|---|---|
| 控制端 | `server.yaml`、`nodes.json`、`node_groups.json`、`dial_agents.json`、需要留存的审计及日志 |
| Agent | `agent.yaml`、`node_id`、`services/`、`dbconns.yaml`、JAR 备份与所需日志 |
| 应用资源 | 实际 JAR、配置、`web_dirs`、JDK、Tomcat、反代程序及配置，可能在数据目录之外 |
| TLS | 证书、CA、私钥及其原路径/权限 |

服务定义导出不能替代整机部署资料备份。备份含 Token、数据库密码或环境变量，应限制访问。数据库数据另按数据库自身的备份流程处理。

恢复同一节点时保留 `node_id`；克隆成新机器时让 Agent 生成新 ID，避免顶替原节点。**不要把 `run/`、`.agent.lock`、升级就绪标记当作跨机迁移资料**；这些记录关联本机进程身份。

普通停止 Agent 会停止业务，计划冷备份时应安排相应窗口。发生进程记录异常时，先检查真实 PID 和旧实例；不要删记录后盲目启动第二份业务。手动迁移目录还需修改系统服务中的 `--data-dir` 以及配置中的应用/JDK/证书路径。

<a id="troubleshooting"></a>

## 🆘 故障排查

| 现象 | 优先检查 |
|---|---|
| 节点不上线 | Token、连接方向、地址/端口、防火墙、Agent 日志 |
| 正向连接失败 | `control_listen` 是否正确绑定，`control_allow` 是否包含 Server 实际来源 IP |
| TLS 校验失败 | 证书 SAN、CA 配置、系统时间；确认 TLS 开关和对应端点一致 |
| 面板 401 / 403 | 密码、只读权限、来源校验；代理外部来源是否加入 `allowed_origins` |
| `http:///api/files/...` | 旧版纯正向下载问题；更新两端，新版正向文件复用 TCP，不靠空 `server_url` 拼地址 |
| 上传 413 / 失败 | 普通请求 4 MiB、上传总请求 2 GiB 限制，代理限制、磁盘空间和两端错误日志 |
| 找不到原配置 | 检查实际 `--data-dir`；旧目录不会自动迁移，新默认目录不等于旧服务目录 |
| 默认目录已是文件 | Unix 程序与数据目录同名；使用 `.bin`/发行名或显式 `--data-dir` |
| Agent 目录被占用 | 检查旧 Agent；同目录锁阻止两个实例，不要删锁绕过 |
| JAR 启动失败/反复重启 | JDK、参数、工作目录、环境、端口、健康检查、原管理器是否也在拉起 |
| 无法接管 PID | PID/创建身份是否变化、真实 Java、明确 `-jar`、JAR 文件及工作目录是否可核实 |
| 接管后日志空白 | 原进程仍写原 stdout/stderr 或原应用日志，没有自动改写输出位置 |
| Agent 升级被拒 | 旧版无交接协议、服务处于不稳定状态，或系统进程保护条件不足 |
| Agent 升级后未上线 | 先看业务是否仍在运行，再查 `agent-upgrade.log`、运行记录和备份，恢复监管 |
| 控制端升级超时 | 查 `server-upgrade.json`、`server-upgrade.log`、证书/监听错误及回滚状态 |
| 清空日志后仍有内容 | 运行进程继续写入属正常；确认清的是当前还是 `.1`，审计会留本次操作 |
| 清空被拒 | 文件是否为配置、链接、多硬链接、非普通文件或范围外路径 |
| 安装脚本拒绝已有配置 | 脚本保护旧安装；使用原程序和原 `--data-dir` 管理，不要覆盖已有配置 |

<a id="development"></a>

## 🧪 构建、测试与开发

### 工具链与构建

使用 **Go 1.20.x，推荐 1.20.14**，保留 Windows 7 兼容性。构建使用纯 Go、关闭 CGO；目标机运行 JarPilot 无需安装 Go。

联网准备机安装工具链并下载依赖：

```bash
go install golang.org/dl/go1.20.14@latest
go1.20.14 download
go1.20.14 mod download
```

离线构建机需提前导入匹配工具链和模块缓存。构建及打包：

```bash
GO=go1.20.14 VERSION=0.22.0 ./build.sh
GO=go1.20.14 VERSION=0.22.0 ./package.sh
```

`package.sh` 自身会调用 `build.sh`，通常只运行打包命令即可。`GO` 可设为工具链绝对路径。产物为：

| 目录 | 内容 |
|---|---|
| `dist/` | Server、Agent 各 6 个平台目标，共 12 个二进制 |
| `dist/packages/` | Windows amd64/386 ZIP；Linux amd64/arm64 tar.gz，共 4 个 Agent 安装包 |

打包会重建 `dist/packages/`。默认包不预填接入信息；可通过 `SERVER_URL`、`TOKEN` 预置，预置包含凭据，应按敏感资料保管。Windows 包内批处理和说明会转为 GBK + CRLF。

### 验证命令

```bash
go1.20.14 test ./...
go1.20.14 test -race ./internal/agent ./internal/server
go1.20.14 vet ./...

GO=go1.20.14 ./scripts/e2e.sh
GO=go1.20.14 E2E_TLS=1 ./scripts/e2e.sh
python3 scripts/test-data-dirs.py --go go1.20.14
GO=go1.20.14 python3 scripts/test-agent-preserve-upgrade.py
GO=go1.20.14 python3 scripts/test-server-upgrade.py
GO=go1.20.14 E2E_TLS=1 python3 scripts/test-server-upgrade.py

node scripts/test-dial-ui.js
node scripts/test-existing-service-ui.js
node scripts/test-log-clear-ui.js
node scripts/test-server-update-ui.js
```

| 测试 | 依赖与验证范围 |
|---|---|
| Go 单测/竞态 | 支持对应工具链/竞态检测的开发主机 |
| `e2e.sh` | macOS/Linux、Bash、curl、Python 3；一个反向和一个纯正向 Agent，文件/发布/日志链路 |
| TLS E2E | 另需支持 `-addext` 的 OpenSSL |
| 数据目录脚本 | Python 3、Go；真实 CLI 默认目录、参数优先级、符号链接和冲突保护 |
| Agent 保留进程升级 | macOS/Linux、Python 3、Go、可用 JDK；真实 JAR、PID、日志与启停/崩溃恢复 |
| 控制端升级脚本 | macOS/Linux、Python 3、Go；真实替换、重启、错误程序拒绝和启动失败回滚 |
| UI 脚本 | Node.js、Chrome/Chromium；可用 `BROWSER_BIN` 指定浏览器，无需 npm 依赖 |

测试在隔离目录运行，不为测试注册真实系统服务。跨平台构建成功不等同于在每个目标操作系统上做过运行验证，部署前仍需在自己的目标环境验收。

### 代码目录与更多资料

```text
cmd/jarpilot-agent/       Agent 入口
cmd/jarpilot-server/      控制端入口
internal/agent/           监管、部署、进程接管、数据库、本机 API 和 CLI
internal/server/          Web/API、节点连接、审计、在线升级
internal/server/web/     内嵌单页界面
internal/proto/          控制与文件传输协议
internal/datadir/        程序旁数据目录规则
internal/securefile/     敏感配置文件权限
deploy/                  离线安装/卸载脚本和包内说明
scripts/                 联调与浏览器回归脚本
```

📚 [版本记录](CHANGELOG.md) · 🇨🇳 [中文发布说明](RELEASE_NOTES_CN.md) · 🇬🇧 [English release notes](RELEASE_NOTES_EN.md) · 🐧 [Linux 安装包说明](deploy/README-linux.txt) · 🪟 [Windows 安装包说明](deploy/README-windows.txt) · 🧑‍💻 [仓库开发约定](AGENTS.md)
