# JarPilot v0.65.1 发布说明

Server 和 Agent 自动清理历次升级留下的文件。

## 主要变化

- **自动清理升级残留文件：**每次升级会在程序目录留下一个 `.upgrade-helper-*` 辅助程序（Agent 约 36 MB、Server 约 15 MB），失败或中断的升级还会留下 `.new-*`、`.failed-*`，此前从不清理。现在程序每次启动时保留最近 15 次升级的文件，更早的删除。升到 0.65.1 后首次启动即清理以前积累的文件。
- 最近 1 小时内的文件不动，以免影响正在进行的升级；只处理本程序名加固定编号格式的普通文件。
- `.old-*` 旧版程序备份的规则不变，升级成功后仍保留最近 10 份。

容器部署、终端实时输出和 Linux 升级修复见 [v0.65.0](https://github.com/xy-xxy/jarpilot/releases/tag/v0.65.0)，完整列表见 [CHANGELOG](https://github.com/xy-xxy/jarpilot/blob/v0.65.1/CHANGELOG.md)。

## 升级注意

- **先升级 Server，再升级 Agent**，始终沿用原 `--data-dir`。两者互不依赖，升级了哪台就清理哪台。
- **从 0.64.0 或更早版本升级：**Linux 上的 Agent 这一次仍需约 2 分钟才上线，期间不要手动重启；CentOS 7、Ubuntu 16.04 等较老的系统须手动替换程序。详见 [v0.65.0](https://github.com/xy-xxy/jarpilot/releases/tag/v0.65.0) 的升级注意。
- 从 v0.62.x 或更早版本升级，请先看 [v0.63.0](https://github.com/xy-xxy/jarpilot/releases/tag/v0.63.0) 的升级注意。

## 尚未验证

- 清理功能在 macOS 实测，未在 Windows 和 Linux 真机验证。
- v0.65.0 的未验证项仍然适用。

## 附件与验证

使用 Go 1.20.14、`CGO_ENABLED=0` 构建。附件包含 Windows、Linux、macOS 的 12 个 Server/Agent 二进制、4 个 Agent 离线安装包和 `SHA256SUMS`。验证包括 Go 全量测试、竞态测试、43 项浏览器回归、108 项端到端检查，与 v0.65.0 的 Server、Agent 两个方向混用各 96 项，以及从 v0.65.0 自升级 Server 和 Agent（业务进程不中断，启动失败自动回滚），全部通过。跨平台编译不能替代在每种目标系统上的实际运行验收。
