# JarPilot v0.67.2 Release Notes

This release:

- keeps the page usable while files upload and distribute, instead of filling the link;
- uploads large files through port forwarders and proxies such as nginx, and says why when one refuses;
- deploys Tomcat from its official package in "添加服务" (add service);
- fixes RustFS not starting after deployment, and lets you reset the RustFS administrator password on the page;
- moves alerts, the operation record, MCP and child Servers into tiles of the home page's Server card that open drawers.

## Highlights

- **The page stays usable during uploads and distribution:**
  - Fixed: while a large file uploaded or distributed, operations on machines took seconds to over ten seconds, or timed out. The Agent doubled the chunks in flight whenever throughput did not clearly drop, up to 64 chunks (about 21 MB) queued on the link, and the page's commands to that machine waited behind them. Browser uploads behaved the same, and could take all six connections the browser opens to one address.
  - Transfers now follow queueing delay: when chunks take more than 100 ms longer than the quickest one, fewer go at once; more only while nothing queues. Browser uploads send at most four chunks at once, leaving connections for the page. The Server no longer writes file chunks in the loop that reads the Agent's messages.
  - Measured with a real Server, Agent and browser over a 10 Mbps link: distributing 25 MB, operations on that machine took 0.1–0.4 s instead of 1.3–10.9 s, with the transfer taking 27 s either way; uploading 10 MB in the browser, page requests took 0.4–0.8 s instead of 1.7–3.1 s, with the upload taking 8.7 s instead of 8.5 s.
- **Uploads through port forwarders and proxies:**
  - Fixed: reaching the Server through a port forwarder or a proxy such as nginx, small files uploaded but files over about 1 MB failed with "控制端未返回加密响应" (the Server returned no encrypted reply). The browser sent 2 MiB chunks, over the 1 MB request limit nginx and similar tools have by default, and the tool refused them (413). Chunks are now 512 KiB, under 1 MiB per request after encryption.
  - When a forwarder answers by itself, the page names its HTTP status and the setting to change, such as "单个请求太大（HTTP 413）…client_max_body_size" (request too large) or "等待控制端响应超时（HTTP 504）…proxy_read_timeout" (timed out waiting for the Server). Refused chunks are no longer retried.
  - When the forwarder stops waiting for the final reply (60 s by default in nginx) while the Server still distributes the file, the page no longer reports a failure at once: it keeps showing the operation's progress until the Server is done, then asks you to refresh and check the result.
- **Deploy Tomcat from its package:**
  - "添加服务 → Tomcat" starts with a choice: "上传安装包部署" (deploy an uploaded package) or "使用机器上已有的" (use one on the machine, the former "添加 Tomcat"). Upload the official Apache Tomcat zip or tar.gz, or a Tomcat packed together with its applications (up to 2 GB), and the Agent extracts it into `apps/<name>/tomcat/`, then:
    - sets the HTTP port in `conf/server.xml`;
    - turns off shutdown port 8005, so one machine can run several Tomcats;
    - removes the bundled docs, examples, manager and host-manager by default;
    - creates logs, temp and work, and makes the scripts executable on Linux;
    - runs it with `catalina run`.
  - Fixed: a Tomcat registered with "使用机器上已有的" was not marked as Tomcat, so "修改" (edit) offered JAR updates instead of "前端与 WAR" (front end and WAR).
- **RustFS:**
  - Fixed: a deployed RustFS did not start, with `local erasure endpoints must use distinct physical disks` in its log. The Agent started it with `--console-enable true`, and RustFS took the `true` for a second data directory. Existing services are corrected when the new Agent starts.
  - New "修改 → 概览 → 重置管理员密码" (reset administrator password): RustFS can be restarted right after saving so the new password takes effect; the password is shown once and never in plain text in the operation record. RustFS data does not depend on the administrator password and stays readable after the restart.
- **Home page:** alerts, the operation record, MCP and child Servers are no longer cards of their own but four tiles of the "控制端信息" (Server) card that summarize them and open a drawer; while alerts wait, the "告警 N" button in the header opens the alert drawer from any page. The "主动连接节点" (dial) list is at most 300 px tall and scrolls inside its card.
- **Also:** every capability an Agent reports now reaches the machine list, so the page does not wrongly ask for an Agent upgrade; a test checks this.

The full list is in the [CHANGELOG](https://github.com/xy-xxy/jarpilot/blob/v0.67.2/CHANGELOG.md).

## Upgrade notes

- **Upgrade the Server first, then the Agents**, always with the same `--data-dir`. The Server alone brings:
  - the forwarder upload fixes;
  - browser uploads that leave room for the page;
  - the RustFS password reset (tested against a 0.67.1 Agent);
  - the Tomcat type fix.
- These need the new Agent, and older Agents show "上传安装包部署" for Tomcat greyed out:
  - distribution that leaves room for the page;
  - the RustFS start fix;
  - deploying Tomcat from a package.
- **RustFS:** the new Agent drops the extra `true` only when the program directory's `true` folder is missing or empty. If it holds data, an older RustFS used it as a second data disk; the Agent leaves it alone and says so in its log. Migrate that data before moving RustFS to 1.0 or later.
- **Behind a proxy:** set its request size limit to 4 MB or more, and its wait for replies to 600 s or more. The "经代理访问" (behind a proxy) section of the README has an nginx example.
- **API clients:** staged upload chunks are 512 KiB instead of 2 MiB. Use the `chunk_size` that `upload_stage=init` returns.
- No data format changed, so you can switch back to the 0.67.1 program.
- Upgrading from 0.67.0 or earlier, read the upgrade notes of [v0.67.1](https://github.com/xy-xxy/jarpilot/releases/tag/v0.67.1) first.

## Not verified

- Neither Tomcat nor RustFS was actually started: running downloaded third-party programs was blocked by this machine's permission check, and that was not worked around.
  - Tomcat: the official 8.5.90, 9.0.98, 10.1.34 and 11.0.2 zips and tar.gz files were checked for extraction, the port and shutdown port settings and script permissions; an official package and an 812 MB package with applications were deployed (not started) through a real Server and Agent.
  - RustFS: the start fix rests on the RustFS source and a user's log. A password reset was saved through a real 0.67.1 Agent, but nobody signed in to RustFS with the new password.
- On real Windows machines: deploying Tomcat, and RustFS starting.
- Bandwidth: measured over a simulated 10 Mbps link on one machine, not a real WAN or link between networks. Relaying from a Server to its child Servers still uses four connections, unchanged. On a slow link a command still waits for the chunk on the wire: about 0.3 s at 10 Mbps, 1.4 s at 2 Mbps.
- Forwarder uploads: verified behind a forwarder with nginx's default settings, not through a real port forwarding tool.

## Assets and validation

Built with Go 1.20.14 and `CGO_ENABLED=0`. The assets are the 12 Server/Agent binaries for Windows, Linux and macOS, 4 offline Agent packages and `SHA256SUMS`.

All of the following passed:

- Go tests, race tests, and Windows and Linux build checks
- 52 browser regressions and 108 end-to-end checks
- 16 child-server end-to-end checks, with the child on this version and on v0.67.1
- Mixing with v0.67.1 Servers and Agents, 96 checks each way
- Self-upgrade of Server and Agent from v0.67.1, with services kept running and automatic rollback when the new program cannot start
- Data directories in which 0.67.2 created a role and an account, changed a password and reset a RustFS password run on the 0.67.1 Server and Agent, which read all of them
- Bandwidth: the Agent's tuning simulated on a virtual clock over 2 Mbps, 10 Mbps, 100 Mbps with a 200 ms round trip, and a gigabit LAN, using 96–100% of the link; then the old and new versions compared with real programs over a 10 Mbps link (figures above)
- Forwarder uploads: 300 KB, 9 MB, 60 MB and 200 MB files uploaded from a real browser behind a forwarder with nginx's default settings, arriving byte for byte
- Tomcat: the seven official packages checked; an official package and an 812 MB package with applications deployed through a real Server and Agent
- Each fix was reverted in turn, and a test caught it

All of the above ran on macOS. Cross-compiling does not replace acceptance testing on each target system.
