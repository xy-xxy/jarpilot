# JarPilot v0.67.4 Release Notes

This release:

- switches the Server to HTTPS when you put a certificate and its private key in the `certs` folder of the Server's data directory and restart it, with Agents connected over `ws://` left as they are;
- says why the new Server did not start when a Server upgrade rolls back.

## Highlights

- **HTTPS from the certs folder:**
  - The Server's data directory has a new `certs` folder (created at start next to `server.yaml`, readable only by the Server's account). Put the certificate (`.crt`, PEM text) and the private key (`.key`, without a password) in it and restart the Server; `server.yaml` stays as it is.
  - One `.crt` and one `.key` are used whatever their names. With more, certificates are matched to keys by content: a self-made CA's `ca.crt` and `ca.key` kept next to the certificate it signed are passed over and the signed certificate is used; between several pairs, the one sharing a name wins. Files not used are named in the log.
  - When the files cannot be used, the Server starts on plain HTTP as before: it does not stop starting, and an upgrade does not roll back because of them. The home page's Server card says "HTTPS 未启用" (HTTPS not enabled) in red with the reason, which also goes to `logs/server.log`. The reasons it explains include:
    - a certificate without a key, or a key without a certificate;
    - a certificate and key that do not belong together;
    - a key with a password;
    - a binary (DER) certificate;
    - `.crt` and `.key` swapped;
    - a `.pem` certificate that needs renaming to `.crt`.
  - With HTTPS on, the Server's port takes HTTPS and plain HTTP together:
    - a browser opening the console or login page over `http://` is sent to the same address over `https://`;
    - Agents connected over `ws://`, child Servers added with `http://`, API and MCP calls keep working, so Agents need no change, though those connections stay unencrypted. To encrypt an Agent's connection, change its `server_url` to `wss://`, adding `tls_ca_file` for a self-signed certificate.
  - The Server card shows the days left on the certificate; hovering over it names the file in use. Taking the files away and restarting returns to HTTP.
  - `tls_cert_file`/`tls_key_file` in `server.yaml` still work and take precedence. When the certificate they name cannot be used, the Server does not start (before, the process kept running without listening), with the reason in `server.log`.
  - Verified with real programs:
    - old and new Agents over `ws://`, a new Agent over `wss://`;
    - deploying a JAR over HTTPS;
    - plain HTTP with the reason shown when the files are wrong;
    - a self-made CA kept next to the certificate it signed;
    - back to HTTP when the files are taken away;
    - headless Chrome sent from `http://` to HTTPS and logging in.
- **Upgrade rollbacks say why:**
  - When the new Server failed to start, an upgrade reported only "等待控制端版本 X 就绪超时" (timed out waiting for version X) or "控制端进程在就绪前退出" (the process exited before it was ready). The reason the new Server wrote to `server.log` now follows, e.g. "…；新控制端日志：无法启用 HTTPS：…；已自动回滚至 0.67.4".
  - The message is written by the version being upgraded from, so it appears on upgrades from 0.67.4 onward.

See the [CHANGELOG](https://github.com/xy-xxy/jarpilot/blob/v0.67.4/CHANGELOG.md) for the full list.

## Upgrade notes

- **Upgrade the Server first, then Agents**, always with the same `--data-dir`. Everything in this release is in the Server; Agents need no upgrade.
- For HTTPS, put the files in place before upgrading, or after upgrading and then restart the Server. The certificate must cover the IP or domain in the browser's address bar; for a self-signed certificate, browsers must trust the CA that signed it first.
- Servers with TLS set in `server.yaml` now also take plain HTTP on the same port after upgrading: browsers opening a page are sent to HTTPS, and `ws://`/`http://` API and Agent connections are no longer refused.
- The `certs` folder is not part of the Server backup; put the files back after moving to another machine or restoring a backup.
- You can switch straight back to the 0.67.3 programs: 0.67.3 does not read the `certs` folder and runs on HTTP.
- Upgrading from 0.67.2 or earlier, read the upgrade notes of [v0.67.3](https://github.com/xy-xxy/jarpilot/releases/tag/v0.67.3) first.

## Not yet verified

- HTTPS was tested on macOS only, not on real Windows or Linux machines, and not with a real public certificate or a chain with intermediate certificates.
- The browser test used headless Chrome trusting the test certificate by fingerprint, not other browsers with an imported CA.
- Middleware and Crest page ports keep their existing HTTPS handling; they were not retested in this release.
