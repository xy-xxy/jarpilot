# JarPilot v0.67.1 Release Notes

This release:

- shows each button only to accounts whose role may use it, so no button is refused when clicked, and fixes server-side permission errors such as custom roles being unable to change their password or sign out;
- deploys the reverse proxy from an uploaded package, with the Agent creating nginx's missing `logs` and `temp` folders;
- keeps selected text while the page refreshes, and stops the page from jumping down on first load;
- explains the cause and the fix of "拒绝跨站请求" (cross-site request refused) and of mistakes in `server.yaml`.

## Highlights

- **Buttons follow the role's permissions:**
  - Fixed (Server): no custom role could change its own password or sign out. A failed sign-out still went back to the login page while the session stayed signed in.
  - Fixed (Server): an operation granted to a role beyond its base let it change but not read. For example, a role based on "只读" (read-only) and granted "执行终端命令" (run terminal commands) was refused when opening "磁盘与挂载" (disks and mounts); the same held for machine environment variables and time sync. Reads and changes are now granted by the same operation.
  - Fixed (Server): custom roles granted "打开中间件页面" (open middleware pages) or "管理反向代理" (manage reverse proxy) got "登录会话已失效或权限不足" (session expired or not permitted) when opening the Crest, Nacos, MinIO and similar pages, also for machines under a child Server.
  - Start, stop, restart, delete, file editing and JAR rollback, as well as the machine tools, alert acknowledgement and release rollback, each show by their own operation. Many buttons used to check only "admin or not" and "read-only or not"; start, stop and restart showed to every role that could open the services page.
  - The developer role no longer sees delete service, delete database connection or the Redis command console, which the Server refuses it.
  - A release that also touched machines the account cannot see shows "含无权机器" (includes machines you cannot see) instead of "整批回退" (roll back the release).
  - "同时部署到其它机器" (deploy to other machines too) lists only this Server's machines, and "关联其他机器目录" (link another machine's folder) only machines under the same Server. Machines under a child Server were listed before, and choosing one failed the whole operation.
  - Accounts without the "数据库" (databases) menu no longer get "读取数据库连接失败" (failed to read database connections) when opening a machine.
- **Reverse proxy deployment from a package:**
  - "反向代理 → 设置" (reverse proxy settings) starts with a choice: "上传安装包部署" (deploy from an uploaded package) or "使用机器上已有的" (use one already on the machine). Deploying takes an install folder and a package: the official nginx zip for Windows is extracted by the Agent without its outer `nginx-<version>` folder; Crest takes its program file or a zip. The Agent sets the program, prefix and configuration paths itself, asks before writing into a folder that has files, and by default tests the configuration and starts only if it passes.
  - Fixed: nginx failed to start when `logs` or `temp` was missing from its prefix (`CreateFile() "…\logs/error.log" failed (3: …)`). They are empty folders in the official zip and get lost when the program is copied or a folder is uploaded in the browser. The Agent now creates the missing folders, as given by `nginx -V`, before saving settings, uploading the program, and testing, starting or reloading.
  - Fixed: "启动" (start) waited until it timed out with nginx on Windows, and reported "已在后台启动" (started in the background) even when nginx failed, for instance on a port in use. It now waits up to 3 seconds: if the program exits, its exit code and output are reported.
- **Page behaviour:**
  - Fixed: text selected for copying was deselected every few seconds by the periodic refresh. The part of the page holding the selection is now left alone and brought up to date once the selection is gone.
  - On first load, the "控制端信息" (Server information) cards on the home page and the resource cards on a machine page are drawn as placeholders at their final size, so what is below no longer jumps down.
- **Errors that say what to do:**
  - "拒绝跨站请求" (cross-site request refused), reached through a port forward or reverse proxy, names the browser's address, the address the Server received, and the line to add to the `allowed_origins` list in `server.yaml`.
  - `allowed_origins`, `trusted_proxies` or `dial_agents` written on one line instead of as a list stops the Server with the line number and the form to use, instead of `cannot unmarshal !!str … into []string`. A list entry ending in `/`, as copied from the address bar, now matches.
  - When the Server fails to start as a system service, the reason is written to `logs/server.log`; before, it went only to a console no one sees.

The full list is in the [CHANGELOG](https://github.com/xy-xxy/jarpilot/blob/v0.67.1/CHANGELOG.md).

## Upgrade notes

- **Upgrade the Server first, then the Agents**, always with the same `--data-dir`. Only deploying the reverse proxy from a package, creating `logs`/`temp`, and the nginx start fix on Windows need the new Agent; with an older Agent the deploy button is greyed out. Everything else needs only the new Server.
- **A few permissions are wider**; `roles.json` is not rewritten:
  - The developer role may set a machine's name and note (it could already add machines).
  - "操作任务" (operations) and "操作记录" (operation record) now follow the "操作任务与审计" (operations and audit) menu. A custom role with that menu sees every account's operation record after the upgrade, which only managers saw before. The built-in operator, developer and viewer roles do not have the menu. **Check which custom roles have it before upgrading.**
  - JAR rollback needs either "更新与回滚 JAR" (update and roll back JARs) or "管理备份" (manage backups); the backup taken before a front-end upload needs "上传与编辑文件" (upload and edit files); the JAR check while adding or registering a JAR service no longer needs "更新与回滚 JAR".
  - An operation granted to a custom role beyond its base also lets it read what that operation changes: with "执行终端命令" (run terminal commands), for example, it can view disks and mounts.
- **Lists in `server.yaml` go one item per line**, each starting with `- `. Written on one line, no version of the Server starts; this one names the line in the error.
- No data format changed, so you can switch back to the 0.67.0 program: 0.67.0 reads roles, accounts and passwords created or changed on 0.67.1.
- Upgrading from 0.66.2 or earlier, read the upgrade notes of [v0.67.0](https://github.com/xy-xxy/jarpilot/releases/tag/v0.67.0) first.

## Not verified

- On real Windows machines: deploying the official nginx zip, creating `logs`/`temp`, and the 3-second wait on start. These were cross-compiled and verified on macOS with a real Agent and a simulated nginx package.
- The automated button permission tests cover the built-in roles, several custom roles and accounts limited to some machines; no role was clicked through in a browser with real accounts.
- Keeping selected text during refreshes was verified in Chrome only.
- Signing in through a port forward was verified with forged request headers, not through a real forwarding tool.

## Assets and validation

Built with Go 1.20.14 and `CGO_ENABLED=0`. The assets are the 12 Server/Agent binaries for Windows, Linux and macOS, 4 offline Agent packages and `SHA256SUMS`.

All of the following passed:

- Go tests, race tests, and Windows and Linux build checks
- 47 browser regressions and 108 end-to-end checks
- 16 child-server end-to-end checks, with the child on this version and on v0.67.0
- Mixing with v0.67.0 Servers and Agents, 96 checks each way
- Self-upgrade of Server and Agent from v0.67.0, with services kept running and automatic rollback when the new program cannot start
- A data directory with roles, accounts and a password change made on 0.67.1 starts on 0.67.0, which reads them all
- Button permissions: each change, reverted one at a time, is caught by a test (7 on the Server, 9 in the page)
- In a browser: the cards below stay in place on first load; selected text survives the periodic refresh in 5 places; deploying from a package works with a real Agent and a simulated nginx package
- On a real Server: with `allowed_origins` as a list, signing in through the forwarded address works; written on one line, the start-up error names the line

All of the above ran on macOS. Cross-compiling does not replace acceptance testing on each target system.
