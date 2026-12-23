#!/usr/bin/env bash
# 发布构建：必须用 Go 1.20.x（最后一个支持 Windows 7 的版本）
# 安装: go install golang.org/dl/go1.20.14@latest && go1.20.14 download
set -euo pipefail
cd "$(dirname "$0")"

GO=${GO:-go1.20.14}
if ! command -v "$GO" >/dev/null 2>&1; then
  if [ -x "$HOME/go/bin/$GO" ]; then GO="$HOME/go/bin/$GO"; else
    echo "未找到 $GO，请先: go install golang.org/dl/go1.20.14@latest && go1.20.14 download" >&2
    exit 1
  fi
fi

VERSION=${VERSION:-0.68.6}
LDFLAGS="-s -w -X jarpilot/internal/version.Version=$VERSION"
mkdir -p dist

build() {
  local name=$1 goos=$2 goarch=$3 suffix=$4
  echo "building $name $goos/$goarch ..."
  if [ "$name" = jarpilot-agent ]; then
    # Agent runs on every managed machine. Disabling inlining trims its
    # executable while preserving the existing single-file feature set.
    GOOS=$goos GOARCH=$goarch CGO_ENABLED=0 "$GO" build -trimpath -gcflags=all=-l \
      -ldflags "$LDFLAGS" -o "dist/${name}-${goos}-${goarch}${suffix}" "./cmd/${name}"
  else
    GOOS=$goos GOARCH=$goarch CGO_ENABLED=0 "$GO" build -trimpath \
      -ldflags "$LDFLAGS" -o "dist/${name}-${goos}-${goarch}${suffix}" "./cmd/${name}"
  fi
}

for name in jarpilot-agent jarpilot-server; do
  build "$name" windows amd64 .exe
  build "$name" windows 386 .exe
  build "$name" linux amd64 ""
  build "$name" linux arm64 ""
  build "$name" darwin amd64 ""
  build "$name" darwin arm64 ""
done

echo "done -> dist/"
ls -lh dist/
