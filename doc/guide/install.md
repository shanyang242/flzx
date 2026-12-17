# 安装面板

面板使用 `docker-compose-v4.yml` 部署前后端两个容器，数据库使用 SQLite。仓库中的 `install.sh` 用于安装节点 agent。

## 1. 准备

准备 Linux AMD64 或 ARM64 服务器，安装 Docker 和 Docker Compose 插件。首次部署使用空数据卷。面板和 Agent 选用同一发布版本。

在首次登录面板前，请先准备以下任意一种安全访问方式：

- **正式入口（推荐）**：已解析的域名、有效 TLS 证书与反向代理（如 Nginx、Caddy），用于同时承载浏览器 HTTPS 访问与节点 WSS 连接。
- **临时受限入口**：尚未配置域名时，仅通过 SSH 本地端口转发或私网/VPN 访问本机回环端口完成首次初始化，不要通过公网明文 `http://` 提交初始凭据。

## 2. 下载配置与端口约束

在新目录执行以下命令。输入你计划部署的 [Release](https://github.com/shanyang242/flzx/releases) 标签。脚本只在首次部署时创建 `.env`，前后端默认只监听本机。

```bash
(
  set -eu
  umask 077
  mkdir flzx
  cd flzx
  read -r -p 'FLZX 版本号 ' version
  test -n "$version"
  curl --proto '=https' --proto-redir '=https' -fsSL \
    "https://github.com/shanyang242/flzx/releases/download/$version/docker-compose-v4.yml" \
    -o docker-compose-v4.yml
  printf 'FLZX_VERSION=%s\nFLZX_SQLITE_VOLUME=flzx_data_%s\nFRONTEND_PORT=127.0.0.1:8080\nBACKEND_PORT=127.0.0.1:6365\nJWT_SECRET=%s\n' \
    "$version" "$(date +%Y%m%d%H%M%S)" "$(openssl rand -hex 32)" > .env
)
cd flzx
```

> **端口安全要求**
>
> - **不要将后端原始端口（容器内 `6365`）直接对公网开放**。Docker 默认向 `0.0.0.0` 发布端口，可能绕过 UFW 等宿主机防火墙规则；建议像上面一样在 `.env` 中写为 `BACKEND_PORT=127.0.0.1:6365`（仅限本机健康检查或本机反代使用）。
> - 前端端口同样建议绑定 `127.0.0.1:8080`，由前置 HTTPS 反向代理统一对外暴露；若反向代理部署在另一台主机，也只应绑定内网地址或在防火墙/安全组中仅放行反代来源 IP。
> - 请妥善保管 `.env` 中的 `JWT_SECRET` 和数据卷名称。重启和恢复时沿用同一份配置。

启动前先确认 Compose 实际解析出的镜像版本与 `.env` 中 `FLZX_VERSION` 一致：

```bash
docker compose -f docker-compose-v4.yml config | grep 'image:'
```

应看到 `flzx-panel-backend` 与 `flzx-panel-frontend` 均为目标 Release 标签。

## 3. 启动服务并检查本机健康状态

```bash
docker compose -f docker-compose-v4.yml pull
docker compose -f docker-compose-v4.yml up -d
docker compose -f docker-compose-v4.yml ps
docker compose -f docker-compose-v4.yml images
```

在本机执行后端健康检查（正常返回 `test`）：

```bash
curl -fsS http://127.0.0.1:6365/flow/test
```

查看服务日志：

```bash
docker compose -f docker-compose-v4.yml logs --tail=100 backend frontend
```

## 4. 准备 TLS 反向代理或受限入口（首次登录前）

在浏览器首次登录前，先打通加密或受限入口：

1. **配置 HTTPS 反向代理（推荐）**：为面板域名配置有效 TLS 证书，将请求反代至前端容器 `127.0.0.1:8080`。前端容器内 Nginx 已自动转发 `/api/v1/`、`/flow/test` 与 `/system-info` 到 `backend:6365`；请确保外层反代：
   - 正确转发 WebSocket 升级头（`Upgrade`、`Connection`）以支持 `/system-info`；
   - 对流式诊断接口（`/api/v1/tunnel/diagnose/stream`、`/api/v1/forward/diagnose/stream`）关闭响应缓冲（如 `proxy_buffering off;`）；
   - 转发 `Host` 和 `X-Forwarded-Proto`。直接接收客户端请求的代理应使用连接来源重写 `X-Real-IP` 与 `X-Forwarded-For`，后续代理逐跳追加来源地址。
2. **临时受限入口（未配置域名时）**：在本地电脑建立 SSH 隧道后访问 `http://127.0.0.1:8080`：

```bash
ssh -N -L 8080:127.0.0.1:8080 root@你的服务器地址
```

### 跨域前端与 WebView

同源部署无需额外配置。分离部署时，在源码根目录构建前端镜像，按需指定以下参数。示例中的域名请换成自己的地址。

```bash
docker build \
  --build-arg VITE_API_BASE=https://api.example.com \
  --build-arg FLZX_TRUSTED_PANEL_ORIGINS=https://panel.example.com,https://panel2.example.com:8443 \
  -t flzx-frontend:local ./vite-frontend
```

`VITE_API_BASE` 设置浏览器使用的 API 基址，末尾无需附加 `/api/v1/`。WebView 可切换的额外地址通过 `FLZX_TRUSTED_PANEL_ORIGINS` 指定，使用英文逗号分隔 HTTPS 来源。请用域名或 IPv4 地址，可带端口，不要包含路径、凭据或通配符。

构建时会为每个地址生成对应的 HTTPS 与 WSS 连接许可。变更清单后需重新构建并部署该前端镜像。若外层代理也设置了内容安全策略，请确保它允许这些来源。跨域 API 仍需正确处理跨域请求和 WebSocket 升级。

### 配置登录限流使用的可信代理

后端独立运行时默认只使用直连地址。新版 Compose 将前端容器固定在 `172.28.0.3`，默认只信任该地址。若调整了 Docker 网段，请一并修改前端容器地址和后端的 `FLZX_TRUSTED_PROXIES`。

有多层反向代理时，在 `.env` 中填入各层代理的实际来源 IP 或专用 CIDR，用英文逗号分隔。后端从右向左检查 `X-Forwarded-For`，遇到第一个不在可信列表中的地址就停止。遗漏外层代理会让多个用户共用一个登录限额。

例如，确认只有宿主机反代能连接前端，且前端看到的反代地址为 `172.28.0.1` 时，可这样设置。

```dotenv
FLZX_TRUSTED_PROXIES=172.28.0.3,172.28.0.1
```

不要直接信任所有私网地址或与普通客户端共用的网段。修改后在部署目录执行 `docker compose -f docker-compose-v4.yml up -d`。无效地址和 `/0` 网段会导致后端拒绝启动。

## 5. 首次登录与配置节点连接地址

通过上一步准备好的 `https://你的面板域名`（或临时 SSH 隧道 / 私网受限入口）打开面板。

首次启动空库时，后端会自动生成随机一次性初始管理员密码并写入 `/app/data/initial-admin-credentials.txt`（权限 `0600`，不会将明文密码打印到容器日志中；也可在空库首次启动前通过 `.env` 中的 `FLZX_INIT_ADMIN_USER` / `FLZX_INIT_ADMIN_PASSWORD` 预设）。使用以下命令查看一次性初始凭据：

```bash
docker compose -f docker-compose-v4.yml exec backend cat /app/data/initial-admin-credentials.txt
```

登录后必须立即修改用户名和密码（修改完成前后端会拒绝其余管理接口，修改完成后系统会自动删除该一次性凭据文件）。

随后进入 **设置 → 基本**，填写节点实际可访问的面板 HTTPS/WSS 入口地址（即已配置有效 TLS 证书且能转发 API 与 `/system-info` WebSocket 的反代地址）：

- 面板与节点之间**仅支持 HTTPS/WSS 加密连接**（未写协议时默认按 TLS 连接，支持裸 `域名:端口` 与 IPv6）。
- 显式 `http://`、`ws://` 及其他非 HTTPS/WSS 协议会被面板、安装脚本与 Agent 直接拒绝，**不会自动降级**。

## 6. 持久化

后端把 SQLite 数据库保存在 `/app/data`。上面的命令通过 `FLZX_SQLITE_VOLUME` 指定独立数据卷。重启时保留原有 `.env`，不要重复生成。若启动时提示数据库版本不兼容，请检查数据卷名称，按[数据备份与恢复](./upgrade.md)处理。
