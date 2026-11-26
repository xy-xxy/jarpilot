# JarPilot v0.66.0 Release Notes

A parent Server can connect to another JarPilot Server and manage the machines of both from one page, including upgrading the child Server.

## Highlights

- **Child Servers:** open "下级控制端" (child Servers) on the home page and enter another Server's address and account. All of its machines then appear in the "⇲ 下级 · name" group on the left. You can start and stop services, publish JARs and files, read logs, use the terminal, manage machine files and upgrade Agents there. The child Server and its Agents need no configuration change and do not have to reach the parent.
- **Permissions and security:** the parent logs in to the child with the saved account and forwards each operation, encrypted at the application layer like the browser does. The child's public key fingerprint is recorded on the first connection. A changed fingerprint is refused until you choose "重新信任" (trust again). The child account's permissions are the upper limit. The parent account's role and machine visibility also apply to child machines, and only the user who ran a terminal command can read or stop it.
- **Files and batch operations:** uploads go to the parent first and are then forwarded to the child in chunks, with automatic retries. The task list shows progress and can cancel the transfer. Batch Agent upgrades can include local and child machines together. Whether a machine needs an upgrade is judged against the version of the Server it belongs to. Middleware consoles and machine web proxies are relayed through the parent's console ports. Database port proxies must still be opened on the child.
- **When a child is unreachable:** its group is marked as not connected and its machines keep their last state but show as offline. An alert is raised after 60 seconds, and the parent logs in again automatically once the child is back. Two Servers that are each other's child do not nest in a loop, and a Server cannot add itself as a child.
- **Upgrade a child Server from the parent:** a super admin can choose "升级" (upgrade) in the child Server list. The page shows the child's platform and version. Pick the matching `jarpilot-server` program, and the parent forwards it to the child in chunks. The child then validates the program and restarts using its own upgrade procedure, rolling back if the new version fails to start. The page shows progress and the result. The saved child account must be the child's super admin. Otherwise the button is greyed out and hovering over it explains why.
- **Machine files context menu:** right-clicking the machine file tree opens JarPilot's own menu instead of the browser's. It has the row's buttons, everything under "更多" (more), and a new "新建文件夹" (new folder) item. On a folder, the new folder is created inside it. On a file, it is created in the file's folder. On blank space, it is created in the current folder. Shift+F10 opens the menu, the arrow keys move through it and Esc closes it.
- **Deploy container button:** a "部署容器" (deploy container) button next to "添加服务" (add service) in the machine header opens the container form directly. The container option inside "添加服务" stays.
- **Fixed Agent upgrades failing on Windows:** an upgrade could fail with "替换程序失败（旧程序已恢复）: rename … being used by another process". This happened because the new program had just been downloaded and test-run, and antivirus or security software held the file open while scanning it. The Agent now waits up to a minute for the file to be released before replacing anything, and services keep running during the wait. It retries if the file is busy partway through. If the replacement still fails, it suggests adding the Agent folder to the scanner's exclusions. Server self-upgrades get the same handling.

Full list: [CHANGELOG](https://github.com/xy-xxy/jarpilot/blob/v0.66.0/CHANGELOG.md) (Chinese). Setup steps are in the README section on child Servers.

## Upgrade notes

- **Upgrade the Server first, then the Agents**, and keep the original `--data-dir`.
- **Only the parent needs 0.66.0.** A child Server can stay on an older version: everything was verified with a 0.65.1 child, and older versions were not tested. A 0.66.0 child also reports its version and prevents loops when two Servers are each other's child. Machines under a child should run the same Agent version as their child Server.
- **The Windows Agent upgrade fix takes effect from 0.66.0 on.** Upgrades are performed by the Agent that is already running, so the upgrade to 0.66.0 itself can still hit the busy-file error. If it does, the old program is restored and services are unaffected. Add the Agent folder to the antivirus exclusions first, or retry later.
- "新建文件夹" (new folder) needs Agent 0.66.0. On older Agents that item is greyed out; the other menu items work.
- 0.66.0 Server backups include `children.json` (child account credentials). Older Servers refuse to restore them.
- From 0.64.0 or older, read the [v0.65.0](https://github.com/xy-xxy/jarpilot/releases/tag/v0.65.0) upgrade notes first.

## Not verified

- On real Windows machines: waiting for the file to be released and retrying the replacement during upgrades (only cross-compiled; its test was not run on Windows), and creating a folder from the context menu.
- Child Servers on real Windows and Linux machines; a child served over HTTPS with a self-signed certificate; children older than 0.65.1; three-level nesting (unit tests only).
- Known limits: pages relayed through the parent need a browser login, not Basic authentication, the same as locally. The child decides the grouping and order of its machines, and they cannot be dragged into local groups.

## Assets and validation

Built with Go 1.20.14 and `CGO_ENABLED=0`. Assets include 12 Server/Agent binaries for Windows, Linux, and macOS, four offline Agent installation archives, and `SHA256SUMS`.

All of the following passed:

- All Go tests, race checks, and Windows and Linux compile checks
- 44 browser regression tests and 108 end-to-end checks
- 15 child Server end-to-end checks, run once with a child on this version and once with a v0.65.1 child, including a real upgrade of the child through the parent
- 96 checks in each direction mixed with the v0.65.1 Server or Agent
- Server and Agent upgrades from v0.65.1, with services kept running and a failed start rolled back

These ran on macOS. Cross-compilation is not runtime validation on every target OS.
