# 🚀 JarPilot 0.21.0 发布说明

JarPilot 0.21.0 面向离线局域网环境，重点改进 Agent 进程交接、已有 JAR 服务接管、日志管理、安装目录和安全边界。

## ✨ 主要更新

### 🔄 Agent 升级保留业务进程

- 支持协议 1 的 Agent 升级时，记录 PID、进程身份、启动状态和重启计数。
- 升级会暂停旧 Agent 监管并保留业务进程；新版 Agent 启动后校验 PID 和进程身份，再继续监管。
- 保留原日志输出和手动启停状态；手动停止的自启动服务不会被升级流程重新拉起。
- Linux systemd、macOS launchd、Windows Job Object 会先进行保护检查，无法确认业务进程可存活时拒绝升级。
- 旧 Agent 首次升级到 0.21.0 需要维护窗口；普通 `stop`、`restart`、卸载仍会停止业务。

### 🧩 添加已有服务

- **登记已有 JAR**：填写目标机上的绝对路径，保存后保持停止，不会自动启动。
- **接管运行中的 JAR**：先输入 PID 读取信息，再确认接管。
- Agent 会核对真实 `java/javaw`、明确的 `-jar` 参数、JAR 文件和 PID 身份，拒绝 PID 复用、非 Java 进程、路径不一致和重复接管。
- 接管不会改变当前 PID、stdout/stderr 或日志位置，也不会自动复制完整环境变量。

### 📝 日志清空与审计

- 支持清空服务、Agent、Agent 升级、nginx/crest、控制端和控制端升级日志。
- 清空在原文件上 truncate，保留文件和打开的文件句柄；运行中的进程可以继续写入。
- 支持当前/轮转日志；自定义文件仅允许 `.log`、`.out`、`.err` 及轮转名称。
- 拒绝符号链接、多硬链接、非普通文件、JAR 和常见配置文件。
- “清空审计记录”同时清空当前和轮转审计文件，并保留本次清空记录。
- 清空操作仅管理员可用，需要确认并写入审计。

### 📁 默认数据目录

默认目录改为真实可执行文件旁的子目录：

```text
jarpilot-server.exe  → jarpilot-server/
jarpilot-agent.exe   → jarpilot-agent/
```

Linux/macOS 建议保留发行文件名或使用 `.bin`，避免无后缀程序与同名数据目录冲突。目录优先级为：`--data-dir` → `JARPILOT_SERVER_HOME`/`JARPILOT_HOME` → 程序旁默认目录。旧安装的原 `--data-dir` 不会自动迁移。

### 🛡️ 其他改进

- 控制端和 Agent 在线升级增加平台、产品、版本、SHA-256 和升级协议校验。
- 正向 TCP 文件传输继续复用控制连接，不依赖 Agent 回连 HTTP。
- 加强敏感配置权限、进程身份、路径、符号链接、来源和请求体保护。
- 完善控制端升级、Agent 保留进程、已有服务、日志清空和数据目录回归测试。

## ⚠️ 升级注意事项

1. 先备份 Server/Agent 配置、应用、JDK、TLS 文件和数据库连接配置。
2. 旧 Agent 首次升级到 0.21.0 时安排维护窗口；之后才可使用保留业务进程的在线升级。
3. 已有外部进程接管前，协调原有 supervisor/systemd/脚本，避免两个管理器同时启动同一 JAR。
4. 控制端在线升级返回 `202` 只代表任务受理，需等待页面确认新版本已监听并就绪。
5. 程序二进制回滚不等于数据或配置迁移回滚，升级前请保留独立备份。

## ✅ 验证

```bash
go1.20.14 test ./...
go1.20.14 test -race ./internal/agent ./internal/server
go1.20.14 vet ./...
GO=go1.20.14 ./scripts/e2e.sh
GO=go1.20.14 E2E_TLS=1 ./scripts/e2e.sh
GO=go1.20.14 python3 scripts/test-agent-preserve-upgrade.py
GO=go1.20.14 python3 scripts/test-server-upgrade.py
node scripts/test-existing-service-ui.js
node scripts/test-log-clear-ui.js
node scripts/test-server-update-ui.js
node scripts/test-dial-ui.js
```

## 📦 构建产物

```bash
VERSION=0.21.0 ./build.sh
VERSION=0.21.0 ./package.sh
```

生成 12 个跨平台二进制和 4 个 Agent 离线安装包，使用 Go 1.20.14 构建。
