# 安装节点 agent

agent 安装在实际承载转发的服务器上，负责连接面板、执行线路配置和上报状态。当前发布支持 Linux AMD64 / ARM64。

## 生成安装命令

1. 在 **设置 → 基本** 保存节点可访问的面板后端地址。
2. 在 **服务器** 页创建服务器，填写它的地址和允许使用的端口范围。
3. 打开该服务器的 **安装** 窗口，选择脚本、Docker 或 Docker Compose，复制对应命令到这台服务器执行。
4. 等待面板中的服务器状态变为在线。

每台服务器使用自己的节点密钥。仅管理员可获取安装命令。安装时使用不留命令历史的受控终端，完成后检查并清理本次安装留下的历史条目。日志、截图和工单中遮盖 `-s` 后的值、`FLZX_AGENT_SECRET`、`FLZX_SECRET` 和 `X-Node-Secret`。限制容器管理接口、配置文件和备份的读取权限，避免转发完整命令。

## 单独发布的 Agent

Agent 单独发布时，GitHub 标签采用 `agent-版本号`，如 `agent-1.2.0`，Docker 镜像标签为对应的 `1.2.0`。发布包包括两个架构的可执行文件、安装脚本及各自的校验文件。完整发布继续使用数字标签。

使用支持独立设置的后端时，将目标发布说明中的 `FLZX_AGENT_VERSION` 和 `FLZX_INSTALL_SCRIPT_SHA256` 一起写入部署目录的 `.env`。前者是完整的 GitHub 标签，后者是对应 `install.sh` 的 64 位十六进制 SHA256 值。使用新版 Compose 运行 `docker compose -f docker-compose-v4.yml up -d --no-deps backend` 使配置生效，期间主控会短暂重启。在面板中重新生成安装命令，核对下载地址和镜像版本。

更改配置不会自动升级正在运行的节点。单独指定其他版本时，缺失或格式错误的校验值会阻止生成命令，脚本内容不符时安装会停止。删除这两项配置后，后端使用构建时固定的版本和校验值。仅升级到前端 1.0.4 的面板仍使用 1.0.3 后端，该后端不支持切换 Agent 标签。

## 脚本安装

使用 Release 中的 `install.sh`。脚本安装纯 Go 编写的 `flzx-agent`（无 UPX 加壳）到 `/etc/flzx-agent`，服务名为 `flzx-agent`，并在 `/etc/flzx-agent/bin/` 预装经 SHA256 校验的 `realm` 二进制。支持 systemd；Alpine 使用 OpenRC，并由脚本准备 Bash、curl 和 CA 证书等运行依赖。卸载时会完整停止 `realm`、清理 `inet flzx_kernel` nftables 表、服务文件与 `/etc/flzx-agent` 目录。

安装或重装时，直接运行该节点在面板中生成的命令。脚本先校验程序摘要和配置，再替换程序。在已验证摘要的新版脚本中选 **4. 保留配置升级** 可沿用节点地址与密钥。先备份节点目录、服务文件和日志覆盖配置，逐台维护。重启会断开现有连接。

首次升级时，Agent 从旧版的 `kernels` 目录复制转发规则和计费周期。若新服务启动失败，脚本会尝试恢复原程序、配置和服务文件，把此次新建的状态目录移到 `/etc/flzx-agent/.failed-migration.*` 下，保留升级前已有的状态。确认旧服务和原端口恢复后再重试。重试会重新读取旧版在回退期间更新的规则和计费周期。

如需手动回退，请停服并恢复同一份备份，核对主控计费基线后再开放流量。

### 运行权限

新版需要完整安装脚本或新版镜像，不能只替换 Agent。启动程序仅在准备目录和切换身份时需要 root，建立主控连接之前会检查三个专用账户与能力集。flzx-agent 只读节点配置，flzx-realm 管理规则和 Realm，flzx-meter 独占 NET_ADMIN。计费通道只接受固定操作、端口和协议。缺少必要权限会拒绝启动或报统计异常。默认使用高端口，未授予绑定低端口的额外能力。

在隔离测试机用 `ps -eo user,pid,comm,args | grep '[f]lzx-agent'` 检查身份，逐个检查 `/proc/<PID>/status` 的 Uid、CapEff、CapPrm、NoNewPrivs。仅计费进程的 CapEff 应为 0000000000001000。用 `sudo -u flzx-realm test ! -r /etc/flzx-agent/config.json` 核对密钥隔离。用 `journalctl -u flzx-agent -n 80` 检查日志，原有 journal 或 null 设置和 systemd 的覆盖文件保留。

从面板卸载会标记停用、停止转发并请求清理计费表。最后由宿主机管理员运行脚本选 **2. 卸载**，或移除容器与不再需要的卷，删除残留密钥。

查看服务：

```bash
# systemd
systemctl status flzx-agent
journalctl -u flzx-agent -n 100 --no-pager

# Alpine / OpenRC
rc-service flzx-agent status
```

## Docker 安装

使用面板生成的命令或 Compose 配置，保持节点配置目录的持久化挂载。镜像为 `ghcr.io/shanyang242/flzx-agent`（内置校验版 `realm` 与 `nftables`）；与宿主机共用网络以监听转发端口。

生成窗口同时提供普通（`NET_ADMIN`）与特权模式。需要通过 `nftables` 统计流量时至少具备 `NET_ADMIN` 权限，不需要额外系统能力时使用普通模式。修改或重建已有节点容器前，沿用它的配置目录和密钥。

## Realm 启动检查

安装时检查 Realm 压缩包，启动和重启前还会核对对应版本和架构的可执行文件 SHA-256 摘要。旧数据卷中的文件若校验失败，请保留日志，核对版本，并从对应的可信发布包恢复文件。启用 Realm 时必须提供一份非空的 `config.toml`，缺失配置时不会沿用旧文件启动。

## 迁移与计费确认

迁移转发前，请先升级面板和涉及的 Agent。面板会核对回执类型、内核、运行状态和配置哈希。Agent 会报告旧计数快照已完成、没有旧计数或仍待同步。面板直接读取 64 位计数，核对快照后再切换计费归属。

若提示“切换快照尚未确认”，新配置可能已经生效，面板会暂时保留原来的计费归属并重试。请检查 Agent 版本、节点连接和 nftables 状态。旧 Agent 无法提供本次新增的确认信息。

## 连接协议

仅支持 `https://` / `wss://` TLS 加密连接（未填写协议时默认按 TLS 连接）。明文 `http://` / `ws://` 已被禁止，证书验证或连接失败时不会降级。请确保域名证书有效，且反向代理能正常转发 `/system-info` WebSocket 请求。

单次下发的原始配置内容最多 4 MiB。面板和 Agent 对加密封装后的整条命令或回执设置 16 MiB 上限，包含切换期间的新旧计数。若中间代理还限制 WebSocket 消息大小，请确保它能转发该大小的完整消息。
