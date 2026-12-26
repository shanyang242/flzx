# 服务器

本页接口均为管理员使用的 JSON POST。

| 路径 | 请求体与用途 |
|------|--------------|
| `/api/v1/node/list` | `{}`，列出服务器 |
| `/api/v1/node/create` | 新建，见下面字段 |
| `/api/v1/node/update` | `id` 加本次修改的字段，可用 `expected` 检查编辑前的值 |
| `/api/v1/node/install` | `{"id":1,"mode":"all"}` 获取安装命令 |
| `/api/v1/node/agent-status` | `{}` 查询主控固定的目标版本、手动升级命令和各节点的升级能力、进度 |
| `/api/v1/node/agent-update` | `{"id":1,"action":"upgrade","targetVersion":"1.2.3"}` 对一台节点发起升级或回退 |
| `/api/v1/node/delete` | `{"id":1,"uninstall":false}` |
| `/api/v1/node/batch-delete` | `{"ids":[1,2],"uninstall":false}` |
| `/api/v1/node/update-order` | `{"nodes":[{"id":1,"inx":0}]}` |
| `/api/v1/node/dismiss-expiry-reminder` | `{"id":1}`，关闭该服务器的到期提醒 |

## 创建与更新

最小创建示例，名称、地址和端口范围需替换为实际值：

```json
{"name":"入口服务器","serverIp":"203.0.113.10","port":"30000-39999"}
```

`serverIp` 必须为字符串，仅接受合法 IPv4、IPv6（含 `[IPv6]:端口`）或主机名（可选 `:1-65535` 数字端口），不得为布尔/数值或包含 `https://`、空白字符、路径、查询参数及非法端口。它是服务器地址，不是节点连接面板的地址。节点密钥由后端生成，不自行伪造。

可维护 `serverIpV4`、`serverIpV6`、`extraIPs`、`tcpListenAddr`、`udpListenAddr`、`interfaceName`、`remark`、`expiryTime`、`renewalCycle`。续期周期可为 `month`、`quarter`、`year` 或 `<n>m` / `<n>y`。

管理员通过 `/api/v1/node/update` 设置 `blockHttp`、`blockTls`、`blockSocks`。三者为 JSON 布尔值，`true` 表示屏蔽，省略保留原值，传数字、字符串或 `null` 会报错。创建时默认全关，开启须等服务器上线后单独更新。修改为非空策略时会检查在线 Agent 能力。全部关闭可离线保存，留意返回的 `warnings`。更改会重新加载该服务器全部 TCP 转发并可能断开已有连接，UDP 不受影响。

```json
{"id":1,"blockHttp":true,"blockTls":false,"blockSocks":true}
```

`/api/v1/node/list` 返回上述三个配置字段。在线服务器另可返回 `tcpFilter.supported` 和运行期间的 `tcpFilter.stats`。无上报时该对象可缺省。统计包括 `listeners`、`active`、`blockedHttp`、`blockedTls`、`blockedSocks`、`bufferLimited` 和 `overLimit`，单位为入口数、连接数和各类拒绝次数。过滤器重启后清零，计费仍使用原端口计数。

`expiryTime` 接受整数毫秒时间戳或对应的十进制字符串，最大值为 `253402300799999`（UTC 9999-12-31 当天最后一毫秒）。传 `0` 或 `null` 清空日期。省略该字段时，创建节点不设到期时间，更新节点保留原日期。负数、超出范围或格式错误的值会导致本次写入失败。

创建成功不保证返回新 ID；再查列表确认。更新时省略的字段（`name`、`serverIp`、`port`、`tcpListenAddr`、`udpListenAddr`、`interfaceName`、`serverIpV4`、`serverIpV6`、`extraIPs`、`remark`、`expiryTime`、`renewalCycle`）均保留数据库现值；显式传空字符串或 `null` 会清空可选文本字段（`tcpListenAddr`、`udpListenAddr` 显式传空时恢复为 `[::]`），而显式传空的 `name`、`serverIp`、`port` 或类型/格式非法的地址会被拒绝。节点连接状态由 agent 上报，不通过编辑 `status` 假装上线。

并发编辑时只提交改动字段。可选的 `expected` 对象填写从服务器列表读取的原值，字段名和单位与更新参数一致。若原值已变，整次保存返回 `code=-1`，请重新读取并核对差异。更新日期或续期周期时建议同时校验这两项。旧客户端省略 `expected` 时，已传入的字段仍表示明确写入。

```json
{"id":1,"remark":"新备注","expected":{"remark":"旧备注"}}
```

编辑节点时，仅当到期时间或归一化后的续期周期发生变化，才会重置 `expiryReminderDismissed`。改名、修改备注、原样回传日期或把 `year` 改写为 `12m` 都保留已关闭状态。

## 安装命令

先由管理员通过设置的 `ip` 配置面板可达地址。`mode: "all"` 返回 `script`、`docker`、`dockerPrivileged`、`dockerCompose`、`dockerComposePrivileged`。

安装版本由后端选择。默认使用构建时固定的 Agent 发布包。支持独立版本的后端可设置 `FLZX_AGENT_VERSION` 为数字完整版本或 `agent-版本号` 标签。切换到其他发布包必须同时提供对应的 `FLZX_INSTALL_SCRIPT_SHA256`。标签或摘要格式错误时接口返回错误，不生成命令。脚本从该标签下载并核验，Docker 和 Compose 使用去掉 `agent-` 前缀的镜像版本。请求字段和权限保持不变。

单独指定 `mode: "docker"` 或 `"docker-compose"` 时返回命令字符串；`privileged: true` 表示请求特权模式，应符合用户的实际部署要求，不默认开启。

返回的命令含节点密钥，只有用户要求获取或部署时才展示/使用，不写入技能、日志或版本控制。生成命令不等于授权远程执行它。

当前发布支持 Linux AMD64、ARM64。脚本安装使用 systemd 或 OpenRC，并在 `/etc/flzx-agent/bin/` 预装经 SHA256 校验的 `realm`；Docker 镜像同样内置 `realm` 与 `nftables`。节点流量由 `nftables`（`inet flzx_kernel` 表）统计，异常原因通过列表中的 `nftError` 字段展示。

安装命令将面板地址规范为 HTTPS，并校验域名、IPv6 和端口。脚本在停服前用校验过摘要的新版程序检查配置。Docker 显式重装时会解除当前数据卷的卸载标记。

## Agent 在线升级和回退

仅管理员可操作。升级和回退都需要重启被控端，会中断此节点上的连接。先明确操作的节点、目标版本和维护窗口。

1. 调用 `agent-status`。外层 `targetTag` 是主控固定的完整发布标签，`targetVersion` 是不带 `agent-` 前缀的版本号，`manualCommand` 是保留原配置且不含节点密钥的升级命令。若未固定稳定版或安装脚本摘要无效，这三个字段为空，`reason` 说明原因。不要把安装命令当作升级命令。
2. 在 `nodes` 中按 `id` 找到目标。每项返回 `mode`（`script`、`docker` 或 `unknown`）、`supported`、`version`、`phase`、`jobId`、`targetVersion`（该节点任务的目标）、`previousVersion` 和 `message`。仅在线、`mode="script"` 且 `supported=true` 的节点支持在线操作。老节点先在宿主机手动升级一次，Docker 或 Compose 需要更新镜像并重建容器。
3. 升级时，向 `agent-update` 提交 `id`、`action:"upgrade"` 和外层 `targetVersion`。仅支持三段数字稳定版本，目标必须高于当前版本。回退时传 `action:"rollback"`，`targetVersion` 必须等于该节点非空的 `previousVersion`。回退使用本地保留的上一版本。不要提交下载地址、脚本、标签或校验值。
4. 返回 `code=0` 说明节点接收了任务，`data` 是对应节点状态。保存 `jobId` 再查询 `agent-status`。状态包括 `idle`、`downloading`、`verifying`、`restarting`、`checking`、`succeeded`、`failed` 和 `rolled_back`。短暂离线期间可能查不到任务，避免重复下发。仅当任务编号一致、`phase="succeeded"` 且运行版本等于目标版本时判定成功。`rolled_back` 表示新版本未通过验收，已自动恢复原版本。

主控会在切换前后检查转发配置、监听和计量状态。批量操作以相同接口逐台执行，失败、自动恢复或结果不确定时暂停，检查节点后再继续。

## 删除

批量删除每次最多提交 100 个 `ids`，重复项也计入请求上限，同一节点只处理一次。先全局去重再分批，保持各批的 `uninstall` 选择一致。分别检查 `deleted`、`failed`、`uninstalled`、`pending`、`unsupported` 和 `warnings`。请求中断时停止后续操作并复查节点列表。

默认只删除面板记录；`uninstall: true` 还会尝试卸载服务器上的 agent、停止 `realm`、清理 `inet flzx_kernel` 表。隔离版 Agent 写入停用标记，最后由宿主机管理员卸载并删除 `/etc/flzx-agent`。先确认服务器是否被隧道使用，并使用用户指定的删除方式。

删除会在卸载前检查最后一个转发入口和未结算回执。收到拒绝时，先为受影响规则增加可用入口或迁移规则，并等待回执处理完成。

检查卸载结果 `done`、`pending`、`unsupported` 与 `warnings`。节点离线时不能把待处理卸载报告为已经完成。
