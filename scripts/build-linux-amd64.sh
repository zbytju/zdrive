#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
OUT_BIN="${ROOT_DIR}/deploy/zdrive-linux-amd64"

if ! command -v go >/dev/null 2>&1; then
  echo "错误：本机未检测到 Go 工具链。请直接将项目上传到宝塔服务器，使用 deploy/Dockerfile 在 Docker 中自动构建。"
  exit 1
fi

echo "正在交叉编译 Linux x86_64 静态二进制..."
(
  cd "${ROOT_DIR}/server"
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$OUT_BIN" .
)

chmod +x "$OUT_BIN"
echo "编译完成：${OUT_BIN}"
echo "提示：可将 deploy/docker-compose.yml 中的 dockerfile 改为 deploy/Dockerfile.prebuilt 后上传至低配服务器直接启动。"
