# 升级与数据备份

> **从旧版切换到 0.0.3**
>
> 本版仅使用 Realm。请先备份旧数据，再按[安装面板](./install.md)使用独立数据卷全新部署，并为各节点安装 0.0.3 版 Agent。旧版 GOST 规则不会自动迁移。下方复用原数据卷的步骤仅适用于兼容版本之间的升级。

## 确认当前部署

记录部署目录、`.env`、Compose 文件、实际使用的数据卷和当前版本。FLZX 后端使用 SQLite，默认数据目录为容器内 `/app/data`。

## 备份数据目录

在实际部署目录中停止后端后复制整个数据目录，前端无需为复制数据而重新构建：

```bash
backup_dir="backups/$(date +%Y%m%d-%H%M%S)"
mkdir -p "$backup_dir"
docker compose -f docker-compose-v4.yml stop backend
docker compose -f docker-compose-v4.yml cp backend:/app/data/. "$backup_dir/"
docker compose -f docker-compose-v4.yml start backend
```

同时保存 `.env` 和实际使用的 Compose 文件。恢复时先停止后端，把备份恢复到同一个持久化数据卷后再启动，核对文件目录和权限。

## 升级面板

1. 阅读目标版本的发布说明，确认是否需要更新节点。
2. 完成数据备份，在 `.env` 中把 `FLZX_VERSION` 改成目标 Release 的版本号。
3. 若更新 Compose 文件，保留已有容器名、端口、JWT 密钥、数据卷和网络设置。
4. 拉取并更新容器：

```bash
docker compose -f docker-compose-v4.yml pull
docker compose -f docker-compose-v4.yml up -d
docker compose -f docker-compose-v4.yml ps
```

访问面板，检查服务器状态、现有隧道和转发。数据卷名称改变会连接到另一份数据，升级时沿用实际使用的卷名。

## 节点维护与回退

节点通过实际部署的脚本服务或 Docker 单独维护。更新前保留该节点的 `config.json`、密钥、配置目录和服务设置，并使用目标 Release 的对应架构程序或镜像。

面板和节点使用不同发布产物；更新面板容器不会自动替换服务器上的 agent。回退时结合对应版本说明和数据库备份，使用原部署配置恢复。
