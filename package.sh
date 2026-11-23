#!/usr/bin/env bash
# 打离线安装包：dist/packages/ 下每平台一个压缩包
# 用法: ./package.sh
#   预置控制端信息（可选）: SERVER_URL=ws://192.168.1.9:7700 TOKEN=xxx ./package.sh
set -euo pipefail
cd "$(dirname "$0")"

VERSION=${VERSION:-0.63.1}
export VERSION
SERVER_URL=${SERVER_URL:-}
TOKEN=${TOKEN:-}

./build.sh

OUT=dist/packages
rm -rf "$OUT"
mkdir -p "$OUT"

write_conf() {
  # windows 记事本友好：CRLF
  printf 'SERVER_URL=%s\r\nTOKEN=%s\r\n' "$SERVER_URL" "$TOKEN" > "$1"
}

# bat/说明转 GBK + CRLF，Win7 记事本/cmd 下不乱码（先加 CRLF 再转码，避免 sed 碰 GBK 字节）
to_gbk_crlf() {
  sed $'s/$/\r/' "$1" | iconv -f UTF-8 -t GBK > "$2"
}

make_windows() {
  local arch=$1
  local name="jarpilot-agent-windows-${arch}-${VERSION}"
  local dir="$OUT/$name"
  mkdir -p "$dir/jdk"
  cp "dist/jarpilot-agent-windows-${arch}.exe" "$dir/jarpilot-agent.exe"
  to_gbk_crlf deploy/install.bat "$dir/install.bat"
  to_gbk_crlf deploy/uninstall.bat "$dir/uninstall.bat"
  to_gbk_crlf deploy/README-windows.txt "$dir/README.txt"
  write_conf "$dir/install.conf"
  printf 'Put green JDK here: this folder must contain bin\\java.exe after unpacking.\r\n' > "$dir/jdk/PUT_JDK_HERE.txt"
  (cd "$OUT" && zip -qr "$name.zip" "$name" && rm -rf "$name")
  echo "packed $name.zip"
}

make_linux() {
  local arch=$1
  local name="jarpilot-agent-linux-${arch}-${VERSION}"
  local dir="$OUT/$name"
  mkdir -p "$dir/jdk"
  cp "dist/jarpilot-agent-linux-${arch}" "$dir/jarpilot-agent"
  cp deploy/install.sh deploy/uninstall.sh "$dir/"
  chmod +x "$dir/install.sh" "$dir/uninstall.sh" "$dir/jarpilot-agent"
  cp deploy/README-linux.txt "$dir/README.txt"
  write_conf "$dir/install.conf"
  printf '把绿色版 JDK 解压到本目录（需存在 bin/java）\n' > "$dir/jdk/PUT_JDK_HERE.txt"
  (cd "$OUT" && tar -czf "$name.tar.gz" "$name" && rm -rf "$name")
  echo "packed $name.tar.gz"
}

make_windows amd64
make_windows 386
make_linux amd64
make_linux arm64

echo "done -> $OUT/"
ls -lh "$OUT"
