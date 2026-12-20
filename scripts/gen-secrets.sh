#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
ENV_FILE="${ROOT_DIR}/deploy/.env"

rand_hex() {
  local bytes="$1"
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex "$bytes"
  else
    od -An -tx1 -N "$bytes" /dev/urandom | tr -d ' \n'
  fi
}

if [ -f "$ENV_FILE" ]; then
  echo "已存在 ${ENV_FILE}。为避免覆盖现有密钥，脚本已退出。"
  echo "如需重新生成，请先备份或删除 ${ENV_FILE} 后再运行。"
  exit 1
fi

ADMIN_PATH="/_adm_$(rand_hex 12)"
ADMIN_SECRET="$(rand_hex 32)"

cat > "$ENV_FILE" <<EOF
LISTEN_ADDR=:8080
PUBLIC_PREFIX=/team-drive
SHARE_PREFIX=/d
SITE_TITLE=小组共享网盘
MAX_UPLOAD_MB=500
MAX_QUOTA_GB=20
TRASH_RETENTION_DAYS=30
AUDIT_MAX_ENTRIES=500
ADMIN_PATH=${ADMIN_PATH}
ADMIN_SECRET=${ADMIN_SECRET}
EOF

chmod 600 "$ENV_FILE"

echo "已生成 ${ENV_FILE}（权限 600）！"
echo ""
echo "请妥善保存以下信息："
echo "  宝塔 Nginx 管理路径 : ${ADMIN_PATH}/"
echo "  MCP ZDRIVE_ADMIN_PATH  : ${ADMIN_PATH}"
echo "  MCP ZDRIVE_ADMIN_SECRET: ${ADMIN_SECRET}"
echo ""
echo "注意：请同步将 deploy/nginx-baota.conf 中的 /_adm_REPLACE_WITH_YOUR_ADMIN_PATH/ 替换为 ${ADMIN_PATH}/"
