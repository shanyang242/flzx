# 安装面板

面板使用 `docker-compose-v4.yml` 部署前后端两个容器，数据库使用 SQLite。仓库中的 `install.sh` 用于安装节点 agent。

## 1. 准备

准备 Linux AMD64 或 ARM64 服务器，安装 Docker 和 Docker Compose 插件。首次部署使用空数据卷。首次安装选择数字标签的完整版本。之后可按[分组件升级](./upgrade.md#分组件升级)在同一版本内单独拉取新版前端。

网页使用 Secure、HttpOnly、SameSite=Strict 会话 Cookie，正式环境请使用同站 HTTPS 入口。跨越登录协议变更时，前端和后端需同时升级。反代需保留 Cookie、Set-Cookie 和 X-FLZX-Browser 请求头。浏览器访问普通 HTTP 私网地址时无法可靠保存 Secure Cookie。

- **正式入口（推荐）**：已解析的域名、有效 TLS 证书与反向代理（如 Nginx、Caddy），用于同时承载浏览器 HTTPS 访问与节点 WSS 连接。
- **临时受限入口**：尚未配置域名时，通过 SSH 隧道访问浏览器信任的本地回环地址，或使用私网 HTTPS 入口完成首次初始化，不要通过公网明文 `http://` 提交初始凭据。

## 2. 下载配置与端口约束

在新目录执行以下命令。输入[完整版本](https://github.com/shanyang242/flzx/releases/latest)的数字标签，例如 `1.0.4`。组件标签不能作为全局版本。脚本只在首次部署时创建 `.env`，前后端默认只监听本机。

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
> - Compose 未设置端口变量时也使用上述两个回环地址。升级时检查原有 `.env`，单独填写端口号（如 `BACKEND_PORT=6365`）会覆盖这个默认值。启动后用 `docker compose -f docker-compose-v4.yml ps` 核对实际绑定。公网面板流量只走反代的 HTTPS/WSS 入口。
> - 每个环境首次部署时独立生成 `JWT_SECRET`。在 Linux 上用 `stat -c '%a %n' .env` 确认权限为 `600`，保留受控的离线备份。重启和恢复时沿用原密钥和对应数据卷。不要把完整的 Compose 展开结果贴进工单。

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
   - 保留浏览器访问的 `Host`（含非标准端口）和 `Origin`。直接接收客户端请求的代理应按实际协议重写 `X-Forwarded-Proto`，用连接来源重写 `X-Real-IP` 与 `X-Forwarded-For`。后续代理逐跳追加来源地址。后端只从[可信代理](#配置登录限流使用的可信代理)接受 `X-Forwarded-Proto: https`。
2. **临时受限入口（未配置域名时）**：在本地电脑建立 SSH 隧道后访问 `http://127.0.0.1:8080`：

```bash
ssh -N -L 8080:127.0.0.1:8080 root@你的服务器地址
```

### 跨域前端与 WebView

同源部署无需额外配置。HTTP 和 WebSocket 共用来源规则。若页面位于 `https://panel.example.com`，API 位于 `https://api.example.com`，需要同时配置两个方向。

**后端允许哪些页面访问**　将页面来源写入后端部署目录的 `.env`，然后重建后端容器。填写浏览器地址栏的 HTTPS 来源，多个来源用英文逗号分隔。非标准端口必须写明，禁止路径、凭据和通配符。

```dotenv
FLZX_ALLOWED_ORIGINS=https://panel.example.com,https://panel2.example.com:8443
```

**浏览器可以连接哪些服务**　在源码根目录构建前端镜像，指定 API 地址及 WebView 使用的额外目标。示例域名请换成实际地址。

```bash
docker build \
  --build-arg VITE_API_BASE=https://api.example.com \
  --build-arg FLZX_TRUSTED_PANEL_ORIGINS=https://api2.example.com:8443 \
  -t flzx-frontend:local ./vite-frontend
```

`VITE_API_BASE` 设置浏览器使用的 API 基址，末尾无需附加 `/api/v1/`。WebView 可切换的额外地址通过 `FLZX_TRUSTED_PANEL_ORIGINS` 指定，使用英文逗号分隔 HTTPS 来源。请用域名或 IPv4 地址，可带端口，不要包含路径、凭据或通配符。

构建时会为每个地址生成对应的 HTTPS 与 WSS 连接许可。变更清单后需重新构建并部署该前端镜像。若外层代理也设置了内容安全策略，请确保它允许这些来源。每个目标后端都要允许对应的页面来源。

未获准的浏览器来源（含 `Origin: null`）会收到 HTTP 403。没有 `Origin` 的 Agent 和命令行客户端仍按原协议鉴权。开发时默认由 Vite 同源代理 API 和 WebSocket，可在启动 Vite 前用 `FLZX_DEV_BACKEND` 指定本地后端地址。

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
