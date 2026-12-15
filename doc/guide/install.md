# 安装面板

面板使用 `docker-compose-v4.yml` 部署前后端两个容器，数据库使用 SQLite。仓库中的 `install.sh` 用于安装节点 agent。

## 准备

服务器需要 Docker 与 Docker Compose 插件，架构为 Linux AMD64 或 ARM64。以下以 `0.0.3` 为例。请使用对应版本的发布文件。

## 下载配置

```bash
mkdir -p flzx
cd flzx
curl -fL https://github.com/shanyang242/flzx/releases/download/0.0.3/docker-compose-v4.yml -o docker-compose-v4.yml
```

创建 `.env`，配置版本、浏览器访问端口、后端端口和随机 JWT 密钥：

```bash
printf 'FLZX_VERSION=0.0.3\nFRONTEND_PORT=8080\nBACKEND_PORT=6365\nJWT_SECRET=%s\n' "$(openssl rand -hex 32)" > .env
```

可按需要修改 `.env` 中的端口。`JWT_SECRET` 应使用自己的随机值，后续升级保留它。

## 启动与登录

```bash
docker compose -f docker-compose-v4.yml up -d
docker compose -f docker-compose-v4.yml ps
```

通过 `http://服务器地址:8080` 访问前端。首次启动空库时，后端会自动生成随机一次性初始管理员密码并写入 `/app/data/initial-admin-credentials.txt`（权限 `0600`，不会将明文密码打印到容器日志中；也可在 `.env` 中通过 `FLZX_INIT_ADMIN_USER` / `FLZX_INIT_ADMIN_PASSWORD` 预设）。使用以下命令查看一次性初始凭据：

```bash
docker compose -f docker-compose-v4.yml exec backend cat /app/data/initial-admin-credentials.txt
```

登录后必须先修改用户名和密码（修改完成前后端会拒绝其余管理接口，修改完成后系统会自动删除该一次性凭据文件）。

后端健康检查可使用：

```bash
curl -fsS http://127.0.0.1:6365/flow/test
```

正常返回 `test`。查看服务日志：

```bash
docker compose -f docker-compose-v4.yml logs --tail=100 backend frontend
```

## 节点连接地址与 HTTPS

在 **设置 → 基本** 中填写节点实际可访问的面板后端地址。使用 HTTPS 时在面板入口部署反向代理和有效证书，确保入口能够代理 API 与 `/system-info` WebSocket 连接。

节点地址未写协议时默认按 TLS 连接。明确使用 HTTP 测试环境时填写 `http://IP:端口`，不能只填写不带协议的地址后期待程序自动改用 HTTP。

## 持久化

Compose 默认使用 `flzx_sqlite_data` 数据卷保存 `/app/data`。`FLZX_SQLITE_VOLUME`、`FLZX_NETWORK` 和容器名可通过 `.env` 自定义。从旧版切换到 0.0.3 时，请先[备份数据](./upgrade.md)，再为新部署指定独立的数据卷名，例如在 `.env` 中设置 `FLZX_SQLITE_VOLUME=flzx_sqlite_data_003`。
