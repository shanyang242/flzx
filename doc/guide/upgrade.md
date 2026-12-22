# 版本升级与数据恢复

第一次部署请按[安装面板](./install.md)创建空数据卷。面板可以反复重启并复用本版数据，遇到不兼容的数据库会停止启动，不会自动转换或清空原库。

## 分组件升级

在 [Releases](https://github.com/shanyang242/flzx/releases) 查看目标版本的兼容说明。数字标签是完整版本。单独发布的标签带组件名前缀，Docker 镜像仍用数字标签。单独发布不会替换完整版本的 `latest` 镜像和下载入口。

| 发布标签示例 | 部署配置 | 生效范围 |
| --- | --- | --- |
| `1.0.3` | `FLZX_VERSION=1.0.3` | 前后端的默认版本 |
| `frontend-1.0.4` | `FLZX_FRONTEND_VERSION=1.0.4` | 仅前端 |
| `backend-1.2.0` | `FLZX_BACKEND_VERSION=1.2.0` | 仅后端 |
| `agent-1.2.0` | [Agent 标签和校验值](./agent.md#单独发布的-agent) | 节点安装命令 |

后两行仅示范命名。已有的按组件配置优先于全局版本。下次整体升级前，检查并移除不再需要的覆盖项。升级后端前先按下文备份数据、配置和密钥，检查是否需要同步更新其他组件。

### 只更新 1.0.3 面板的前端

以下示例适用于使用官方 Compose 的 1.0.3 实例。先备份原有的 `.env` 和 `docker-compose-v4.yml`，保留原有密钥、端口、卷名和 `FLZX_VERSION=1.0.3`。下载新版配置到新文件，若有本地定制，先合并配置差异。

```bash
curl -fsSL https://github.com/shanyang242/flzx/releases/download/frontend-1.0.4/docker-compose-v4.yml -o docker-compose-v4.yml.new
```

在原有 `.env` 添加或修改一行 `FLZX_FRONTEND_VERSION=1.0.4`。运行下列命令，确认只有前端指向 1.0.4，后端仍为 1.0.3。

```bash
docker compose -f docker-compose-v4.yml.new config --images
```

确认无误后在同一目录执行以下命令。前端容器会短暂重建，后端和节点继续运行。

```bash
mv docker-compose-v4.yml.new docker-compose-v4.yml
docker compose -f docker-compose-v4.yml up -d --no-deps --pull always frontend
docker compose -f docker-compose-v4.yml ps
docker compose -f docker-compose-v4.yml images
```

刷新网页，核对侧栏版本、登录和服务器状态。需要回退时，将 `FLZX_FRONTEND_VERSION` 改回 `1.0.3`，再执行同一条前端更新命令。无需重新安装面板或重建数据卷。

## 从 1.0.2 升级至 1.0.3

升级前保留原数据库、配置和密钥。新版在结构 12 上新增独立的登录事件和通知渠道表，1.0.2 可忽略它们。回退期间不记录新事件或发送通知。若需回退，先关闭通知，保管好包含加密 Bot Token 的备份。变更主控密钥后需要重新配置 Telegram。

登录统计与通知仅需更新主控前后端。1.0.0–1.0.2 节点仍可使用。要启用节点权限隔离，请先备份节点目录和服务配置，然后逐台使用 1.0.3 的[完整安装脚本或镜像](./agent.md#运行权限)。脚本安装请选择 **4. 保留配置升级**。节点重启会断开现有连接，确认该节点重新上线、转发和计费正常后再升级下一台。

## 从 1.0.1 升级

先在维护窗口备份整个数据目录、Compose 配置和密钥。新版在事务中把结构 11 升至 12，新增网页会话、动态验证码和恢复码表。已有账号默认关闭动态验证码。前后端需同时升级，随后刷新网页并重新登录。管理接口和实时监控均只接受网页会话，用户 JWT 已停用。转发规则和计费数据保留，Agent 无需随本次改动升级。

请保管好与数据库配套的 `JWT_SECRET` 或数据目录内的 `jwt_secret`。此密钥仍用于计算会话摘要，动态验证码也使用由它派生的专用密钥加密保存。直接更换密钥会使旧验证器无法校验。应提前保存未使用的恢复码并安排重新绑定。

**回退**　旧版不会打开结构 12。停止新版，使用独立卷恢复升级前的 1.0.1 备份，重新生成旧版的 JWT 签名密钥并同时恢复对应前后端，防止历史令牌重新生效。回退到旧版会丢失备份之后的修改和计费增量，也会失去 TOTP 保护。先核对差异并限制访问。不要将新版库的版本号直接改回 11。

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
