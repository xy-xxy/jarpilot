#!/bin/sh
# JarPilot Agent 卸载（Linux）
set -e

if [ "$(id -u)" != "0" ]; then
  echo "[错误] 请用 root 或 sudo 运行: sudo ./uninstall.sh"
  exit 1
fi

BIN=/opt/jarpilot/jarpilot-agent.bin
DATA_DIR=/opt/jarpilot/jarpilot-agent
if [ ! -x "$BIN" ]; then
  echo "[提示] 未找到 $BIN，可能未安装"
  exit 0
fi

echo "停止并卸载系统服务（本机受管的 jar 服务会一并停止）..."
"$BIN" --data-dir "$DATA_DIR" stop || true
"$BIN" --data-dir "$DATA_DIR" uninstall

echo
echo "[完成] 已卸载系统服务"
echo "数据目录 ${DATA_DIR}（服务定义/日志/备份/JDK）已保留。"
echo "程序 $BIN 与 /usr/local/bin/jarpilot-agent 入口也已保留。"
echo "旧版数据目录不会被迁移或删除。"
