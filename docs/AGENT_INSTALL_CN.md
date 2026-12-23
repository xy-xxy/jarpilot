# JarPilot Agent 部署手册

适用版本：v0.68.6。本文面向离线 Windows/Linux 机器，覆盖首次部署、正向与反向连接、验证、升级和排障。截图使用演示数据，不含真实 Token。**已有 Agent 的机器请先确认原程序和数据目录，不要把首次安装脚本当成升级脚本。**

## 部署流程速览

1. 在控制端机器查看接入 Token，并准备目标平台的 Agent 安装包。
2. 判断连接方向：目标机器能访问控制端，选反向回连；只能由控制端访问目标机器，选正向监听。
3. 在目标机器安装 Agent，所有命令始终使用同一个 `--data-dir`。
4. 配置 `agent.yaml`，启动系统服务；在控制端确认节点上线并执行只读验证。
5. 如需运行 JAR，再配置 JDK、服务定义和健康检查。

## 1. 安装前准备

- 从 `dist/packages/` 选择**目标机器平台和架构**的离线安装包；手动安装则从 `dist/` 选择对应二进制。Windows 7 使用本项目以 Go 1.20.14 构建的产物。
- 确定固定的程序路径和数据目录。配置、服务定义、日志、JDK 和备份都在数据目录；以后升级必须继续使用同一个 `--data-dir`。
- 在**控制端机器**执行 `jarpilot-server token --data-dir <实际Server数据目录>` 查看接入 Token。不要把 Token 放在截图、工单或聊天中；CLI 的 `--token` 参数可能进入命令历史和进程列表。
- 决定连接方向：Agent 能访问控制端用回连；只能由控制端访问 Agent 时用正向监听。所需网络端口见下表。

| 方式 | 发起方 | 目标端口 | Agent 配置 |
|---|---|---|---|
| 回连 | Agent → Server | Server 的 `7700` 或自定义端口 | `server_url`、`token` |
| 正向 | Server → Agent | Agent 的 `control_listen`，例如 `7720` | `control_listen`、`token`，按需 `control_allow` 与 TLS |
| 本地 API | 仅 Agent 本机 | 默认 `127.0.0.1:7717` | `listen_addr`；通常无需对外开放 |

**安装时无须先安装 JDK。**需要部署 Java 服务时，可在网页“JDK 管理”中安装，或让服务使用系统已有 JDK。

## 2. Windows 首次安装

### 2.1 使用离线安装包

解压对应架构的 `jarpilot-agent-windows-amd64-0.68.6.zip` 或 `jarpilot-agent-windows-386-0.68.6.zip`。可在包内 `install.conf` 填 `SERVER_URL` 和 `TOKEN`，也可运行时输入。以管理员身份运行 `install.bat`。

默认安装位置：

```text
程序     C:\jarpilot\jarpilot-agent.exe
数据目录 C:\jarpilot\jarpilot-agent
服务名   jarpilot-agent
日志     C:\jarpilot\jarpilot-agent\logs\agent.log
```

安装脚本只支持**首次安装和反向回连**；发现旧服务或旧配置会停止，不会覆盖数据。纯正向连接或自定义目录使用下面的手动安装方式。若把 Token 写进 `install.conf`，完成后限制该文件读取或删除它。

### 2.2 手动安装到固定目录

在管理员 **PowerShell** 中执行。以下示例把程序放在 `D:\Project`，数据放在 `C:\ProgramData\jarpilot`：

```powershell
& 'D:\Project\jarpilot-agent.exe' --version
& 'D:\Project\jarpilot-agent.exe' install --data-dir 'C:\ProgramData\jarpilot'
& 'D:\Project\jarpilot-agent.exe' join 'ws://192.168.2.2:7700' --token '在本机填入控制端Token' --data-dir 'C:\ProgramData\jarpilot'
& 'D:\Project\jarpilot-agent.exe' start --data-dir 'C:\ProgramData\jarpilot'
& 'D:\Project\jarpilot-agent.exe' status --data-dir 'C:\ProgramData\jarpilot'
```

若控制端使用 HTTPS/WSS，把地址改为 `wss://...`；私有 CA 可增加 `--tls-ca-file 'D:\Project\server-ca.crt'`。PowerShell 的 `&` 是执行带引号程序路径的运算符；在 **CMD** 中不要复制 `PS C:\...>` 提示符，也不要使用 `&`：

```bat
"D:\Project\jarpilot-agent.exe" status --data-dir "C:\ProgramData\jarpilot"
```

![控制端看到的在线 Agent（演示数据）](images/manual/machine.png)

## 3. Linux 首次安装

### 3.1 使用离线安装包

解压对应架构的 `jarpilot-agent-linux-amd64-0.68.6.tar.gz` 或 `jarpilot-agent-linux-arm64-0.68.6.tar.gz`。可在 `install.conf` 预填 `SERVER_URL`、`TOKEN`，也可运行时输入。安装包顶层还有一个同名目录，先进入该目录：

```bash
tar -xzf jarpilot-agent-linux-amd64-0.68.6.tar.gz
cd jarpilot-agent-linux-amd64-0.68.6
sudo ./install.sh
```

脚本默认安装为：

```text
程序     /opt/jarpilot/jarpilot-agent.bin
数据目录 /opt/jarpilot/jarpilot-agent
命令入口 /usr/local/bin/jarpilot-agent
日志     /opt/jarpilot/jarpilot-agent/logs/agent.log
```

系统服务已存在时安装脚本会停止；先确认原程序和原数据目录，再决定升级方式。

### 3.2 手动安装

```bash
sudo mkdir -p /opt/jarpilot
sudo install -m 0755 ./jarpilot-agent-linux-amd64 /opt/jarpilot/jarpilot-agent.bin
sudo /opt/jarpilot/jarpilot-agent.bin install --data-dir /opt/jarpilot/jarpilot-agent
sudo /opt/jarpilot/jarpilot-agent.bin join ws://192.168.2.2:7700 \
  --token '在本机填入控制端Token' --data-dir /opt/jarpilot/jarpilot-agent
sudo /opt/jarpilot/jarpilot-agent.bin start --data-dir /opt/jarpilot/jarpilot-agent
sudo /opt/jarpilot/jarpilot-agent.bin status --data-dir /opt/jarpilot/jarpilot-agent
```

如果从解压后的安装包手动安装，复制源文件名为 `./jarpilot-agent`，目标程序仍可命名为 `jarpilot-agent.bin`。`agent.yaml` 中有 Token，请限制数据目录及配置文件的读取权限。使用 systemd 的机器可执行 `systemctl status jarpilot-agent` 看服务状态。

## 4. 选择连接方向

### 4.1 Agent 回连控制端

在 Agent 数据目录的 `agent.yaml` 中核对：

```yaml
node_name: app-01
server_url: ws://192.168.2.2:7700
token: "与控制端一致的Token"
```

HTTPS/WSS 环境使用 `wss://`；私有 CA 可配置 `tls_ca_file`。控制端把证书放进 `certs` 文件夹启用 HTTPS 后（0.67.4 起），同一端口仍接受 `ws://`，已接入的 Agent 不改也能连上，只是连接仍为明文。Agent 发起连接，防火墙需允许 Agent 出站访问控制端。服务启动后，网页左侧应出现节点。**回连模式不需要在 Agent 机器对外开放 `7717`**；本地 API 默认只监听回环地址。

### 4.2 控制端主动拨号 Agent

若 Agent 不能回连，先在 Agent 上配置正向监听。示例 Linux `agent.yaml`：

```yaml
node_name: app-01
server_url: ""
token: "与控制端一致的Token"
control_listen: 0.0.0.0:7720
control_allow:
  - 192.168.2.2
```

Windows 同样在实际数据目录的 `agent.yaml` 修改。`control_allow` 填**控制端到 Agent 的实际来源 IP**；若经 NAT 或跳板，可能与浏览器访问的控制端地址不同。修改后需要重启 Agent 才生效。随后在控制端主页“主动连接节点”填写 `AgentIP:7720`；使用 TLS 时勾选证书连接并上传 Agent 的 CRT。

也可以先用 CLI 写入监听和白名单，再核对 `agent.yaml`：

```bash
sudo /opt/jarpilot/jarpilot-agent.bin --data-dir /opt/jarpilot/jarpilot-agent \
  listen 0.0.0.0:7720 --token '在本机填入控制端Token' --allow 192.168.2.2
```

`listen` **不会自动清空**已有 `server_url`。只使用正向连接时，仍需在 `agent.yaml` 中把 `server_url` 清空，再重启服务。正向连接可在可信内网仅用 Token；跨不可信网络应配置正向 TLS，并让控制端核验证书。

![控制端主动连接节点（演示数据）](images/manual/add-machine.png)

正向 TLS 需在 Agent 配对设置 `control_tls_cert_file` 和 `control_tls_key_file`；Agent 持有证书及私钥，Server 只需信任并验证 CRT。使用 IP 拨号时证书 SAN 需要包含该 IP。`control_listen` 是 JarPilot 控制端口，不是业务健康检查端口，也不是本地 API 的 `7717`。

### 4.3 跳板和路径型 WebSocket

当控制端只能访问跳板 Agent，由跳板访问目标 Agent 时，控制端拨号地址可用 `via://跳板节点ID/目标IP:端口`。跳板的 `agent.yaml` 必须显式给出 `relay_allow`，只允许目标地址和端口。若外部地址带 `/jarpilot` 等路径，目标 Agent 应使用独立的 `control_ws_listen`，或由 Nginx 转发到该监听；原始 TCP 监听无法直接理解 HTTP 路径。配置示例和 TLS 说明见 [README：连接方式](../README.md#connections)。

例如跳板可以访问 `10.91.142.16:7720`，在跳板的 `agent.yaml` 填入：

```yaml
relay_allow:
  - "10.91.142.16:7720"
```

重启跳板 Agent 后，在控制端“主动连接节点”填写 `via://跳板节点ID/10.91.142.16:7720`。目标 Agent 的 `control_allow` 应允许**跳板机的来源 IP**。如目标改用 WebSocket 路径，则在目标配置 `control_ws_listen`、可选 `control_ws_path`，并在拨号地址后追加相应路径。Agent 本机的 `listen_addr`、`control_listen`、`control_ws_listen` 不能占用同一个端口。

### 4.4 关键配置项

| 字段 | 用途 | 常见检查点 |
|---|---|---|
| `node_name` | 控制端显示的机器名 | 不影响节点 ID；显示备注可在网页修改 |
| `server_url` | Agent 回连 Server | 只用正向时设为 `""` |
| `token` | 控制通道认证 | 回连或正向任一种启用时都不能为空 |
| `control_listen` | 原始 TCP 正向控制端口 | 防火墙允许 Server 或跳板访问 |
| `control_ws_listen`、`control_ws_path` | 带路径的 WebSocket 正向监听 | 与 `control_listen` 使用不同端口 |
| `control_allow` | 正向来源 IP/CIDR 白名单 | 填 Agent 实际看到的来源，支持 CIDR |
| `relay_allow` | 跳板允许转发的目标地址 | 留空时不能作为跳板 |
| `listen_addr` | Agent 本地 API | 默认 `127.0.0.1:7717`，通常不对外开放 |
| `java_home` | Agent 默认 JDK | 服务也可单独选择 JDK |

## 5. 验证、日志和排障

安装后依次验证：

1. 在目标机器执行 `status`，确认 `jarpilot-agent` 系统服务处于运行状态；再确认进程命令行带有预期的 `--data-dir`。
2. 在控制端网页左侧找到新节点，核对机器名、系统架构、Agent 版本和“在线”。首次出现节点后可在“账号 → 账号列表 → 机器权限”中授予需要操作它的账号。一次安装了多台时，点主页“控制端信息”里的“机器连接”卡片（0.68.5 起），在一张表里核对全部机器的状态、IP、系统、Agent 版本和硬件信息，“版本不一致”可只看版本与控制端不同的机器。
3. 回连模式核对目标机器到 Server 地址的连通性；正向模式核对 Agent 的监听端口及 Server 到 Agent 的连通性。网络通，不代表 Token/TLS 已通过认证。
4. 在网页点节点的“刷新”，确认控制连接延迟和受管服务列表能更新；有权限时可打开“Agent 日志”查看启动过程。

正向监听和连通性可用以下只读命令检查：

```bash
# Linux Agent 机器
sudo systemctl status jarpilot-agent --no-pager
sudo ss -ltnp | grep ':7720'
```

```powershell
# Windows Agent 机器
Get-CimInstance Win32_Process -Filter "Name='jarpilot-agent.exe'" | Select-Object ProcessId,CommandLine
Get-NetTCPConnection -State Listen | Where-Object LocalPort -eq 7720
```

```powershell
# Windows 控制端机器：只确认 TCP 可达
Test-NetConnection 目标AgentIP -Port 7720
```

若目标是 Windows 7，系统可能没有 `Get-CimInstance`、`Get-NetTCPConnection` 或 `Test-NetConnection`；可用 `wmic process where "name='jarpilot-agent.exe'" get ProcessId,CommandLine` 查看进程，用 `netstat -ano | findstr :7720` 检查本机监听，在其他有测试命令的机器上确认远端连通性。

确认运行程序的真实数据目录：

```powershell
# Windows PowerShell
Get-CimInstance Win32_Process -Filter "Name='jarpilot-agent.exe'" | Select-Object ProcessId,CommandLine
Get-Content 'C:\ProgramData\jarpilot\logs\agent.log' -Tail 80
```

```bash
# Linux
systemctl status jarpilot-agent
journalctl -u jarpilot-agent -n 80 --no-pager
tail -n 80 /opt/jarpilot/jarpilot-agent/logs/agent.log
```

实际日志应以进程命令行或服务定义中的 `--data-dir` 为准。Agent 本地 `status` 可同时显示系统服务状态和本地 API 信息。

| 日志或现象 | 检查方法 |
|---|---|
| `EOF`，Agent 记录“控制端 Token 无效” | 在控制端本机查看接入 Token，与 Agent 的 `agent.yaml` 比对；修改后重启 Agent |
| `IP 不在白名单` | 核对 Agent 看到的控制端实际出口 IP，调整 `control_allow` |
| `连接过多或暂时限流` | 连续失败可能暂禁来源 IP 10 分钟；先解决 Token/TLS 错误再重试 |
| `配置 server_url、control_listen 或 control_ws_listen 时必须设置非空 token` | 在实际数据目录的 `agent.yaml` 填入与 Server 一致的非空 `token`；只用正向模式时还需清空不需要的 `server_url` |
| TLS 证书错误 | 核对 CRT 有效期、SAN、拨号 IP/域名、Agent 的 `.pem`/`.key` 配对 |
| 控制端口未监听 | 检查 `control_listen` 是否正确、端口是否被占用、Agent 启动日志 |
| 服务进程在运行但网页离线 | 检查 Agent 进程、实际数据目录、控制连接和控制端日志；勿启动第二个使用同数据目录的 Agent |
| `服务已启动但网页状态为 stopped` | 对比进程 PID、JAR 绝对路径和 Agent 服务定义；若原 systemd 服务仍自动拉起同一程序，应先确认接管方式，避免双实例 |

## 6. 升级、备份与卸载

在网页节点页点击“升级 Agent”，选择目标平台对应的**原始可执行文件**；页面会在目标 Agent 支持时自动压缩后上传，无需手动选择 ZIP/tar.gz。批量升级按平台选择机器。新版 Agent 支持进程交接，正常升级保持受管业务 PID，但旧版首次迁移和异常失败仍需按维护窗口计划。升级后旧程序备份最多保留十份；辅助程序等升级残留文件在程序启动时自动清理，保留最近 15 次升级的（0.65.1 起）。先升级 Server，再升级需要新功能的 Agent。由 Agent 启动的 nginx / Crest 在升级期间照常运行（0.68.4 起）；从 0.68.3 或更早版本升级时，Crest 仍会退出一次，升级后在“反向代理”页签点“启动”。升级跳板与下级时先升级下级、等待其重新上线，再升级跳板。

升级后通常几秒内重新上线。Linux 上从 0.64.0 及更早版本升级时约 2 分钟后才上线，期间业务不受影响，不要手动重启 Agent；已运行 0.65.0 后再升级不再等待。CentOS 7、Ubuntu 16.04 等较老的系统，0.64.0 及更早版本不能在线升级，首次升到 0.65.0 须在维护窗口停止服务、替换程序文件、再启动（停止 Agent 会停止其业务）。

备份至少包含数据目录的 `agent.yaml`、`services/`、`dbconns.yaml`、`machine_env.json`、`nginx_watch.json`（开启反向代理自动拉起时）、`jdk/`、`backups/`，以及业务数据目录。Agent 普通 `stop`、`restart` 和卸载会停止受管服务，不等同于在线升级的进程交接。

卸载只在确认业务可中断后执行，保留数据目录供手工恢复。Windows 使用管理员终端 `jarpilot-agent.exe uninstall --data-dir ...`；Linux 可使用安装包 `sudo ./uninstall.sh`。卸载前再次核对程序路径和原 `--data-dir`。**普通 `stop/restart/uninstall` 会停止 Agent 监管的业务进程；在线升级采用单独的进程交接流程。** 反向代理不在其中：停止或卸载 Agent 后 nginx / Crest 继续运行，需要时先在页面上停止。
