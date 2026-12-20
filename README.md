# zdrive

[![Version](https://img.shields.io/badge/version-v1.1.0-5856d6?style=flat-square)](https://github.com/zbytju/zdrive/releases/tag/v1.1.0)
[![Go](https://img.shields.io/badge/Go-1.23%20stdlib-00ADD8?style=flat-square)](https://go.dev/)
[![Docker](https://img.shields.io/badge/Docker-Alpine%20~20MB-2496ED?style=flat-square)](https://www.docker.com/)
[![License](https://img.shields.io/badge/License-MIT-10b981?style=flat-square)](LICENSE)

极简、超低资源占用的自托管团队/小组共享网盘与文件集中传输 Docker 应用。

后端使用 **纯 Go 1.23 标准库**（零外部 Go 模块依赖）并通过 `go:embed` 内嵌纯原生现代网盘前端，打包为极简 Alpine Docker 镜像，常驻内存仅约 **15–30 MB**，空闲时几乎零 CPU 占用。适合在 1 核 1G/2G 等轻型 Ubuntu / Linux 服务器及宝塔面板上长期稳定运行。

---

## 核心特性（v1.1.0）

- **双重精确路径隔离与 `444` 静默拒绝**：仅放行自定义入口路径（如 `https://drive.example.com/team-drive`）；未授权路径（含根路径 `/` 与探测路径）在 Nginx 层直接 `444` 静默断连、Go 容器侧再兜底返回 `404`，全站附带 `X-Robots-Tag: noindex, nofollow, noarchive` 防收录响应头。
- **零门槛小组协作与浏览器在线预览**：免登录即用，支持目录浏览、多文件拖拽流式上传（同名自动追加后缀防覆盖）、新建文件夹、重命名、移动、下载，以及纯浏览器端在线预览（图片、PDF、Markdown/代码/文本、音视频），不消耗服务端转码 CPU；内嵌浅色/深色主题自适应与手机端适配。
- **单文件分享直链（v1.1.0 新增）**：为任意文件生成独立短码下载链接（`/d/<16位随机短码>`），打开即以 `Content-Disposition: attachment` 触发下载，**不暴露网盘主入口**；支持永久 / 1 天 / 7 天 / 30 天有效期、下载计数、一键撤销，以及文件重命名/移动后自动跟随更新。
- **防误删隐藏回收站与磁盘配额保护**：网页端删除文件仅移入隐藏回收站（公网不可彻底清空，支持按天自动清理）；默认单文件上限 `500 MB`、总容量配额 `20 GB`（含回收站空间），流式落盘配合 Nginx `proxy_request_buffering off` 上传大文件几乎不占内存。
- **静态资源 SHA-256 自动指纹（v1.1.0 新增）**：内置前端静态资源自动附加内容哈希 `?v=<sha256>`，更新镜像后浏览器即时生效，避免缓存错配。
- **AI 专属加密管理通道 + 本地 MCP Server**：采用 **HTTPS + 独立随机隐藏路径 + HMAC-SHA256 防重放签名（±60s 时间窗与 Nonce 去重）+ 应用层 AES-256-GCM 载荷加密**（纯标准库实现）。配套零依赖 Node.js MCP Server（17 个原生工具），可让 AI 助手安全读写文件、整理目录、管理分享直链、恢复/清空回收站及查看审计日志。

---

## 目录结构

```text
zdrive/
├── server/          # Go 1.23 服务端 + go:embed 内嵌前端（零外部 Go 模块依赖）
├── mcp-server/      # 本地 MCP Server（零外部 npm 依赖，需 Node.js >= 20）
├── deploy/          # Dockerfile、Dockerfile.prebuilt、docker-compose.yml、宝塔 Nginx 模板、.env.example
├── scripts/         # 随机密钥生成脚本 & 低配服务器本地交叉编译脚本
└── LICENSE          # MIT License
```

---

## 一、Docker 快速部署（Ubuntu / Linux / 宝塔面板）

### 第 1 步：获取源码并生成随机密钥

```bash
git clone https://github.com/zbytju/zdrive.git
cd zdrive
chmod +x scripts/gen-secrets.sh scripts/build-linux-amd64.sh
./scripts/gen-secrets.sh
```

脚本会创建权限为 `600` 的 `deploy/.env`，并自动生成高强度随机 `ADMIN_PATH` 与 256-bit `ADMIN_SECRET`。请记录输出值，并按需修改 `PUBLIC_PREFIX`（建议改为你团队专属的自定义路径，如 `/my-team-space`）、`SITE_TITLE`、`MAX_UPLOAD_MB` 和 `MAX_QUOTA_GB`。

### 第 2 步：启动 Docker 容器

```bash
cd deploy
docker compose up -d --build
```

> 容器默认启用 `read_only: true`、`no-new-privileges:true`、内存上限 `128m`、CPU 上限 `0.50`，并**仅监听宿主机回环地址 `127.0.0.1:18080`**，不向公网直接暴露容器端口。

本地健康检查验证：

```bash
docker ps | grep zdrive
curl -i http://127.0.0.1:18080/team-drive/api/health   # 替换为你的 PUBLIC_PREFIX，应返回 200 {"ok":true}
curl -i http://127.0.0.1:18080/                        # 应返回 404
```

> **低配服务器（如 1 核 1G 无 Swap）防 OOM 备选**：可在开发机运行 `./scripts/build-linux-amd64.sh` 交叉编译静态二进制至 `deploy/zdrive-linux-amd64`，并将 `deploy/docker-compose.yml` 中的 `dockerfile` 切换为 `deploy/Dockerfile.prebuilt` 后启动。

### 第 3 步：配置 Nginx HTTPS 与 `444` 静默拦截

1. 为你的域名（例如 `drive.example.com`）配置 DNS 解析，在宝塔面板或原生 Nginx 中创建纯静态站点并启用 Let's Encrypt HTTPS 与强制 HTTPS（防火墙仅放行 `80`/`443`，**不要放行 `18080`**）。
2. 复制 `deploy/nginx-baota.conf` 的规则至站点的 `server { ... }` 内：
   - 将 `/team-drive` 替换为你 `deploy/.env` 中的 `PUBLIC_PREFIX`；
   - 将 `/_adm_REPLACE_WITH_YOUR_ADMIN_PATH/` 替换为你生成的真实 `ADMIN_PATH`（保留末尾 `/`）；
   - 如使用宝塔默认模板，请确保删除或注释默认正则缓存块（`gif|jpg|png`、`js|css`），避免劫持静态资源代理。
3. 执行 `nginx -t && nginx -s reload` 生效。

验收：
- 访问 `https://drive.example.com/<你的PUBLIC_PREFIX>` -> 正常进入共享网盘。
- 访问 `https://drive.example.com/` 或任意未授权路径 -> Nginx 直接 `444` 静默断开。

---

## 二、本地接入 MCP Server（AI 加密管理通道）

配套的 `mcp-server/` 仅依赖 Node.js（>= 20）内置模块，零第三方 npm 包。参考 `mcp-server/antigravity-mcp.example.json` 加入你的 MCP 客户端配置：

```json
{
  "mcpServers": {
    "zdrive": {
      "command": "node",
      "args": [
        "/path/to/zdrive/mcp-server/index.mjs"
      ],
      "env": {
        "ZDRIVE_URL": "https://drive.example.com",
        "ZDRIVE_ADMIN_PATH": "/_adm_REPLACE_WITH_YOUR_ADMIN_PATH",
        "ZDRIVE_ADMIN_SECRET": "REPLACE_WITH_64_HEX_CHARS_256BIT_MASTER_KEY"
      }
    }
  }
}
```

> 也支持将敏感配置单独写入权限为 `600` 的本地文件，并在 `env` 中仅设置 `"ZDRIVE_ENV_FILE": "/path/to/.zdrive-mcp.env"`。

内置 **17 个加密 MCP 工具**：
- 状态与日志：`drive_status`、`drive_audit_log`
- 浏览与搜索：`drive_list`、`drive_search`
- 文本与文件传输：`drive_read_text`、`drive_write_text`、`drive_upload_file`、`drive_download_file`
- 目录整理：`drive_mkdir`、`drive_move_or_rename`、`drive_delete`
- 回收站管理：`drive_trash_list`、`drive_trash_restore`、`drive_trash_purge`
- 直链分享管理（v1.1.0）：`drive_share_create`、`drive_share_list`、`drive_share_revoke`

---

## 三、本地测试

```bash
# 运行 Go 服务端单元测试（路径门槛、流式上传、XSS 沙箱防护、加密重放防御、直链分享生命周期）
cd server && go test -v ./...

# 运行本地 MCP Server 与加密协议单元测试
node --test mcp-server/mcp.test.mjs
```

---

## 四、更新日志

### v1.1.0
- 新增单文件分享直链（`/d/<短码>`）：强制附件下载、支持有效期与下载计数、随时撤销、文件重命名/移动自动跟随，且不暴露网盘入口。
- 前端文件操作栏与预览弹窗新增一键生成/管理分享直链入口，并新增静态资源 SHA-256 内容指纹防缓存错配。
- 本地 MCP Server 新增 `drive_share_create`、`drive_share_list`、`drive_share_revoke` 三个工具并升级协议信息至 `1.1.0`。
- 新增 `-version` 启动参数与完整的 Docker/Nginx 脱敏部署模板。

### v1.0.0
- 首个版本：纯 Go 1.23 单二进制 + 内嵌现代网盘前端 + 隐藏回收站 + 配额与流式落盘 + Nginx 444 路径隔离 + AES-256-GCM / HMAC-SHA256 加密 AI 管理通道与 MCP Server。

---

## License

[MIT](LICENSE) © 2026 Young
