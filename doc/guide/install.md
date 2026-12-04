# 安装面板

面板使用 `docker-compose-v4.yml` 部署前后端两个容器，数据库使用 SQLite。仓库中的 `install.sh` 用于安装节点 agent。

## 准备

服务器需要 Docker 与 Docker Compose 插件，架构为 Linux AMD64 或 ARM64。下面以已发布的 `0.0.1` 测试版为例；后续版本使用对应 Release 中的文件和版本号。

## 下载配置

```bash
mkdir -p flzx
cd flzx
curl -fL https://github.com/shanyang242/flzx/releases/download/0.0.1/docker-compose-v4.yml -o docker-compose-v4.yml
```

创建 `.env`，配置版本、浏览器访问端口、后端端口和随机 JWT 密钥：

```bash
printf 'FLZX_VERSION=0.0.1\nFRONTEND_PORT=8080\nBACKEND_PORT=6365\nJWT_SECRET=%s\n' "$(openssl rand -hex 32)" > .env
```

可按需要修改 `.env` 中的端口。`JWT_SECRET` 应使用自己的随机值，后续升级保留它。

## 启动与登录

```bash
docker compose -f docker-compose-v4.yml up -d
docker compose -f docker-compose-v4.yml ps
```

通过 `http://服务器地址:8080` 访问前端。首次账号为 `admin_user`，密码为 `admin_user`；登录后按提示更改账号密码。

后端健康检查可使用：

```bash
curl -fsS http://127.0.0.1:6365/flow/test
```

正常返回 `test`。查看服务日志：

```bash
docker compose -f docker-compose-v4.yml logs --tail=100 backend frontend
```

## 节点连接地址与 HTTPS

在 **设置 → 基本** 中填写节点实际可访问的面板后端地址。使用 HTTPS 时在面板入口部署反向代理和有效证书，确保入口能够代理 API、`/system-info` WebSocket 与 `/flow/` 上报请求。

节点地址未写协议时默认按 TLS 连接。明确使用 HTTP 测试环境时填写 `http://IP:端口`，不能只填写不带协议的地址后期待程序自动改用 HTTP。

## 持久化

Compose 默认使用 `flzx_sqlite_data` 数据卷保存 `/app/data`。`FLZX_SQLITE_VOLUME`、`FLZX_NETWORK` 和容器名可通过 `.env` 自定义。已有部署升级时沿用原来的数据卷与配置，操作说明见 [升级与数据备份](./upgrade.md)。
