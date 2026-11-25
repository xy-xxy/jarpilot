# JarPilot v0.65.0 Release Notes

Adds container deployment (Docker / Podman) and live terminal output, and fixes slow Agent upgrades on Linux and online upgrades that failed on older systems.

## Highlights

- **Container deployment:** "Add service → Container" runs a container on the target machine's Docker or Podman. Images can be uploaded (a `docker save` archive, .tar / .tar.gz, up to 2 GB), chosen from those on the machine, loaded from an archive on the machine, or pulled from a registry (credentials are used once and not stored). Ports, mounts and environment variables use docker's own notation, one per line; a `docker run` command can be pasted to fill in the form.
- **Managed like any other service:** start and stop, batch operations, logs, start dependencies, scheduled restarts, health checks and restart after a crash; shows memory, CPU and the reason for a failure (exit code, out of memory, last log line). Without a configured health check the image's own check is used.
- **Stopping, restarting or upgrading the Agent does not affect containers:** Docker runs them, and the Agent resumes supervision when it is back.
- **Changing the image:** if the new image does not run properly, the previous container is restored automatically. The last 5 images are kept and can be switched back to. Images are pinned by ID, so an overwritten tag does not affect the version in use.
- **Changing the configuration:** the container is recreated on restart; the old one is removed only after the new one has started, and kept if it fails. Anonymous volumes declared by the image are carried over.
- **Checks before deployment:** whether Docker is usable, CPU architecture, container name and port conflicts, and whether configuration files to be mounted exist.
- **Deleting a container service:** the container, volumes, image and service directory can be removed selectively; directories mounted from elsewhere on the machine are listed but never deleted.
- **Live terminal output:** output of commands such as `ping` and `tail -f` appears while they run; end them with the Stop button or Ctrl+C. Closing the drawer or reloading the page does not stop a command; reopen the terminal to keep watching. The time limit is 1 minute, 10 minutes or 1 hour.
- **Fix: slow Agent upgrades on Linux.** On systemd machines an upgraded Agent came back after about 2 minutes; it now takes two to three seconds.
- **Fix: online upgrades on older systems.** On older systemd releases such as CentOS 7 and Ubuntu 16.04, upgrading the Server or Agent failed with `unrecognized option '--no-block'` or `Unknown assignment TimeoutStartSec=120`.
- **Fix:** a terminal command that started a background process (such as `nohup … &`) was reported as failed.

Full list: [CHANGELOG](https://github.com/xy-xxy/jarpilot/blob/v0.65.0/CHANGELOG.md) (Chinese).

## Upgrade notes

- **Upgrade the Server first, then the Agents**, and keep the original `--data-dir`. Containers and live terminal output require Server and Agent 0.65.0; on older Agents containers are unavailable and the terminal shows output when the command ends. Everything else keeps working.
- **The old program performs the upgrade:** on Linux, upgrading an Agent from 0.64.0 or older still takes about 2 minutes this one time. Services are not affected; do not restart the Agent manually meanwhile. Later upgrades take seconds.
- **CentOS 7, Ubuntu 16.04 and similar:** system services of 0.64.0 or older cannot be upgraded online (the upgrade is cancelled and the old program keeps running). For the first upgrade to 0.65.0, stop the service, replace the program file and start it again. Stopping an Agent stops its services, so plan a maintenance window; stopping the Server affects neither Agents nor services.
- Containers require Docker or Podman to be installed and running on the target machine and usable by the Agent's account. JarPilot does not install Docker, does not support Compose files and does not adopt containers that are already running.
- **Being able to deploy containers means being able to run programs on that machine with Docker's privileges** (usually equal to root). It follows the "add service" permission, which the operator and developer roles have by default.
- Files that are not mounted are lost when a container is recreated.
- After downgrading to an Agent before 0.65.0, container services keep their definition but are not shown, and the containers keep running; they reappear after upgrading again.
- From v0.62.x or older, read the [v0.63.0](https://github.com/xy-xxy/jarpilot/releases/tag/v0.63.0) upgrade notes first.

## Not verified

- Containers were tested in full with Docker 20.10 and in their main flows with Podman 4.3, both on Debian 12; Docker Desktop on Windows and macOS, cgroup v1 machines (such as CentOS 7) and images of several GB were not.
- Live terminal output was tested on macOS and Debian 12, not on a real Windows machine.
- The upgrade fixes were tested on systemd 219 (CentOS 7), 229 (Ubuntu 16.04), 252 (Debian 12) and 257 (Debian 13), all but 252 inside systemd-nspawn on a virtual machine; x86 machines, Kylin and UOS were not tested.

## Assets and validation

Built with Go 1.20.14 and `CGO_ENABLED=0`. Assets include 12 Server/Agent binaries for Windows, Linux, and macOS, four offline Agent installation archives, and `SHA256SUMS`. Validation: all Go tests, race checks, 43 browser regression tests and 107 end-to-end checks, 96 checks in each direction mixed with the v0.64.0 Server or Agent, and upgrades of Server and Agent from v0.64.0 (services kept running, failed start rolled back), all passed. Cross-compilation is not runtime validation on every target OS.
