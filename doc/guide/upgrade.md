# 版本升级与数据恢复

第一次部署请按[安装面板](./install.md)创建空数据卷。面板可以反复重启并复用本版数据，遇到不兼容的数据库会停止启动，不会自动转换或清空原库。

## 已使用 1.0.7，仅更新前端

本次更新优化了登录页的 Turnstile 人机验证和 TOTP 动态验证码自动填充。**两项都未启用的用户可以跳过本次前端镜像更新。**

如果已启用其中任一功能，请核对 [1.0.7 发布说明](https://github.com/shanyang242/flzx/releases/tag/1.0.7) 中的北京时间。若此前已拉取过镜像，或不确定拉取时间，请确认前端镜像标签为 `1.0.7`，在原部署目录执行以下命令。

```bash
docker compose -f docker-compose-v4.yml up -d --no-deps --pull always frontend
```

刷新浏览器后即可使用新的登录界面。版本号仍为 `1.0.7`，无需更新后端或 Agent。

## 已使用 1.0.6，仅更新前端

本次前端重建修正了转发详情中标反的上传和下载箭头。请核对 [1.0.6 发布说明](https://github.com/shanyang242/flzx/releases/tag/1.0.6) 中的镜像更新时间。如果在此之前已拉取 `1.0.6` 前端镜像，或不确定拉取时间，请在原部署目录执行以下命令，然后刷新浏览器。后端和 Agent 无需更新。

```bash
docker compose -f docker-compose-v4.yml up -d --no-deps --pull always frontend
```

## 从 1.0.5 升级至 1.0.6

1. 先[备份主控](#备份)，保留原有 `.env`、`JWT_SECRET`、数据卷、端口和反向代理配置。数据库新增的通知字段由主控启动时自动补充。
2. 在原部署目录使用 [1.0.6 完整发布](https://github.com/shanyang242/flzx/releases/tag/1.0.6) 提供的 `docker-compose-v4.yml`。将 `.env` 中的 `FLZX_VERSION` 改为 `1.0.6`。若单独固定过前后端版本，请检查[版本覆盖项](#使用不同的组件版本)。要使用随版 Agent，移除旧的 `FLZX_AGENT_VERSION` 和 `FLZX_INSTALL_SCRIPT_SHA256` 覆盖项。
3. 执行 `docker compose -f docker-compose-v4.yml config --images`，确认前后端均指向 `1.0.6`，再执行 `docker compose -f docker-compose-v4.yml up -d --pull always`。登录面板检查服务器状态、转发和计量。Telegram 运维通知和日报此时即可使用。

## 启用 Agent 在线升级

旧版 Agent 没有独立的升级服务。首次安装这项系统服务需要 root 权限，更新主控无法代替这一步。使用 1.0.6 脚本新装的节点已经包含升级服务。

脚本部署的旧节点请先备份节点目录，在 **服务器** 页打开在线节点的 **更新说明 → 复制升级命令**，以 root 身份在该节点上直接执行。命令自动保留配置，无需选择菜单。若自行运行新版交互式安装脚本，选择 **4. 保留配置升级**。

节点重启会中断该节点的连接。请逐台确认 `flzx-agent` 和 `flzx-updater` 正常运行，面板显示新版 Agent，转发和计量恢复后再继续。后续兼容版本可从[服务器页在线升级](./agent.md#在线升级与回退)。Docker 或 Docker Compose 节点仍需在宿主机更新镜像，保留原配置和数据卷。

## 从 1.0.4 升级至 1.0.5

1. 先[备份主控](#备份)，保留原有 `JWT_SECRET`、数据卷名称、端口和反向代理配置。此版本无需手动迁移数据库或重新创建转发规则。
2. 在原部署目录使用 [1.0.5 完整发布](https://github.com/shanyang242/flzx/releases/tag/1.0.5) 中的 `docker-compose-v4.yml`。在 `.env` 中设置 `FLZX_VERSION=1.0.5`。如果此前单独固定过组件版本，检查[版本覆盖项](#使用不同的组件版本)，移除不再需要的覆盖项。要使用随版 Agent 安装命令，请同时移除旧的 `FLZX_AGENT_VERSION` 和 `FLZX_INSTALL_SCRIPT_SHA256` 覆盖项。
3. 运行 `docker compose -f docker-compose-v4.yml config --images`，确认前后端镜像都指向 `1.0.5`，再运行 `docker compose -f docker-compose-v4.yml up -d --pull always`。登录确认服务器在线、转发和流量统计正常。
4. 在低流量时段逐台升级统计流量的 Linux Agent。先备份节点配置和状态目录。脚本安装选择 **4. 保留配置升级**，Docker 安装使用 `ghcr.io/shanyang242/flzx-agent:1.0.5` 并沿用原数据卷。重启会断开该节点的现有连接。确认节点重新上线、端口可用、流量正常入账后，再操作下一台。

旧版 Agent 可以分批升级。只有主控和对应节点都升级后，新的[计量回执确认机制](./agent.md#迁移与计费确认)才会生效。若面板提示“切换快照尚未确认”，请保留节点的 `meter-state/nft.json`，先检查节点连接、磁盘空间和目录权限，等待结算完成再迁移转发。

## 从 1.0.3 升级至 1.0.4

1. 按下文[备份](#备份)数据和配置，保留原有 `JWT_SECRET`、数据卷名称及端口设置。使用 [1.0.4 完整发布](https://github.com/shanyang242/flzx/releases/tag/1.0.4) 中的 `docker-compose-v4.yml`，设置 `FLZX_VERSION=1.0.4`。检查并移除不再需要的组件版本覆盖项。
2. 运行 `docker compose -f docker-compose-v4.yml config --images`，确认前后端都使用 `1.0.4`。再运行 `docker compose -f docker-compose-v4.yml up -d --pull always`。即使曾经拉取单独发布的 1.0.4 前端，也需要重新拉取。旧前端镜像可通过 `1.0.4-rev-b975ee57305c` 固定。
3. 登录并检查服务器状态、转发和计费。既有服务器的[协议屏蔽](./servers.md#屏蔽协议)默认关闭。准备开启的节点请先备份配置，逐台使用 1.0.4 安装脚本的 **4. 保留配置升级** 或更新 Agent 镜像。节点重启会断开现有连接。

回退主控或 Agent 前，关闭全部屏蔽开关并确认已同步。旧版 Agent 无法加载包含过滤入口的配置。

## 分组件升级

### 只更新 1.0.3 面板的前端

查看 [1.0.3 发布说明](https://github.com/shanyang242/flzx/releases/tag/1.0.3) 中的前端更新日期。已使用官方 1.0.3 Compose 的实例保留当前文件和 `.env`，无需更换后端、数据库或节点。若曾在新版 Compose 中设置 `FLZX_FRONTEND_VERSION=1.0.4`，先改为 `1.0.3`，或在全局版本已经是 `1.0.3` 时移除这一项。

在部署目录检查镜像名称。确认前后端均指向 `1.0.3` 后，单独拉取并重建前端。面板会短暂刷新，后端和节点继续运行。

```bash
docker compose -f docker-compose-v4.yml config --images
docker compose -f docker-compose-v4.yml up -d --no-deps --pull always frontend
docker compose -f docker-compose-v4.yml ps
```

刷新页面后核对图标、登录和服务器状态。侧栏版本仍为 1.0.3。可通过以下命令检查运行中的前端镜像摘要，与发布说明中固定标签的摘要前缀对照。

```bash
docker image inspect "$(docker compose -f docker-compose-v4.yml images -q frontend)" --format '{{json .RepoDigests}}'
```

**固定或回退前端**　从发布说明复制指定的前端固定标签。在部署目录新建 `frontend-pin.yml`，将下面示例的标签替换为目标标签，再执行更新。此方式也适用于原版 1.0.3 Compose。

```yaml
services:
  frontend:
    image: ghcr.io/shanyang242/flzx-panel-frontend:1.0.3-rev-9684231b8993
```

```bash
docker compose -f docker-compose-v4.yml -f frontend-pin.yml up -d --no-deps --pull always frontend
```

继续固定时，每次部署都带上两个 `-f` 参数。要恢复跟随 1.0.3 的前端更新，只使用原 Compose 执行本节第一组命令。

### 使用不同的组件版本

[Releases](https://github.com/shanyang242/flzx/releases) 中的数字标签是完整版本。需要分开指定版本时，先检查目标版本的兼容说明。以下为新版 Compose 的配置示例，原版 1.0.3 Compose 只读取全局版本。

| 发布标签示例 | 部署配置 | 生效范围 |
| --- | --- | --- |
| `1.0.6` | `FLZX_VERSION=1.0.6` | 前后端的默认版本 |
| `frontend-1.2.0` | `FLZX_FRONTEND_VERSION=1.2.0` | 仅前端 |
| `backend-1.2.0` | `FLZX_BACKEND_VERSION=1.2.0` | 仅后端 |
| `agent-1.2.0` | [Agent 标签和校验值](./agent.md#单独发布的-agent) | 节点安装命令 |

按组件配置优先于全局版本。下次整体升级前，检查并移除不再需要的覆盖项。升级后端前先按下文备份数据、配置和密钥，检查是否需要同步更新其他组件。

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
