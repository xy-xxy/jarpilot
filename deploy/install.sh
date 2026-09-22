#!/bin/sh
# JarPilot Agent 离线安装（Linux）
set -e

if [ "$(id -u)" != "0" ]; then
  echo "[错误] 请用 root 或 sudo 运行: sudo ./install.sh"
  exit 1
fi

PKG_DIR=$(cd "$(dirname "$0")" && pwd)
INSTALL_DIR=/opt/jarpilot
BIN="$INSTALL_DIR/jarpilot-agent.bin"
DATA_DIR="$INSTALL_DIR/jarpilot-agent"
LINK=/usr/local/bin/jarpilot-agent

# This installer is for a fresh service. Never silently switch an existing
# service to a different data directory or overwrite a legacy executable.
for service_file in /etc/systemd/system/jarpilot-agent.service /etc/init.d/jarpilot-agent /etc/init/jarpilot-agent.conf; do
  if [ -e "$service_file" ]; then
    echo "[错误] 检测到已有系统服务: $service_file"
    echo "请使用原程序和原 --data-dir 管理或卸载旧服务；本脚本不迁移旧数据。"
    exit 1
  fi
done
if [ -e "$LINK" ] || [ -L "$LINK" ]; then
  if [ ! -L "$LINK" ] || [ "$(readlink "$LINK")" != "$BIN" ]; then
    echo "[错误] 已有程序入口 ${LINK}；为保护旧安装，本脚本不会覆盖它。"
    echo "请先确认旧程序和数据目录，再手动处理该入口。"
    exit 1
  fi
fi
if [ -e "$DATA_DIR" ] && [ ! -d "$DATA_DIR" ]; then
  echo "[错误] 数据目录位置已被文件占用: $DATA_DIR"
  exit 1
fi
if [ -e "$DATA_DIR/agent.yaml" ]; then
  echo "[错误] 检测到已有配置 $DATA_DIR/agent.yaml，不会覆盖。"
  echo "如需重新注册，请显式使用原 --data-dir 执行 install/start。"
  exit 1
fi
if [ -x "$PKG_DIR/jdk/bin/java" ] && [ -e "$DATA_DIR/jdk" ]; then
  echo "[错误] 已有 JDK 目录 $DATA_DIR/jdk，不会合并或覆盖。"
  exit 1
fi
echo "============================================"
echo "  JarPilot Agent 离线安装"
echo "  程序: $BIN"
echo "  数据目录: $DATA_DIR"
echo "============================================"

SERVER_URL=""
TOKEN=""
if [ -f "$PKG_DIR/install.conf" ]; then
  SERVER_URL=$(sed -n 's/\r$//; s/^SERVER_URL=//p' "$PKG_DIR/install.conf" | head -1)
  TOKEN=$(sed -n 's/\r$//; s/^TOKEN=//p' "$PKG_DIR/install.conf" | head -1)
fi
if [ -z "$SERVER_URL" ]; then
  printf "控制端地址(如 ws://192.168.1.9:7700): "
  IFS= read -r SERVER_URL
fi
if [ -z "$TOKEN" ]; then
  printf "接入令牌(控制端执行 jarpilot-server token 查看): "
  IFS= read -r TOKEN
fi
[ -n "$SERVER_URL" ] || { echo "[错误] 控制端地址不能为空"; exit 1; }
[ -n "$TOKEN" ] || { echo "[错误] 接入令牌不能为空"; exit 1; }

mkdir -p "$INSTALL_DIR" "$(dirname "$LINK")"
install -m 0755 "$PKG_DIR/jarpilot-agent" "$BIN"
if [ ! -L "$LINK" ]; then
  ln -s "$BIN" "$LINK"
fi

WITH_JDK=0
if [ -x "$PKG_DIR/jdk/bin/java" ]; then
  echo "检测到内置 JDK，复制到 $DATA_DIR/jdk ..."
  mkdir -p "$DATA_DIR"
  cp -r "$PKG_DIR/jdk" "$DATA_DIR/jdk"
  WITH_JDK=1
fi

echo "注册系统服务..."
"$BIN" --data-dir "$DATA_DIR" install
echo "写入控制端配置..."
if [ "$WITH_JDK" = 1 ]; then
  "$BIN" --data-dir "$DATA_DIR" join "$SERVER_URL" --token "$TOKEN" --java-home "$DATA_DIR/jdk"
else
  "$BIN" --data-dir "$DATA_DIR" join "$SERVER_URL" --token "$TOKEN"
fi
echo "启动服务..."
"$BIN" --data-dir "$DATA_DIR" start
echo
"$BIN" --data-dir "$DATA_DIR" status
echo
echo "[完成] JarPilot Agent 已安装并启动，稍后可在控制端 Web 面板看到本机上线"
