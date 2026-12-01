# 升级

## FLYX 命名兼容

新安装仅使用 SQLite，对应 `flyx-panel-backend`、`flyx-panel-frontend` 容器，以及 `flyx-sqlite-data` 数据卷和 `flyx-network` 网络。安装脚本会把这些名称写入 `.env`。

旧部署升级时继续使用原容器与 SQLite 数据卷，不搬动已有数据。Compose 中保留的旧默认值用于兼容旧版面板直接下载新版配置的升级方式。手动部署如需使用新名称，应显式配置 `PANEL_BACKEND_CONTAINER`、`PANEL_FRONTEND_CONTAINER`、`FLYX_SQLITE_VOLUME` 和 `FLYX_NETWORK`；已有部署请填写实际使用的名称，不能将数据卷改成一个空的新卷。自定义部署应在升级前核对这些参数。

版本变量统一为 `FLYX_VERSION`，升级脚本同时更新旧的 `FLUX_VERSION`，供旧模板或回退使用。其他配置优先读取 `FLYX_*`，未设置时兼容对应的 `FLUX_*` / `FLVX_*` 旧名称。通行证密钥的公开 origin 保持原值，浏览器的主题和列表偏好自动兼容旧键。

节点新安装使用 `flyx-agent` 服务及 `/etc/flyx-agent`。旧节点继续在 `/etc/flux_agent` 中运行 `flux_agent`，保留配置、内核状态、待上报流量及调优备份。新版程序按自身安装位置执行升级和回退。Docker 重装命令会识别已有容器的数据挂载，镜像拉取成功后才替换容器；发现新旧容器同时存在或挂载不明确时停止。

已有 nftables 表和计数 epoch 继续沿用，新建状态使用 FLYX 名称，避免仅因项目改名重置统计。只有升级前就已配置的 nftables 服务器会沿用旧的 `flvx` 表，之后新添加的服务器只使用 `flyx` 表。内部的用户凭据、数字标记及 API 数据字段保持兼容。旧镜像名作为过渡别名继续发布。

## 和 flux-panel / FLVX 装在同一台服务器

FLYX 3.4.0 之前和 flux-panel、FLVX 用的是同一套名字，所以安装脚本只在确认是 FLYX 自己的旧安装时才沿用旧名字，其他面板的安装不会被接管、改写或删除：

- **面板**：使用 `ghcr.io/shanyang242/flzx-panel-backend` 与 `ghcr.io/shanyang242/flzx-panel-frontend` 镜像，通过 `docker-compose-v4.yml` 部署。
- **节点脚本安装**：默认安装到 `/etc/flzx-agent`，服务名为 `flzx-agent`。
- **节点 Docker 安装**：使用 `ghcr.io/shanyang242/flzx-agent` 镜像，容器名为 `flzx-agent`。
- **nftables 转发**：FLVX 也用 `flvx` 表，新添加的服务器不会读写它

两个面板的 agent 共用宿主机网络，同一个端口只能给其中一个面板的转发使用。

回退前保留部署目录中的 `.env`、`docker-compose.yml` 及备份，使用该安装对应的原配置恢复；新安装回到不识别新资源参数的历史版本时，需要显式保留原数据卷挂载。API Skill 的迁移见 [AI Skill](../ai-skill.md)。

## 从 PostgreSQL 迁移到 SQLite

当前版本已移除 PostgreSQL 支持，后端与 Compose 仅支持 SQLite（默认文件 `/app/data/gost.db`）。如果旧部署的 `.env` 中仍配置了 `DB_TYPE=postgres` 或非空的 `DATABASE_URL`，新版后端启动时会**主动报错并拒绝启动**，以避免无声切回空白或迁移前遗留的旧 `gost.db`。

原 PostgreSQL 部署升级前，请按以下步骤先将数据迁移到 SQLite：

### 1. 停止旧后端并备份 PostgreSQL

在原部署目录中仅停止旧后端，保留 PostgreSQL 容器（或外部 PostgreSQL 实例）运行并先做完整逻辑备份：

```bash
source .env
docker compose stop backend
docker exec "${PANEL_POSTGRES_CONTAINER:-flux-panel-postgres}" \
  pg_dump -U "${POSTGRES_USER:-flux_panel}" "${POSTGRES_DB:-flux_panel}" > pg_backup.sql
```

### 2. 指定目标版本并初始化 SQLite 库结构

旧部署的 `.env` 通常固定了旧版 `FLYX_VERSION`，**不要直接复用旧变量**。先显式指定要升级的目标版本标签（`TARGET_VERSION`），拉取新版后端镜像后对临时目录启动容器并等待 `/flow/test` 就绪，确保新版后端已完整建出当前 17 张核心表的 SQLite 结构（`gost.db`）：

```bash
# 如需固定版本，将 latest 替换为目标发布标签（例如 4.0.0），后续步骤与 .env 必须使用同一标签
TARGET_VERSION="latest"
docker pull "ghcr.io/shanyang242/flzx-panel-backend:${TARGET_VERSION}"

(
  set -e
  mkdir -p ./sqlite-migrate
  # 如重跑本步骤，先备份已有 gost.db，且仅清理主库与 -wal/-shm，绝不删除历史 .bak 备份
  if [ -f ./sqlite-migrate/gost.db ]; then
    cp ./sqlite-migrate/gost.db "./sqlite-migrate/gost.db.bak.$(date +%Y%m%d%H%M%S)"
  fi
  rm -f ./sqlite-migrate/gost.db ./sqlite-migrate/gost.db-wal ./sqlite-migrate/gost.db-shm

  docker rm -f flyx-init-sqlite >/dev/null 2>&1 || true
  docker run --rm -d --name flyx-init-sqlite \
    -v "$(pwd)/sqlite-migrate:/app/data" \
    -e DB_TYPE=sqlite \
    -e DB_PATH=/app/data/gost.db \
    -e JWT_SECRET="${JWT_SECRET:-init-secret}" \
    "ghcr.io/shanyang242/flzx-panel-backend:${TARGET_VERSION}"

  ready=0
  for _ in $(seq 1 30); do
    if docker exec flyx-init-sqlite wget -q --spider http://127.0.0.1:6365/flow/test 2>/dev/null; then
      ready=1
      break
    fi
    sleep 1
  done
  if [ "$ready" -ne 1 ]; then
    docker logs flyx-init-sqlite || true
    docker stop flyx-init-sqlite || true
    echo "初始化 SQLite 超时或失败，请检查上方日志" >&2
    exit 1
  fi
  docker stop flyx-init-sqlite
)
```

### 3. 从 PostgreSQL 按列名导出并导入 SQLite

SQLite 的 `.import --csv` 默认按**列位置**映射，且容易把空字段当作空字符串 `""` 而非 `NULL`、也不会转换 PostgreSQL 的布尔值 `t`/`f`。因此推荐先用 PostgreSQL 原生 `row_to_json` 导出为 JSONL（保留精确列名、`null`、布尔值与多行文本转义），再通过脚本按目标 SQLite 表头自动完成**列名交集映射**与**类型转换**。

#### 字段映射与类型转换规则

- **按列名对齐（忽略列顺序与废弃列）**：导入脚本读取目标 SQLite 表的 `PRAGMA table_info`，按列名匹配插入；旧 PostgreSQL 中已删除的历史列（如监控/地理/探针列）自动跳过，新版新增且带默认值的列自动回落到 SQLite 默认值。
- **`NULL` 与空字符串区分**：JSON `null` 对应 SQLite `NULL`（如 `forward.speed_id`、`tunnel.in_ip`、`node.expiry_time` 等可空列）；JSON `""` 保留为空字符串；若旧库 `NULL` 落到新版 `NOT NULL` 且带默认值的列，脚本省略该列以套用 SQLite 默认值。
- **类型转换**：PostgreSQL `boolean`（JSON `true`/`false`）转为 SQLite `INTEGER`（`1`/`0`）；`json`/`jsonb` 序列化为 `TEXT`；数值列按目标 SQLite 列类型写入 `INTEGER` / `REAL`。
- **清理初始种子行**：写入前先清空第 2 步空库初始化生成的默认行（如默认 `admin_user`、默认 `vite_config`），并重置 `sqlite_sequence`，避免主键与唯一索引冲突。

#### 3.1 从 PostgreSQL 导出核心表（JSONL）

当前核心表共 17 张：`user`、`node`、`tunnel`、`chain_tunnel`、`forward`、`forward_port`、`user_tunnel`、`speed_limit`、`statistics_flow`、`vite_config`、`nft_counter_state`、`traffic_cursor`、`counter_epoch`、`counter_stream`、`node_kernel`、`node_uninstall`、`schema_version`。

> 若使用外部 PostgreSQL，将下方 `docker exec ... psql -U ... -d ...` 替换为 `psql "$DATABASE_URL"` 即可。

```bash
(
  set -e
  mkdir -p ./pg-jsonl
  rm -f ./pg-jsonl/*.jsonl
  TABLES="user node tunnel chain_tunnel forward forward_port user_tunnel speed_limit statistics_flow vite_config nft_counter_state traffic_cursor counter_epoch counter_stream node_kernel node_uninstall schema_version"

  for tbl in $TABLES; do
    exists=$(docker exec "${PANEL_POSTGRES_CONTAINER:-flux-panel-postgres}" \
      psql -X -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-flux_panel}" -d "${POSTGRES_DB:-flux_panel}" \
      -tAc "SELECT to_regclass('public.\"${tbl}\"') IS NOT NULL;")
    if [ "$exists" = "t" ]; then
      docker exec "${PANEL_POSTGRES_CONTAINER:-flux-panel-postgres}" \
        psql -X -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-flux_panel}" -d "${POSTGRES_DB:-flux_panel}" \
        -tA -c "SELECT row_to_json(t) FROM \"${tbl}\" AS t;" \
        > "./pg-jsonl/${tbl}.jsonl"
    fi
  done
)
```

#### 3.2 导入到 `./sqlite-migrate/gost.db`

使用 Python 标准库（无需额外依赖，通过 `python:3-alpine` 容器执行）在单个事务内完成按列名导入、类型转换、WAL 刷盘合并为单文件以及完整性检查：

```bash
cat <<'PY' > ./pg-jsonl/import_sqlite.py
import glob
import json
import os
import sqlite3
import sys

REQUIRED_TABLES = {
    "user",
    "node",
    "tunnel",
    "chain_tunnel",
    "forward",
    "forward_port",
    "user_tunnel",
    "speed_limit",
    "statistics_flow",
    "vite_config",
    "nft_counter_state",
    "traffic_cursor",
    "counter_epoch",
    "counter_stream",
    "node_kernel",
    "node_uninstall",
    "schema_version",
}

db_path, jsonl_dir = sys.argv[1], sys.argv[2]
if not os.path.isfile(db_path):
    raise RuntimeError(f"target sqlite file not found: {db_path}")

jsonl_files = sorted(glob.glob(os.path.join(jsonl_dir, "*.jsonl")))
if not jsonl_files:
    raise RuntimeError(f"no .jsonl files found in {jsonl_dir}")

conn = sqlite3.connect(db_path, isolation_level=None)
conn.execute("PRAGMA foreign_keys = OFF;")

try:
    existing_tables = {
        row[0]
        for row in conn.execute(
            "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'"
        ).fetchall()
    }
    missing_tables = sorted(REQUIRED_TABLES - existing_tables)
    if missing_tables:
        raise RuntimeError(
            f"target sqlite missing required tables (re-run step 2): {', '.join(missing_tables)}"
        )

    has_seq = conn.execute(
        "SELECT 1 FROM sqlite_master WHERE type='table' AND name='sqlite_sequence'"
    ).fetchone() is not None

    conn.execute("BEGIN;")
    imported_tables = set()
    for path in jsonl_files:
        table = os.path.splitext(os.path.basename(path))[0]
        info = conn.execute(f'PRAGMA table_info("{table}")').fetchall()
        if not info:
            raise RuntimeError(f"target sqlite missing table: {table}")

        with open(path, "r", encoding="utf-8") as fh:
            lines = [ln.strip() for ln in fh if ln.strip()]

        if table == "schema_version" and not lines:
            print("keep schema_version from initialized sqlite")
            imported_tables.add(table)
            continue

        col_meta = {
            row[1]: {"type": (row[2] or "").upper(), "notnull": row[3], "default": row[4]}
            for row in info
        }
        conn.execute(f'DELETE FROM "{table}"')
        if has_seq:
            conn.execute("DELETE FROM sqlite_sequence WHERE name = ?", (table,))

        for raw in lines:
            obj = json.loads(raw)
            cols, vals = [], []
            for k, v in obj.items():
                meta = col_meta.get(k)
                if meta is None:
                    continue
                if v is None:
                    if meta["notnull"] and meta["default"] is not None:
                        continue
                    vals.append(None)
                elif isinstance(v, bool):
                    vals.append(1 if v else 0)
                elif isinstance(v, (dict, list)):
                    vals.append(json.dumps(v, ensure_ascii=False))
                elif isinstance(v, str) and "INT" in meta["type"]:
                    vals.append(int(v))
                elif isinstance(v, str) and any(t in meta["type"] for t in ("REAL", "FLOA", "DOUB")):
                    vals.append(float(v))
                else:
                    vals.append(v)
                cols.append(k)

            if not cols:
                continue
            col_sql = ", ".join(f'"{c}"' for c in cols)
            ph_sql = ", ".join("?" for _ in cols)
            conn.execute(f'INSERT INTO "{table}" ({col_sql}) VALUES ({ph_sql})', vals)

        imported_tables.add(table)
        print(f"imported {table}: {len(lines)} rows")

    if "user" not in imported_tables:
        raise RuntimeError("missing user.jsonl export; refusing to commit incomplete migration")

    conn.execute("COMMIT;")
    # 将 WAL 日志完整合并回单文件 gost.db，确保第 4 步拷贝单文件不丢数据
    conn.execute("PRAGMA wal_checkpoint(TRUNCATE);")
    conn.execute("PRAGMA journal_mode = DELETE;")
    check = conn.execute("PRAGMA integrity_check;").fetchone()
    print(f"integrity_check: {check[0]}")
    if check[0] != "ok":
        raise RuntimeError(f"sqlite integrity_check failed: {check[0]}")
except Exception:
    if conn.in_transaction:
        conn.execute("ROLLBACK;")
    raise
finally:
    conn.close()
PY

docker run --rm \
  -v "$(pwd)/sqlite-migrate:/sqlite" \
  -v "$(pwd)/pg-jsonl:/pg-jsonl:ro" \
  python:3-alpine \
  python3 /pg-jsonl/import_sqlite.py /sqlite/gost.db /pg-jsonl
```

确认脚本输出每张表的导入行数且最后打印 `integrity_check: ok` 后，再继续下一步。

### 4. 写入实际 SQLite 数据卷并更新 `.env`

确认 `./sqlite-migrate/gost.db` 数据完整后，写入后端实际挂载的 `/app/data` 数据卷（如已存在旧 `gost.db` 会先备份，并清理遗留的 `-wal`/`-shm` 防止冲突）：

```bash
BACKEND_CID=$(docker compose ps -aq backend)
if [ -n "$BACKEND_CID" ]; then
  docker run --rm --volumes-from "$BACKEND_CID" -v "$(pwd)/sqlite-migrate:/src" alpine sh -c '
    [ -f /app/data/gost.db ] && cp /app/data/gost.db "/app/data/gost.db.pre-pg-migrate.$(date +%Y%m%d%H%M%S)"
    rm -f /app/data/gost.db-wal /app/data/gost.db-shm
    cp /src/gost.db /app/data/gost.db
  '
else
  SQLITE_VOL="${FLYX_SQLITE_VOLUME:-sqlite_data}"
  docker run --rm -v "${SQLITE_VOL}:/app/data" -v "$(pwd)/sqlite-migrate:/src" alpine sh -c '
    [ -f /app/data/gost.db ] && cp /app/data/gost.db "/app/data/gost.db.pre-pg-migrate.$(date +%Y%m%d%H%M%S)"
    rm -f /app/data/gost.db-wal /app/data/gost.db-shm
    cp /src/gost.db /app/data/gost.db
  '
fi
```

编辑部署目录中的 `.env`，切换为 SQLite、清空 `DATABASE_URL`，并**同步将版本号更新为与第 2 步 `TARGET_VERSION` 一致的目标版本**（若 `.env` 中存在旧版 `FLUX_VERSION` 也一并更新或删除）：

```bash
DB_TYPE=sqlite
DATABASE_URL=
FLYX_VERSION=latest   # 替换为与上方 TARGET_VERSION 完全一致的新版标签
```

### 5. 拉取目标版本镜像、启动并验收

更新新版 `docker-compose.yml` 后拉取目标版本镜像并启动服务：

```bash
docker compose pull
docker compose up -d --remove-orphans
docker compose logs -f backend
```

登录面板核对用户、服务器、隧道、转发规则、系统设置及历史流量均正常后，再按需备份并清理旧的 PostgreSQL 数据卷（`postgres_data` / `flyx-postgres-data`）。

## 面板内升级

**设置** → **系统与升级** → **面板自升级** → **检查更新** → **立即升级**。

升级会拉取新镜像并重建前后端容器，约 1 分钟后刷新页面即可。页面没有变化时，通常是浏览器或 CDN 缓存，刷新或清理缓存即可。

## 脚本升级

重新运行安装脚本，选 `2. 更新面板`。脚本会按运行中容器的标签找到部署目录（新安装默认为 `/opt/flyx-panel`）；找不到时，在部署目录（存放 `docker-compose.yml` 和 `.env` 的目录）里运行：

```bash
curl -L https://github.com/shanyang242/flzx/releases/latest/download/panel_install.sh -o panel_install.sh && chmod +x panel_install.sh && ./panel_install.sh
```

数据会保留，更新前会自动备份到部署目录的 `backups/`。

## 指定版本

到 [Releases](https://github.com/shanyang242/flzx/releases) 复制对应版本的命令，例如：

```bash
curl -L https://github.com/shanyang242/flzx/releases/download/3.0.7/panel_install.sh -o panel_install.sh && chmod +x panel_install.sh && ./panel_install.sh
```

## agent 升级

**服务器** 页选择服务器 → **升级**，留空版本即使用最新版；点 **多选** 可以批量升级。也可以在服务器上重新运行服务器安装脚本。

面板升级后建议把 agent 也升级到同一版本：新功能（例如回程检测、订阅流量统计）需要新 agent，旧 agent 能照常转发，只是用不了这些功能。内核（Xray / sing-box / Snell）的版本在 **落地 → 内核** 里单独更换，见 [内核与协议](./kernels.md)。

### 流量可靠上报

先升级面板，再升级 agent。新版 agent 将已采集、待确认的转发流量保存在工作目录的 `traffic-*.json` 中，网络失败或重启后继续重试；面板按批次去重，规则流量、共享用量和统计记录一起提交。请保留该目录及文件，容器部署需要保留 agent 数据卷。

旧 agent 仍可向新版面板上报，但不能获得跨重试去重和本地待发送缓冲的保障。新版 agent 连接不支持 `/flow/upload/v2` 的旧面板时会保留待上报数据，升级面板后继续发送。缓冲保护已落盘的采样；进程突然退出前尚未采集或落盘的字节无法补回。

面板游标因旧备份恢复或数据库重建而丢失时，节点会保留当前待确认批次，重新建立上报流并继续发送。完整流量数据备份现在同时保存去重游标；导入旧格式完整备份会清理所恢复节点的旧游标，让节点自动重新建立上报流。部分数据导入不替换游标。已被节点确认并删除、但不在备份中的历史用量不能凭空恢复。

明确被面板拒绝的批次会拆分重试，正常条目继续入账。仍无效的单条记录或批次身份冲突会保存在同目录的 `traffic-*.json.rejected-*.json`，并打印日志；这些记录不自动重新入账，需要检查配置和账目后人工处理。留档或队列保存失败时保留原批次。普通网络错误、代理返回的错误页和无法识别的响应不会触发丢弃。

## 修复面板内升级

面板内升级提示“部署docker-compose.yml不可用”时：3.0.6 及更早版本的面板内升级会把后端容器的部署目录挂载弄丢，之后面板内升级会一直提示这个错误。数据不受影响，修复一次即可：

1. 在服务器上进入存放 `docker-compose.yml` 和 `.env` 的目录（常见为 `/root`，或当初运行安装脚本的目录），用 `ls` 确认这两个文件都在
2. 执行：

   ```bash
   docker compose up -d --force-recreate backend frontend
   ```

也可以在该目录运行 3.0.7 及以后的安装脚本，选“更新面板”，会顺带修复。

## 发布仓库是私有仓库

仓库设为私有时，GitHub 不再对外提供 Release 文件和镜像，服务器安装会受限（公开仓库 shanyang242/flzx 不需要额外配置）：

1. 在 GitHub **Settings** → **Developer settings** → **Personal access tokens (classic)** 新建令牌，勾选 `repo`；面板内升级还要拉取私有镜像，再勾选 `read:packages`。
2. 在面板部署目录的 `.env` 里加一行 `GITHUB_TOKEN=令牌`，然后 `docker compose up -d` 重建后端（旧版 `docker-compose.yml` 需要在 `backend.environment` 里加上 `GITHUB_TOKEN: ${GITHUB_TOKEN:-}`，见 [常见问题](./faq.md)）。令牌只在面板服务器上，不会显示在网页里，也不会进入备份。
3. **设置** → **服务器与监控** 打开 **GitHub 加速**，加速地址选 **面板中转**。服务器从面板下载 agent 和安装脚本，令牌只留在面板上，不会下发到服务器。

之后面板内升级、服务器 **升级** 按钮和面板生成的安装命令都和以前一样使用。用 Docker 方式部署的服务器拉取私有镜像前，需要在服务器上先 `docker login ghcr.io`（用户名是 GitHub 用户名，密码是带 `read:packages` 的令牌）。

::: tip
面板经中转下载私有仓库的文件需要 3.5.7 或更新的版本。面板还是旧版本时，先在部署目录手动升级一次：`docker login ghcr.io` 后，把 `.env` 里的 `FLYX_VERSION` 改成新版本号，再运行 `docker compose pull && docker compose up -d`。
:::

::: warning
面板中转对能访问面板地址的人开放，配置令牌后，私有仓库的 Release 文件（agent、安装脚本、compose 文件）也能经面板中转下载，源码不会。
:::

