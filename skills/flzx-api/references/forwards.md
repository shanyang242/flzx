# 转发

管理员可查看和管理转发；普通用户仅能操作自己的规则及已授权隧道。所有本页接口使用 JSON POST。

| 路径 | 请求体 |
|------|--------|
| `/api/v1/forward/list` | `{}`，普通用户只返回自己的规则 |
| `/api/v1/forward/create` | 见下方配置 |
| `/api/v1/forward/update` | `id` 和需要保留的业务配置 |
| `/api/v1/forward/pause` | `{"id":1}` |
| `/api/v1/forward/resume` | `{"id":1}` |
| `/api/v1/forward/delete` | `{"id":1}` |
| `/api/v1/forward/diagnose` | `{"forwardId":1}` |
| `/api/v1/forward/update-order` | `{"forwards":[{"id":1,"inx":0}]}` |
| `/api/v1/forward/batch-delete` | `{"ids":[1,2]}` |
| `/api/v1/forward/batch-pause` | `{"ids":[1,2]}` |
| `/api/v1/forward/batch-resume` | `{"ids":[1,2]}` |
| `/api/v1/forward/batch-redeploy` | `{"ids":[1,2]}` |
| `/api/v1/forward/batch-change-tunnel` | `{"forwardIds":[1,2],"targetTunnelId":3}` |

批量接口的 `ids` 和 `forwardIds` 每次最多 100 项，按原数组长度检查后去重。先对全部 ID 去重再分批顺序提交。逐批合计成功、待同步、失败数并保留失败明细。响应不确定时停止后续批次并查询当前状态，避免重复写入。

## 创建与更新

```json
{"name":"示例转发","tunnelId":1,"remoteAddr":"example.com:443","inPort":30000,"strategy":"round"}
```

创建需要 `name`、有效的 `tunnelId` 和 `remoteAddr`。监听端口 `inPort` 取值为 `1–65535`，须落在所有入口服务器的共同允许区间内。创建时留空或传 `0` 可自动选口。没有共同的可用端口时返回错误。负数、小数及无法解析的端口均被拒绝。固定端口和自动选口都要避开同一入口服务器已被其他转发占用的端口。

编辑同一隧道上的规则时，留空、传 `0` 或省略 `inPort` 会保留每个入口的端口。列表中的 `inPort` 只代表第一个入口。只有希望所有入口统一使用某个端口时，才在更新时显式提交该端口。切换隧道时，显式传 `inPort: null` 或 `0` 会在目标隧道自动分配可用端口；省略 `inPort` 仍校验并沿用原端口；显式指定具体端口则严格校验目标隧道范围和占用。

`remoteAddr` 可用逗号或换行分隔多个目标；IPv6 目标使用 `[IPv6]:port`。普通用户的每个目标都必须解析为允许的公网地址；内网、回环、链路本地等地址会被拒绝。

显式目标顺序保留，同一域名的多个解析结果按稳定顺序下发。普通用户的运行中规则遇到临时 DNS 故障时，已校验的公网地址最多可沿用至上次解析成功后 1 分钟。新建、编辑、恢复仍需当前解析成功。域名不存在或返回不允许的地址时不会回退到旧地址。

`inIp` 只允许 IP，不含端口。多入口隧道不能设置转发专属监听 IP；普通用户还受入口服务器允许地址限制。

`strategy` 是多目标负载均衡策略，支持 `round`（轮询，默认）和 `hash`（IP 哈希）。可选 PROXY Protocol 字段 `proxyProtocolReceive`、`proxyProtocolSend` 应按实际上下游能力填写；不要为普通 TCP 转发自动开启。

规则归属创建时的当前登录用户，没有通过提交 `userId` 为另一用户创建规则的接口。管理员的规则不能假定为普通用户规则。

管理员代为迁移时，按规则所属用户检查目标隧道授权、到期时间、流量及规则名额。批量切换与重新下发分别返回已确认的 `successCount`、待同步的 `pendingCount` 和失败的 `failCount`。没有待同步项时可省略 `pendingCount`。旧监听清理失败会进入重试队列。

创建成功有时只返回空成功或 `warnings`，通过列表确认新规则和实际分配端口。更新前读取当前配置，保留未修改字段。用户配额与隧道授权见 [用户与配额](users-limits.md)。

列表中的 `inIp` 展示入口地址及端口，`listenIp` 表示单入口配置的监听 IP，默认监听或多入口时为空字符串。创建或更新期间，列表可能临时返回 `savePending: true`。连接中断后，应等该标记消失，再核对名称、隧道、目标、指定的端口及监听 IP、策略和 PROXY Protocol 配置。仅凭 `updatedTime` 变化无法确认保存成功。

重新下发启用的规则时检查所属账号和授权的状态、到期时间及剩余流量。迁移需由新版 Agent 明确确认旧计数快照。确认前原计费归属会保留，查看 `warnings` 并等待重试。每批成功、待同步和失败数之和应等于该批去重后的请求项数。

## 诊断、删除与流量

诊断返回结果不等于所有节点和最终应用始终可用，应报告具体失败步骤。调用诊断时用 `forwardId`，暂停/恢复/删除时用 `id`。

普通删除会处理节点服务。`POST /api/v1/forward/force-delete` 仅在用户明确接受只清除面板记录及潜在残留服务时使用，不能作为普通删除失败的自动替代。

`POST /api/v1/forward/reset-flow` 的请求体为 `{"id":1}`，仅管理员可调用。它是重置计数的写操作，不是查询。

列表的 `inFlow`、`outFlow` 是按隧道模式和倍率计算的计费字节。`rawInFlow`、`rawOutFlow` 为实际统计的原始字节。重置规则流量会清零两组计数。批量操作即使 `code: 0` 也可能有未完成项，请检查三项计数、`failures` 和 `warnings`。
