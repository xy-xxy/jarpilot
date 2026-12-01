# 🛠️ JarPilot

**离线局域网中的 Java 服务部署与运维平台**

📌 当前版本 **0.67.2** · 🪟 Windows 7+ · 🐧 Linux · 🍎 macOS · 📦 单文件程序 · ☕ 多版本 JDK

在一台机器部署控制端，每台目标机器运行一个 Agent。通过浏览器即可管理 JAR、查看日志、分发文件、接管已有 Java 进程和升级程序，无需逐台登录操作。

“离线”指运行环境不需要访问互联网，浏览器、控制端和 Agent 之间仍需具备相应的局域网连通性。JarPilot 本身不依赖外部数据库；运行 Java 服务需要准备 JDK，管理 Tomcat、nginx 或 crest 需要准备对应程序。

## 🧭 文档导航

| 开始使用 | 日常运维 | 管理与开发 |
|---|---|---|
| [功能与架构](#overview) | [服务配置与已有进程接管](#services) | [在线升级与版本兼容](#upgrades) |
| [平台、文件与数据目录](#layout) | [JAR、文件和前端发布](#deployments) | [账号权限与安全](#security) |
| [本机快速体验](#quickstart) | [JDK、Tomcat、反代与数据库](#extensions) | [CLI 与 API 速查](#commands) |
| [安装为系统服务](#installation) | [日志、清空与审计](#logs) | [备份、恢复与迁移](#backup) |
| [连接方式与 TLS](#connections) · [下级控制端](#child-servers) · [MCP 接入](#mcp) | [配置项参考](#configuration) | [故障排查](#troubleshooting) · [构建与测试](#development) |

完整操作：[系统操作手册（含截图）](docs/SYSTEM_OPERATION_CN.md) · [Agent 安装与连接手册（含截图）](docs/AGENT_INSTALL_CN.md)。按角色上手：👷 [运维操作手册](docs/roles/OPERATOR_CN.md) · 💻 [开发操作手册](docs/roles/DEVELOPER_CN.md)。

<a id="overview"></a>

## ✨ 功能与架构

| 模块 | 提供的功能 |
|---|---|
| 🖥️ 节点 | 在线状态、控制连接延迟、中文备注、搜索、机器资源、离线节点保留与移除；接入下级控制端统一管理其机器 |
| ☕ 服务 | 注册 JAR、批量启停、崩溃拉起、健康检查、启动顺序、每日定时重启 |
| 🧩 已有服务 | 登记目标机器上的 JAR 文件，或按 PID 接管已经运行的 `java -jar` 进程 |
| 📦 发布 | JAR/JDK 预检、批量分发、可选健康验收与失败回滚、历史版本、配置编辑、前端目录上传 |
| 🐳 容器 | 在 Docker / Podman 上部署容器服务：上传镜像包或从仓库拉取、端口与挂载、换镜像失败自动恢复、历史镜像切回 |
| 🧰 环境 | JDK 分发、多 JDK 选择、Tomcat/Nacos、缓存服务和文件服务、nginx / crest 管理 |
| 🗄️ 数据库 | Agent 本地连接 Redis、MySQL、PostgreSQL、Oracle、SQL Server、达梦，探活及执行查询/命令 |
| 📝 日志 | 尾部查看、刷新、筛选、编码转换、下载、按文件清空、操作审计 |
| 🔄 升级 | 控制端在线升级与启动失败回滚；新版 Agent 保留业务进程的交接升级 |
| 🔐 访问控制 | 超级管理员/管理员/运维/开发/只读账号、Agent Token、TLS、来源校验、路径边界和进程身份校验 |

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
│  ├─ server.yaml               控制端配置；首次密码会迁移出此文件
│  ├─ users.json                面板账号、角色及密码哈希
│  ├─ roles.json                可配置角色的菜单与操作权限
│  ├─ nodes.json                历史节点及备注
│  ├─ node_groups.json          自定义机器分组、归属及手动排序
│  ├─ dial_agents.json          面板添加的正向拨号地址
│  ├─ uploads\                  上传暂存
│  ├─ logs\                     运行日志、升级日志
│  ├─ audit\                    操作审计：最近 30 天每天一个 audit-2026-11-27.log，更早的按月归档为 audit-2026-10.zip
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
./dist/jarpilot-server-linux-amd64 ui-password --data-dir /tmp/jarpilot-demo-server
```

记录输出的初始管理员密码和 Token，编辑 `/tmp/jarpilot-demo-server/server.yaml`，把 `listen_addr` 改为 `127.0.0.1:7700`，保留生成的凭据，然后启动：

```bash
./dist/jarpilot-server-linux-amd64 run --data-dir /tmp/jarpilot-demo-server
```

**终端二：配置并运行 Agent。**

```bash
./dist/jarpilot-agent-linux-amd64 join ws://127.0.0.1:7700 \
  --token '替换为上一步的Token' --data-dir /tmp/jarpilot-demo-agent

./dist/jarpilot-agent-linux-amd64 run --data-dir /tmp/jarpilot-demo-agent
```

浏览器打开 [本机面板](http://127.0.0.1:7700)，用用户名 `admin` 和初始管理员密码登录，确认左侧出现节点。首次安装不要求有 JDK；启动 JAR 之前再配置 JDK 即可。

这组示例使用本机 HTTP。部署到其他机器时，按后文设置访问密码、连接方向及所需 TLS。

<a id="installation"></a>

## 📥 安装为系统服务

安装只注册服务；先完成配置，再执行 `start`。Windows 使用管理员终端，Unix 使用有权限的账户或 `sudo`。控制端服务名为 `jarpilot-server`，Agent 服务名为 `jarpilot-agent`。

### 🪟 Windows 手动安装

将匹配架构的程序放到 `D:\JarPilot`。在控制端机器的管理员 **cmd** 中执行：

```bat
"D:\JarPilot\jarpilot-server.exe" install --data-dir "D:\JarPilot\jarpilot-server"
rem 查看已生成的 ui_password；为公网监听设置 TLS 证书/私钥，并确认 ui_password 至少 8 位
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

| 对比 | 反向 WS/WSS | 正向 TCP/TLS 或路径型 WS/WSS |
|---|---|---|
| 谁建立连接 | Agent → Server | Server → Agent |
| 适用网络 | Agent 能访问控制端 | 控制端能访问 Agent，Agent 无法主动回连 |
| 控制端入口 | HTTP(S) 服务上的 `/ws/agent` | 面板“主动连接节点”或 `dial_agents` |
| Agent 配置 | `server_url`、`token` | 原始 TCP 用 `control_listen`；带路径访问用 `control_ws_listen`、可选 `control_ws_path`；两者都需 `token` |
| 文件传输 | Agent 经 HTTP(S) 下载 | 复用同一条控制连接分块传输 |
| TLS | WSS + HTTPS | 原始 TCP/TLS 或 WSS；可上传 Agent CRT |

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

若控制台要用 `http://192.168.1.186:7777/jarpilot/` 访问，可在 `server.yaml` 设置 `listen_addr: 0.0.0.0:7777`、`base_path: /jarpilot`；反向 Agent 设置 `server_url: ws://192.168.1.186:7777/jarpilot`。Agent 会连接 `/jarpilot/ws/agent`，控制台页面、登录和 API 都使用相同前缀。放在反向代理后时，可让代理保留 `/jarpilot` 前缀转发给 Server，也可剥离此前缀；两种方式都可用，但浏览器访问的外部地址必须保留 `/jarpilot`。若需 HTTPS/WSS，外部地址换成 `https://`/`wss://`，并按上文配置可信证书。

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
control_tls_cert_file: /etc/jarpilot/agent.crt
control_tls_key_file: /etc/jarpilot/agent.key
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

`listen` 不会清空已有 `server_url`。希望只使用正向连接时，应手动清空该项并重启 Agent。内网部署可不启用正向 TLS；公网或不可信网络应配置 `control_tls_cert_file`/`control_tls_key_file`。若控制端来源 IP 固定，可配置 `control_allow`（支持 IP 和 CIDR）；来源 IP 会变化时可留空，连接依靠 Token 认证，因此明文模式只应在可信内网使用。

“主动连接节点”已保存地址的“刷新连接”按钮和“更多”下拉框并排常显；下拉框可选择允许或禁止机器重启、TLS 证书更新、旧 Agent 握手切换及移除。点“刷新连接”会立即断开当前控制连接并重拨，保留已保存地址、证书及重启开关；它不会重启 Agent 或业务服务。地址与权限未变化时，自动刷新不会重建正在使用的下拉框。

正向 TCP 使用共享 Token 的双向随机挑战 HMAC，不会在握手中直接发送 Token；Server 与接受拨号的 Agent 都需升级到支持此握手的版本。新 Server 不会自动降级到旧版明文 Token 握手，反向 WebSocket 连接认证方式不变。

0.56.1 起，Agent 正向控制端口对未认证连接限制全局及单 IP 并发握手数。同一来源 IP 在 1 分钟内连续 6 次握手失败后，暂停接受其新连接 10 分钟；认证成功会清除失败计数。大量无效连接的日志每分钟最多输出 20 条，其余合并统计。此机制不要求固定控制端 IP，不影响已认证的控制连接；但公网部署仍应配置 TLS，并保护 Token。

如果已更新 Server，旧 Agent 因正向握手不兼容而离线：展开主页“主动连接节点”，在原拨号地址旁点“连接旧 Agent”；节点重新上线后，在节点页用“升级 Agent”上传对应平台的新二进制。升级完成、旧连接断开后，再点该地址的“切回 HMAC”。如拨号地址尚未保存在面板，也可临时添加 `legacy://IP:端口`（跳板为 `legacy://via://跳板节点ID/目标IP:端口`）。旧协议会直接发送 Token，只用于可信内网或已启用正向 TLS 的临时迁移。0.21.0 以前、不支持保留进程升级的 Agent 需安排维护窗口；普通 `stop/restart` 会停止其监管的 JAR。

0.57.0 起，新版 Server 和 Agent 在 HMAC 握手后协商加密控制消息及文件块；新版 Agent 的反向 WS/WSS 连接也使用 HMAC 握手和加密控制通道。节点 API 的 `encrypted_control: true` 表示当前连接已使用此通道。旧 Agent 仍可连接新版 Server，旧连接按原协议传输；升级 Agent 后才启用加密。旧版 Server 也可连接新版 Agent，连接会回退到旧控制协议。若需要验证对端身份并防止主动中间人攻击，仍应配置 TLS。

如果控制端只能连接一台跳板 Agent，而跳板机可以访问目标 Agent，可在“主动连接节点”填写 `via://跳板Agent节点ID/目标IP:端口`，例如 `via://8c709e69d3d6/10.0.0.25:7720`。跳板 Agent 必须在线并在其 `agent.yaml` 显式配置 `relay_allow`（如 `10.0.0.0/8:7720`）；目标 Agent 仍需设置 `control_listen`、开放端口；如果配置了 `control_allow`，需要允许跳板机的来源地址。控制端会通过跳板 Agent 转发原有控制协议，目标 Agent 仍使用控制端配置的 Token 验证。跳板节点离线时，控制端会暂停这条 `via://` 地址对下级的拨号；跳板上线或重连后立即尝试下级，不再等待原重试退避。跳板在线但目标连接失败时仍按退避间隔重试。普通 `IP:端口` 连接方式不变。

### 正向路径地址与跳板

HTTP 的 `/jarpilot` 路径不能转发原始 TCP。目标 Agent 需单独启用 WebSocket 控制监听，然后控制端才能填写 `IP:端口/jarpilot` 或 `via://跳板ID/IP:端口/jarpilot`：

```yaml
# 目标机器的 agent.yaml；和本地 API、原始 TCP 可同时开启，但监听端口不能重复
token: "与控制端相同的Token"
control_ws_listen: 0.0.0.0:7777
control_ws_path: /jarpilot
```

这样目标 Agent 直接提供 `/jarpilot/ws/control`；例如在控制端添加 `192.168.1.186:7777/jarpilot`。若由 Nginx 将外部 `/jarpilot/` **剥离前缀**后转发到 Agent，则 Agent 的 `control_ws_path` 留空，外部仍填写同样的带路径地址。需要加密时在页面勾选 TLS 并上传 CRT，或直接填写 `wss://域名:端口/jarpilot` 使用受信任证书。Agent 的 `control_allow` 此时匹配直接连接方或代理的来源 IP。

跳板示例：`via://8c709e69d3d6/172.163.12.22:7777/jarpilot`。跳板 Agent 的白名单仍只写目标 TCP 地址和端口：

```yaml
relay_allow:
  - "172.163.12.22:7777"
```

跳板只转发到 `172.163.12.22:7777`，控制端在转发通道中完成 WebSocket 升级和 Token 随机挑战认证。旧的 `IP:端口`、`via://跳板ID/IP:端口` 仍走原始 TCP；带路径的 WebSocket 地址不支持旧版明文 Token 握手。需要更新控制端、目标 Agent 和所用跳板 Agent。

在机器的“反向代理 → 设置”中点击“查找正在运行的 nginx”，Agent 只枚举当前运行的 nginx 进程，不搜索磁盘上的未启动安装。选择候选项会填写可执行文件、启动参数中的 `-p` 前缀与 `-c` 配置文件、可确认的配置目录；核对后再点“保存”，查找本身不修改配置或重启进程。系统 nginx 可能使用编译时默认前缀，未显式指定 `-p` 时无需强行填写程序目录。需要同时更新控制端和目标 Agent 至 0.40.0；Agent 运行账号无法读取其他用户的进程信息时，相关进程可能不显示。

0.62.27 起，把“类型”切到 Crest 后，同一入口会查找正在运行的 Crest PID，识别程序绝对路径和可确认的 `-c` 配置文件；Linux 还可用进程实际工作目录解析相对 `-c`。选择候选项只填表，保存后 JarPilot 才用这些路径管理现有 Crest；不会重启或替换当前 PID。无法确认的配置路径须手工核对，Crest 管理页面的 URL 和 token 不从进程参数读取，仍需单独填写。该功能需更新目标 Agent；如果原 systemd 服务也会自动拉起 Crest，需避免双方同时启动第二个实例。

### 正向 TLS

在上述正向配置中加入：

```yaml
# agent.yaml
control_tls_cert_file: /etc/jarpilot/agent.crt
control_tls_key_file: /etc/jarpilot/agent.key
```

```yaml
# server.yaml
dial_tls: false
dial_tls_ca_file: /etc/jarpilot/agent.crt
```

HTTPS/WSS 和正向 TLS 均要求 TLS 1.2 或更新协议，验证证书链和目标主机名，不在失败时退回明文。使用 IP 连接时，证书 SAN 必须包含该 IP。

只有一台 Agent 使用证书时，保持 `dial_tls: false`，在面板添加该机器时勾选“TLS 证书连接”，输入 `Agent域名:端口` 或 `Agent IP:端口`。配置文件可直接写 `tls://Agent域名:端口`；经跳板写 `tls://via://跳板节点ID/Agent域名:端口`。其他未加 `tls://` 的地址继续使用普通 TCP。`dial_tls: true` 是兼容旧配置的全局模式，会让**所有正向拨号**使用 TLS。

只有 `.crt` 和 `.key`、没有单独的 CA 文件时，在“主动连接节点”添加 TLS 拨号地址时直接上传 **Agent 的 `.crt`**，控制端不需要私钥。该证书仅绑定这条拨号地址；控制端会核对证书有效期、服务端用途及拨号目标的 SAN，并只接受这张证书。已保存的 TLS 拨号地址可在“迁移 / 操作”列点击“更新证书”上传新 CRT，保存后立即重新连接；换证书时无需重启控制端。按域名连接时 SAN 须包含该域名，按 IP 连接时须包含该 IP。未上传 CRT 时，仍可使用 `dial_tls_ca_file` 或系统信任的 CA；若已有 CA，也可继续填写 CA 证书路径。此处是 TLS 加密的控制 TCP 协议，**不是 HTTP**，不要填写 `https://`。控制端网页自身的 HTTPS 证书不会自动用于 Agent 连接。

### 文件传输与反向代理

正向文件传输每块最多 256 KiB，按连接和任务授权，验证总大小和 SHA-256；无需 Agent → Server HTTP 回连。控制连接断线会使本次传输失败，不自动改用 HTTP。

反向连接的 Agent 通过 HTTP 从控制端拉取文件。0.63.0 起中断后按 HTTP Range 从已收到的位置续传（连续 5 次没有进展才放弃），60 秒收不到数据会主动断开重连，不再等到总超时；文件收齐后照常核对 SHA-256。

经跳板（`via://`）的连接，控制端到目标 Agent 的数据由跳板 Agent 转发。旧版本每 64 KiB 要等一个完整往返才发下一块，记录头还单独占一次往返，跨网段或高延迟链路上只有几十 KB/s。0.63.0 起控制端把写入合并后再发送；**跳板 Agent 也升级到 0.63.0** 后，最多 8 块 × 256 KiB 同时在途并由跳板按序号重排，读取方向也会预读。实测往返 200 ms 时从 167 KB/s 提升到约 3.4 MB/s，往返 600 ms 时从 48 KB/s 提升到约 1.2 MB/s。只升级控制端、跳板 Agent 仍为旧版时只有合并写入带来的小幅提升；目标 Agent 的版本不影响这段速度。

反向文件下载默认从 `server_url` 推导 HTTP(S) 基址，控制端可用以下配置覆盖：

```yaml
public_url: https://ops.example.com/jarpilot
allowed_origins:
  - https://ops.example.com
```

`allowed_origins`、`trusted_proxies`、`dial_agents` 都是列表：冒号后换行，每项一行，以 `- ` 开头，缩进用空格。只有一项也要这样写；写在同一行（`allowed_origins: http://10.0.0.5:9040`）控制端会启动失败，0.67.1 起报错会指出第几行。

`public_url` 必须是 Agent 可达的最终地址，不含账号、查询参数或片段。若带 `/jarpilot` 前缀，代理需将文件请求正确转发到控制端 `/api/files/...`。HTTP 文件下载拒绝重定向，不能只依赖 HTTP → HTTPS 跳转。

<a id="behind-proxy"></a>

TLS 在代理上终止、或端口转发/代理改写了 `Host` 请求头时，将外部浏览器来源（浏览器地址栏里的“协议://主机:端口”）加入 `allowed_origins`，否则登录和修改操作会报“拒绝跨站请求”。这不是启用跨域 API 的 CORS 配置；它用于 WebSocket 和变更请求的来源校验。代理还需正确转发 WebSocket、上传请求，并允许足够的上传大小和处理时间：

- **单个请求大小**：浏览器上传按 512 KiB 分片（0.67.1 及更早的版本是 2 MiB），加上加密后每个请求不到 1 MiB，nginx 默认的 `client_max_body_size 1m` 也能通过。保存配置文件等其他请求最大 4 MiB，建议设为 `client_max_body_size 4m;` 或更大。
- **等待响应的时间**：分片传完后的最后一个请求，要等控制端把文件分发到机器、替换并验收后才返回，慢链路上可能要几分钟。nginx 默认 `proxy_read_timeout` 只有 60 秒，建议设为 `proxy_read_timeout 600s;`。转发工具先断开时，页面会继续跟着这次操作直到控制端处理结束，再提示刷新确认结果；但机器在下级控制端上时，断开会让一级停止向下级转传。

```nginx
location / {
    proxy_pass http://控制端IP:7700;
    proxy_set_header Host $http_host;
    client_max_body_size 4m;
    proxy_read_timeout 600s;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
}
```

请求被转发工具或代理拦下时（返回它自己的错误页），页面会显示它返回的 HTTP 状态和要调的设置，如“单个请求太大（HTTP 413）”“等待控制端响应超时（HTTP 504）”，不再是“控制端未返回加密响应”。

<a id="child-servers"></a>

### ⇲ 下级控制端（一级控制端管理另一套控制端的机器）

一级控制端可以接入另一套 JarPilot 控制端（下级）：下级的全部机器出现在一级左侧的“⇲ 下级 · 名称”分组中，点开就能像本地机器一样启停、发布 JAR、看日志、用终端、管理文件、升级 Agent 等。下级控制端和它的 Agent 不需要改任何配置，也不需要能访问一级。

**接入步骤**

1. 在下级控制端建一个专用账号（如 `upper-link`），角色决定一级能做到的上限；一般给“管理员”，只想看不改就给“只读”。该账号要能看到想管的机器（“全部机器”或逐台授权）。
2. 一级用超级管理员登录，主页展开“下级控制端”，填名称、下级地址（下级网页的地址，如 `http://10.0.0.8:7700`；设了 `base_path` 要带上，如 `https://ops.example.com/jarpilot`）、下级账号和密码，点“添加下级控制端”。一级会立即登录一次，地址或密码不对会直接报错，不会保存。
3. 几秒后左侧出现“⇲ 下级 · 名称”分组。下级 HTTPS 使用自签或私有 CA 时，在表单里粘贴 CA 证书（PEM）。

**工作方式**

- 一级只调用下级已有的网页接口，下级不必为此升级：已验证下级为 0.65.1 时全部功能可用（更早的版本未验证）。下级为 0.66.0 及以后时还能显示其版本，并防止两套控制端互为上下级时循环嵌套。
- 一级每 3 秒读取一次下级的机器列表；对下级机器的每个操作由一级转发给下级。一级与下级之间的请求和浏览器一样经过应用层加密，账号密码和会话不会以明文出现在网络上。
- 首次连接时记录下级的加密公钥指纹（列表中“指纹”），之后指纹变化会拒绝连接，防止被冒充；下级重装或恢复了数据目录导致指纹变化时，确认无误后点“重新信任”。
- 浏览器上传的文件先完整传到一级，再按分片传给下级（每片失败自动重试），任务列表显示“正在分发到 下级控制端「名称」”的进度，可以终止。
- 中间件控制台、机器网页代理由一级的控制台端口（`console_port_start` 起 64 个端口，从高往低使用）转接到下级，浏览器只需能访问一级。数据库端口代理请在下级控制端开启。
- 批量升级 Agent 可以同时勾选本地和下级的机器，一级先升级本地的，再把文件交给各下级升级其机器。下级的机器要用**与下级控制端同版本**的 Agent，页面按所属控制端的版本判断是否需要升级。
- 下级连不上时，分组标“未连接”，机器显示为离线并保留最后一次的状态；持续 60 秒会产生一条告警，恢复后自动重新登录。慢网上经一级传文件时，读取下级的机器列表可能超时；只要下级 30 秒内回应过或正在传文件，就继续显示最后一次读到的状态，不标“未连接”。下级拒绝连接或返回错误时立即标出。
- **升级下级控制端**：列表每行的“升级”先显示下级的平台（如 `linux/amd64`）和当前版本，再选择对应平台的 `jarpilot-server` 程序。文件先传到一级，再分片转给下级，由下级按自己“升级控制端”的流程校验、重启，失败自动回滚；页面显示进度和结果。下级重启期间它的机器暂时显示离线，Agent 和业务服务不受影响。**保存的下级账号必须是下级的超级管理员**，否则按钮为灰色，鼠标悬停显示原因（可点“修改”换账号）。已验证可把 0.65.1 的下级升到新版本。

**权限**

- 只有超级管理员能添加、修改、移除、升级下级控制端；管理员可以查看列表和连接状态。
- 一级账号的角色和“机器查看权限”对下级机器同样生效（账号授权里下级机器显示为“下级 · 名称”）；下级保存的那个账号是上限。终端命令仍然只有执行人能看输出和停止。
- 下级机器的分组和顺序由下级控制端决定，一级不能把它们拖进本地分组。
- 下级账号密码保存在一级数据目录的 `children.json`（权限 0600），也包含在控制端备份中，请按敏感资料保管。移除下级只是不再显示和转发，下级控制端及其机器不受影响。

<a id="mcp"></a>
### 🤖 MCP 接入（让 AI 助手操作控制端）

局域网里支持 MCP（Model Context Protocol）的 AI 助手，如 Claude Code、Cursor、Cherry Studio、VS Code，可以连接控制端，用自然语言查看和操作机器：查状态、启停服务、看日志、执行命令、发布 JAR、改配置文件、管数据库等，网页上能做的都能做。

**开启步骤**

1. 超级管理员登录，点主页“控制端信息”里的“MCP 接入”卡片（0.67.2 起；之前是主页上单独的一张卡片），在打开的抽屉里勾选“开启 MCP 接入”。默认还勾选了“仅允许局域网地址”，只接受本机、10.x、172.16–31.x、192.168.x 和 IPv6 内网地址。
2. 填令牌名称（如“张三的 Claude Code”），选绑定账号、权限（与账号相同 / 只读）和有效期，点“生成令牌”。**令牌只显示这一次。**
3. 把页面给出的配置填进 AI 助手：
   - Claude Code：`claude mcp add --transport http jarpilot http://控制端IP:7700/mcp --header "Authorization: Bearer 令牌"`
   - 其他客户端：类型选 Streamable HTTP（有的叫 http），地址 `http://控制端IP:7700/mcp`（设了 `base_path` 要带上，如 `/jarpilot/mcp`），请求头 `Authorization: Bearer 令牌`。

**工作方式**

- 传输方式是 Streamable HTTP，只回 JSON，不建立会话。兼容 MCP 2026-07-28 版本，也兼容 2024-11-05 到 2025-11-25 之间使用 `initialize` 握手的客户端。已用官方 TypeScript SDK 1.32.2 和 1.15.1 实际连接验证。
- 常用操作有专门的工具：列出机器、列出服务、启动/停止/重启服务、查看日志、执行命令（以及继续读取或中断还在运行的命令）。其余功能用“调用控制端接口”工具调用控制端 HTTP 接口，AI 会先用“查询接口说明”查接口和参数。上传文件用“上传文件”工具，单个最多 16 MiB。
- 更大的文件（例如几百 MB 的 JAR）：令牌也可以作为 `Authorization: Bearer` 调用控制端 API，用 curl 直接上传，页面上给出了示例。
- 每个工具的参数和返回、可调用和被禁止的接口、用 curl 直接调用 MCP 的方法、报错和限制，见 [MCP 调用说明](internal/server/mcp_guide.md)。同一份说明在卡片标题行点“调用说明”就能在页面上查看（不需要先开启 MCP 或生成令牌），示例命令里的地址会换成当前控制端的地址。

**权限与安全**

- 令牌以绑定账号的身份操作：角色、操作权限、可见机器都和用这个账号登录网页时相同，下级控制端的机器也一样。
- 只读令牌只能查看，以及读取服务的配置文件和 Nginx 配置；不能读取机器上的任意文件（其中可能有 Agent 令牌和系统密码）。
- 以下操作即使账号有权限，令牌也不能做，只能在网页上操作：修改账号、密码和角色（含重置密码、新建账号）；下载或恢复控制端备份（备份含 Agent 令牌和下级控制端密码）；管理 MCP 设置和令牌；打开机器网页代理和中间件控制台。这样令牌泄露后，撤销它就能收回全部权限。
- 账号权限修改后立即作用于它的令牌，正在执行的调用每发一个请求都会重新检查；删除账号会一并撤销它的令牌；修改密码不影响令牌。
- AI 经 MCP 做的操作在“操作记录”和“操作任务”（进行中、最近完成）里带紫色的“MCP · 令牌名”标签，过滤框输入 `MCP` 可以只看这些记录。修改类操作按网页同样的方式逐个记录；只查看的工具调用每次记一条（如“[机器] 列出机器上的服务”），被拒绝的尝试也会记下（结果 403）。
- 控制端只保存令牌的 SHA-256（数据目录 `mcp.json`，权限 0600，包含在控制端备份中）。令牌泄露时在页面上点“撤销”即可。恢复控制端备份会恢复备份当时的 MCP 设置和令牌，恢复后请检查令牌列表。
- 取消“开启 MCP 接入”后，所有令牌立即失效；重新开启后恢复。
- “仅允许局域网地址”看的是客户端的真实地址：控制端前面有反向代理时，要把代理地址加进 `server.yaml` 的 `trusted_proxies`，否则带转发头的请求无法确认来源，会被拒绝。
- 控制端是 HTTP 时，令牌会在局域网里明文传输，有条件请配置 HTTPS。浏览器的跨站请求会被拒绝；令牌连续输错会被暂时限制，且与登录密码分开计数。
- AI 助手可能执行停止服务、执行命令这类操作。日常使用请给令牌绑定权限合适的账号；只需要查看时用只读令牌。

<a id="configuration"></a>

## ⚙️ 配置项参考

配置中涉及的路径位于**配置所属机器**。`server.yaml`、`agent.yaml` 的手工修改通常需要重启对应程序；面板保存的服务定义主要影响下一次业务启动。

### Server：`server.yaml`

| 字段 | 默认/含义 |
|---|---|
| `listen_addr` | `0.0.0.0:7700`；Web、API、反向 WS 和文件下载入口 |
| `console_port_start` | 默认 `17800`；原生中间件控制台按需占用从此端口起连续 64 个控制端端口 |
| `token` | 首次为空时自动生成；Agent 接入及反向文件下载的共享令牌 |
| `ui_password` | 仅首次初始化用：为空时自动生成初始管理员密码；启动时迁移为 `users.json` 中的 `admin` 账号并清除明文配置 |
| `viewer_password` | 仅迁移旧配置用：非空时创建 `viewer` 只读账号并清除明文配置 |
| `tls_cert_file` / `tls_key_file` | 同时配置启用 HTTPS/WSS |
| `public_url` | 反向文件下载可选基址；正向 TCP 文件传输不使用 |
| `base_path` | 可选的控制台/API/WebSocket 路径前缀，如 `/jarpilot` |
| `allowed_origins` | 额外可信浏览器来源，完整来源不带路径；列表，每项一行以 `- ` 开头 |
| `trusted_proxies` | 可提供 `X-Forwarded-For` 的代理 IP/CIDR；代理必须覆盖该请求头 |
| `dial_agents` | 预置的正向拨号 `host:port` 或 `host:port/路径` 列表 |
| `dial_tls` | 所有正向拨号统一使用 TLS；默认关闭，可对单条地址使用 `tls://` |
| `dial_tls_ca_file` | 控制端信任的 Agent 证书或签发 CA；单条 `tls://` 连接也可在页面直接上传 CRT，上传后优先使用该地址绑定的证书 |

查看 Token：`jarpilot-server token --data-dir /实际Server数据目录`。首次启动前可用 `jarpilot-server ui-password --data-dir /实际Server数据目录` 查看初始密码；启动后密码只保存为哈希，无法查看。忘记密码时，在 Server 机器运行 `jarpilot-server ui-password --reset [用户名] --data-dir /实际Server数据目录`，记下新随机密码并重启 Server 使其生效。请勿把命令输出的凭据粘贴到工单或聊天。

### Agent：`agent.yaml`

| 字段 | 默认/含义 |
|---|---|
| `node_name` | 默认机器主机名 |
| `listen_addr` | 本机 API 默认 `127.0.0.1:7717` |
| `server_url` | 反向控制端地址；纯正向可留空 |
| `token` | 与控制端一致；连接控制端或开放正向控制时应非空 |
| `control_listen` | 正向控制监听地址；空则关闭 |
| `control_ws_listen` | 可选的 HTTP(S) WebSocket 控制监听地址，独立于本地 API 和原始 TCP |
| `control_ws_path` | WebSocket 控制入口的可选路径前缀，如 `/jarpilot` |
| `control_allow` | 可选的正向来源 IP/CIDR 白名单；控制端出口地址固定时建议配置 |
| `relay_allow` | 跳板允许连接的目标 `host:port` 或 `CIDR:port`；空列表禁用跳板 |
| `control_tls_cert_file` / `control_tls_key_file` | 正向监听的 TLS 证书和私钥，必须成对 |
| `tls_ca_file` | 连接 HTTPS/WSS 控制端时的额外 CA，空则用系统 CA |
| `java_home` | Agent 默认 JDK，可由服务级设置覆盖 |
| `nginx` | 反代对象：`type`、`bin`、`prefix`、`conf_dir`、`conf_file` |

Agent 启动前会严格校验 `agent.yaml` 的字段名、地址、端口、Token、白名单与 TLS 配置，并先占用本地 API、`control_listen` 和 `control_ws_listen` 指定的端口。配置错误或端口被占用时直接启动失败，前台运行会返回错误，系统服务启动日志会记录原因；不再出现服务启动成功但控制端口未监听的情况。反向连接的 Server 暂时离线不视为配置错误，Agent 仍会启动并自动重连。

JDK 查找顺序：**服务 `java_home` → Agent `java_home` → `JAVA_HOME` → PATH 中的 java**。

<a id="services"></a>

## ☕ 服务配置与已有进程接管

### 🗂️ 左侧机器分组与排序

未分组的 Agent 显示在左侧“根目录”。管理员可点击“新建分组”创建自定义分组，通过组名旁按钮重命名或删除；点击机器旁“分组”，在下拉框中选择目标组或“未分组（根目录）”。在线和离线机器都可以调整分组。

点击分组标题可展开或折叠。搜索支持机器名称、备注、IP 和分组名称，匹配结果会临时展开；清除搜索后恢复原折叠状态。只读账号可查看、搜索和折叠分组，分组变更需要管理员权限。

管理员可拖动机器旁的排序把手，调整**同一分组内**的位置，根目录也支持。聚焦把手后按 **Alt + ↑ / ↓** 可逐项移动；组名旁的“恢复默认”恢复按机器名称排序。在线、离线机器均可排序，自动刷新不会打断拖动；搜索期间暂停排序，清除搜索后即可继续。跨组移动仍使用机器旁的“分组”按钮。

左侧每台机器显示为紧凑卡片。第一行优先显示自定义备注，没有备注时显示主机名；下方显示 IP、连接延迟、系统平台和运行服务数。过长内容会省略，鼠标悬浮可查看完整文本；完整节点 ID 在机器详情页显示。

每台机器在左侧列表和节点详情中显示连接延迟。Server 每 10 秒通过现有控制通道发起一次轻量请求，显示的是 Server 到 Agent 的请求往返时间（毫秒），包括链路传输、排队和 Agent 响应，并非 ICMP `ping`。探测失败显示“延迟超时”，离线显示“—”；旧 Agent 显示“延迟待升级”。此功能需 Server 和 Agent 都更新到 0.27.0 或更新版本。

自定义分组也可拖动组名旁的把手排序，或聚焦把手后按 **Alt + ↑ / ↓**。**根目录固定在顶部**；“恢复分组顺序”恢复按分组名称排序，不改变组内机器顺序。手动排序后，新建分组追加在最后，重命名保留位置；分组顺序同样由控制端保存并在所有浏览器中共享。

手动顺序按分组保存，新增或移入的机器显示在已排序机器之后；未设置手动顺序的分组使用机器名称排序。若拖动期间分组成员发生变化，页面会提示重新排序，不会把其他组的机器移过来。这只调整控制台的显示顺序，不改变 Agent 连接或服务启动顺序。

删除分组会将成员移回根目录，机器与服务继续保留。分组名称、归属、分组顺序和机器顺序保存在控制端 `node_groups.json`，所有浏览器共享，控制端重启和 Agent 重连后仍保留；折叠偏好保存在当前浏览器。移除离线节点后，其原分组归属及已保存的排序位置仍保留，同一节点 ID 再次接入时恢复；删除该分组会同时清理这类历史归属。迁移控制端时请一并备份此文件。

机器和分组排序只需更新控制端，Agent 无需升级。新版可读取旧的分组文件，首次保存后写入包含排序的新版格式；若要回退到不支持排序的旧控制端，应同时恢复升级前备份的 `node_groups.json`。

### 添加和管理受管服务

右侧添加抽屉的“新建 JAR 服务”标签支持上传新 JAR，也能填写已有 JAR 路径。可以选择只添加或添加并启动。服务名仅允许字母、数字、`_`、`.`、`-`，并以字母或数字开头；中文名称填写在备注中。

新建 JAR 服务的 JVM 参数默认填入 `-Dfile.encoding=UTF-8 -Xms256m -Xmx512m`；可以在提交前改写或清空，不会自动改动已有服务。

上传新 JAR 且“目标机器 jar 路径”留空时，默认放在 Agent 数据目录的 `apps/服务名/服务名.jar`，一起上传的配置文件放在同一服务目录。例如数据目录为 `/opt/jarpilot-agent`、服务名为 `order-api` 时，JAR 位于 `/opt/jarpilot-agent/apps/order-api/order-api.jar`，`application.yml` 位于 `/opt/jarpilot-agent/apps/order-api/application.yml`。不同服务即使配置文件同名也互不覆盖。填写了目标 JAR 路径时，配置文件仍放在所填 JAR 的目录；已有服务的路径不会自动迁移。

节点顶部“添加服务”打开右侧添加抽屉，用于登记目标机器上的 JAR 文件或接管运行进程；抽屉内还可切换到“新建 JAR 服务”“Tomcat（上传官方安装包部署，或登记已有安装）”“部署 Nacos”“缓存服务”和“文件服务”标签。抽屉支持调整宽度、关闭按钮、遮罩和 Esc 关闭；自动状态刷新保留正在填写的内容。切换节点或返回主页时关闭抽屉，后续操作始终绑定打开抽屉时的目标节点。

“修改 → 配置文件”以目录树展示 JAR 所在目录下的文件和子文件夹，点击文件夹按需展开，可查看空目录、深层目录及分页结果。编辑、查看和删除使用完整相对路径；支持新版目录树的 Agent 可在子文件夹内操作，旧 Agent 继续展示其已返回的根目录文件。当前服务正在使用的 JAR、目录、符号链接和特殊文件不能按普通配置文件重命名或删除。

较旧 Agent 尚不支持登记或接管时，该入口默认打开“新建 JAR 服务”，仍可新建服务和添加 Tomcat；登记与接管标签需升级 Agent 后使用。

服务表展示状态、PID、内存、运行时长、重启次数、健康检查和部署路径，支持排序、筛选、批量启停。删除服务会先停止进程，保留日志；不是“不停机解除接管”。

单项“操作”列按服务状态显示按钮：未运行时只显示“启动”；运行中、启动中或等待重试时显示“停止”和“重启”。不适用的按钮直接隐藏，不占用列宽；按钮文字保持原样。

勾选服务行前的复选框，可使用“启动所选”“停止所选”“重启所选”；按钮在勾选后出现。列表上方可搜索服务，并按运行中、异常、已停止筛选。操作前会列出目标节点和实际要执行的服务名单。启动跳过正在运行、启动中或等待重试的服务，停止和重启只处理这些活动状态。

表头复选框只全选或取消**当前筛选结果**，部分选中时显示半选状态。筛选隐藏的勾选项仍计入已选数量和所选操作范围，页面会显示其数量；“清空选择”取消当前节点所有勾选。反向代理不参与服务多选。

勾选按节点保留在当前打开的页面中，自动状态刷新、排序、拖拽和切换节点不会清空；已删除服务会移出选择，新服务不会自动选中。重新加载页面后选择清空。批量操作执行期间重复提交会被阻止，切换节点不会改变已确认的操作目标。

### 🖥️ 分辨率、缩放与服务显示顺序

- 控制台随窗口大小和浏览器缩放调整布局：工具栏自动换行，窄屏表单改为单列；窄屏通过页头“☰ 节点”展开机器列表。页头“状态刷新”控制机器/服务列表的自动刷新；机器详情的“采集频率”旁可点击“刷新”，立即向 Agent 重新读取该机器的服务状态及 CPU、内存、磁盘信息，即使自动刷新设为“暂停”也可使用。

主页和节点页采用独立圆角卡片的岛屿布局，机器信息与服务列表分开显示；控制端近期操作任务在卡片内滚动。主要按钮配有简洁图标，机器、分组和服务的排序手柄使用上下箭头。

0.64.0 起卡片还显示：1/5/15 分钟负载、可用内存、交换分区（Windows 为提交内存）、占用最高的挂载点、每秒读写次数、TCP 连接数与 TIME_WAIT（TW）、受管服务异常数与重启合计、机器与控制端的时间差；负载、交换分区、挂载点、TCP 和时间差需 Agent 0.64.0，采集不到的项不显示。挂载点只统计可写的本地文件系统，不含网络盘、FUSE、只读挂载和容器内部挂载，占比按 `df` 口径；文件数（inode）比空间更紧张时显示“文件数”。时间差在 2 秒内视为一致，5 秒以上变色。控制端信息同样显示这些指标，并有“机器连接”卡片和进程内存、数据目录剩余、在线账号、TLS 证书剩余天数。

机器详情的磁盘容量后紧接磁盘 I/O、网络及受管服务摘要；这些指标以紧凑宽度排布，积累足够采样后在卡片内显示铺满宽度的小折线图。点击“运行中”数量可在抽屉中查看运行中服务的 CPU/内存曲线；抽屉按服务、CPU、常驻内存三列对齐。速率需要两次采样，首次显示“采样中”；CPU 占用以单个核心为 100%，多线程服务可能超过 100%。容量达到 1 TB 后按 1024 进制显示 TB。Agent 机器页与控制端首页的 CPU、内存、物理磁盘卡片直接显示每核柱图、内存环形占比和整块物理盘容量横条，无需打开资源抽屉。CPU 百分比与核心数同排，内存环形图右侧分行显示已用与总计。物理盘横条显示该盘已用空间占总容量的比例，数值为“已用 / 总容量”；物理盘多时可在卡片内滚动，滚动条隐藏；各监控图表靠卡片底部对齐。已用量只统计能明确映射到该物理盘的文件系统；跨盘卷、无挂载卷及旧 Agent 显示“已用不可用”，需要 Server 与目标 Agent 升级到 0.61.5。Linux/Windows Agent 0.59.0 可采集每核 CPU，macOS 当前纯 Go 构建显示不可用；整盘容量支持三平台，需 Server 与 Agent 同时升级到 0.59.1。“系统信息”卡片在原运行时长之外显示 Windows 版本或 Linux 发行版名称、版本、系统位数及内核，Linux 名称取自 `/etc/os-release`（如 CentOS、麒麟、Ubuntu）；控制端本机也采用相同布局。Linux 可额外显示内核 I/O 压力；macOS 暂无可靠的磁盘读写延迟采集，Windows 磁盘性能计数器取不到时也会标示不可用。新监控需要 Server 与 Agent 同时升级到 0.58.0 或更新版本。节点标题按钮顺序为 Agent 日志、机器操作、JDK 管理、添加服务；导入/导出配置位于采集频率左侧。按钮与输入框统一圆角和焦点样式，操作按钮按用途区分颜色。
- 服务表、审计和文件等宽表格在各自区域横向滚动，保留完整列；日志、修改等抽屉会在窗口缩小或放大页面后重新限制宽度。
- 点击服务、状态、PID、端口、内存、运行时长、重启次数列头，依次切换升序、降序、手动顺序；列头也支持 Enter 或空格操作。
- 拖动表头右侧分隔线可调整该列宽度，聚焦分隔线后也可按左右方向键调整；“恢复列宽”回到默认自适应宽度。自定义列宽保存在当前浏览器，所有节点共用，刷新或切换节点后保留；内容过宽时在表格内横向滚动。
- 点击“手动排序”后，列表复选框隐藏、拖动手柄显示，按钮变为“完成”；用鼠标拖动服务名前的 `↕ 拖动`，按蓝色落点线调整位置；也可聚焦手柄后按 `Alt + ↑ / ↓` 上下移动。点击“完成”恢复复选框并隐藏拖动手柄；“恢复默认”回到按服务名排列。
- 列排序和拖动顺序按节点保存在当前浏览器，刷新页面或切换节点后仍保留；未保存过位置的新服务追加到手动列表末尾。自动状态刷新不会中断正在进行的拖动。
- 进入手动排序时会清空当前服务筛选并退出列排序；排序期间批量操作隐藏，切换节点或列排序会退出排序模式，避免隐藏行或自动排序造成位置歧义。反向代理在机器页单独的页签中管理。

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
depends_on: [redis, config-center]  # 示例：需先在同一 Agent 注册这两个服务
start_order: 1
start_delay_seconds: 10
deploy_timeout_seconds: 90   # 发布后验收超时；0 或省略使用默认值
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
- `depends_on` 是同一 Agent 上的服务名。手动或自动启动 A 时，已运行的依赖 B 保持不动；未运行则先启动 B，最多等待 30 秒进入 `running`，再启动 A。B 缺失、失败或依赖成环时 A 不启动。若 A 已运行，重复点击启动不会操作依赖；停止 B 不会自动停止已运行的 A。启动依赖需要 0.37.0 或更新的 Agent，旧 Agent 会拒绝保存带依赖的配置。
- `start_order` 越小越先尝试自动启动；`start_delay_seconds` 是启动后的等待，不是依赖健康就绪检查。依赖启动只等待 `running`，不等待健康检查通过。
- `daily_restart` 按 Agent 本机时间触发。
- `deploy_timeout_seconds` 仅在更新 JAR 时勾选“等待健康验收”后生效，范围 0–600 秒；配置健康检查时默认等待启动宽限期加 60 秒，未配置时默认等待进程稳定运行 10 秒（最多 30 秒）。
- 健康检查支持 TCP 和 HTTP，正常检查间隔约 15 秒；`restart_after_fails: 0` 关闭健康失败自动重启。
- `max_retries: 0` 表示不限重试；稳定运行后会重置连续失败计数。

### 🧩 添加服务：登记文件

节点顶部点击“添加服务”，选择“已有 JAR 文件（只登记）”：

1. 填目标机上的绝对 JAR 路径和唯一服务名。
2. 核对 JDK、工作目录、JVM 参数、应用参数与环境变量。
3. 保存后状态为 `stopped`，不会自动启动；需要时再点“启动”。

该入口默认不开启自动启动和崩溃重启。即使勾选开机自启，本次“登记”操作也不会启动程序。若 JAR 已在运行，应使用下一种模式，避免重复启动。

### 🔗 添加服务：接管运行进程

1. 从节点顶部“添加服务”进入，选择“接手现有中间件”可只看 Nacos、Redis、MinIO、RustFS；普通 JAR 仍在“添加服务 → 接管运行中的进程”。页面自动检索 PID；选择一个 PID 后读取详情，也可手动输入 PID 后点击“读取进程”或按回车。中间件专用入口、Nacos 版本和端口自动识别需 Server 与 Agent 都升级到 0.50.0。因权限不足无法读取的进程可能不出现在列表中。
2. Java/Nacos 进程仍必须明确通过 `-jar` 启动；Agent 校验实际 JAR 文件、真实可执行程序和进程身份。Redis/MinIO/RustFS 进程按可执行文件识别，保存时再次核对该文件与 PID 身份，拒绝接管无关程序或已经变化的进程。
3. 读取成功后，Java 服务名默认取 JAR 文件名，工作目录默认取 JAR 所在目录；Nacos 优先取安装目录，并从 `conf/application.properties` 读取 2.x/3.x 版本与主端口，保存时用于健康检查和后续页面管理。未识别出版本时必须手动选择；接管前确认发行包中的 `bin/startup.sh` 或 `startup.cmd` 存在，以便 Agent 下次按默认 MODE 重启。缓存/文件服务会带入可执行文件、参数和可读取的原工作目录。已手填的服务名和工作目录不会被覆盖。Redis 若使用配置文件，程序参数第一行须为目标机器上真实 `redis.conf` 的绝对路径；Redis 改写进程标题导致无法还原原参数时，页面会要求手动填写此路径，或明确勾选原进程未使用配置文件及额外参数。 若有 Redis 查询权限，可用 `INFO server` 返回的 `config_file` 字段核实原路径；不要把数据库密码贴到工单。不可仅因 PID 仍在运行就按默认参数重启。MinIO/RustFS 必须补齐原管理员账号、密码环境变量，避免重启后使用默认凭据。切换到另一 PID 时，页面会清除上一进程填写的环境变量。
4. 确认接管。保存不停止或重启当前进程；以后通过 Agent 重启时按这里保存的可执行文件、参数、目录和环境变量启动。

接管保留当前 PID 和原有日志输出，不会重启业务或把原 stdout/stderr 重定向到 Agent 日志。无法核实进程身份或目标文件时会拒绝接管。

已有服务表单的 JVM/应用参数按**每行一个参数**填写，包含空格的参数无需拆开。原环境变量不会完整自动恢复，需要核对；下次通过 Agent 启动时使用保存的配置。

Windows 无法读取原进程工作目录时，表单会先填入 JAR 所在目录；如果实际工作目录不同，必须手动改成原目录。原始 `-jar` 是相对路径且无法核实目录时，不能接管。外部进程的停止不会假定其进程组由 Agent 创建，避免连带终止原 shell。

保存前必须填写服务名；接管模式还需成功读取当前 PID，并核对原进程工作目录。缺少信息时，页面会弹出具体原因、定位到需要补填的字段，并在保存按钮上方保留错误提示；读取或保存期间按钮会暂时禁用。取消接管确认不会保存，也不会停止原进程。

Windows 系统服务启动的 JAR，请填写实际 `java.exe` / `javaw.exe` 子进程的 PID，而非服务启动器的 PID。例如 `yx-sso.exe` 拉起 `java.exe -jar D:\Project\sso\yx-sso.jar` 时，应选择后者。读取进程会给出服务名和工作目录默认值；实际工作目录可能与 JAR 所在目录不同，请在接管前核对。

> 🔎 若原程序还有系统服务、守护程序或定时脚本负责自动拉起，请先协调原管理机制，避免两个管理器重复启动。停用外部管理器时也要确认它是否会同时停止业务进程。

### 🧩 机器环境变量（受管服务）

在节点页点击“机器环境变量”，按每行 `KEY=VALUE` 编辑后保存。此设置属于**选中的 Agent**，对它以后启动的全部受管服务生效，包括已接手的 JAR、Nacos、Redis、MinIO 和 RustFS；原来已运行的进程不会改变，需选择合适时间重启对应服务。它不会修改 Windows/Linux/macOS 的系统全局环境变量，也不会改变 Agent 自身的环境。单个服务在“修改”中配置的同名环境变量优先于机器级设置。若未单独指定 JDK，机器级 `JAVA_HOME` 可供后续 Java 服务启动使用。

变量保存在目标 Agent 数据目录的私有 `machine_env.json`，每次启动服务时重新读取。页面保存会检查配置版本，其他人改过后需重新读取再保存。只有超级管理员、管理员和运维角色可查看及修改；旧 Agent 需升级到 0.51.0。导出服务定义不会包含这份节点级环境配置；迁移机器时应单独核对。

### 🕒 离线同步机器时间和时区

超级管理员或管理员在节点页点击“同步时间/时区”，可先查看目标机器的当前时间与时区，再将**当前浏览器所在电脑**的时间和时区同步过去。请先校准这台电脑；JarPilot 不向外网或 NTP 服务器请求时间，控制端机器自身的时钟也不会用作时间源。此功能需要 Server 和目标 Agent 均升级到 0.53.0。

目标 Agent 需要有修改系统时钟和时区的权限：Linux 通常需要 root 或 `CAP_SYS_TIME` 且可使用 `timedatectl`，macOS 需要管理员权限，Windows 需以具有系统时间/时区修改权限的服务账号运行。界面会估计连接延迟，但网络波动会影响精度；同步后若运行中的服务缓存了时区，需安排重启该服务。同步操作记录在控制端操作记录中。

### 💻 远程终端命令

超级管理员和管理员可在在线节点页点击“终端”，向目标 Agent 发送命令并查看输出、退出码和耗时。输入框按 Enter 执行命令、Shift+Enter 换行，也可点“执行命令”按钮。Windows 使用 `cmd.exe /D /C`，Linux/macOS 使用 `/bin/sh -c`；命令以 **Agent 服务进程的系统账号**运行，工作目录为 Agent 数据目录。每条命令独立执行，`cd` 不会影响下一条。0.65.0 起（Server 与 Agent 均需升级）输出随命令运行实时显示，`ping`、`tail -f` 这类不会自己结束的命令可用“停止”按钮或 Ctrl+C 结束（有选中文字时 Ctrl+C 仍是复制）：Linux/macOS 先发中断信号，`ping` 会照常打印统计，2 秒内没有结束或再点一次则强制结束；Windows 直接结束整个进程树。最长运行可选 1 分钟、10 分钟、1 小时，到时自动结束。关闭抽屉或刷新页面不会停止命令，重新打开该机器的终端可继续查看和停止，只有执行它的账号能看到。Agent 停止时结束仍在运行的命令。Agent 保留最近约 1 MiB 输出供读取，页面最多显示约 512 KiB，超出时省略较早的部分；每台机器最多同时运行 16 条命令。不提供键盘输入，`vi`、`top` 这类交互程序不能用（`top -b` 可以）。程序写到管道时可能自行积攒输出：Linux 上含 `|` 的命令在有 `stdbuf`（coreutils）时多数程序按行输出；仍被积攒时用程序自己的参数，如 `grep --line-buffered`、`tcpdump -l`、`mawk -W interactive`。目标 Agent 低于 0.65.0 时仍在命令结束后一次显示，时限 10–120 秒，输出最多 256 KiB。0.67.0 起控制端操作记录保存每条命令的全文（最长 4096 字节），命令结束时再记一条“终端命令结束”，带退出码、是否超时或被中断和耗时（两条用 `command_id` 关联，页面上合并成一行“执行终端命令”，结果列显示退出码和耗时，还没结束的显示“已开始”；旧版 Agent 一次执行完的命令只有一条）；结束状态由控制端在后台读取，浏览器关掉或 AI 没读完输出也照样记下，Agent 不用升级。命令内容只有超级管理员能在操作记录里看到，命令和程序的输出不保存。下级控制端机器上的命令，“终端命令结束”记在下级控制端自己的操作记录里。0.62.14 起，当前浏览器按账号和机器保留最近 20 条已执行命令，供填入重用，不保存输出。此功能需要 Server 和目标 Agent 均升级到 0.56.0；运维、开发和只读角色无权执行。

0.62.25 起，终端、反向代理命令及 SQL 文本输出框右上角的复制图标可复制当前输出。Ctrl+F / ⌘+F 默认查找当前打开的编辑器或结果窗口，也能切换到整个 JarPilot 页面；Enter/Shift+Enter 切换结果，Escape 关闭查找框。

节点标题旁的“机器操作”菜单统一收纳终端、机器环境变量、同步时间/时区和重启机器。菜单项仍按账号角色、Agent 能力与机器重启开关分别控制；已安排重启时可在同一菜单取消，倒计时显示在菜单旁。状态自动刷新不会收起已展开的菜单。

通过不可信网络使用终端时，应为控制连接启用 WSS 或正向 TLS，以验证连接对端并保护页面代码。新版 Server 与 Agent 的应用层加密可防止被动抓包读取命令和输出。命令正文会作为目标机器上的 shell 进程参数出现，因此不要直接在命令中写入密码或令牌。超时会终止受管 shell 进程；若命令主动启动脱离它的后台进程，后台进程可能继续运行。

<a id="deployments"></a>

## 📦 JAR、文件和前端发布

### JAR 更新与回滚

在服务“修改”抽屉上传新 JAR，可勾选其它节点的同名服务进行批量分发。目标 Agent 需要支持安全发布（0.29.0 或更新）。控制端按顺序先发布当前机器，只有它返回成功才继续其它机器；任一台失败，后续机器会跳过。默认成功表示重启请求已被 Agent 接受；勾选健康验收时才等待新服务通过检查。已成功更新的其它机器不会因为后一台失败而回滚，因此批量发布不是跨节点事务。

也可在同一文件选择框一次选择多个 JAR。页面按文件名和服务名、当前 JAR 文件名自动匹配；未匹配的在文件与服务对应表中手动指定，同一个服务不能对应两个文件。每个文件可单独勾选其它在线机器上的同名服务。确认后按文件顺序逐项上传，每个文件先更新当前机器，再逐台更新所选机器；每台分别备份、重启和验收。某项失败时停止后续文件，已成功的服务保持新版本。多文件任务逐个请求，每个文件的传输等待按大小放宽；慢链路等待策略需要 Server 和 Agent 均升级到 0.60.2。0.62.4 起，浏览器中文件使用 2 MiB 分片、最多 3 路并发，失败分片独立重试；新版 Agent 也并发拉取控制端文件块。文件收齐后仍核对 SHA256，旧版页面与命令行上传接口保持可用。0.62.5 起，在浏览器上传或控制端向 Agent 分发文件时，发起者都能在进度条点击“终止上传”；分发中会撤销文件授权，文件传完进入替换和验收后按钮隐藏。

进度条先显示浏览器到控制端的上传百分比，再显示控制端向当前 Agent 分发的字节百分比和批量任务的总百分比；“操作任务”也显示当前目标机器与总进度。文件已传完但 Agent 仍在启动、验收时，总进度最多显示 99%，收到操作结果后才完成。运维、开发等角色只能读取自己的任务进度，管理员仍可查看全部任务。

新版 JAR 的文件选择控件固定在更新抽屉中，自动刷新不会在系统文件选择窗口打开期间替换控件，已选文件和人工对应关系会保留。

```text
接收文件 → 校验 SHA-256 → 检查 JAR class 与所选 JDK 版本
         → 停止原运行服务 → 备份旧 JAR → 替换并启动
         → 等待进程稳定/健康检查通过；失败则恢复旧 JAR
```

每个服务保留最近 5 份 JAR 备份。历史版本回滚会备份当前 JAR、恢复选中版本，随后启动服务；原先停止的服务也会被启动。

JAR 历史版本表格显示备注；对应记录的“操作”列保留“回滚”和“更多”，从“更多 → 填写/修改备注”设置或清空，也可在“更多”中删除备份。更新和回滚时不另填备注。备注最多 500 字，随备份保存在目标 Agent 数据目录，删除或清理备份时一并移除。使用备注需控制端和目标 Agent 均升级到 0.41.0 或更新版本；旧 Agent 仍可正常更新。

有备份管理权限的账号可在“修改 → 历史版本”中对单条 JAR 备份点击“删除备份”。确认框会列出目标节点、服务和文件；删除后该文件不再可用于回滚，操作本身不会停止或重启服务。当前配置仍引用的 JAR 文件不允许按备份删除。

预检读取外层 JAR 的 class 文件版本，并运行所选 `java -version` 比对；例如 class file 61.0 需要 Java 17。低版本 JDK 会在停止旧服务前被拒绝。已有 JAR 的添加表单也会先检查；自定义 `exec`、动态加载代码和内嵌依赖无法完整判断，运行时仍可能发现其它不兼容问题。

0.62.20 起，更新 JAR 默认在文件替换并成功下发重启请求后返回成功，不等待新进程启动或健康检查；服务状态与健康结果稍后在列表查看，后续失败不会因此自动回滚。需要严格发布时勾选“等待健康验收，失败自动回滚”：配置了 TCP/HTTP 健康检查时等待新进程持续运行且检查通过，未配置时等待进程稳定运行约 10 秒。验收失败会停止新进程，从本次备份恢复旧 JAR，并尽量恢复原服务；首次部署没有旧 JAR 时无法自动回滚。只上传而不启动停止状态的服务时不做运行验收。新默认行为需要目标 Agent 更新到 0.62.20；旧 Agent 仍按原方式等待验收。

### 配置文件与前端目录

| 操作 | 行为 |
|---|---|
| 单文件上传/在线编辑 | JAR 配置等普通服务文件通常先生成同名 `.bak`；前端文件更新已有整目录 ZIP 备份，不再额外生成 `.bak` |
| 前端单文件上传 | 更新前自动将整个旧前端目录压缩为 ZIP；只覆盖所选文件，同次更新共用一份备份 |
| 前端文件夹上传 | 先备份旧目录，上传 ZIP 并在校验、解压后完整替换前端目录；旧版哈希资源和 `.bak` 不进入新目录 |
| 重命名前端目录 | 可将 `dist` 改为备份名；服务定义中的目录配置不会自动修改 |
| 查看大文件 | 日志抽屉读取尾部；在线读取编辑限制为 1 MiB |

服务文件相对路径以 `workdir` 为根，未配置则用 JAR 所在目录。`web:0`、`web:1` 对应 `web_dirs` 的第 1、2 个目录。相对路径使用 `/`，拒绝路径穿越、危险设备名及越界符号链接；Web 和反代文件接口限定在配置的操作目录内。

在服务“修改 → 配置文件（jar 同目录）”的文件树中，管理员、运维或开发账号可在根目录或已有文件夹下点“新建文件夹”。普通文件旁的“移动”可从树中选择已有目标文件夹，也可移回根目录；移动后保留原文件名，目标同名文件不会覆盖。正在运行的 JAR、目录和符号链接不能移动。此功能需要 0.26.0 或更新的 Agent。

前端“文件列表”按文件夹树形展示，点击目录展开或折叠，可查看空目录与深层子目录。目录按需读取，每页最多 1000 项，更多内容通过“加载更多”继续读取；自动刷新保留展开状态，并重新加载已展开目录的第一页。普通文件提供下载入口，二进制和超过在线编辑上限的文件也可下载；编辑、删除仍按各自权限显示。操作使用完整相对路径；目录和符号链接不能作为普通文件下载或删除。JAR 同目录的配置文件树和反向代理配置树也提供普通文件下载。下载经控制端按块转发，不要求浏览器直连 Agent；需同时更新控制端和目标 Agent。

树形浏览需要新版 Agent。旧 Agent 返回的已知文件仍会折成树显示，并提示升级；空目录和原接口未返回的深层文件需要升级后查看。API 使用 `GET .../files?scope=web:0&tree=1&path=assets&offset=0` 单层读取目录，响应中的 `next_offset` 用于加载下一页。

### 🗜️ 前端更新自动压缩备份

在“修改 → 前端文件”上传文件或文件夹时，先备份当前所选前端目录的全部旧内容，备份成功后才开始写入。同一次更新只生成一份完整快照。上传文件夹始终打包为 ZIP 并完整替换目录；上传单个或多个文件只覆盖所选文件。首次部署时目标目录不存在或为空，会说明无需备份；备份失败则停止本次更新。完整替换需控制端和目标 Agent 0.62.26 或更新版本。

备份存放在目标 Agent 数据目录的 `backups/<服务名>/web/<目录标识>/`，采用唯一时间戳 ZIP 文件名，按服务和实际前端目录分别保留最近 **5 份**。备份不会写入正在发布的前端目录；面板显示历史备份的时间、大小和完整路径，上传失败后也保留已生成备份的位置。ZIP 内从前端目录根开始保留相对路径。

“最近前端备份”列表显示备注；对应记录的“操作”列保留“回滚”和“更多”，从“更多 → 填写/修改备注”设置或清空，也可在“更多”中删除备份。更新和回滚时不另填备注。备注与备份一起保留、删除，最多 500 字，需目标 Agent 0.41.0 或更新版本。

在“最近前端备份”中点击“回滚”，可把所选目录**整体恢复为该 ZIP 的内容**，备份后新增的文件也会被移除。Agent 会先在旁边的临时目录严格校验并解压 ZIP，再把当前目录压缩备份，最后切换目录；旧 ZIP 和回滚前的当前目录备份都会保留在历史中。JAR 服务不会因此重启，但正在提供的静态文件可能短暂不可用，浏览器缓存也可能需要刷新。损坏的 ZIP、越界路径、符号链接或过大归档会在替换当前目录前被拒绝。此功能需要 0.30.0 或更新的 Agent。

备份列表的“标识”列会标出**最近一次回滚**选中的 ZIP（“回滚目标”）和回滚前自动保存的 ZIP（“回滚前备份”），悬浮可看回滚时间。标识保存在 Agent 数据目录，刷新页面或重启 Agent 后仍可见；再次回滚会更新为最近一次的两份，备份被删除或按保留数量清理后不再显示。显示标识需要 0.31.0 或更新的 Agent。

“最近前端备份”列表中的“删除备份”可删除指定 ZIP，需管理员确认具体目录和文件，前端更新期间按钮禁用。删除成功后列表刷新；与该 ZIP 关联的上传凭据随即失效，不能再凭已删除的备份继续覆盖文件。JAR 与 ZIP 删除均只处理各自备份目录下的单个备份文件，拒绝路径穿越、符号链接和目录；旧 Agent 需升级后才能使用删除功能。

请同时更新控制端和目标 Agent。旧 Agent 不支持此功能时，面板会提示升级并阻止无备份覆盖；支持保留进程升级的节点可使用旁边的“升级 Agent”入口。原有目录重命名、在线编辑和文件删除功能仍独立使用；自动整目录备份针对上传更新，不为普通编辑或删除创建快照。

前端目录下拉框显示实际路径的最后一段，如 `D:\nginx\site\dist` 显示为 `dist`。要更改该文字，选中目录并点旁边“重命名目录”，只填写新文件夹名。Agent 会重命名真实目录、同步更新该服务的 `web_dirs`，并迁移该目录的历史 ZIP 备份；失败时尝试恢复原目录。其它服务也引用该目录时会拒绝重命名。若 nginx 等外部配置引用旧路径，仍需手动修改其配置并按需重载。该同步行为需控制端和目标 Agent 0.42.2 或更新版本。

只想补充识别信息时，可在同一行点击“设置备注”。例如给 `D:\nginx\site\dist` 填“官网首页”，下拉框显示“官网首页（dist）”；留空可清除备注。备注保存在目标 Agent 的服务定义 `web_dir_notes` 中，不改变真实路径、文件夹或 nginx 配置；真实目录改名时备注会跟着迁移。备注最多 100 字，需要控制端和目标 Agent 0.43.0 或更新版本。

前端文件夹更新先在独立临时目录解压、校验，再替换旧目录；新版本未包含的旧资源会被清理。若替换失败，Agent 尝试恢复旧目录。单文件更新仍只覆盖所选文件，其他旧文件保持不动；上传失败时可在“最近前端备份”选择更新前的 ZIP 回滚。备份读取到符号链接、特殊文件、文件变动或不安全的目录关系时会拒绝继续，避免生成不完整或越界备份。

### 跨机前端目录（服务在 A，静态文件在 B）

先让 A、B 两台机器的 Agent 都接入控制端。在 A 的服务行点“修改 → 前端文件 → 关联其他机器目录”，选择 B，填写 **B 机器上的绝对路径**（如 `/opt/nginx/yltpt/referral/dist`），点“保存关联”。B 不需要事先添加普通服务：新版 B Agent 会自动登记一个不启动进程的前端管理条目。也可选择 B 上已有服务及其前端目录。A 服务的 `web_dirs` 仍只表示 A 本机目录；跨机关联由控制端保存在 `remote_web_links.json`，应随控制端数据目录备份。

关联后继续留在 A 的服务“修改”抽屉，在前端目录下拉框选择带 **B 机器名** 的目录。浏览、上传、更新前整目录备份、历史备份备注、回滚、文件下载和删除都发到 B Agent；备份也保存在 B 的 Agent 数据目录。解除关联只清除控制端的关联及自动登记的管理条目，**不删除 B 上的前端文件**。B 离线时不能执行这些文件操作；B Agent 的运行账户还需要有目录读写权限。反向代理仍在 B 节点的“反向代理”行维护，规则指向 A 的服务 IP 与端口；改完先检测配置再重载。此能力需更新控制端和 B Agent；A Agent 无需因跨机目录单独升级。

![A 服务页面直接管理 B 机器的前端目录（演示数据）](docs/images/roles/remote-frontend.png)

API 批量客户端可先 `POST /api/nodes/{节点}/services/{服务}/webdir/backup`，请求体为 `{"scope":"web:0","note":"可选备注"}`，取得 `backup_id` 后，在同次所有 `/file` 上传的 multipart 中传 `web_backup_id`。凭据限当前服务和实际目录，一小时有效，Agent 重启或备份被清理后需重新准备；未传凭据的单次前端上传也会自动备份，错误或失效凭据会阻止上传。直接单次上传前端文件时，也可在 multipart 的 `file` 字段之前传 `note`。`GET .../webdir/backups?scope=web:0` 可列出历史备份。`POST .../backups/note` 和 `POST .../webdir/backups/note` 可按备份文件设置备注；空备注表示清除。

备份删除与前端回滚可由管理员、运维或开发账号执行：`.../backups/delete` 使用 `{"file":"备份.jar"}`；`.../webdir/backups/delete` 和 `.../webdir/rollback` 使用 `{"scope":"web:0","file":"备份.zip","expected_path":"列表返回的完整路径"}`。文件名必须取自对应备份列表；`expected_path` 用于校验目标未改变，不是任意文件访问路径。

服务根作用域保留管理员显式绝对路径读写能力，因此管理权限不是仅限于一个应用目录的沙箱。配置文件和非前端范围的更新仍需按需要自行备份。

<a id="extensions"></a>

## 🧰 JDK、Tomcat、反代与数据库

### ☕ JDK 管理

节点页上传绿色 JDK 的 `.zip`、`.tar.gz` 或 `.tgz`，填写名称，如 `jdk8`、`jdk17`。程序会剥离共同顶层目录，并安装到 Agent 数据目录 `jdk/<名称>/`。

服务可在面板选择已安装 JDK，也可填写机器上现成的 JDK 路径。0.62.9 起可在 JDK 管理页登记机器现有 JDK 的绝对目录；Agent 验证 `bin/java` 后纳入列表和服务下拉框。移除登记只删记录，不删除机器上的 JDK 文件。删除被 Agent 默认配置或服务 `java_home` 引用的 JarPilot 安装 JDK 会被拒绝。**同名安装会替换原目录，不同于受保护的删除操作**；更新正在使用的 JDK 前，应先停止相关业务或用新名称安装并切换。

管理员可在 JDK 管理页给已安装或已登记的 JDK 导入 CRT/PEM/DER 证书。Agent 校验 X.509 格式，先备份该 JDK 的 `lib/security/cacerts`（JDK 8 也支持 `jre/lib/security/cacerts`），再调用本 JDK 的 `keytool` 按别名导入；信任库密码留空时使用 `changeit`。此功能只上传并导入公开证书，不需要 KEY 私钥。已有 Java 进程需要重启才能读取更新后的信任库。上传经现有控制连接传输，目标机器无需外网；给登记的机器已有 JDK 导入证书需 Agent 对其信任库有写入权限，并使用 0.62.9 或更新版本。

“已安装”列表的“手动导入证书”列可展开查看该 JDK 通过 JarPilot 导入的证书别名、名称、签发者、SHA-256 指纹、有效期和导入时间。记录保存在该 JDK 目录的 `.jarpilot-certificates.json`，刷新后仍可查看；更新同名 JDK 会替换整个目录，导入记录和改过的 `cacerts` 都需重新导入。此列表只记录通过 JarPilot 手动导入的证书，不枚举 JDK 原有的全部信任证书。

### 🐈 Tomcat

节点“添加服务 → Tomcat”有两种方式：

- **上传安装包部署**：上传 Apache Tomcat 官方二进制包（`apache-tomcat-版本.zip` 或 `.tar.gz`，不是 `-src` 源码包），也可以是连同应用一起打包的 Tomcat（最大 2 GB；Tomcat 放在包里下一层、旁边还有说明文件等也能找到），填服务名、JDK、HTTP 端口和 JVM 参数，点“只部署”或“部署并启动”。Agent 解压到数据目录下的 `apps/服务名/tomcat/`（去掉外层的 `apache-tomcat-版本` 文件夹），并：
  - 把 `conf/server.xml` 里第一个 HTTP/1.1 连接器的端口改成填写的端口，注释掉的连接器、AJP 和 SSL 连接器不动；
  - 关闭关机端口（`<Server port="-1">`）。Tomcat 由 Agent 启停，用不到它；不关的话同一台机器上的第二个 Tomcat 会因 8005 被占用而启动后立即退出；
  - 默认删除自带的 `docs`、`examples`、`manager`、`host-manager` 应用，保留 `ROOT`（可取消勾选）；
  - 补建 `logs`、`temp`、`work`；Linux 上给 `bin/*.sh` 加执行权限（官方 zip 里的脚本没有执行权限）。

  不选 JDK 时使用“机器环境变量”里的 `JAVA_HOME`；都没有时 Windows 上拒绝部署（`catalina.bat` 必须有 `JAVA_HOME`），Linux 上可用 PATH 里的 `java`。Tomcat 8.5 需要 Java 7+，9 需要 Java 8+，10.1 需要 Java 11+，11 需要 Java 17+。Windows 选 zip，Linux 两种都可以。需要升级 Agent；旧 Agent 只能用下面的方式。
- **使用机器上已有的**：填写目标机上的 `CATALINA_HOME`、JDK、端口和 JVM 参数，Tomcat 本体需提前放到目标机，`server.xml` 不做修改。

两种方式都以 `catalina run` 前台方式托管，`webapps` 配为前端目录，部署后在服务“修改 → 前端与 WAR”上传 WAR。删除服务时，上传部署的 Tomcat 可以连同 `apps/服务名` 一起删除；已有的 Tomcat 安装目录不会被删除。

### Nacos

在节点“添加服务 → 部署 Nacos”上传官方 `nacos-server` ZIP 或 tar.gz 离线发行包，选择 2.x 或 3.x、JDK、主端口和堆内存，再点“部署”或“部署并启动”。Nacos 2.x 需要 JDK 8+；Nacos 3.x 需要 JDK 17+。安装位置为 Agent 数据目录下的 `apps/服务名/nacos/`。部署需要新版 Server 与目标 Agent；旧 Agent 的标签会提示升级。[Nacos 2.x 官方快速开始](https://nacos.io/en/docs/v2/quick-start/)、[Nacos 3.x 官方快速开始](https://nacos.io/en/docs/latest/quickstart/quick-start/)列出了对应运行环境和发行包格式。

Agent 会直接启动并监管 Nacos 的 Java 进程，不调用会将 Java 放到后台的 `startup.sh`；每次启动读取发行包 `startup.sh` 的默认 `MODE`（Windows 可读取 `startup.cmd`），单机时添加 `-Dnacos.standalone=true`。**官方包默认是集群模式，没有外部数据库时无法启动（日志报 `db.num is null`）**；0.64.0 起部署时选择运行模式：“单机，内置数据库”（默认）、“单机，外部数据库”或“集群”，Agent 写入启动脚本的 MODE、`conf/application.properties` 的数据库连接和 `conf/cluster.conf`，数据库见下一段。已有 Nacos 在“修改 → 概览”查看并切换模式，重启后生效；旧 Agent 也可在“文件”里把 `bin/startup.sh` 的 `MODE` 改为 `standalone`。旧版 JarPilot 生成的 Nacos 服务定义会在新版 Agent 重新加载时移除旧参数，已运行进程在下次重启前不受影响。服务列表可启动、停止、重启、查看状态与日志；“修改 → 配置文件”从安装根目录展示 `conf/`、`logs/` 等子目录。部署时填写的主端口会写入对应版本的 `application.properties` 并用于健康检查。部署表单可设置鉴权开关、初始管理员密码和鉴权密钥；切换 Nacos 版本不会清除鉴权勾选，填写初始管理员密码后隐藏“仅部署”，只显示“部署并启动”，成功启动后尝试初始化管理员；各随机生成按钮只在本次部署时填写；3.x 初次部署会为发行包中缺失的鉴权密钥生成随机值并写入该文件。若只部署不启动，可在后续启动后通过命名空间/配置抽屉初始化管理员。请限制安装目录的访问权限。以后若修改 Nacos 主端口，也需同步修改 JarPilot 服务的健康检查目标。为避免只替换单个 JAR 造成版本文件不一致，Nacos 不提供普通服务的 JAR 更新入口；升级完整发行包时请先部署新的独立实例并迁移配置。删除服务定义不会自动删除 Nacos 安装目录和数据，持久化数据仍需按 Nacos 的存储方式单独备份。

**Nacos 数据库**（Agent 0.64.0 起）支持 MySQL、PostgreSQL、Oracle、SQL Server 和达梦，部署时填写，部署后在“修改 → 概览 → 数据库设置”修改，也可改回内置数据库。“测试连接”由目标机器发起，并检查 Nacos 的表是否已建；“建表”执行安装目录 `conf/` 或插件 JAR 里的建表脚本，只在没有同名表时执行，跳过脚本中的 DROP，含存储过程等语句的脚本不执行；Nacos 3.2.4 的 Oracle 脚本有两处 Oracle 不接受的写法（默认值顺序、保留字 `resource`），执行时自动纠正。首次使用外部数据库的顺序是：只部署 → 测试连接并建表 → 启动。保存时旧文件存为 `application.properties.bak`，密码留空表示不变，重启后生效；**不迁移已有的命名空间、配置和用户**，切换前先在 Nacos 控制台导出；集群的每个节点都要改。多个地址、Oracle SID 等写法可直接填 JDBC 地址。

**达梦**只需上传驱动。保存设置时，Agent 读取该 Nacos 自带的 MySQL 数据源映射，生成 `plugins/jarpilot-nacos-dm-datasource.jar`，把它们注册为 `dm` 并改写达梦不接受的写法（反引号、`GROUP_CONCAT`、大字段 `DISTINCT`）；`plugins/` 里已有其它达梦插件时不再生成。建表由 `conf/mysql-schema.sql` 转换成达梦语法。“模式名”留空为账号的默认模式。Nacos 3.2.4 与 2.5.1 已在达梦 8 上实测；数据库须为默认兼容模式，`COMPATIBLE_MODE=2`（Oracle，空串等同 NULL）未验证。

Nacos 自身只支持 MySQL 和内置数据库，其它数据库要求 Nacos 2.2 或更新，并在 `plugins/` 放入数据源插件和 JDBC 驱动，页面会检查并说明缺什么，可在同一处上传：

| 数据库 | 数据源插件 | JDBC 驱动 |
|---|---|---|
| MySQL | 自带 | 自带 |
| PostgreSQL | Nacos 3.2.4 自带 | Nacos 3.2.4 自带 |
| Oracle | Nacos 3.2.4 自带 | 自备 `ojdbc8.jar` 或更新 |
| SQL Server | [nacos-plugin](https://github.com/nacos-group/nacos-plugin) 的 `nacos-mssql-datasource-plugin-ext` 与 `ext-base` | 自备 `mssql-jdbc` |
| 达梦 8 | JarPilot 按 Nacos 版本自动生成 | 自备 `DmJdbcDriver18.jar`（达梦安装目录 `drivers/jdbc`；JDK 8 也可用） |

nacos-plugin 没有发布包，须自行编译与 Nacos 版本对应的提交，不对应时 Nacos 会因缺少表映射启动失败。驱动和插件受各自许可约束，JarPilot 不附带。

在 Nacos 服务行点击“修改”，再选择“打开命名空间与配置管理”。输入 **Nacos 自己的账号和密码**鉴权后，可以查看命名空间、配置列表及配置内容；可新增、修改、删除命名空间，也可新增配置、编辑内容后发布或删除配置。默认命名空间不能删除；修改已有配置会校验读取时的内容版本，避免覆盖他人刚修改的内容。Nacos 2.x 使用其 v2 管理接口（配置列表沿用 2.x 控制台接口），3.x 使用 v3 Admin API；两者的命名空间和配置操作都由目标 Agent 请求本机 Nacos，不让浏览器直接访问 Nacos 端口。[Nacos 2.x OpenAPI](https://nacos.io/en/docs/v2/guide/user/open-api/)、[Nacos 3.x Admin API](https://nacos.io/en/docs/latest/manual/admin/admin-api/)。账号密码只保存在当前打开的抽屉内存中，关闭即清除，不写入服务配置；需要控制端与目标 Agent 均升级到 0.48.0。Nacos 3.x 的命名空间管理要求 Nacos 管理员权限，最终能否读写仍由 Nacos 自身鉴权决定。通过不可信网络传输这些凭据时应使用 HTTPS/WSS 或正向 TLS。

若 Nacos 显示启动成功后又关闭，先在 Agent 机器执行 `jarpilot-agent svc status nacos --data-dir /实际Agent数据目录`，查看状态、重启次数和最近错误。Agent 日志会记录启动 PID、停止/重启请求及进程退出原因；Nacos 自身的错误还可能写在其安装目录的 `logs/` 中。健康检查配置了 `startup_grace_seconds: 45` 时，不会在启动后的第 1 秒触发健康失败重启。不要仅凭 Nacos 的 Spring WARN 或关闭日志推断原因。

Nacos、MinIO、RustFS 的服务行还可点击“页面”，在新窗口使用中间件自己的完整 Web 控制台。浏览器访问控制端新增的独立端口，控制端经已有 Agent 控制连接转发到 Agent 本机中间件；Agent 无需开放新端口，控制端也无需能直连中间件。Nacos 2.x 使用其主端口和 `/nacos/`；3.x 独立控制台默认 8080，若在 `conf/application.properties` 修改 `nacos.console.port`，转发会读取该值，与注册/API 主端口分开。[Nacos 3.x 端口说明](https://nacos.io/en/docs/latest/manual/admin/deployment/deployment-overview/)。

接手现有 RustFS 时，若原命令未写 `--console-address`，Agent 会优先使用服务/机器环境变量 `RUSTFS_CONSOLE_ADDRESS`；未配置时，可采用健康检查端口（仅当它不同于 S3/API 端口），再退到 RustFS 默认控制台端口 `9001`。若健康检查指向 S3/API 端口（常见为 `9000`），不能把它用于打开页面。控制台被 `RUSTFS_CONSOLE_ENABLE=false` 禁用时，页面会直接提示。

控制端默认从 `17800` 开始为已打开的页面分配端口，最多 64 个，可用 `server.yaml` 的 `console_port_start` 修改起始端口。浏览器须能访问控制端这些端口；若 Server 监听 `127.0.0.1`，新端口也只监听本机。启用 Server TLS 时新端口复用相同证书；证书须匹配浏览器访问的主机名。若主面板仅通过外部 HTTPS 反代访问，应同时为页面端口配置可访问的 HTTPS 转发或让 Server 自身启用 TLS，否则安全会话 Cookie 无法在 HTTP 页面端口使用。新版加密登录通过一次性票据为新窗口建立独立页面会话，票据不交给中间件；页面每次请求仍检查 JarPilot 登录会话及服务操作角色。进入中间件后，其内部权限由中间件自身账号控制。Redis 没有自带 Web 控制台，仍通过 JarPilot 的数据库抽屉管理。旧 Agent 若不支持此转发，点击时会显示具体错误；正向 TCP/WebSocket 的 0.49.0–0.49.3 Agent 可由新版控制端直接尝试转发。

### 缓存服务与文件服务

“缓存服务”可部署 Redis 或达梦新云缓存数据库 CDM；“文件服务”可部署 MinIO 或 RustFS。上传的是**与目标机器系统、CPU 一致的程序文件**（如 `redis-server`，Windows 为 `.exe`），Agent 将它放到 `apps/服务名/bin/` 并直接监管前台进程。选择“部署并启动”后可从服务列表启停、重启、查看状态与日志；程序目录里的配置文件可在“修改 → 配置文件”查看或编辑。Redis 使用生成的 `redis.conf`，固定以前台模式运行并开启 AOF；MinIO 与 RustFS 的监听端口、控制台端口、数据目录和管理员凭据写入受管服务配置。

0.64.0 起也可以直接上传含该程序的安装包，Agent 取出程序后安装，旧 Agent 只接收程序文件本身：

| 产品 | 可上传 | 说明 |
|---|---|---|
| Redis（Linux） | `redis-server`、`.rpm`、`.zip`、`.tar.gz` | 如 [Redis 官方 8.0.6 el8 RPM](https://packages.redis.io/rpm/rockylinux8/amd64/redis-8.0.6-1.x86_64.rpm)（需 glibc ≥ 2.28 和 OpenSSL 1.1）。只安装 `redis-server`，不含 RedisJSON 等模块 |
| Redis（Windows） | `redis-server.exe`、`.zip` | 同目录的 DLL 一并安装 |
| 达梦新云 CDM | 达梦官方 `.rpm`，或安装目录打成的 `.tar.gz` / `.zip` | 仅 Linux，按 CPU 选择 x86 或飞腾/鲲鹏版 |
| MinIO、RustFS | 程序文件、`.rpm`、`.zip`、`.tar.gz` | — |

redis.io 和 GitHub 上的 `redis-x.x.x.tar.gz` 是**源码**，须编译后上传 `src/redis-server`；误传源码包、系统或 CPU 不符的程序、非程序文件时，Agent 会说明原因并拒绝，不留下残余文件。安装前 Agent 还会在目标机器上试运行一次 `--version`：内存页大小不符（如 64K 页的 ARM64 机器）、缺动态库、系统库版本过低、CPU 指令不支持、磁盘以 noexec 挂载等问题当场报出并取消部署；CDM 只在明确无法运行时拒绝。RPM 只解出文件，不执行包内脚本、不登记到系统 RPM 库；xz/zstd 压缩的 RPM 需要目标机器有 `xz`/`zstd` 或 `rpm2cpio` 命令。

**达梦新云缓存数据库（CDM）** 安装在 `apps/服务名/cdm/`，实例配置为 `apps/服务名/cdm_server.ini`：以安装包内的 `cdm_server.ini` 样例为底，只改写 `bind`、`port`、`daemonize no`、`dir`、`requirepass`，并把样例中的 `/opt/dmncdb/cdm` 换成实际目录，其余（包括持久化策略）保持厂商默认。授权文件可在部署时选择，原文件留作 `cdm_server.key.bak`；以后更换时，停止服务，在“机器操作 → 机器文件”打开 Agent 数据目录下的 `apps/服务名/cdm/bin`，上传新的 `cdm_server.key` 并勾选覆盖（原文件留 `.bak`），启动后用 `info license` 核对。程序和数据目录不能含空格。CDM 兼容 Redis 协议，在数据库连接中按 Redis 类型添加即可管理。当前只部署单机实例，不含主备集群和监视器。实现依据[达梦官方安装手册](https://www.dameng.com/upload/file/20251031/%E8%BE%BE%E6%A2%A6%E7%BC%93%E5%AD%98%E6%95%B0%E6%8D%AE%E5%BA%93-%E5%8D%95%E6%9C%BA%E3%80%81%E4%B8%BB%E5%A4%87%E5%AE%89%E8%A3%85%E6%89%8B%E5%86%8C.pdf)，**尚未用真实 CDM 安装包验收**，首次使用请先在测试机验证。

[Redis 前台运行说明](https://redis.io/docs/latest/operate/oss_and_stack/management/admin/)、[MinIO 服务命令](https://min.io/docs/minio/linux/reference/minio-server/minio-server.html)、[RustFS CLI 参数](https://docs.rustfs.com/en/reference/cli)。

0.64.0 起 Redis 与 CDM 的“修改”页为专用页面，显示连接地址、密码状态、内存、持久化、数据目录与失败原因。“编辑配置”直接读写 `redis.conf` / `cdm_server.ini` 中的监听地址、端口、密码、内存上限与淘汰策略、AOF、RDB 快照、最大连接数和空闲超时，只改写有变动的参数，旧文件存为 `.bak`，重启后生效；其它参数用“编辑 redis.conf”。改端口或监听地址时，健康检查若仍指向原地址会自动跟随。**已有数据的实例不要直接在这里把 AOF 从关闭改为开启再重启**：Redis 启动时只从 AOF 加载，原有 RDB 数据不会载入，应先在数据库控制台执行 `CONFIG SET appendonly yes` 并等重写完成。页面保存前会再次提示。修改密码后，应用和数据库连接中的密码需同步修改。只升级 Server 即可使用这些页面。

服务启动失败或退出的原因（如没有执行权限、程序与 CPU 不匹配、退出码或信号）会写入服务日志，需 Agent 0.64.0。“机器文件”上传的新文件没有执行权限，用它替换程序文件后需在目标机器执行 `chmod +x`。ARM64 机器若报 `<jemalloc>: Unsupported system page size`，说明程序不支持该机器的内存页大小（`getconf PAGESIZE` 查看），需换用支持 64K 页的构建。

默认监听 IP 为 `127.0.0.1`；需要远程访问时可填写实际网卡 IP 或 `0.0.0.0`，同时检查防火墙和服务自身认证。密码留空时 Agent 会生成随机初始密码，并在部署成功后显示供复制；文件服务的管理员账号也可自动生成。Redis 密码保存在程序目录的 `redis.conf` 中，文件服务凭据保存在 Agent 的服务定义中；请限制 Agent 数据目录访问。持久化数据默认放在数据目录下的 `cache/服务名`（Redis）或 `storage/服务名`（MinIO/RustFS），与程序文件树分开；也可指定其它绝对路径。删除受管服务定义不会删除数据，数据备份和完整程序升级需按对应产品流程处理。RustFS 官方将 Windows 构建定位为开发调试用途，生产环境建议 Linux。[RustFS 安装说明](https://docs.rustfs.com/en/installation)。

**重置 RustFS 管理员密码**：服务“修改 → 概览 → 重置管理员密码”，填新密码（12–128 位，不能含换行，与部署时要求相同；可点“随机生成”），保存后可勾选立即重启 RustFS 使其生效。改的是这个服务启动时的环境变量 `RUSTFS_SECRET_KEY`，管理员账号不变；接管时密码写在启动参数 `--secret-key` 里的，会移到环境变量里（操作记录里显示为“（已隐藏）”）。密码来自文件（`--secret-key-file` 或 `RUSTFS_SECRET_KEY_FILE`）时不能在页面上改，请修改那个文件。RustFS 存储的数据不依赖管理员密码（IAM 数据由单独的 `RUSTFS_IAM_MASTER_KEY` 保护），重启后数据照常可用；用旧密码连接的程序要改成新密码，已签发的临时凭证会失效。新密码只在保存后显示一次。需要“修改与删除服务”权限，重启还需要“启动、停止、重启服务”；只需升级控制端，0.67.1 的 Agent 即可使用。MinIO 暂不提供此功能。

0.67.1 及更早的版本部署 RustFS 时，启动参数写的是 `--console-enable true`。RustFS 的 `--console-enable` 是不带值的开关，后面的 `true` 被当成第二个数据目录，即程序目录下的 `true` 文件夹。RustFS 1.0 起要求多个数据目录在不同的物理磁盘上，于是报 `local erasure endpoints must use distinct physical disks` 并拒绝启动。0.67.2 起 Agent 部署时不再带这个 `true`；已有的 RustFS 服务在 Agent 启动时自动修正，前提是程序目录下的 `true` 文件夹不存在或是空的。如果这个文件夹里已有数据（旧版 RustFS 把它当作第二块盘用过），Agent 不会改动，并在 Agent 日志里提示：去掉它会让 RustFS 少一半数据盘，需要先按 RustFS 的方法迁移数据，再换 RustFS 版本。

### 🐳 容器服务（Docker / Podman）

需要 Server 与 Agent 均为 0.65.0，目标机器已安装并运行 Docker（或 Podman），Agent 的系统账号能使用它（通常以 root 运行；非 root 账号须加入 `docker` 组并重启 Agent）。JarPilot 不安装 Docker，也不管理 Compose 文件。**能部署容器等于能在该机器上以 Docker 的权限运行程序**，对应角色权限里单独的“部署容器”，运维和开发角色默认拥有。

点击机器标题“添加服务”右侧的“部署容器（Docker）”（蓝色按钮，只显示容器部署），或“添加服务 → 容器”。表单分两个标签：默认的“命令”可粘贴现成的 `docker run` 命令，点“填入表单”拆到各项，也可以直接部署；“其他”里是镜像来源、服务名、端口、挂载、环境变量和监管等各项。直接部署时如果有需要补填的项，会自动切到“其他”。镜像来源：

| 来源 | 说明 |
|---|---|
| 上传镜像包 | `docker save` 导出的 `.tar` / `.tar.gz`，最大 2 GB。`docker export` 导出的是容器文件系统，不能用。 |
| 机器上已有的镜像 | 从列表选择，可点选镜像声明的端口和数据目录。 |
| 机器上的镜像包文件 | 填绝对路径，大小不限，适合超过 2 GB 的镜像。 |
| 从镜像仓库拉取 | 如内网 Harbor。账号密码只用于这一次，不写入机器的 Docker 登录信息。使用 HTTP 或自签证书的仓库须先在该机器的 Docker 中配置。 |

端口映射、目录挂载和环境变量每行一个，写法与 `docker run` 的 `-p`、`-v`、`-e` 相同；“命令”标签可把现成的命令拆到各项。挂载来源有三种：`./` 开头放在服务目录（`apps/服务名`，可在“修改 → 文件”上传和编辑）、`/` 开头是机器上的路径、只写名称是 Docker 数据卷。先“只部署”，上传配置文件后再启动，适合需要挂载配置文件的镜像。其它 `docker run` 选项填到“更多设置 → 其它参数”；`--name`、`--restart`、`-d`、`--rm` 由 JarPilot 管理，不能填写。

容器名就是服务名，重启策略固定为 `no`，崩溃重启、开机启动、启动依赖和定时重启由 Agent 的监管设置负责。容器由 Docker 运行，**Agent 停止、重启或升级时容器继续运行**，Agent 起来后自动恢复监管；开机时 Docker 比 Agent 晚启动会持续重试，不计入失败次数。日志直接读取容器输出；Docker 默认的 json-file 日志自动限制为 3 个 20 MB，不能在页面清空，“启停记录”里是 Agent 记下的启动和退出原因。Linux 上内存与 CPU 按整个容器统计；macOS 和 Windows 的 Docker Desktop 在虚拟机里，不显示 PID 和资源占用。

修改配置保存后，下次启动或重启时重建容器：先改名保留旧容器，新容器启动成功才删除，失败则恢复。**没有挂载出来的文件不会带到新容器**；镜像用 `VOLUME` 声明、又没有挂载的目录是匿名数据卷，会自动带过去。“修改 → 镜像”更换镜像时，新镜像不能正常运行、或健康检查不通过，会自动恢复原来的容器和镜像；保留最近 5 个历史镜像可以切回。镜像按 ID 固定，重新导入同名标签不会改变正在运行的版本。旧镜像占用的磁盘不会自动清理。

删除服务默认只移除登记，容器停止后保留；选择“同时删除文件”可勾选容器、数据卷、镜像和服务目录，其它容器正在使用的镜像和数据卷不会删除，`/` 开头挂载的目录只列出、不删除。降级到 0.65.0 之前的 Agent 时，容器服务的定义会保留但不显示，容器照常运行，升级回来后恢复。

### 🌐 nginx / crest

节点的反向代理管理支持配置路径、配置文件编辑/上传、程序上传、检测、重载、启停和日志。`type: nginx` 使用 `prefix` 和默认 `conf/`；`type: crest` 使用 `conf_file`，配置目录默认取该文件所在目录。

“反向代理 → 设置”顶部先选部署方式：

- **上传安装包部署**（机器上还没有 nginx / Crest 时，未配置的机器默认是这一项）：选类型，填安装目录（如 `D:\nginx`、`/opt/nginx`，不存在会创建），选安装包，点“部署”。nginx 上传官方 Windows 版 zip（nginx.org 下载的 `nginx-版本号.zip`），外层的 `nginx-版本号` 文件夹会自动去掉；Crest 上传 `crest.exe`（或 `crest`）程序文件，或包含它的 zip。页面先显示将设置的程序、前缀和配置路径；Agent 解压后自动保存这些路径，并建好 nginx 运行需要的 `logs`、`temp` 目录。安装目录里已有文件时先询问，确认后才用安装包里的文件覆盖同名文件（包括 `conf` 里的配置文件），不在安装包里的文件保留；包里找不到程序时报错，并删除这次新建的目录。默认勾选“部署后检测配置，通过后启动”，结果显示在管理页的输出框里。Linux 上一般用系统软件包安装 nginx，再选“使用机器上已有的”。需要目标 Agent 为 0.67.1 或更新版本，旧 Agent 的“部署”按钮为灰色。
- **使用机器上已有的**：查找正在运行的进程，或手工填写路径后保存。“上传程序文件”用于更新已有程序。

“可执行文件”须填写程序文件本身，例如 `/app/nginx/sbin/nginx`，不能填写安装目录 `/app/nginx/`；后者可填在 nginx 的“前缀目录 -p”。0.62.21 起 Agent 会在保存和执行前识别误填目录，并对不可执行文件给出明确错误。

nginx 的错误日志、pid 文件和临时文件常常写在前缀目录下的 `logs`、`temp` 里（Windows 版都是）。复制程序或用浏览器上传文件夹时会丢掉这两个空文件夹，nginx 就会报 `CreateFile() "…\logs/error.log" failed (3: The system cannot find the path specified)` 而起不来。现在 Agent 在保存设置、上传程序以及检测、启动、重载之前，按 `nginx -V` 的编译选项检查这些目录，缺了就建好，并在结果里列出；用系统软件包安装、路径为绝对路径的 nginx 不受影响。启动时最多等 3 秒：程序这期间退出就按退出码报告成功或失败并显示它的输出（如端口被占用）；还在运行就算启动成功（Windows 版 nginx 和 Crest 都在前台运行，原来会一直等到超时）。

Crest 运行后，服务列表的“反向代理”行和管理抽屉提供“页面”。先在“反向代理 → 管理 → 设置”填写 Crest **完整管理页面 URL**（`console_url`），格式如 `http://127.0.0.1:8899/ui?token=<Crest 令牌>`。请从 Crest 启动输出复制此地址，勿填写业务监听端口；JarPilot 不会把 `crest -s status` 的业务 `listening=` 地址当作管理页面地址。URL 仅保存在 Agent 的私有配置文件中，普通反向代理查询不会回显令牌；修改设置时留空会保留旧 URL，也可勾选清除。页面经现有 Agent 控制连接转发，无需控制端或浏览器直连 Crest。需要 Server 与该节点 Agent 均升级到 0.53.2；JarPilot 返回的独立页面端口需能从浏览器访问控制端。此入口对超级管理员、管理员和开发角色开放，Crest 未运行或管理页面 URL 未配置时不可用。

“配置目录文件”使用目录树展示，点击文件夹可展开、折叠，支持空目录、深层配置和“加载更多”（每次最多 1000 项）。每个普通文件夹旁有“上传文件”“重命名”“删除”：上传会把所选文件直接放入该文件夹，不使用上方“目标子目录”输入框；重命名只改当前文件夹名，目标同名时拒绝覆盖；删除会递归移除该文件夹及全部内容，操作前必须确认完整路径。普通文件旁有“重命名”和“下载”，只改当前文件名且不覆盖同名目标；目录、符号链接和特殊文件不能按普通文件重命名或下载。根目录仍用顶部“上传文件”，不能通过目录树重命名或删除。目录按需加载，刷新保留展开状态；nginx 和 crest 均以当前配置目录为根，文件编辑、删除使用完整相对路径。符号链接目录不提供上述目录操作。修改名称后若反代规则引用旧路径，请同步修改规则，再检测配置并重载；下载、重命名和目录管理需要新版 Agent。

树形浏览需要新版 Agent；旧 Agent 的已知文件会折成兼容树并显示升级提示。节点或配置切换后，过期读取结果不会覆盖新页面；正在进行的文件操作与保存、检测、重载绑定原目标节点。API 为 `GET /api/nodes/{节点}/nginx/files?tree=1&path=conf.d&offset=0`，不带 `tree=1` 时保留原文件列表接口。

文件保存后应先检测，再重载。反代操作只执行配置程序的固定动作；单独通过反代“启动”拉起的程序，不自动获得普通受管服务的崩溃重启策略。需要完整监管时，应另行注册为受管进程。

### 删除服务与文件

服务行或“修改”抽屉点“删除”，默认只从 JarPilot 移除服务，程序、数据、备份和日志都留在机器上。选择“同时删除文件”后，Agent 列出该服务的文件供勾选（默认只勾程序；程序目录里有服务数据时标明并且不勾，如 Nacos 的内置数据库），输入服务名确认后才删除，**无法恢复**。可删除的只有：Agent 数据目录下 `apps/`、`cache/`、`storage/`、`backups/` 中以服务名命名的目录、该服务的 JAR 文件（不动同目录其它文件）、服务的前端目录和服务日志。被其它服务或反向代理使用、符号链接、系统目录、部署时另行指定的数据目录、接管的 Nacos/Tomcat 安装目录不会删除，并在窗口中说明原因。需 Agent 0.64.0，旧 Agent 只能移除登记。

### 磁盘挂载（Linux）

点机器页“物理磁盘”卡片，或“机器操作 → 磁盘与挂载”。未挂载但已有 ext2/3/4、xfs、btrfs 文件系统的盘直接挂载；没有任何文件系统、分区表或数据签名的空盘，选择 xfs/ext4、输入设备名确认后格式化并挂载。挂载目录可以直接填写（不存在会创建）、点常用目录，或逐级浏览选择；已有目录必须是空的，系统目录和符号链接会被拒绝。勾选“开机自动挂载”时按 UUID 写入 `/etc/fstab`（`defaults,nofail`，磁盘缺失不影响开机），写入前备份为 `/etc/fstab.jarpilot-时间.bak`，系统读不回该行则自动撤销。已挂载但没有写入 fstab 的盘会标出“重启后失效”，可一键设为自动挂载。

LVM、软 RAID、加密卷、交换分区、根盘、只读盘和带分区表的盘只显示，不提供修改。需要 Agent 0.64.0 且以 root 运行，机器上有 `lsblk`、`wipefs`、`blkid`、`mount`、`findmnt`（util-linux 自带）；仅超级管理员和管理员且有“执行终端命令”权限的账号可用。

### 🗄️ Redis / MySQL / PostgreSQL / Oracle / SQL Server / 达梦

在节点页添加连接，点击“查询”进入数据库抽屉，可切换可视化数据管理和命令控制台。数据库连接由该节点 Agent 发起，所以 `127.0.0.1` 指 Agent 本机，可访问只允许本机连接的数据库。新增连接不能覆盖已有同名连接；编辑时默认保留密码，勾选“修改密码”后留空才表示清空。拥有数据库菜单查看权限的账号可查看列表中的实时连通状态并点击“测试”重新探测，不因此获得编辑或 SQL 权限。Redis 支持 ACL 用户名和密码。

机器页“机器操作 → 机器文件”按角色的“查看与管理机器文件”权限开放，可浏览目标机器的绝对目录树、复制文件路径、查看和编辑 1 MB 内的 UTF-8 文本、重命名、下载和删除普通文件。可把本地文件上传到当前目录；默认拒绝覆盖同名文件，明确勾选覆盖后会保留 `.bak` 备份。上传使用分片传输和进度区的终止按钮。此功能需 0.62.6 或更新的 Server 和 Agent。

0.62.9 起，文件行显示“查看、下载、复制路径、更多”，更多下拉包含编辑、移动、重命名、删除；文件夹行显示“展开、进入、复制路径、更多”，更多下拉包含上传、ZIP 下载、重命名、递归删除。文件和文件夹删除均显示完整路径让用户确认，后端再次校验；磁盘根目录与顶层系统目录不可删除。浏览器与 Agent 的文件分片并发上限提高到 5 路。

0.62.13 起，机器文件、服务文件和反向代理文件下载最多并行读取 64 个 256 KiB 分块，再按原文件顺序输出到浏览器。页面显示下载进度；下载文件夹时仍由 Agent 先生成 ZIP，完成后清理临时包。远端延迟较高时，并行读取可减少逐块等待，但下载仍受链路总带宽影响。下载内容不写入控制端磁盘；0.63.1 起单个下载在控制端内存中最多保留 256 个尚未发给浏览器的分块（64 MiB），某一块迟到时不再继续读入后面的内容。

0.63.1 起机器文件树在图标左侧用 ▸/▾ 展开收起文件夹（点名称也可），不再有“展开”按钮；点文本文件名直接查看，“复制路径”只在文件上提供。顶部路径框随展开、收起变化，“上传文件”“上一级”以它为准。

0.66.0 起在机器文件树里点右键会打开 JarPilot 自己的操作菜单（替代浏览器菜单）：文件和文件夹的菜单包含查看、编辑、下载、上传、复制路径、移动、重命名、删除等全部操作，另有“新建文件夹”（在文件夹上建在其中，在文件上建在所在文件夹，在空白处建在当前文件夹）。键盘可用 Shift+F10 或菜单键打开，方向键选择，Esc 关闭；触屏上长按打开。文件树每行只显示名称、大小和时间，不再有右侧的操作按钮，操作都在右键菜单里。新建文件夹需目标 Agent 为 0.66.0，旧 Agent 上该项为灰色。

0.62.14 起，下载进度显示在右上角“下载”浮层列表，可终止下载、重新下载并查看当前账号最近 10 条记录。刷新页面会把进行中的下载标为“已中断”；重新下载从头开始。只保存文件名、来源和请求地址，不在浏览器记录文件内容。

0.62.15 起，控制端经跳板机接收数据时会预取代理读取分块，减少小缓冲区造成的往返次数。若 Xftp 与 JarPilot 对同一文件的速度仍有明显差异，可在下载列表查看实际速率，并结合机器延迟、是否经跳板机及链路负载继续定位。

0.62.10 起，某台 Agent 升级期间该机器的程序、文件和服务变更操作会被拒绝，节点页显示“Agent 升级中”；已开始的变更完成后才能启动 Agent 升级。失败时解除锁定，成功时等待新 Agent 重新上线。0.62.12 起，跳板机承载的下级控制连接和临时代理流量不计入业务变更，允许在下级升级完成后升级跳板机。

0.62.11 起，浏览器分片与 Agent 文件块拉取按吞吐和重试情况调整并发路数；“操作任务”的“当前并发”列显示分发阶段的路数。0.67.2 起改为按排队延迟调整，上传时页面照常可用：每一块从请求到收到的时间若比最快的一块多出 100 毫秒以上，说明链路已满、数据开始排队，就减少同时传输的块数；没有排队时才增加。链路满了以后再多传只会加长队列，而页面发给机器的命令就排在这个队列后面。Agent 拉取从 2 路起步、最多 64 路；浏览器上传从 2 路起步、最多 4 路（浏览器对同一地址最多开 6 个连接，要给页面自己的请求留出连接）。在 10 Mbps 链路上分发 25 MB 时，页面对这台机器的操作从等待 1–11 秒降到 0.4 秒以内，传输时间不变。链路很慢时，页面命令仍要等正在传的那一块传完（Agent 一块 256 KiB，浏览器一块 512 KiB）。数据库端口代理单条最多 64 个并发客户端、全部数据库代理合计最多 192 个；机器网页代理单页最多 64 个并发连接，Agent 共享转发连接最多 256 个。链路总带宽、丢包和磁盘写入仍可能成为瓶颈，并发增加不保证必然提速。

“机器操作 → 网页代理”可通过控制端与 Agent 打开该机自身 IP 的 HTTP 页面（默认 `127.0.0.1`），适用于只监听本机的管理网页。需“代理机器本机网页”角色权限和加密控制通道；每次手动开启，无连接 10 分钟或运行满 2 小时自动关闭，也可手动关闭。控制端会监听一个临时页面端口，浏览器须能访问该端口；首次打开使用一次性票据建立页面会话。

0.62.23 起，拥有角色权限时即使目标 Agent 暂不具备网页代理条件，也可打开抽屉查看具体原因；只有 Agent 在线、支持该功能且控制通道已加密时才能实际打开页面。

0.62.19 起，同一代理页面的 HTTP 资源请求可复用短时上游连接，减少重复的 Agent relay 建连；新版 Agent 支持一次读取最多 128 KiB，上游连接空闲 20 秒后释放。网页代理仍受链路带宽、目标页面资源数量和 Agent 延迟影响。

具有数据库菜单和“数据库端口代理”操作权限、且获准查看目标机器的账号，可在“数据库连接 → 端口代理”中选择一条已保存连接，填写允许访问的客户端 IP 或 CIDR（如 `192.168.2.30`、`192.168.2.0/24`），点击“开启代理”。控制端在所有网卡上分配随机 TCP 端口，页面显示 `控制端地址:本次端口`，数据库客户端使用该地址和数据库账号连接；Agent 连接到所选配置中的目标主机和端口。可同时开启最多 16 条不同连接，每条最多 64 个客户端，全部代理合计最多 192 个客户端；同一条连接关闭后可重新开启并获得新端口。10 分钟没有传输数据或运行满 2 小时会自动关闭，页面显示两种剩余时间；手动关闭与控制端重启也会立即释放端口，不自动恢复。使用前请放行本次随机端口的控制端防火墙规则。此功能需要新版 Server 与 Agent 且两者控制通道已加密；客户端到控制端的原生 TCP 协议仍由数据库自身负责认证和加密配置。跨盘或多地址重定向的数据库协议需在实际客户端验证。

SQL 控制台可用分号分隔 2–20 条 SQL 语句，按该数据库自己的引号和注释规则拆分（如 MySQL 的 `#` 注释与反斜杠转义、PostgreSQL 的 `$$`、SQL Server 的 `[名称]`）。新版 Agent 会在同一数据库事务中按顺序执行，任意一条失败就回滚之前的语句；成功后逐条显示查询或影响行数。批量事务只接受 SELECT、SHOW、DESCRIBE、EXPLAIN、INSERT、UPDATE、DELETE、MERGE；DDL、显式 COMMIT/ROLLBACK、存储过程和客户端 `DELIMITER` 等需单独执行，避免无法回滚的操作。MySQL 非事务型表（如 MyISAM）不提供数据库级回滚保证；要使用批量事务，应确保相关表使用事务型引擎。0.62.11 起同一网页执行窗口可同时运行最多 64 条独立只读 SQL，结果分别保留；写入和批量事务等待当前窗口的只读查询结束，并在 Agent 上独占该连接。Redis 命令保持原行为。此功能需要更新控制端和目标 Agent。

**达梦 DM8 连接**默认端口为 `5236`，填写用户名和密码；“库/模式”可选填登录后的默认 Schema。连接由目标 Agent 发起，页面支持测试连通性、版本读取和 SQL 控制台的查询与写入；达梦暂未开放可视化表格增删改查，SQL 写入仍受账号权限与页面确认约束。连接测试失败时，原因会直接显示在连接行；不同平台的公开驱动副本对密码特殊字符采用各自兼容的连接串格式。公开 Go 驱动副本被编入离线 Agent：常规平台与 32 位平台使用兼容各自工具链的不同副本；达梦官方说明 Git 托管副本并非官方维护版本。

**PostgreSQL 与 SQL Server 连接**（Agent 0.64.0 起）默认端口 5432、1433，必须填用户名。PostgreSQL 优先用 SSL，服务器不支持时改用明文连接，“库/模式”填数据库名，留空为 `postgres`。SQL Server 加密登录过程、不校验证书，兼容只支持 TLS 1.0 的旧版本，“库/模式”留空为该账号的默认库；命名实例填它实际监听的端口，`EXEC` 的结果集会显示。两者的表数据管理显示账号默认模式（通常是 `public` / `dbo`）里的表，其它模式用 SQL 控制台。SQL Server 的 `char`/`varchar` 列存不下的字符会拒绝写入，不会变成问号。二进制、数组、枚举、带时区时间等类型只显示不编辑。驱动为 `lib/pq` 与 `microsoft/go-mssqldb`，随 Agent 内置。

**MySQL / PostgreSQL / Oracle / SQL Server 表数据管理**支持表列表、字段结构、分页查询、按列筛选及排序、新增行、编辑行和删除单行。筛选提供等于、包含文本、是 NULL、不是 NULL；默认每页 50 行，最多 100 行。表列表最多显示 1000 项；数据表最多 128 列，单元格超过 4096 字符会截断并禁止编辑该行。

行表单中，勾选“填写/修改”才会提交该字段；未勾选表示使用数据库默认值或保持原值。“NULL”与空字符串分开处理，整数和小数以字符串传输，保留大整数及十进制精度。生成列不能填写，可视化编辑不修改主键。Oracle 本身把空字符串视为 NULL。

可视化写入需要可验证的主键，支持复合主键；无主键、视图及 MySQL 非 InnoDB 表只提供查询。二进制、LOB、不支持类型或截断行不提供可视化修改/删除。更新和删除在事务中按主键重新读取并比对原值，只允许影响一行；数据或表结构改变后会拒绝旧操作，页面保留草稿供重新读取、核对后再保存。

**Redis 键管理**使用 SCAN 按模式搜索，支持精确键名查看、类型和 TTL、新建、整值替换、删除及调整过期时间。支持 string、hash、list、set、zset；字符串直接编辑，其余类型使用条目 JSON，数字分数也以字符串填写。列表页显示本次扫描结果；空页仍可能有下一页，扫描不是数据库快照。

TTL 可选择保持原过期时间、永久或设置正整数秒数，0 秒不作为保存选项。新建只允许不存在的键，覆盖已有键须先读取；修改和删除会比对键的原类型、内容及到期时间，避免覆盖其它客户端的新值。集合最多读取/编辑 200 项，内容最多 1 MiB；截断、二进制或其它类型仅展示，二进制以 Base64 查看。该客户端用于直连 Redis，未实现 Cluster 重定向；可视化操作需要相应的 EVAL、读取及写入权限，整值替换还会使用临时键和 RENAME，受限 ACL 会返回明确错误。

**命令控制台**保留多行 SQL / Redis 命令、快捷模板、Ctrl/⌘+Enter 执行、耗时与影响行数反馈。SQL 原始查询最多返回 500 行。表格结果可复制或导出当前页 CSV，导出会处理可能被表格软件解释为公式的文本。超级管理员和管理员可使用 SQL 与 Redis 命令；开发角色可新增、编辑数据库连接，并在 SQL 数据库连接执行 SQL（包括写入），但不能删除连接或使用 Redis 命令控制台。开发角色编辑连接必须带当前连接版本；连接配置变化后应刷新并重新打开。实际执行权限还受数据库账号限制。

0.62.14 起，SQL 控制台按当前账号、机器和连接在浏览器保留最近 20 条已执行 SQL；点击历史只填入输入框，不自动执行，查询结果不保存。只要脚本包含非查询语句，执行前就要求确认目标和 SQL 内容。请勿在 SQL 或终端命令中直接填写密码或令牌，浏览器历史会保留命令正文。

只读账号可使用新版 Agent 的结构化表/键查询，不能运行任意命令、修改连接或写数据。连接配置更新会使旧页面上下文失效；行和键的编辑凭据限当前连接与目标、一次有效，并在十分钟后失效。失败后不会自动重试写入；先重新读取并核实实际结果，再决定是否继续。

可视化数据库功能需要同时更新控制端和 Agent；旧 Agent 保留原命令控制台并显示升级提示。连接配置以受限权限原子保存到 Agent 的 `dbconns.yaml`；密码不返回页面。结构化接口为 `GET /api/nodes/{节点}/db/{连接}/data?op=tables|schema|rows|scan|get` 和管理员 `POST .../data`，写请求携带连接 `expected`，修改/删除还需读取结果中的 `row_token`。

### 📤 配置导入/导出

节点页可以导出全部服务定义 JSON，再导入另一节点；同名定义会覆盖。它不打包 JAR、JDK、数据库连接、环境外的文件或 TLS 私钥。导入后应逐一核对新机器路径；更新运行中服务的定义不会立即重启当前进程。

<a id="logs"></a>

### 📜 发布记录与整批回退

0.63.0 起控制端记录每次 JAR 发布：服务、文件名、大小、SHA-256、发布人，以及每台目标机器的结果和 Agent 在替换前自动生成的备份名。入口为主页“发布记录 → 查看全部”，或服务“修改 → 发布记录”只看该服务。

“整批回退”把本次发布成功的每台机器恢复到发布前的 JAR，逐台调用与“历史版本 → 回滚”相同的接口：服务原本在运行时会重启，原先停止的服务也会被启动。每条记录只能整批回退一次；备份已被轮换清理（每个服务保留最近 5 份）或机器离线时，该机器单独显示失败，其它机器照常回退。查看发布记录需要“发布记录”菜单权限，列表只显示账号能看到的机器；整批回退还需要“整批回退发布”操作权限，并且能看到记录中的全部机器（0.67.0 前分别借用“受管服务”菜单和“管理备份”权限）。记录保存在控制端 `releases.json`，最多保留 300 条；本功能只用到旧 Agent 已有的回滚接口，不要求升级 Agent。

### ⇄ 多机对比

服务“修改 → 多机对比”列出部署了同名服务的机器，勾选两台或更多在线机器后对比：

- 服务定义：JAR 路径、启动命令、JDK、JVM 参数、程序参数、工作目录、自启、依赖、定时重启、崩溃拉起、健康检查、前端目录和每个环境变量，不一致的行会标出；
- JAR 文件：按大小和修改时间比较；
- 配置文件内容：从 JAR 所在目录的文本配置中选一个文件，以第一台机器为基准显示逐行差异和上下文。

对比只读取数据，不修改任何机器，使用的都是旧 Agent 已有的接口。

<a id="events"></a>

## 🚨 告警事件与资源历史

### 告警事件

控制端根据各 Agent 已经上报的状态生成告警事件，不需要升级 Agent：

| 事件 | 级别 | 触发条件 |
|---|---|---|
| 服务异常退出、已自动重启 | 警告 | 崩溃自动拉起次数增加；同一服务 5 分钟内只记一条 |
| 服务连续重启失败 | 严重 | 服务进入 `failed`，带上最后一次错误 |
| 健康检查失败 / 恢复 | 警告 / 恢复 | 健康状态从 OK 变为 FAIL，或反过来 |
| 机器离线 / 恢复连接 | 严重 / 恢复 | 断线持续 30 秒仍未重连才告警，短暂重连不记录 |
| 磁盘使用率过高 / 恢复 | 警告（≥90%）、严重（≥95%）/ 恢复（<85%） | Agent 数据目录所在分区，来自每分钟一次的采样 |

主页“控制端信息”里的“告警事件”卡片显示待确认告警数和当前异常数，点开是告警抽屉（0.67.2 起；之前是主页上单独的一张卡片）：列出待确认的警告和严重事件，上方“当前异常”一行列出此刻离线的机器和异常的服务，点击可跳到该机器。有待确认告警时页头显示“告警 N”，在任何页面点它都能打开这个抽屉。勾选“显示已确认与恢复记录”可查看全部历史。确认告警需要“确认告警”操作权限（0.67.0 起单独授权）；只读账号只能查看。

### 资源历史曲线

控制端每分钟向每台在线机器采样一次 CPU、内存、Agent 数据目录所在磁盘的使用率，以及运行中服务的内存和 CPU，按天追加到 `<控制端数据目录>/metrics/<节点ID>/<日期>.jsonl`，保留 7 天。在机器页展开“资源历史曲线”，可选 1 小时、6 小时、24 小时或 7 天：

- CPU、内存、磁盘各一张图，另有一张显示内存峰值最高的 4 个服务；
- 鼠标悬停显示该时刻的数值；控制端或机器离线期间不连线，留出空档；
- 较长时间范围会按时间段取平均（磁盘取最大值），最多 360 个点；“查看数据表”列出全部点。

采样使用旧 Agent 已有的机器信息接口。控制端升级到 0.63.0 后才开始记录，约 1 分钟后出现第一个点。

## 📝 日志、清空与审计

日志抽屉支持自动刷新、关键字筛选、高亮、当前/轮转切换、UTF-8/GBK 编码选择，以及下载尾部最多 10000 行。下载是所选文件的尾部快照，不是完整历史备份。

| 来源与入口 | 可选文件/清空范围 |
|---|---|
| 服务行“日志” | Agent `logs/<服务名>.log`、`.log.1` |
| 服务文件列表“查看” | 服务目录中的文件尾部；清空仅允许 `.log/.out/.err` 及允许的轮转名称 |
| 节点“Agent 日志” | `agent.log`、`agent-upgrade.log` 及所选 `.1` |
| 反向代理日志 | 反代日志目录中所选文件；清空限制为可识别的日志名称 |
| 主页“控制端日志” | `server.log`、`server-upgrade.log` 及所选 `.1` |
| 主页“控制端信息”里的“操作记录”卡片 | 卡片显示最近一条操作，点开是操作记录抽屉（0.67.2 起；之前是主页上单独的一张卡片）：审计最近记录；记录在数据目录 `audit\` 下，最近 30 天每天一个文件，更早的按月归档为 zip；清空会删除全部每日文件和归档。0.67.0 起超级管理员看得到终端命令全文和每条记录的“详情”（提交的内容，密码等已隐藏） |

有权限的账号点击“清空日志”并确认后，清空**整个选中文件**，不受筛选词、显示行数或滚动位置影响。开发角色仅新增普通服务日志的页面清空入口；系统日志和审计仍按原权限控制。操作截断原文件，不删除重建，保留打开的文件句柄；业务可以继续写日志，所以清空后立即出现新内容是正常的。

清空拒绝非普通文件、符号链接、多硬链接，以及 JAR、常见配置/程序文件等不允许的目标。缺失日志不会被清空操作创建。清空审计后，仍会记录本次清空动作。

服务 stdout/stderr 日志在**下一次打开启动日志文件时**检查 50 MiB 阈值并轮转为 `.1`；不是所有日志都实时按 50 MiB 滚动。审计在追加时按 10 MiB 阈值轮转。Agent/Server 自身及升级日志没有相同的自动轮转保证，需定期检查磁盘。

接管外部 JAR 后，输出仍在它原来的日志位置；不会自动出现在新的 `<服务名>.log` 中。可通过服务目录日志查看，或按原日志系统管理。

<a id="upgrades"></a>

## 🔄 在线升级与版本兼容

在线升级指**从浏览器上传匹配平台的可信二进制**，不需要机器联网下载。完整性、平台及程序探针校验不能替代发行签名验证。升级前保存页面编辑、备份配置，并等待正在执行的发布任务结束。

### 升级控制端

入口：主页 → 控制端信息 → **升级控制端**。

“升级控制端”使用原生文件控件打开选择窗口；选定文件后，页面再次确认是否有正在执行的操作任务，确认无任务才继续上传。控件不会被状态轮询重建。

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
| Linux systemd | root 系统服务，需要 `systemd-run`、`systemctl`；helper 在独立 unit 中运行。CentOS 7、Ubuntu 16.04 等较老的 systemd 需已运行 0.65.0 或更高版本 |
| macOS launchd | root 系统服务，需要 `launchctl`；helper 独立运行 |
| `go run`、未支持的管理方式 | 不支持，页面显示原因 |

系统服务是通过 `jarpilot-server install` 注册的服务；自定义服务名或其它进程管理器应按相应方式手动升级。

升级后实际启动方式：

```text
前台模式：<原程序路径> run --data-dir <原数据目录>（后台运行）
服务模式：helper 执行 start --data-dir <原数据目录>，由服务管理器按原配置拉起
```

状态文件：`server-upgrade.json`；日志：`logs/server-upgrade.log`；旧版备份：`<原程序路径>.old-<任务ID>`。成功升级后，同一控制端程序最多保留最近 10 份旧版二进制，包含本次替换前的版本；失败和回滚时不清理。0.65.1 起，Server 和 Agent 每次启动时清理程序目录中的升级残留文件（`.upgrade-helper-*` 辅助程序，以及失败或中断留下的 `.new-*`、`.failed-*`），保留最近 15 次升级的，最近 1 小时内的不动。若自动恢复失败，按状态文件记录的目标/备份路径处理，先确认辅助程序和服务状态，避免同时运行两个实例。

### 升级 Agent，保留 JAR 运行

入口：节点“升级 Agent”，或主页“批量升级 Agent”。当前 Agent 和上传目标必须支持 **0.21.0 引入的进程交接协议**。

0.62.10 起只需选择对应平台的原始 Agent 可执行文件。浏览器会在目标 Agent 支持时自动压缩上传，Agent 解压、校验平台和版本后才替换程序；旧 Agent 首次升级自动使用原文件。无需在文件管理器中选择压缩包，安装后的程序仍是单文件。

```text
校验新 Agent 和运行环境 → 记录进程身份、状态 → 暂停旧监管
→ 保留业务进程并退出旧 Agent → 新 Agent 按 PID＋创建身份恢复监管
```

升级保留运行中的 PID、日志句柄及手动启停状态：手动启动的非自启服务继续运行，手动停止的自启服务不会因这次升级被拉起。交接期间暂不能执行业务变更操作。业务自身崩溃或健康失败仍可能导致退出/重启，保留进程升级不是业务健康保证。

| 环境 | 保留进程升级要求 |
|---|---|
| 前台正式程序 | 由独立 helper 后台启动新版，沿用原数据目录 |
| Linux 服务 | root systemd 的实际 `jarpilot-agent.service`；确认 `KillMode=process` 生效，必要时建立专用 drop-in 并重载。CentOS 7、Ubuntu 16.04 等较老的 systemd 需已运行 0.65.0 或更高版本 |
| macOS 服务 | 磁盘和已加载 launchd 配置均具备 `AbandonProcessGroup=true`；仅改文件未重载不算生效 |
| Windows | 不受会随父进程退出影响业务的 Job Object 绑定；无法确认时拒绝 |

升级后通常几秒内重新上线。Linux 上由 0.64.0 及更早版本升级时，旧程序要等 systemd 的重启间隔，约 2 分钟后上线，期间业务不受影响，不要手动重启 Agent；已运行 0.65.0 后再升级不再等待。

CentOS 7、Ubuntu 16.04 等较老的系统，0.64.0 及更早版本的 Server 和 Agent 不能在线升级（报 `unrecognized option '--no-block'` 或 `Unknown assignment TimeoutStartSec=120`，旧程序照常运行）。首次升到 0.65.0 须停止服务、替换程序文件、再启动；停止 Agent 会停止其业务，请安排维护窗口。

普通 `stop`、`restart` 和卸载 Agent **仍会停止业务**。新安装的系统服务带相应保护配置；旧安装首次迁移需要维护窗口，不能承诺旧版首次升级也保持 PID。

批量升级包含跳板 Agent 及其通过 `via://` 连接的下级 Agent 时，控制端根据正在使用的拨号连接自动先升级下级，等待下级以新版本重新上线后才升级跳板；下级失败或 10 分钟内未重新上线会跳过跳板。只有同一平台的节点能使用同一二进制批量升级；跨平台需先分批升级下级，再升级跳板。

弱网升级时，0.60.0 控制端按上传二进制大小延长 Agent 响应时限；控制通道以 32 KiB 分块传输，0.60.0 Agent 对单块延长等待并可重试。旧 Agent 自身仍有 10 分钟总下载上限：若首轮在线升级在低速网络中超时，可在目标机器维护窗口手动替换 Agent；升级到 0.60.0 后再使用新的弱网策略。若经过 Nginx 等反向代理，还需将代理的上传大小和读写超时设置到足以覆盖实际传输时间。

主页“批量升级 Agent”位于控制端信息下方，展开或收起的状态记在当前浏览器；按系统/架构并列展示平台卡片，桌面端左、中、右依次为 linux/amd64、linux/arm64、windows/amd64；每张卡片标题下以紧凑表格列出机器与 Agent 版本，过多时在卡片内滚动；平台卡片限制宽度，避免列表过宽。机器显示当前版本、与控制端版本是否一致及能否保留业务进程升级。各平台可单独全选或清空，底部显示已选数量；勾选另一平台会清空之前的勾选，选择机器后上传对应平台的 Agent 二进制。定时刷新会保留各平台机器列表的滚动位置，列表内容变化时也会尽量恢复原位置。

Agent 新程序未能重新上线时，业务可能仍在运行但暂时失去监管。检查 `logs/agent-upgrade.log`、运行日志和 `.old-*` 备份，核实进程身份后恢复 Agent；不要直接删除 `run/` 或锁文件并启动第二套业务。Agent 升级不提供与控制端完全相同的启动失败自动回滚保证。Agent 辅助程序确认重新启动命令已发起后，同一程序最多保留最近 10 份 `.old-*` 旧版二进制，包含本次替换前的版本；辅助程序报错时不清理。辅助程序等残留文件的清理与控制端相同（保留最近 15 次升级的）。若新 Agent 随后启动失败，本次旧版仍保留，但更早的备份可能已按上限清理。

### 控制端数据备份与恢复

0.63.0 起超级管理员可在主页“控制端信息”标题行右侧点“下载备份”得到备份 ZIP，内容为 `server.yaml`（含 Agent token）、账号与角色、机器列表与标签、分组、主动连接、远程前端关联、`api-crypto.key`、告警事件、发布记录、下级控制端（`children.json`，含下级账号密码，0.66.0 起）和 MCP 设置与令牌（`mcp.json`，只含令牌哈希，0.67.0 起）。日志、审计、上传暂存和监控采样不在其中。备份含 Agent token 与账号密码哈希，请按敏感资料保管。

“从备份恢复”先校验 ZIP（只接受上述文件名、JSON 必须有效、`server.yaml` 必须带 token），再暂存为数据目录中的 `restore-pending.zip`，**重启控制端后才生效**；生效前页面可取消。控制端下次启动时，在读取任何配置之前先把当前数据另存为 `backups/pre-restore-<时间>.zip`，再写入备份内容。暂存的备份校验失败时会改名为 `.failed` 并沿用现有数据启动。这样运行中的控制端不会在重启前用内存里的旧状态覆盖恢复的文件。

控制端已停止时也可用命令行：

```bash
jarpilot-server --data-dir <目录> backup /安全位置/jarpilot-backup.zip
jarpilot-server --data-dir <目录> restore /安全位置/jarpilot-backup.zip   # 先停止 server
```

恢复了 `server.yaml` 时 Agent token 随之恢复，原有 Agent 不需改配置即可重新连接。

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
| 管理面板 | 用户名和密码登录；超级管理员与管理员可在已授权机器上执行远程终端命令，权限相当于该 Agent 的系统运行账号 |
| 运维面板 | 可添加/移除拨号机器、设置备注，添加与维护服务、文件及备份；不能重启整台机器 |
| 开发面板 | 可新增机器和服务、新增及编辑数据库连接、管理文件与备份、清空服务日志、操作反向代理、修改可视化数据库数据和执行 SQL |
| 只读面板 | 只读账号可查看状态和日志；审计和控制端升级状态另限管理员 |
| Agent 控制连接 | 反向 WS 使用 Token；正向 TCP 使用共享 Token 的随机挑战 HMAC，另可限制来源 IP/CIDR |
| 反向文件下载 | `X-JarPilot-Token` 请求头 |
| Agent 本机 API | 有 Token 时要求相同请求头；CLI 自动从配置读取并发送 |

首次初始化会生成 `admin` 超级管理员账号；旧版的 `ui_password`、`viewer_password` 会迁移为 `admin`、`viewer` 账号，密码用 bcrypt 哈希写入仅属主可读的 `users.json`，并从 `server.yaml` 清除。页面提供登录、退出、本人修改密码；超级管理员可管理全部账号，管理员可管理非超级管理员账号，包括添加、修改角色、重置密码和删除，但不能创建或授予超级管理员角色，也不能升级控制端。“添加账号”的初始密码框默认填入 `123456789`，创建前可以改写；权限选择下会简要说明所选角色可操作的功能。最后一个超级管理员不能删除，也不能降级；修改角色或重置密码会使目标账号的现有登录会话失效，目标账号需重新登录。管理员保留机器、服务、数据库、反向代理、Agent 升级和操作任务权限；运维保留机器连接与服务、文件和备份管理，但不能重启整机；开发保留服务启停、JAR/配置文件及数据库数据操作，并可新增机器和服务、新增及编辑数据库连接、管理文件与备份、清空普通服务日志、操作反向代理和执行 MySQL/Oracle/达梦 SQL。旧版只读（viewer）账号继续可用。控制台顶部和登录页都能选择跟随系统、浅色或深色主题；选择保存在当前浏览器，刷新和重新登录后保持，跟随系统时会随系统配色变化。新密码至少 8 个字符。

0.61.1 起，超级管理员可在“账号 → 角色管理”修改预置的开发（`developer`）和运维（`operator`）角色，也可新建角色，直接勾选可见菜单及操作按钮，再在账号列表或添加账号时绑定角色。新角色只需填写显示名称，标识可留空自动生成；选中的操作权限可以超出基础角色原有范围，但控制端升级、角色管理等超级管理员专属能力仍固定保留给超级管理员。超级管理员不出现在可编辑账号和角色列表；旧管理员、只读账号继续可登录，页面提示将其改绑为保留角色。0.61.3 起，“机器列表”和“监控”分别勾选；关闭监控会隐藏节点资源卡片并拒绝对应数据接口，旧版合并权限会自动迁移为两项。账号行的“更多”菜单包含重置密码、机器权限和删除；重置密码在该行展开输入，不再另设整页表单。“添加服务”按类型分成七项操作权限，与添加服务时的按钮一一对应：添加 JAR 服务、部署 Nacos、部署缓存服务（Redis、达梦 CDM）、部署文件服务（MinIO、RustFS）、部署容器、添加 Tomcat、登记或接管已有服务（JAR、进程、中间件）；机器标题的“添加服务”“部署容器（Docker）”按钮和添加服务里的类型按钮只显示角色拥有的项，服务端按同样的划分校验。旧版本保存的角色若勾选了“添加服务”，升级后自动获得全部七项；升级只在内存中迁移，不改写 `roles.json`。**在 0.66.1 上保存过角色后，如要回退到 0.66.0 或更早的控制端，先恢复升级前的 `roles.json`**，旧版不认识新的权限项，会拒绝加载角色文件而无法启动。0.67.0 起，发布记录和告警确认有了自己的权限：菜单权限新增“发布记录”（主页发布记录卡片、服务“修改”里的“发布记录”按钮和发布记录接口），操作权限新增“整批回退发布”和“确认告警”；角色编辑里的操作权限按“机器、添加服务、服务运维、发布与告警、数据库、反向代理与 JDK、账号与任务”分组显示。旧角色升级后自动补齐：有“受管服务”菜单的获得“发布记录”，有“管理备份”的获得“整批回退发布”，有“启动、停止、重启服务”的获得“确认告警”，升级前后能做的事不变；同样只在内存中迁移，不改写 `roles.json`。**在 0.67.0 上保存过角色后，如要回退到更早的控制端，先恢复升级前的 `roles.json`**。角色存储于 `roles.json`，修改角色定义会注销绑定账号的现有会话。菜单权限和操作权限在服务端再次校验，机器查看范围仍由账号的机器权限单独限制。删除角色前须先为绑定账号更换角色。若要回退到 0.61.0 之前的控制端，先恢复创建自定义角色前的 `users.json`，否则旧版无法识别自定义角色；升级或回退前应同时备份 `users.json` 和 `roles.json`。

0.62.18 起，“查看与管理机器文件”和“代理机器本机网页”按钮权限可以独立于“机器列表”菜单授予。角色勾选按钮后，还须在对应账号的“机器权限”中授权目标机器；保存角色后请让该账号重新登录。

0.61.2 起，账号设置中只显示“修改我的密码”和“添加账号”的入口按钮；点击后在弹窗里填写表单。关闭弹窗会丢弃未提交输入，创建失败则保留当前输入以便修正。

超级管理员可在“账号 → 账号列表 → 机器权限”按账号分配“全部机器”或指定机器。未授权的机器不会出现在该账号的节点列表中，直接调用其节点 API 也会返回“节点不存在”；批量发布、跨机前端和原生控制台同样检查目标机器权限。现有账号升级时保留全部机器可见权限；新建非超级管理员账号默认没有机器权限，需创建后明确授权。超级管理员始终可见全部机器。仅能查看部分机器的管理员不能修改全局节点分组，也不会看到其他机器的拨号地址、审计与操作记录或控制端日志。机器权限卡片显示所属分组，支持按分组名称搜索；根目录机器显示为“根目录”。机器授权保存在控制端 `users.json`，保存后立即生效。

超级管理员在“账号”抽屉添加运维账号。运维账号能使用左侧“添加机器”发起正向拨号，也能对服务执行添加、编辑、删除、启停、部署、文件与备份操作；它不能管理账号、节点分组、数据库、反向代理、控制端/Agent 升级、审计或旧协议拨号。由于添加服务可配置运行程序，运维账号在目标 Agent 上仍具有很高的操作权限，应只分配给可信人员。

管理员主页新增“操作任务”：显示所有已认证账号当前执行的非 GET API 操作、发起账号、开始时间、执行阶段和耗时。上传显示已接收字节与上传百分比；批量 JAR 部署和批量 Agent 升级显示已处理机器数；没有可量化进度的操作只显示执行阶段与耗时，不虚报完成百分比。最近完成操作与 HTTP 结果显示在同一面板，完整历史点“控制端信息”里的“操作记录”卡片打开抽屉查看，保存在数据目录的 `audit` 文件夹：0.67.0 起每天一个文件（如 `audit-2026-11-27.log`，按控制端本地日期），最近 30 天（含当天）保持每日文件；每天第一次写入时，更早的每日文件按月打包进同一文件夹的 `audit-2026-10.zip`（zip 里是当月每天的 `.log`，Windows 可直接打开），压缩包写好并替换成功后才删除原文件，失败时原文件保留、第二天重试；压缩包一直保留在控制端，不自动删除。不再按 10 MB 轮转。升级后第一次使用时，旧版的 `audit.log` 和 `audit.log.1` 按每条记录的日期拆进每日文件后删除，其中 30 天前的随即归档；回退到旧版后，旧版重新从空的 `audit.log` 开始记，看不到 `audit` 文件夹里的记录。0.67.0 起操作记录同时保存每次修改操作提交的 JSON 内容和查询参数：密码、令牌、密钥类字段（名称含 password、secret、token 等）和环境变量里同类名称的值记为“（已隐藏）”，文件内容只记字节数，上传的文件不记录，超长文字和列表会截断；终端命令单独保存全文，并在结束时另记一条带退出码的“终端命令结束”；数据库控制台执行的 SQL 或 Redis 命令也单独保存全文（最长 64 KiB），同一条记录带上执行结果摘要（返回几行、影响几行、批量几条，失败时的错误信息），查到的数据不保存。被拒绝的尝试也带上提交的内容。这些内容只有超级管理员能看：操作记录表格在操作下方显示命令（终端以 `$` 开头，SQL 以 `>` 开头），结果列显示退出码或 SQL 执行结果，多一列“详情”，过滤框可以按命令、SQL 和提交的内容搜索；管理员等其他角色看到的记录、`GET /api/audit` 和最近完成列表都不含这些字段。管理员和超级管理员可在操作任务中点击“终止操作”；发起上传的账号也可在上传进度条终止自己的文件传输。浏览器上传会停止后续分片并清理暂存文件，Agent 仍在拉取文件块时会立即撤销传输授权；传输完成后，正在进行的替换、重启和健康验收不能安全中断，批量任务会在当前节点处理结束后跳过后续节点。控制端升级计划不能安全终止。正在执行的请求只保存在 Server 内存；控制端升级的独立计划写入数据目录，重启后仍可查看状态与发起人。被动 GET 轮询不计作用户操作。控制端升级入口会检查正在执行的其他用户操作，有任务时拒绝升级，避免中断任务。

正向连接的机器默认禁止整机重启。超级管理员或管理员可在主页“主动连接节点 ▸”的对应拨号地址行，在“迁移 / 操作”下开启“可重启机器”；开关按拨号地址保存，旧地址切换握手协议时会随地址迁移。运维和开发账号可查看开关，但不能修改或重启机器。反向连接的机器没有拨号地址开关，也只允许超级管理员或管理员安排整机重启。

节点顶部的“重启机器”仅对在线、支持重启计划控制且已获准重启的 Agent 启用。提交后显示约一分钟倒计时和“取消重启”；计划保存在 Agent 数据目录，Agent 重启后仍会恢复尚未到期的计划。关闭拨号地址的开关会禁止新计划，已安排的计划仍可取消。倒计时到期后，Agent 调用操作系统命令重启整台机器；运行中的 JAR 与其他业务都会中断，Agent 运行账户需要有重启系统的权限。旧 Agent 需升级到当前版本才能使用这套计划与取消功能。

浏览器加密登录的会话在当前标签页 sessionStorage 中保存，有效期 12 小时，并随 API 请求加密发送；旧版明文登录接口仍可使用 HttpOnly、SameSite=Strict Cookie。变更请求需携带页面取得的 CSRF 校验值。命令行 API 仍支持 HTTP Basic Auth，但必须使用真实用户名。连续 8 次输错密码后，该来源 IP 会被限时锁定 15 分钟。默认不信任 `X-Forwarded-For`；只有配置 `trusted_proxies` 的代理对端才会按转发链识别来源，代理必须覆盖而非追加用户传来的请求头。部分“读取”操作使用 POST，因此只读账号也不能执行，例如在线编辑读文件、读取待接管进程、数据库探活/查询。

浏览器变更请求检查 `Origin`、`Referer`、`Sec-Fetch-Site`；Agent 本机 API 拒绝这些浏览器来源头。未配置本机 API Token 时，仅允许回环来源和 `localhost`/回环 Host。默认保留 `127.0.0.1:7717`，不要把本机接口当作公网管理入口。

0.57.0 起，控制台页面对 JarPilot 自有 `/api/` 请求体、响应体及上传下载内容使用应用层加密；登录会话也经加密头传递。Server 数据目录中的 `api-crypto.key` 是私钥，需随其他敏感数据保护和备份。新版 Server 与 Agent 的正向、反向控制消息和文件块也会加密。旧 Agent、旧版脚本或直接调用 API 的客户端仍可沿用旧协议和明文接口，迁移完成前应通过 TLS 或可信内网保护这些流量。Nacos、MinIO、Crest 等原生页面代理不属于 JarPilot 自有 API 加密范围。

应用层加密保护被动抓包；HTTP 上的页面脚本和加密公钥仍可能被主动中间人替换。公网或不可信网络应启用 HTTPS/WSS/正向 TLS，以验证对端身份。Server 非回环监听仍要求至少 8 位管理密码；使用同机 HTTPS 反向代理时，可把 Server 绑定到 `127.0.0.1`。Agent `control_allow` 在控制端来源 IP 固定时可进一步限制来源；动态出口地址可留空。持有管理权限可以配置可执行程序、数据库连接和文件路径，权限相当于 Agent 运行账户能够执行的操作。

通过跳板转发的 TCP 目标默认全部拒绝。需要跳板的 Agent 必须显式配置 `relay_allow`，例如 `relay_allow: ["10.20.0.0/16:7720"]`；只允许明确列出的目标网段和端口。公网使用仍建议将面板限制在 VPN 或带 MFA/来源访问策略的网关后，TLS 和密码保护不能替代网络访问控制。

Unix 加载/保存敏感配置会收紧为 `0600`，运行账户需要有修改权限；Windows 仍依赖目录 ACL。TLS 私钥的权限由部署者管理。普通 API 请求体上限为 4 MiB；JAR、Nacos、缓存/文件服务等 multipart 上传在 Server 端走流式处理，总请求上限为 2 GiB（含表单开销）。浏览器会先生成加密上传数据，上传大文件时需为浏览器预留足够内存。若经反向代理访问，还需允许相应的代理上传大小与超时时间。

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

`svc apply` 创建或更新定义；`svc rm` 先停止再删除定义。`svc add A --depends-on B` 可指定同机服务 B 为启动前置条件，多个依赖可重复传 `--depends-on`。`svc add --jvm-opts` / `--args` 使用空白拆分，包含空格或空参数的复杂配置请用 YAML 数组或已有服务表单的逐行参数。完整选项用 `--help` 查询。

### 控制端 API

`{node}` 为节点 ID，`{name}` 为服务名，动态路径段应 URL 编码。常用接口：

| 方法 | 路径 | 用途 |
|---|---|---|
| GET | `/api/me`、`/api/nodes`、`/api/server/info` | 身份、节点（含下级控制端的机器，ID 为 `下级ID~节点ID`）、控制端信息 |
| GET / POST | `/api/children` | 管理员查看 / 超级管理员添加或修改下级控制端（`{"name","url","username","password","ca_pem"}`，修改带 `id`） |
| POST | `/api/children/remove`、`reconnect`、`retrust` | 超级管理员移除 / 重新连接 / 重新信任公钥，`{"id":"..."}` |
| GET | `/api/children/upgrade-info?id=` | 超级管理员读取下级的版本、平台和是否支持线上升级 |
| POST | `/api/children/upgrade?id=` | 超级管理员上传 `jarpilot-server` 程序升级下级（支持分片上传），返回下级的 `upgrade_id` |
| GET | `/api/children/upgrade-status?id=` | 超级管理员读取下级的升级状态（下级重启期间返回 502） |
| POST | `/mcp` | MCP 端点（Streamable HTTP），请求头 `Authorization: Bearer 令牌`；需超级管理员先在主页“MCP 接入”开启 |
| GET / PUT | `/api/mcp` | 超级管理员读取 / 修改 MCP 设置（`{"enabled":true,"lan_only":true}`） |
| POST / DELETE | `/api/mcp/tokens` / `/api/mcp/tokens/{id}` | 超级管理员生成令牌（`{"name","username","read_only","expires_days"}`，令牌只在响应中出现一次）/ 撤销令牌 |
| GET / POST | `/login` / `/api/login` | 登录页 / 账号密码登录 |
| POST | `/api/logout`、`/api/users/password` | 退出登录 / 本人修改密码 |
| GET / POST | `/api/users` | 管理员列出 / 添加账号 |
| POST / DELETE | `/api/users/{用户名}/reset` / `/api/users/{用户名}` | 管理员重置密码 / 删除账号 |
| GET / POST | `/api/nodes/{node}/services` | 列表 / 添加定义 |
| GET / PUT / DELETE | `/api/nodes/{node}/services/{name}` | 查看 / 更新 / 删除服务 |
| POST | `/api/nodes/{node}/services/{name}/start`、`stop`、`restart` | 业务启停 |
| POST | `/api/nodes/{node}/reboot` | 超级管理员或管理员安排整机重启（约 60 秒后） |
| POST | `/api/nodes/{node}/existing-service/inspect` | `{"pid":1234}`，检查现有 Java 进程 |
| POST | `/api/nodes/{node}/existing-service` | `{"spec":{...},"pid":1234,"identity":"读取返回值"}`；登记文件用 PID 0 |
| POST | `/api/nodes/{node}/services/{name}/jar`、`file` | multipart JAR / 文件上传 |
| GET | `/api/nodes/{node}/containers` | Docker / Podman 是否可用、镜像、网络和容器名；`image` 参数查看一个镜像声明的端口和数据目录 |
| POST | `/api/nodes/{node}/containers` | 部署容器，JSON `{"source":{"type":"local"},"fields":{"spec":{...},"start":true}}`；`type` 为 `local`、`path`、`pull`。上传镜像包用 multipart：先 `request` 字段（同上，不含 `source`），后 `file` |
| POST | `/api/nodes/{node}/services/{name}/container` | 更换镜像，`fields` 为 `image`；回到历史镜像用 `type` `history` 和 `history_id` |
| POST | `/api/nodes/{node}/terminal/start`、`/terminal/stop/{id}` | 执行终端命令 / 停止，JSON `command`、`timeout_seconds`（1–3600） |
| GET | `/api/nodes/{node}/terminal/output/{id}` | 读取终端输出，`offset` 为上次返回的位置，`wait` 为最多等待秒数（0–20） |
| POST | `/api/nodes/{node}/jar-preflight` | 用目标机器已有 JAR 与所选 JDK 做版本预检，JSON 服务定义 |
| POST | `/api/nodes/{node}/services/{name}/files/mkdir` | 在服务文件根目录内创建单层文件夹，JSON `path`（相对路径） |
| POST | `/api/nodes/{node}/services/{name}/files/move` | 移动普通文件到已有文件夹，JSON `path`、`destination`（空字符串为根目录） |
| POST | `/api/nodes/{node}/services/{name}/webdir/rollback` | 从选中 ZIP 整体恢复前端目录，回滚前自动备份当前目录 |
| GET / POST | `/api/nodes/{node}/services/{name}/backups` / `rollback` | 备份列表 / 回滚 |
| GET | `/api/nodes/{node}/services/{name}/logs` | 服务日志，支持 `lines`、`prev`、`file`、`encoding` |
| POST | `/api/nodes/{node}/services/{name}/logs/clear` | 清所选日志，JSON `file`、`prev` |
| GET / POST | `/api/server/logs` / `/api/server/logs/clear` | 控制端日志读取 / 清空 |
| GET / POST | `/api/audit` / `/api/audit/clear` | 管理员审计读取 / 清空 |
| GET | `/api/operations` | 管理员查看当前操作、最近完成记录和控制端升级状态 |
| POST | `/api/nodes/{node}/agent`、`/api/agents/upgrade` | Agent 单台 / 批量升级 |
| POST / GET | `/api/server/upgrade` / `/api/server/upgrade/status` | 控制端升级 / 查询结果 |
| GET / POST | `/api/users` | 超级管理员管理全部账号；管理员管理非超级管理员账号 |
| POST | `/api/users/{username}/role`、`/reset` | 超级管理员或管理员修改可管理账号的角色 / 重置密码；前者 JSON `role`，后者 JSON `password` |
| GET / POST | `/api/dial` | 列出 / 添加正向拨号 |
| POST | `/api/dial/remove` | 移除拨号，JSON `endpoint` |
| POST | `/api/dial/legacy` | 临时切换该地址的新旧正向握手，JSON `endpoint` |
| POST | `/api/dial/reboot` | 管理员设置正向拨号地址的整机重启开关，JSON `endpoint`、`allowed` |
| GET / POST | `/api/nodes/{id}/reboot` | 读取重启计划 / 安排约一分钟后的整机重启 |
| POST | `/api/nodes/{id}/reboot/cancel` | 取消尚未执行的重启计划 |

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
| 控制端 | `server.yaml`、`users.json`、`nodes.json`、`node_groups.json`、`dial_agents.json`、`remote_web_links.json`、需要留存的审计及日志 |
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
| Agent 启动失败 | 查看 Agent 启动输出或 `logs/agent.log`；检查 `agent.yaml` 字段拼写、Token、端口占用与 TLS 文件 |
| 控制端启动失败 | 查看 `logs/server.log` 末尾“控制端启动失败”一行（0.67.1 起，作为系统服务启动时原因也写在这里）；常见是 `server.yaml` 格式错误，如列表写在了一行（`allowed_origins`、`trusted_proxies`、`dial_agents` 要换行，每项一行以 `- ` 开头）、缩进用了 Tab（只能用空格）、冒号后缺空格 |
| 正向连接失败 | `control_listen` 是否正确绑定，`control_allow` 是否包含 Server 实际来源 IP |
| TLS 校验失败 | 证书 SAN、CA 配置、系统时间；确认 TLS 开关和对应端点一致 |
| 面板 401 / 403 | 密码、只读权限、来源校验；代理外部来源是否加入 `allowed_origins` |
| 经端口转发或反向代理访问，登录时报“拒绝跨站请求” | 浏览器地址和控制端收到的 `Host` 不一致：转发工具改写了 Host（如 Nginx `proxy_pass` 没有 `proxy_set_header Host $http_host;`），或转发端是 HTTPS、到控制端是 HTTP。0.67.1 起报错会列出两边的地址。在 `server.yaml` 的 `allowed_origins` 列表里加一行 `  - 协议://主机:端口`（浏览器地址栏里的，不带路径），重启控制端 |
| `http:///api/files/...` | 旧版纯正向下载问题；更新两端，新版正向文件复用 TCP，不靠空 `server_url` 拼地址 |
| 上传 413 / 失败 | 普通请求 4 MiB、上传总请求 2 GiB 限制，代理限制、磁盘空间和两端错误日志 |
| 经端口转发或代理访问时，小文件能传、大文件报“控制端未返回加密响应”或“单个请求太大（HTTP 413）” | 转发工具限制了单个请求的大小（nginx 默认 1m），0.67.1 及更早的版本每个上传分片 2 MiB 会被拒绝。升级控制端到 0.67.2 或更新的版本（分片 512 KiB），或把转发工具的限制调到 4m 以上；见[经代理访问](#behind-proxy)的 nginx 示例 |
| 经转发上传大文件时，传完后报“等待控制端响应超时（HTTP 504）” | 转发工具等待响应的时间太短（nginx 默认 60 秒）。控制端一般仍在分发，页面会跟着这次操作直到结束；把等待时间调到 600 秒以上 |
| 找不到原配置 | 检查实际 `--data-dir`；旧目录不会自动迁移，新默认目录不等于旧服务目录 |
| 默认目录已是文件 | Unix 程序与数据目录同名；使用 `.bin`/发行名或显式 `--data-dir` |
| Agent 目录被占用 | 检查旧 Agent；同目录锁阻止两个实例，不要删锁绕过 |
| JAR 启动失败/反复重启 | JDK、参数、工作目录、环境、端口、健康检查、原管理器是否也在拉起 |
| 无法接管 PID | PID/创建身份是否变化、真实 Java、明确 `-jar`、JAR 文件及工作目录是否可核实 |
| 接管后日志空白 | 原进程仍写原 stdout/stderr 或原应用日志，没有自动改写输出位置 |
| Agent 升级被拒 | 旧版无交接协议、服务处于不稳定状态，或系统进程保护条件不足 |
| Agent 升级后未上线 | 先看业务是否仍在运行，再查 `agent-upgrade.log`、运行记录和备份，恢复监管 |
| 经一级给下级的机器上传 JAR、升级 Agent 或下级时，下级的机器全部显示离线、分组标“未连接”，传完又恢复 | 一级到下级的网速慢，转发的文件占满线路，一级读取下级机器列表超时。下级和 Agent 实际没有断开，传完自动恢复。0.66.1 及更早版本读取超时一次就判定下级连不上；把**一级**控制端升级到 0.66.2 或更新版本可解决，下级不必升级 |
| 升级控制端（本机或经一级升级下级）选对了 `jarpilot-server-windows-amd64.exe` 仍报“请选择构建好的 jarpilot-server 二进制，不能上传 Agent、压缩包或其它文件” | 这是 0.66.0 及更早版本的笼统说法，实际是新程序刚写入后读不了，通常被杀毒或安全软件拦截、隔离。在该机器的杀毒软件里查看拦截、隔离记录并放行，或把控制端程序目录加入信任区后重试；也可在该机器上手工替换程序。0.66.1 起会等文件可读并报出具体原因；一级为 0.66.1 时，经一级升级旧下级也会给出这一说明 |
| Windows 上升级控制端或上传文件报`open …\uploads\….bin: Operation did not complete successfully because the file contains a virus or potentially unwanted software`，或“判定为病毒或潜在不需要的软件” | 那台机器的 Microsoft Defender 或其他杀毒软件把上传的文件当成了病毒并拦截、隔离。JarPilot 的程序没有数字签名，容易被误报。先用发布附件里的 `SHA256SUMS` 核对文件（`certutil -hashfile 文件名 SHA256`），确认没被改动；再在该机器的“Windows 安全中心 → 病毒和威胁防护 → 保护历史记录”里找到这条记录，选择“允许在设备上”，并在“病毒和威胁防护设置 → 排除项”里加入控制端的数据目录和程序目录（Agent 机器加入 Agent 的目录），然后重试。等待或重传都没用。也建议这样排除一次：同一种误报还可能在定期扫描时隔离已安装的程序，导致服务停止。经一级升级下级时，要在**下级**机器上处理。0.66.2 起提示会直接说明是哪台机器拦截了哪个文件和这些步骤；经一级升级下级时，一级为 0.66.2 即可 |
| Windows 升级报“替换程序失败（旧程序已恢复）… being used by another process” | 杀毒或安全软件在扫描刚下载的新程序；把 Agent 目录加入其信任区后重试。0.66.0 起 Agent 会等扫描结束再替换，但升级由机器上的旧 Agent 执行，升到 0.66.0 这一次仍可能遇到 |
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

0.63.0 起依赖源码已用 `go mod vendor` 固化在仓库的 `vendor/` 目录，构建时 Go 自动使用它，离线构建机只需 Go 1.20.14 工具链，不再依赖模块缓存或 gitee/GitHub 镜像是否可用。升级依赖后需重新执行 `go1.20.14 mod vendor` 并一并提交 `vendor/`。构建及打包：

```bash
GO=go1.20.14 VERSION=0.67.2 ./build.sh
GO=go1.20.14 VERSION=0.67.2 ./package.sh
```

`package.sh` 自身会调用 `build.sh`，通常只运行打包命令即可。`GO` 可设为工具链绝对路径。产物为：

默认构建会对 Agent 关闭 Go 函数内联以缩小六个平台的可执行文件；Server 仍使用原构建参数。此设置不改变功能，但在高负载下可能略增 CPU 使用，当前尚未单独量化该差异。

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

./scripts/test-ui-all.sh            # 全部浏览器 UI 回归脚本，可加名称片段过滤
E2E_SERVER_BIN=<新版 server> E2E_AGENT_BIN=<旧版 agent> ./scripts/e2e.sh   # 混合版本兼容检查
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

📚 [版本记录](CHANGELOG.md) · 🇨🇳 [中文发布说明](RELEASE_NOTES_CN.md) · 🇬🇧 [English release notes](RELEASE_NOTES_EN.md) · 📖 [完整系统操作手册](docs/SYSTEM_OPERATION_CN.md) · 🧩 [Agent 安装手册](docs/AGENT_INSTALL_CN.md) · 👷 [运维手册](docs/roles/OPERATOR_CN.md) · 💻 [开发手册](docs/roles/DEVELOPER_CN.md) · 🐧 [Linux 安装包说明](deploy/README-linux.txt) · 🪟 [Windows 安装包说明](deploy/README-windows.txt) · 🧑‍💻 [仓库开发约定](AGENTS.md)
