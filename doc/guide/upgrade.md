# 数据备份与恢复

第一次部署请按[安装面板](./install.md)创建空数据卷。面板可以反复重启并复用本版数据，遇到不兼容的数据库会停止启动，不会自动转换或清空原库。

## 备份

在部署目录中操作。备份期间面板会短暂离线。备份文件含用户数据和节点密钥，请限制访问。

```bash
(
  set -eu
  umask 077
  backup_dir="backups/$(date +%Y%m%d-%H%M%S)"
  mkdir -p "$backup_dir/data"
  cp .env docker-compose-v4.yml "$backup_dir/"
  docker compose -f docker-compose-v4.yml stop backend
  trap 'docker compose -f docker-compose-v4.yml start backend' EXIT
  docker compose -f docker-compose-v4.yml cp backend:/app/data/. "$backup_dir/data/"
)
```

## 恢复同版本备份

1. 在独立目录放入备份的 `.env` 和 `docker-compose-v4.yml`。保留版本和 `JWT_SECRET`，将 `FLZX_SQLITE_VOLUME` 指向新的空卷。
2. 停止正在使用相同容器名和端口的实例，保留原数据卷。执行 `docker compose -f docker-compose-v4.yml create backend`。
3. 将备份中 `data` 目录的全部内容复制到尚未启动的容器。示例中的路径请替换为实际备份路径。

```bash
docker compose -f docker-compose-v4.yml cp ./data/. backend:/app/data/
docker compose -f docker-compose-v4.yml up -d
docker compose -f docker-compose-v4.yml ps
```

登录后核对节点、隧道、用户配额和转发规则。更换机器时还要核对域名和 TLS 代理，确保 Agent 能够重连。
