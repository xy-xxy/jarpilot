# JarPilot v0.67.3 Release Notes

This release:

- lets you cap the speed of file uploads and distribution, leaving bandwidth for the page and for other traffic on the same link;
- limits "deploy to other machines at the same time" to machines of one group, with ungrouped machines updated one by one;
- fixes middleware pages of a child Server reached through a port forwarder or nginx.

## Highlights

- **Transfer limits:**
  - 0.67.2 stopped uploads and distribution from blocking the page, but a transfer still took most of the link. A super administrator can now open the new "传输限速" (transfer limit) tile in the home page's Server card and set two caps in MB/s. Empty or 0 means no limit, the minimum is 0.1 MB/s, and the page shows the equivalent in Mbit/s:
    - "上传到控制端" (uploads to the Server): files from browsers, MCP and parent Servers;
    - "控制端发出" (sent by the Server): files distributed to machines (including through jump hosts), HTTP downloads by older Agents, and files passed on to child Servers.
  - Transfers in the same direction share the cap. A saved change applies at once, also to transfers already running.
  - Only file transfers are limited: page operations, commands, logs, databases and downloads are not. File chunks for an Agent wait in their own queue, so the Agent's replies to other operations do not queue behind them.
  - The browser paces its upload slices to the upload cap too, so when a tool in front of the Server buffers whole requests before passing them on (such as nginx), the browser's leg to that tool is limited as well. Upload progress shows "限速 X MB/s" (limited to X MB/s); distribution progress shows the send cap.
  - Other accounts see the current caps on the tile but cannot change them. Each change is recorded in the operation record as "修改传输限速" (change transfer limit) with the two new speeds.
  - Measured with a real Server, Agent and browser on a local link:
    - with uploads capped at 2 MB/s, uploads ran at 2.03 MB/s;
    - with sending capped at 2 MB/s, about 2.05 MB/s went over the link, 1.54 MB/s of file content (chunks for an Agent grow by about a third when encoded, and the cap counts what is actually sent);
    - lifting the cap mid-transfer finished the rest at once;
    - page requests took about 0.06 s throughout;
    - a 0.67.1 Agent received 17 MB at 0.1 MB/s in 226.6 s, without timeouts.
- **Deploying at the same time stays within one group:**
  - When updating a JAR, "同时部署到其它机器的同名服务" (also deploy to the same-name service on other machines) lists only online machines in the same group as this one that have a service of the same name, and its title names the group. With several JARs chosen, each file's "同步部署到同组其它机器" (also deploy to other machines of the group) follows the same rule.
  - Ungrouped (root) machines no longer offer deploying at the same time and are updated one by one. To deploy several together, move them into one group first.
  - The Server checks this as well: when `targets` of `POST /api/nodes/{id}/services/{name}/jar` names a machine of another group, or this machine is ungrouped, the whole request is refused with the machine and group named, and nothing is deployed. If a machine changes group after the page was drawn, "上传并重启" (upload and restart) asks you to choose again.
  - "整批回退" (roll back the whole release) in the release record is unchanged and rolls back the machines that were deployed.
- **Middleware pages of child Servers behind forwarders:**
  - Fixed: when a parent reached a child through a port forwarder or nginx, opening a middleware console (Nacos, MinIO, RustFS), a Crest page or a machine web page on the child's machines failed with "下级控制端返回的页面地址不属于该控制端" (the child returned a page address that does not belong to it). The forwarder rewrote `Host`, the child built the page address from the host it saw, and the parent refused an address that did not match the one the child was added with. Even with matching hosts, forwarders usually pass only the web port, so the parent could not reach the child's console ports anyway.
  - With both parent and child on this version, pages now go through the child's web address (the one the child was added with), so the parent only needs to reach that address, not the child's console ports. Multi-level children relay level by level.
  - With a child on 0.67.2 or earlier, the parent takes only the port from the child's answer and connects to the host of the address the child was added with. If that fails, the error names the address and port to open and suggests upgrading the child.
  - When relaying through the child's web address, the parent does the cross-site check (after forwarding, `Host` has changed and the child cannot compare it): the parent's relay port refuses submissions and WebSockets from other sites. The child's ticket and login checks are unchanged. The relay credential is given only to the parent and opens only the page already opened.
  - Reproduced and verified with real programs: parent → a forwarder that rewrites `Host` and passes only the child's web port → child. A 0.67.2 parent showed the error above; this version with a child of this version opened the page with all page requests going through the child's web address; this version with a 0.67.2 child opened it too.

See the [CHANGELOG](https://github.com/xy-xxy/jarpilot/blob/v0.67.3/CHANGELOG.md) for the full list.

## Upgrade notes

- **Upgrade the Server first, then Agents**, always with the same `--data-dir`. Everything in this release is in the Server, so upgrading the Server alone is enough.
  - Transfer limits: Agents on 0.67.2 or later also fetch fewer chunks at once under a cap. Agents on 0.67.1 or earlier still request many chunks at once; the Server drops chunks that have waited 150 s (the Agent asks again after 3 minutes), so they do not waste bandwidth.
  - Middleware pages of child Servers: the parent must be upgraded. Once the child is upgraded too, the parent only needs to reach the child's web address.
- **Deploying at the same time changes scope:** after upgrading, ungrouped machines can no longer deploy to other machines at the same time, and neither can machines across groups. If you updated several machines together this way, move them into one group in the machine list first. Deployments through the API or MCP with `targets` need one group as well.
- Transfer limits are stored in `transfer_limits.json` in the data directory and are not part of the Server backup (older versions fail to restore a backup containing files they do not know). Set them again after moving to another machine or restoring a backup.
- You can switch straight back to the 0.67.2 programs: 0.67.2 does not read `transfer_limits.json`, so transfers are no longer limited, and deploying at the same time ignores groups again.
- Upgrading from 0.67.1 or earlier, read the upgrade notes of [v0.67.2](https://github.com/xy-xxy/jarpilot/releases/tag/v0.67.2) first.

## Not yet verified

- Transfer limits were measured on a local link only, not over a real WAN, with nginx in front of the Server for browser uploads, or when distributing through a `via://` jump host.
- Middleware pages of child Servers: the forwarder was a Go reverse proxy that rewrites `Host`, not real nginx or a commercial port forwarder; not tested on real Windows machines.
- Deploying within one group: the page was checked with headless Chrome page tests and the Server with its tests and the end-to-end script, not by clicking through in a real browser.
