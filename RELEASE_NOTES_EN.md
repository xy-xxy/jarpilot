# JarPilot v0.66.1 Release Notes

Role permissions are now granted per kind of service, deploying containers and working in the machine file tree take fewer steps, and a failed Server upgrade explains what actually went wrong.

## Highlights

- **Permissions per kind of service:** the "添加服务" (add service) permission is split into seven, one for each button used to add a service:
  - add a JAR service
  - deploy Nacos
  - deploy a cache service (Redis, DM CDM)
  - deploy a file service (MinIO, RustFS)
  - deploy a container
  - add Tomcat
  - register or take over an existing service (JAR, process, middleware)

  The "添加服务" and "部署容器" buttons in the machine header, and the kind buttons inside "添加服务", show only what the role holds. The Server enforces the same split. Cache and file services share one endpoint, so they are checked by the kind requested. "Register existing" and "take over middleware" are the same operation on the Server, so they are one permission.
- **Deploying a container:** the "部署容器" (deploy container) button in the machine header now opens the container form alone. Opened from "添加服务 → 容器" (add service → container), the drawer still lists every kind. The form has two tabs, "命令" (command) and "其他" (other), and opens on "命令". Paste a `docker run` command there, then either fill the form with it or deploy directly. The image source, service name, ports, mounts and the other settings are on "其他", and the form switches there when something needs filling in.
- **Machine file tree:** the buttons and the "更多" (more) list at the right of each row are gone, and every action is in the right-click menu. Touch screens open the menu with a long press, and keyboards with Shift+F10.
- **Fixed: a Server upgrade wrongly reporting "请选择构建好的 jarpilot-server 二进制…" (choose a built jarpilot-server binary):** this could happen with the right program. The new program had just been written, and antivirus or security software was scanning it, blocking it or had quarantined it. Validation could not read the file, and older versions reported that as a wrong file. The Server now waits up to a minute for the file to become readable. If it still cannot read it, it reports the operating system's error and how to allow the file. A quarantined (deleted) file is named as such. The `--version` check also waits for a busy file.
- **Upgrading a child Server from the parent:**
  - The parent checks the chosen file first and explains a wrong one instead of forwarding it. The message names what the file is (an Agent program, an archive, a program for another platform, an incomplete file) and which file to choose, such as `jarpilot-server-windows-amd64.exe`.
  - Each forwarded chunk is checked against what the child stored.
  - When an older child refuses a correct file with that old message, the parent explains that the child could not read the file and how to fix it.
  - The upgrade panel and the confirmation name the file to choose.

Full list: [CHANGELOG](https://github.com/xy-xxy/jarpilot/blob/v0.66.1/CHANGELOG.md) (Chinese).

## Upgrade notes

- **Upgrade the Server first, then the Agents**, and keep the original `--data-dir`. This release changes only the Server; the Agent has no functional changes and need not be upgraded.
- **Roles migrate automatically:** a role that held "添加服务" gets all seven new permissions, so nothing is lost; remove the ones you do not want afterwards. The built-in manager, operator and developer roles hold all seven by default. The migration happens in memory and does not rewrite `roles.json`.
- **Rolling back:** once a role has been saved on 0.66.1, restore the `roles.json` from before the upgrade before going back to 0.66.0 or older. Older versions do not know the new permissions, refuse the role file and do not start. The automatic rollback after a failed upgrade is not affected.
- Waiting for an unreadable new program and naming the real error take effect once the Server being upgraded runs 0.66.1. When a 0.66.1 parent upgrades an older child, the parent already explains the refusal, but the operating system's error appears only after the child has been upgraded. On Windows, if the message still appears, allow the new program in that machine's antivirus or add the Server's program folder to its exclusions and retry, or replace the program on that machine by hand.
- From 0.65.1 or older, read the [v0.66.0](https://github.com/xy-xxy/jarpilot/releases/tag/v0.66.0) upgrade notes first.

## Not verified

- On real Windows machines: waiting for and reporting a new program that antivirus holds or quarantines. Its test only runs on Windows and was only cross-compiled here.
- Opening the file menu with a long press on a real touch device. This was only simulated in a desktop browser.

## Assets and validation

Built with Go 1.20.14 and `CGO_ENABLED=0`. Assets include 12 Server/Agent binaries for Windows, Linux, and macOS, four offline Agent installation archives, and `SHA256SUMS`.

All of the following passed:

- All Go tests, race checks, and Windows and Linux compile checks
- 44 browser regression tests and 108 end-to-end checks
- 16 child Server end-to-end checks, run with a child on this version, on v0.66.0 and on v0.65.1, including a wrong file refused on the parent without reaching the child and a real upgrade of the child through the parent
- 96 checks in each direction mixed with the v0.66.0 Server or Agent
- Server and Agent upgrades from v0.66.0, with services kept running and a failed start rolled back

These ran on macOS. Cross-compilation is not runtime validation on every target OS.
