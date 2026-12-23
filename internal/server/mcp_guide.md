# JarPilot MCP 调用说明

适用于 JarPilot 0.67.0 起。如何开启 MCP、生成令牌和安全设计，见 README 的“MCP 接入”一节。本文说明 AI 助手或脚本连上控制端后可以用的内容：

- 有哪些工具，每个工具的参数和返回值；
- 用 `jarpilot_api` 能调用哪些控制端接口，哪些接口 MCP 不能调用；
- 不用 AI 客户端、直接用 curl 调用 MCP 的方法；
- 报错的含义和各项大小、时间限制。

超级管理员在控制端首页“MCP 接入”卡片的标题行点“调用说明”，可以在页面上查看本文（不需要先开启 MCP 或生成令牌），示例命令里的地址会换成当前控制端的地址。

日常使用时不必记这些：AI 助手会读取工具说明，需要时自己调用 `jarpilot_api_reference` 查接口。本文供管理员了解 AI 能做什么，以及自己写脚本时参考。

## 目录

1. [连接方式](#1-连接方式)
2. [工具一览](#2-工具一览)
3. [各工具的参数和返回](#3-各工具的参数和返回)
4. [用 jarpilot_api 能调用的接口](#4-用-jarpilot_api-能调用的接口)
5. [MCP 不能调用的接口](#5-mcp-不能调用的接口)
6. [直接用 curl 调用 MCP](#6-直接用-curl-调用-mcp)
7. [用令牌直接调用 REST 接口（传大文件）](#7-用令牌直接调用-rest-接口传大文件)
8. [报错说明](#8-报错说明)
9. [限制一览](#9-限制一览)
10. [操作记录](#10-操作记录)

---

## 1. 连接方式

| 项目 | 说明 |
|---|---|
| 地址 | `http://控制端IP:7700/mcp`。设了 `base_path` 要带上，例如 `http://控制端IP:7700/jarpilot/mcp`；配了 HTTPS 时用 `https://` |
| 方法 | 只接受 `POST`。`GET`、`DELETE` 返回 405：控制端不提供事件流，也不建立会话 |
| 认证 | 请求头 `Authorization: Bearer jpmcp_…`。令牌由超级管理员在首页“MCP 接入（AI 助手）”生成 |
| 传输方式 | Streamable HTTP，响应一律是 `application/json`，不使用 SSE |
| 协议版本 | 新版 `2026-07-28`：每个请求在 `_meta` 里写版本，用 `server/discover` 获取服务信息。旧版 `2025-11-25`、`2025-06-18`、`2025-03-26`、`2024-11-05`：先用 `initialize` 握手。两种方式都支持 |
| 支持的方法 | `initialize`、`server/discover`、`ping`、`tools/list`、`tools/call`；`resources/list`、`prompts/list` 返回空列表；通知（`notifications/*`）返回 202 |

**Claude Code**

```bash
claude mcp add --transport http jarpilot http://控制端IP:7700/mcp --header "Authorization: Bearer 令牌"
```

**Cursor、Cherry Studio、VS Code 等**（客户端要求选类型时选 Streamable HTTP，有的叫 http）

```json
{
  "mcpServers": {
    "jarpilot": {
      "type": "http",
      "url": "http://控制端IP:7700/mcp",
      "headers": { "Authorization": "Bearer 令牌" }
    }
  }
}
```

生成令牌或点列表中“重置密钥”后，卡片会显示填好地址和令牌的配置，直接复制即可（也可在列表中随时对令牌“改名”）。

**令牌的身份**：令牌绑定一个账号，用这个账号的角色、操作权限和可见机器（含下级控制端的机器），与该账号登录网页时完全相同。令牌分两种：

- **可操作**：账号能做的都能做，第 5 节列出的接口除外。
- **只读**：只能查看。连上后只能看到 5 个工具，见下表。

## 2. 工具一览

| 工具 | 中文名 | 只读令牌 | 用途 |
|---|---|:-:|---|
| `jarpilot_list_machines` | 列出机器 | ✓ | 全部可见机器：在线状态、系统、IP、Agent 版本、服务运行数、有问题的服务 |
| `jarpilot_list_services` | 列出机器上的服务 | ✓ | 一台机器上的服务和实时状态 |
| `jarpilot_service_logs` | 查看服务日志 | ✓ | 服务日志的最后若干行 |
| `jarpilot_service_control` | 启动/停止/重启服务 | — | 启动、停止、重启一个服务 |
| `jarpilot_run_command` | 在机器上执行命令 | — | 执行一条 shell 命令，和网页“终端”相同 |
| `jarpilot_command_output` | 读取或停止正在执行的命令 | — | 继续读取长时间运行的命令输出，或中断命令 |
| `jarpilot_api` | 调用控制端接口 | ✓ | 调用任意 `/api/` 接口，网页上的操作都能完成（只读令牌只能查看） |
| `jarpilot_upload` | 上传文件到控制端接口 | — | 发布小体积 JAR、上传配置文件等，单个文件最多 16 MiB |
| `jarpilot_large_upload` | 大文件直接上传提示 | — | 超过 16 MiB 的大文件或本机安装包（最大 2 GiB），生成含 30 分钟单路径临时上传凭证的 `curl` 直传命令 |
| `jarpilot_api_reference` | 查询控制端接口说明 | ✓ | 查接口路径、参数和返回字段 |

前 6 个工具覆盖最常用的操作，AI 不用查接口就能用。其余功能（部署、配置文件、机器文件、数据库、Nginx、JDK、发布与回退、下级控制端、升级等）通过 `jarpilot_api` 调用，AI 会先用 `jarpilot_api_reference` 查路径和字段。

### 参数 `machine` 的写法

带 `machine` 参数的工具，可以填以下任意一种：

- 机器 ID：本机连接的机器是 12 位十六进制，如 `1e814b35a913`；下级控制端的机器是 `下级ID~机器ID`，如 `a1b2c3d4~1e814b35a913`，多级时继续用 `~` 连接。
- 机器名称或备注名：不区分大小写，必须只匹配一台机器。有重名时会报错，并列出这些机器的 ID。

## 3. 各工具的参数和返回

参数名后带 `*` 的为必填。

### 3.1 jarpilot_list_machines（列出机器）

| 参数 | 类型 | 说明 |
|---|---|---|
| `filter` | 字符串 | 可选。按名称、备注名、ID、IP、下级控制端名称过滤，包含即可 |

返回 JSON：

```json
{
  "machines": [
    {
      "id": "1e814b35a913",
      "name": "app-01",
      "label": "应用1",
      "online": true,
      "system": "linux/amd64",
      "ip": "10.0.0.11",
      "agent_version": "0.67.0",
      "child_server": "地市控制端",
      "services_running": 5,
      "services_total": 6,
      "problem_services": ["yx-admin(failed)"],
      "terminal": true,
      "note": "机器离线，服务状态是离线前最后一次上报的，不代表现在在运行"
    }
  ],
  "count": 1
}
```

- `problem_services`：状态为 `failed`、`backoff` 或健康检查失败的服务，写成“服务名(状态)”。
- `terminal`：这台机器的 Agent 是否支持执行命令。
- `child_server`：只有下级控制端的机器才有，多级时写成“一级 › 二级”。
- `note`：只在三种情况下出现：机器离线、下级控制端未连接、Agent 正在升级。这时服务状态是最后一次上报的，不代表现在的状态。

### 3.2 jarpilot_list_services（列出机器上的服务）

| 参数 | 类型 | 说明 |
|---|---|---|
| `machine`* | 字符串 | 机器 ID 或名称 |

返回 `{"machine": {"id", "name", "online"}, "services": [...]}`。每个服务包含：

| 字段 | 说明 |
|---|---|
| `name`、`label`、`kind` | 服务名、备注名、类型（空表示 JAR，其他如 `nacos`、`tomcat`、`redis`、`minio`、`container`） |
| `state` | `stopped`、`starting`、`running`、`backoff`（重启等待中）、`failed` |
| `pid`、`uptime_sec`、`restarts` | 进程号、运行秒数、自动重启次数 |
| `healthy`、`last_error` | 健康检查结果、最近一次错误 |
| `auto_start` | 是否随 Agent 自动启动 |
| `jar` | JAR 路径 |
| `mem_rss`、`cpu_percent` | 内存（字节）、CPU 占用 |
| `container` | 容器服务的运行时和镜像 `{"runtime", "image"}` |
| `backend_updated_at`、`frontend_updated_at` | 后端程序（JAR、容器服务定义或绝对路径的启动程序）和前端目录（取所有前端目录中最新的文件或子目录）的最后修改时间，Unix 毫秒；查不到或 Agent 低于 0.68.5 时不返回 |

### 3.3 jarpilot_service_logs（查看服务日志）

| 参数 | 类型 | 说明 |
|---|---|---|
| `machine`* | 字符串 | 机器 ID 或名称 |
| `service`* | 字符串 | 服务名 |
| `lines` | 整数 | 行数，1–5000，默认 200 |
| `file` | 字符串 | 服务目录下的其他日志文件，相对路径，如 `logs/app.log` |
| `prev` | 布尔 | 读取上一份滚动日志（`服务名.log.1`） |
| `encoding` | 字符串 | `auto`（默认）、`utf-8`、`gbk` |

返回日志文本。容器服务不带 `file`、`prev` 时读取容器日志。内容超过 512 KiB 时只保留最后部分。账号需要“日志”菜单权限。

### 3.4 jarpilot_service_control（启动/停止/重启服务）

| 参数 | 类型 | 说明 |
|---|---|---|
| `machine`* | 字符串 | 机器 ID 或名称 |
| `service`* | 字符串 | 服务名 |
| `action`* | 字符串 | `start` 启动、`stop` 停止、`restart` 重启 |

- 启动和重启会先启动它依赖（`depends_on`）的服务。
- 工具等服务操作完成后才返回：启动、重启最多等 10 分钟，停止最多等 12 分钟。
- 需要操作权限“启动、停止、重启服务”。

成功时返回“已重启 app-01 上的服务 yx-admin。…”，失败时返回控制端的中文报错。

### 3.5 jarpilot_run_command（在机器上执行命令）

| 参数 | 类型 | 说明 |
|---|---|---|
| `machine`* | 字符串 | 机器 ID 或名称 |
| `command`* | 字符串 | 命令，最多 4096 字节 |
| `timeout_seconds` | 整数 | 命令最长运行时间，1–3600，默认 600，超时由 Agent 结束 |
| `wait_seconds` | 整数 | 本次调用最多等多久，0–120，默认 30 |

- Linux、macOS 用 `/bin/sh -c` 执行，Windows 用 `cmd.exe /D /C` 执行。命令以 Agent 的运行账号、在 Agent 数据目录下运行，和网页“终端”相同。
- 每条命令单独执行，上一条的 `cd` 和环境变量不会保留到下一条。
- 需要账号角色是超级管理员或管理员（自定义角色看它的基础角色），并且有操作权限“执行终端命令”。每台机器最多同时运行 16 条命令。
- 机器离线时直接报错。

返回文本的第一行是状态：

- `命令已结束，退出码 0（用时 35 ms）。`
- `命令超时，已被结束…`，或 `命令已被中断…`
- `命令仍在运行。继续读取：jarpilot_command_output，machine="…"，command_id="…"，offset=1234；要中断时加 stop=true。`

后面是机器名和输出。退出码不为 0 或超时时，结果标记为出错（`isError: true`）。每次调用最多返回 256 KiB 输出，超出时保留最后部分。

旧版 Agent 不支持流式输出，这时工具一直等到命令结束才返回，命令最长 120 秒。

### 3.6 jarpilot_command_output（读取或停止正在执行的命令）

| 参数 | 类型 | 说明 |
|---|---|---|
| `machine`* | 字符串 | 与启动命令时相同 |
| `command_id`* | 字符串 | `jarpilot_run_command` 返回的 command_id |
| `offset`* | 整数 | 上次返回的 offset |
| `wait_seconds` | 整数 | 最多等多久，0–120，默认 30 |
| `stop` | 布尔 | 先中断命令再读取：第一次发 Ctrl+C，2 秒后强制结束；再次 stop 立即结束 |

返回格式和 `jarpilot_run_command` 相同。

- 只有启动命令的账号能读取和中断。
- 命令结束超过 5 分钟或 Agent 重启过后，结果不再保留，这时返回“Agent 已不再保留它的结果”。
- Agent 只保留最后 1 MiB 输出，读得太慢时中间部分会丢掉，返回里会注明。

### 3.7 jarpilot_api（调用控制端接口）

| 参数 | 类型 | 说明 |
|---|---|---|
| `method`* | 字符串 | `GET`、`POST`、`PUT`、`DELETE` |
| `path`* | 字符串 | 以 `/api/` 开头的路径，可以带查询串。路径中的机器 ID、服务名按 URL 规则转义。不能含 `.`、`..` 段，不能带协议和主机 |
| `query` | 对象 | 查询参数，追加到 path 后，值为字符串、数字或布尔 |
| `body` | 任意 JSON | 请求体，按接口要求传 JSON 对象或数组；GET、DELETE 一般不传 |

返回文本：

```text
HTTP 200
Content-Disposition: …（只有下载类接口才有这一行）

{接口的原始响应}
```

- JSON 和文本原样返回。
- 二进制内容用 base64 返回，最多 1 MiB；更大的只返回类型和大小，请到网页上下载。
- 文本超过 1 MiB 时截断，并提示用分页、行数或过滤参数缩小范围。
- HTTP 状态 ≥ 400 时结果标记为出错，正文里是接口的中文报错，例如 `{"error":"节点 \"app-01\" 当前离线"}`。

示例：

```json
{"method": "GET", "path": "/api/nodes/1e814b35a913/services/yx-admin"}
{"method": "POST", "path": "/api/nodes/1e814b35a913/services/yx-admin/files/read", "body": {"path": "application.yml"}}
{"method": "GET", "path": "/api/releases", "query": {"service": "yx-admin", "n": 10}}
```

### 3.8 jarpilot_upload（上传文件到控制端接口）

| 参数 | 类型 | 说明 |
|---|---|---|
| `path`* | 字符串 | 上传接口路径，如 `/api/nodes/{id}/services/{name}/jar` |
| `filename`* | 字符串 | 文件名，如 `app.jar`。有的接口按扩展名判断格式，要写对 |
| `content_base64` | 字符串 | 文件内容的 base64，二进制文件用这个 |
| `content_text` | 字符串 | 文本文件内容，与 `content_base64` 二选一 |
| `fields` | 对象 | 和文件一起提交的表单字段，如 `{"note": "修复登录"}` |
| `file_field` | 字符串 | 文件字段名，默认 `file` |

- 文件解码后最多 16 MiB。超过 16 MiB 的大文件或本机磁盘上的安装包不要转 base64，请调用 `jarpilot_large_upload` 获取带临时上传凭证的 `curl` 直传命令（若误调 `jarpilot_upload` 传入超限内容或未传内容，也会直接返回该 `curl` 命令）。
- 查询参数直接写在 path 里，例如 `…/jar?restart=1&verify=1`。
- 表单字段先于文件发送，与网页上传的顺序相同。

示例（发布 JAR 并重启，等健康检查通过，失败自动回退）：

```json
{
  "path": "/api/nodes/1e814b35a913/services/yx-admin/jar?restart=1&verify=1",
  "filename": "yx-admin.jar",
  "content_base64": "UEsDBBQAAAAI…",
  "fields": {"note": "修复导出超时"}
}
```

### 3.9 jarpilot_large_upload（大文件直接上传提示）

| 参数 | 类型 | 说明 |
|---|---|---|
| `machine` | 字符串 | 机器 ID 或唯一名称/备注名；与 `service` 一起传时自动生成发布 JAR 路径 |
| `service` | 字符串 | 服务名（配合 `machine` 生成 `/api/nodes/{id}/services/{name}/jar`） |
| `path` | 字符串 | 任意上传接口路径（以 `/api/` 开头，可带查询串），如 `/api/nodes/{id}/jdks`、`/api/nodes/{id}/system-packages/preflight` |
| `local_file` | 字符串 | 本机待上传文件路径，默认 `app.jar` |
| `restart` | 布尔 | 发布 JAR 时是否替换后重启（`machine`+`service` 模式默认 `true`） |
| `verify` | 布尔 | 发布 JAR 时是否等待健康检查并在失败时自动回滚 |
| `fields` | 对象 | 与文件一起提交的表单字段，生成的 `curl` 中自动排在文件字段之前 |
| `file_field` | 字符串 | 文件字段名，默认 `file` |

- 用于上传超过 16 MiB 的大文件或本机现成安装包（单个文件最大 2 GiB），避免 AI 读取大文件转 base64。
- 传入目标路径（或 `machine` + `service`）且当前账号对该路径有上传权限时，签发一个 **30 分钟内仅对该上传接口路径有效** 的临时凭证 `jpupl_…`，返回可直接在本机终端执行的 `curl` 命令（不会回显永久 `jpmcp_…` 令牌明文；用户手里的原 `jpmcp_…` 令牌同样有效）。
- 不传任何路径参数时，返回常用大文件上传接口一览与标准 `curl` 命令模板。

### 3.10 jarpilot_api_reference（查询控制端接口说明）

| 参数 | 类型 | 说明 |
|---|---|---|
| `section` | 字符串 | 章节标题或其中一部分，如 `Services`、`Terminal`、`Databases` |
| `search` | 字符串 | 关键词，返回包含它的接口条目，如 `rollback`、`nginx` |

不带参数时返回通用约定和章节目录。内容是英文，供 AI 阅读，原文是源码里的 `internal/server/mcp_api.md`，随程序一起编译。

章节：Conventions、Identity、Machines (nodes)、Services、Deployment by service kind、Files of a service、Releases and backups (JAR)、Machine files、Terminal、Disks (Linux)、System packages (Linux)、Machine settings, time, reboot、JDKs、Reverse proxy (nginx / Crest)、Databases、Logs、Monitoring、Operations、Audit、Accounts and roles、Machine groups and order、Dial、Child servers、Agent upgrade、Server info, upgrade, backup, logs、Downloads、Appendix A: ServiceSpec、Appendix B: Staged (chunked) upload。

---

## 4. 用 jarpilot_api 能调用的接口

下表按功能列出主要接口。`{id}` 是机器 ID，`{name}` 是服务名。每个接口还要满足账号的菜单和操作权限；只读令牌只能调用 GET 接口，以及标“只读可用”的两个 POST。

完整的字段说明用 `jarpilot_api_reference` 查询，或看源码里的 `internal/server/mcp_api.md`。

### 4.1 账号与机器

| 接口 | 说明 |
|---|---|
| `GET /api/me` | 当前账号：角色、可用菜单和操作权限 |
| `GET /api/nodes` | 全部可见机器（含下级）、服务状态、功能标志 |
| `GET /api/nodes/{id}/sysinfo` | 实时 CPU、内存、磁盘、网络、系统版本 |
| `GET /api/machines/sysinfo` | 一次读取全部在线可见机器的实时 CPU、内存、磁盘和系统版本（0.68.5 起） |
| `GET /api/nodes/{id}/export` | 导出机器上所有服务定义 |
| `POST /api/nodes/{id}/label` | 修改机器备注名 `{label}` |
| `DELETE /api/nodes/{id}` | 移除已离线的机器记录 |
| `GET/POST /api/node-groups`、`…/{gid}/rename`、`…/{gid}/delete`、`…/order`、`…/group-order` | 机器分组和排序 |
| `POST /api/nodes/{id}/group` | 把机器移到分组 `{group_id}` |

### 4.2 服务

| 接口 | 说明 |
|---|---|
| `GET /api/nodes/{id}/services` | 服务列表和实时状态 |
| `GET /api/nodes/{id}/services/{name}` | 服务定义和状态 |
| `POST /api/nodes/{id}/services` | 新建服务定义（ServiceSpec） |
| `PUT /api/nodes/{id}/services/{name}` | 新建或替换服务定义，重启后生效 |
| `POST /api/nodes/{id}/services/{name}/start` \| `stop` \| `restart` | 启停服务 |
| `GET /api/nodes/{id}/services/{name}/remove-plan` | 删除服务时可一并删除的文件 |
| `DELETE /api/nodes/{id}/services/{name}` | 删除服务，可带 `items`、`revision` 一并删文件 |
| `POST /api/nodes/{id}/jar-preflight` | 检查 JAR 与 Java 版本是否兼容 |

### 4.3 部署

| 接口 | 说明 |
|---|---|
| `POST /api/nodes/{id}/services/{name}/jar` | 上传新 JAR（multipart）。`?restart=1` 替换后重启，`verify=1` 等健康检查、失败自动回退；`targets` 可同时发到多台同名服务 |
| `POST /api/nodes/{id}/tomcat` | 登记已有 Tomcat |
| `POST /api/nodes/{id}/nacos` | 上传安装包部署 Nacos（multipart） |
| `POST /api/nodes/{id}/services/{name}/nacos/database` | 读取、测试、修改 Nacos 数据源 |
| `POST /api/nodes/{id}/services/{name}/nacos` | Nacos 命名空间和配置管理 |
| `POST /api/nodes/{id}/binary-service` | 部署 Redis、达梦 CDM、MinIO、RustFS（multipart） |
| `GET/POST /api/nodes/{id}/containers` | 查看容器运行时；部署容器服务（本机镜像、拉取、镜像包） |
| `POST /api/nodes/{id}/services/{name}/container` | 更换镜像或回到历史镜像 |
| `GET /api/nodes/{id}/existing-service/processes` | 机器上可接管的进程 |
| `POST /api/nodes/{id}/existing-service/inspect`、`…/existing-service` | 检查进程、登记或接管已有服务 |

### 4.4 服务文件、前端目录、备份与发布

| 接口 | 说明 |
|---|---|
| `GET /api/nodes/{id}/services/{name}/files` | 列出服务目录的文件，`tree=1` 按目录逐层列出 |
| `POST …/services/{name}/files/read` | 读取文本文件（≤1 MB），`{path, scope?}`。**只读可用** |
| `POST …/files/write` \| `rename` \| `mkdir` \| `move` \| `delete` | 写入（自动备份旧文件）、改名、新建文件夹、移动、删除 |
| `GET …/files/download?path=` | 下载文件 |
| `POST /api/nodes/{id}/services/{name}/file` | 上传任意文件（multipart），可解压 zip 到前端目录 |
| `POST …/webdir/backup`、`GET …/webdir/backups`、`POST …/webdir/rollback` | 前端目录发布前备份、列出备份、回退 |
| `POST …/webdir/backups/delete` \| `note`、`…/webdir/rename` | 删除备份、备份备注、前端目录改名 |
| `GET/POST …/remote-web`、`DELETE …/remote-web/{linkId}` | 关联其他机器上的前端目录 |
| `GET …/services/{name}/backups` | JAR 备份列表 |
| `POST …/rollback`、`…/backups/delete`、`…/backups/note` | 回退到 JAR 备份、删除备份、备份备注 |
| `GET /api/releases` | JAR 发布记录，需要“发布记录”菜单 |
| `POST /api/releases/{rid}/rollback` | 整批回退一次发布，需要“发布记录”菜单和“整批回退发布”权限 |

### 4.5 机器文件、终端、磁盘、系统

| 接口 | 说明 |
|---|---|
| `POST /api/nodes/{id}/machine-files` | 机器上任意绝对路径：`op` 为 `list`、`read`、`write`、`rename`、`move`、`mkdir`、`rename-dir`、`delete-dir`、`delete`。只读令牌不能用 |
| `GET …/machine-files/download`、`…/download-folder`；`POST …/machine-files/upload` | 下载文件、整个文件夹打包下载、上传文件 |
| `POST /api/nodes/{id}/terminal/start`、`GET …/terminal/output/{cmdId}`、`POST …/terminal/stop/{cmdId}` | 执行命令（`jarpilot_run_command` 就是调用这三个接口） |
| `GET /api/nodes/{id}/disks`、`POST …/disks/dirs`、`…/disks/mount` | Linux 磁盘查看、挂载、格式化 |
| `GET /api/nodes/{id}/system-packages`、`POST …/preflight`、`POST …/install`、`GET …/output`、`POST …/cancel` | Linux 离线系统包环境查看、上传归档预检、确认批量安装、读取流式输出、取消预检暂存 |
| `GET/PUT /api/nodes/{id}/machine-env` | 机器级环境变量 |
| `GET/POST /api/nodes/{id}/system-time` | 查看或设置时间和时区 |
| `GET/POST /api/nodes/{id}/reboot`、`…/reboot/cancel` | 重启机器（约 1 分钟后）、取消重启 |
| `GET/POST /api/nodes/{id}/jdks`、`…/jdks/register`、`DELETE …/jdks/{jdk}`、`POST …/jdks/{jdk}/certs` | JDK 安装、登记、删除、导入 CA 证书 |

### 4.6 反向代理（Nginx / Crest）

| 接口 | 说明 |
|---|---|
| `GET/PUT /api/nodes/{id}/nginx`、`GET …/nginx/discover` | 代理状态和设置、查找正在运行的代理进程 |
| `GET …/nginx/files`、`POST …/nginx/read` | 列出、读取配置文件。`nginx/read` **只读可用** |
| `POST …/nginx/write` \| `delete` \| `rename-file` \| `rename-dir` \| `delete-dir` \| `upload` | 修改配置文件 |
| `POST …/nginx/exec` | `{op}` 为 `test`、`reload`、`start`、`stop`、`status`、`version` |
| `GET …/nginx/logs`、`POST …/nginx/logs/clear` | 代理日志 |

### 4.7 数据库

| 接口 | 说明 |
|---|---|
| `GET /api/nodes/{id}/db` | 数据库连接列表（不含密码） |
| `POST /api/nodes/{id}/db`、`…/db/{conn}/rename`、`DELETE …/db/{conn}` | 新建、修改、改名、删除连接 |
| `GET …/db/{conn}/ping` | 测试连接 |
| `POST …/db/{conn}/query` | 执行 SQL 或 Redis 命令，`{query, expected?, batch?}`（`query` 最大 1 MiB，`batch` 事务支持 2–200 条 SQL，最多返回 500 行） |
| `GET/POST …/db/{conn}/data` | 按表浏览、筛选、增删改数据，Redis 键浏览 |

### 4.8 日志、监控、操作任务

| 接口 | 说明 |
|---|---|
| `GET /api/nodes/{id}/services/{name}/logs`、`POST …/logs/clear` | 服务日志、清空日志 |
| `GET /api/nodes/{id}/agentlog`、`POST …/agentlog/clear` | Agent 自身日志 |
| `GET /api/server/logs`、`POST /api/server/logs/clear` | 控制端日志 |
| `GET /api/events`、`POST /api/events/ack` | 告警事件、确认告警（需要“确认告警”权限） |
| `GET /api/nodes/{id}/metrics?range=1h\|6h\|24h\|7d` | 资源历史曲线 |
| `GET /api/operations`、`/api/operations/mine`、`POST …/cancel`、`POST …/pause` | 进行中的操作、终止操作、暂停或继续文件分发 |
| `GET /api/audit` | 操作记录：`n` 读取最近若干条；`from`、`to`、`q` 按时间和关键字检索全部历史，含按月归档（0.68.6 起） |

### 4.9 主动连接、下级控制端、升级、控制端

| 接口 | 说明 |
|---|---|
| `GET/POST /api/dial`、`…/dial/cert`、`…/dial/edit`、`…/dial/remove`、`…/dial/reconnect`、`…/dial/reboot` | 控制端主动连接 Agent 的地址（`edit` 原地修改已保存的地址，重启开关保留） |
| `GET/POST /api/children`、`…/children/remove` \| `reconnect` \| `retrust` | 下级控制端 |
| `GET …/children/upgrade-info`、`POST …/children/upgrade`、`GET …/children/upgrade-status` | 升级下级控制端 |
| `POST /api/nodes/{id}/agent`、`POST /api/agents/upgrade` | 升级一台或多台机器的 Agent |
| `GET /api/server/info` | 控制端信息 |
| `POST /api/server/upgrade`、`GET /api/server/upgrade/status` | 升级控制端 |
| `GET /api/users`、`GET /api/roles` | 查看账号和角色（修改不能用 MCP，见下一节） |

## 5. MCP 不能调用的接口

以下接口即使账号有权限，令牌也会被拒绝（HTTP 403），只能在网页上操作。这样令牌泄露后，撤销它就能收回全部权限，泄露的令牌也拿不走 Agent 令牌和密码。

**所有令牌**

| 接口 | 原因 |
|---|---|
| `/api/users`、`/api/users/*`、`/api/roles`、`/api/roles/*` 的 POST、PUT、DELETE | 不能新建账号、重置密码、改角色和机器授权（查看可以） |
| `/api/users/password` | 不能改自己的密码 |
| `/api/server/backup`、`/api/server/restore` | 备份含 Agent 令牌和下级控制端密码 |
| `/api/mcp`、`/api/mcp/*` | 不能管理 MCP 设置和令牌 |
| `/api/nodes/{id}/web-proxy`、`…/services/{name}/console`、`…/nginx/console` | 网页代理和中间件控制台只能在浏览器里打开 |
| `/api/login`、`/api/logout`、`/api/crypto/*`、`/api/files/*`、`/api/db-proxy` | 浏览器登录、Agent 下载通道、数据库端口代理 |

**只读令牌另外不能用**

- 所有修改操作（POST、PUT、DELETE），只有两个只是读取的 POST 例外：`services/{name}/files/read` 和 `nginx/read`，并且路径不能是 `\\主机\共享` 这样的网络路径。
- `/api/nodes/{id}/machine-files` 下的全部接口，包括列出、读取、下载。机器上的任意文件里可能有 Agent 令牌和系统密码。

## 6. 直接用 curl 调用 MCP

用于调试或写脚本。下面的命令里，`T` 是令牌，`U` 是 MCP 地址：

```bash
T=jpmcp_xxxxxxxx
U=http://控制端IP:7700/mcp
```

### 6.1 旧版协议（initialize 握手）

```bash
curl -s $U -H "Authorization: Bearer $T" -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"curl","version":"1"}}}'
```

返回协商的版本、`serverInfo`（含控制端版本号）和使用说明。控制端不建立会话，握手之后每个请求都是独立的，不需要 `Mcp-Session-Id`。

列出工具：

```bash
curl -s $U -H "Authorization: Bearer $T" -H 'Content-Type: application/json' \
  -H 'MCP-Protocol-Version: 2025-11-25' \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
```

调用工具：

```bash
curl -s $U -H "Authorization: Bearer $T" -H 'Content-Type: application/json' \
  -H 'MCP-Protocol-Version: 2025-11-25' \
  -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"jarpilot_list_machines","arguments":{"filter":"应用"}}}'
```

返回：

```json
{"jsonrpc":"2.0","id":3,"result":{"resultType":"complete","isError":false,
 "content":[{"type":"text","text":"{\n \"machines\": [ … ],\n \"count\": 2\n}"}]}}
```

工具结果都是一段文本，放在 `result.content[0].text` 里；`isError` 为 `true` 表示工具执行失败，原因写在这段文本里。

### 6.2 新版协议（2026-07-28）

不需要握手，每个请求在 `_meta` 里写版本：

```bash
curl -s $U -H "Authorization: Bearer $T" -H 'Content-Type: application/json' \
  -H 'MCP-Protocol-Version: 2026-07-28' \
  -d '{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}'

curl -s $U -H "Authorization: Bearer $T" -H 'Content-Type: application/json' \
  -H 'MCP-Protocol-Version: 2026-07-28' -H 'Mcp-Method: tools/call' -H 'Mcp-Name: jarpilot_service_logs' \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"},"name":"jarpilot_service_logs","arguments":{"machine":"app-01","service":"yx-admin","lines":50}}}'
```

`MCP-Protocol-Version`、`Mcp-Method`、`Mcp-Name` 请求头都可以不发；发了就必须和消息内容一致，否则返回 400。

### 6.3 批量请求

2025-03-26 版本允许把多条消息放进一个 JSON 数组里发送，最多 32 条，返回的也是数组。

## 7. 用令牌直接调用 REST 接口（传大文件）

MCP 令牌也可以作为 `Authorization: Bearer` 直接调用 `/api/` 接口，权限和限制与通过 MCP 调用相同（包括第 5 节）。超过 16 MiB 的文件（最大 2 GiB）用这种方式上传；AI 助手可直接调用 `jarpilot_large_upload` 生成带 30 分钟单路径临时凭证 `jpupl_…` 的可执行 `curl` 命令（手工脚本用原 `jpmcp_…` 令牌同样有效）：

```bash
# 发布 JAR，替换后重启，等健康检查，失败自动回退
curl -H "Authorization: Bearer $T" -F "note=修复导出超时" -F "file=@yx-admin.jar" \
  "http://控制端IP:7700/api/nodes/1e814b35a913/services/yx-admin/jar?restart=1&verify=1"
```

- 表单字段要写在 `file` 前面。
- 上传接口单个文件最大 2 GiB。慢网或经跳板转发时，可以改用分片上传（每片 512 KiB，可并发、可重试，`jpupl_…` 临时凭证对同一上传路径的分片上传同样有效），步骤见接口说明的 Appendix B。
- 用 REST 直接调用的操作，在操作记录里同样标注令牌名。

## 8. 报错说明

### 8.1 连接和认证（HTTP 状态）

| HTTP | 报错 | 处理 |
|---|---|---|
| 401 | MCP 令牌无效、已撤销或已过期 | 检查请求头是否为 `Authorization: Bearer 令牌`；令牌丢失时可在列表中点“重置密钥”（已过期或已撤销时重新生成） |
| 403 | MCP 访问未开启… | 超级管理员在首页“MCP 接入”勾选“开启 MCP 接入” |
| 403 | MCP 只允许局域网地址访问… | 客户端不在局域网地址段；经过反向代理时把代理地址加进 `server.yaml` 的 `trusted_proxies`；确需外网访问时取消“仅允许局域网地址” |
| 403 | 拒绝跨站请求 | 浏览器网页里发起的跨站请求，命令行和 AI 客户端不会遇到 |
| 405 | MCP 端点只接受 POST | 客户端类型选 Streamable HTTP，不要选 SSE |
| 413 | 请求超过 24 MiB | 文件太大，改用第 7 节的 curl 上传 |
| 429 | 令牌校验失败次数过多，请稍后重试 | 同一地址 10 分钟内令牌错 8 次，暂停 15 分钟；与网页登录密码分开计数 |

### 8.2 JSON-RPC 错误

| 代码 | 含义 |
|---|---|
| -32700 | 请求不是有效的 JSON |
| -32600 | 不是 JSON-RPC 2.0 请求 |
| -32601 | 不支持的方法（新版协议下 HTTP 状态为 404） |
| -32602 | 参数错误，例如工具名不存在（只读令牌调用修改类工具也是这个错误） |
| -32020 | 请求头与消息内容不一致（`MCP-Protocol-Version`、`Mcp-Method`、`Mcp-Name`） |
| -32022 | 不支持的协议版本，`error.data.supported` 列出支持的版本 |

### 8.3 工具执行失败

协议层面成功、但工具没能完成时，返回 `isError: true`，原因写在文本里，例如：

- `这个 MCP 令牌只读，不能执行修改操作`
- `MCP 令牌不能下载或恢复控制端备份…，请在网页上操作`
- `当前账号无权查看此菜单`，或其他权限不足的提示
- `HTTP 502：节点 "app-01" 当前离线`
- `有 2 台机器叫“app”，请改用机器 ID：…`
- `没有找到机器“xxx”（或当前账号看不到它）`

接口的 HTTP 状态码含义：400 参数错或 Agent 版本太旧；403 没有权限；404 路径不存在，或机器、服务不在账号可见范围；409 冲突、正忙或操作已终止；502 机器离线或 Agent 出错。

## 9. 限制一览

| 项目 | 限制 |
|---|---|
| 单个 MCP 请求体 | 24 MiB |
| `jarpilot_upload` 文件大小 | 解码后 16 MiB（超限文件用 `jarpilot_large_upload` 生成 `curl` 流式直传，最大 2 GiB） |
| 大文件临时上传凭证（`jpupl_…`） | 有效期 30 分钟，仅限签发时的单个上传接口路径（不可用于 `/mcp` 或其他路径），最多同时保留 256 个 |
| 大请求（超过 1 MiB）并发 | 同时处理 2 个，其余排队 |
| 工具返回的文本 | 1 MiB；日志 512 KiB（保留最后部分）；接口说明每次 256 KiB |
| `jarpilot_api` 读取接口响应 | 最多 8 MiB，超过后停止读取 |
| 命令长度 / 超时 / 单次等待 | 4096 字节 / 1–3600 秒（默认 600） / 0–120 秒（默认 30） |
| 命令输出 | 每次调用 256 KiB；Agent 保留最后 1 MiB；结束后保留 5 分钟 |
| 每台机器同时运行的命令 | 16 条 |
| 数据库命令（`db/{conn}/query`） | `query` 最大 1 MiB；批量事务（`batch`）2–200 条 SQL；单次最多返回 500 行 |
| 日志行数 | 工具最多 5000 行；`jarpilot_api` 直接调用日志接口最多 10000 行 |
| 批量消息 | 1–32 条 |
| 令牌数量 / 名称长度 / 有效期 | 最多 100 个 / 40 个字符 / 0（不过期）到 3650 天 |
| 令牌校验失败 | 同一地址 10 分钟内 8 次，暂停 15 分钟 |
| 工具列表缓存 | 客户端可缓存 5 分钟 |

## 10. 操作记录

AI 经 MCP 做的操作，在首页“操作记录”和“操作任务”（进行中、最近完成）里带紫色的“MCP · 令牌名”标签。在过滤框输入 `MCP`，可以只看这些记录；默认只在最近 100 条里过滤，点“查询全量记录”可连同时间范围一起检索全部历史。

- **修改类操作**：每个请求记一条，和网页操作一样，例如“[app-01] 执行终端命令”。
- **只查看的工具调用**：每次调用记一条，例如“[app-01] 列出机器上的服务”。
- **被拒绝的尝试**：也会记下，结果为 403，例如 AI 想下载控制端备份被拒。
- **终端命令**：`jarpilot_run_command` 执行的命令全文记在“执行终端命令”这一条里，命令结束时另记退出码、是否超时或被中断和耗时；页面上两者合并成一行，结果列显示退出码。输出不保存。
- **数据库命令**：经 `jarpilot_api` 执行的 SQL 或 Redis 命令（`POST …/db/{连接}/query`）记下（超过 64 KiB 时保留前 64 KiB 并注明总字节数），同一条里带执行结果摘要（返回几行、影响几行或失败原因），查到的数据不保存。命令和提交的内容只有超级管理员能看到（表格里的命令和“详情”）。

通过 `GET /api/audit` 读取时，MCP 记录的 `via` 字段为 `MCP · 令牌名`，`tool` 字段为工具的中文名；超级管理员读取时还有 `command`（命令全文）、`query`、`request`（提交的内容，密码等已隐藏），命令结束那条的 `method` 为 `END`，`exit` 里是退出码等，和开始那条用相同的 `command_id` 关联。

检索全部历史（0.68.6 起）时，加上 `from`、`to`（控制端本地时间）或 `q`（关键字），例如 `GET /api/audit?from=2026-12-01&to=2026-12-23T18:00&q=MCP&limit=50`；都不限时用 `all=1`。此时命令的开始与结束已合并成一条，`exit` 和 `end_time` 直接在这一条里；`total` 是匹配总数，`truncated` 为 `true` 表示没有全部返回。`limit` 默认 2000、最多 5000，让 AI 查询时建议设小一些。非超级管理员不能用命令、SQL 或提交内容里的文字查找。
