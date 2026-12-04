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

## 创建与更新

```json
{"name":"示例转发","tunnelId":1,"remoteAddr":"example.com:443","inPort":30000,"strategy":"fifo"}
```

必需字段：`name`、有效的 `tunnelId`、`remoteAddr`。监听端口 `inPort` 为 `1–65535` 且必须在入口服务器允许范围内；未指定或为 `0` 时后端尝试分配。用户要求固定端口时不能静默改成随机端口。

`remoteAddr` 可用逗号或换行分隔多个目标；IPv6 目标使用 `[IPv6]:port`。普通用户的每个目标都必须解析为允许的公网地址；内网、回环、链路本地等地址会被拒绝。

`inIp` 只允许 IP，不含端口。多入口隧道不能设置转发专属监听 IP；普通用户还受入口服务器允许地址限制。

`strategy` 是多目标选择策略。可选 PROXY Protocol 字段 `proxyProtocolReceive`、`proxyProtocolSend` 应按实际上下游能力填写；不要为普通 TCP 转发自动开启。

规则归属创建时的当前登录用户，没有通过提交 `userId` 为另一用户创建规则的接口。管理员的规则不能假定为普通用户规则。

创建成功有时只返回空成功或 `warnings`，通过列表确认新规则和实际分配端口。更新前读取当前配置，保留未修改字段。套餐限速优先通过用户隧道授权绑定，见 [用户与限速](users-limits.md)。

## 诊断、删除与流量

诊断返回结果不等于所有节点和最终应用始终可用，应报告具体失败步骤。调用诊断时用 `forwardId`，暂停/恢复/删除时用 `id`。

普通删除会处理节点服务。`POST /api/v1/forward/force-delete` 仅在用户明确接受只清除面板记录及潜在残留服务时使用，不能作为普通删除失败的自动替代。

`POST /api/v1/forward/reset-flow` 的请求体为 `{"id":1}`，仅管理员可调用。它是重置计数的写操作，不是查询。

列表的 `inFlow`、`outFlow` 按字节展示；用户配额实际计费还受隧道单/双向模式及倍率影响。批量操作即使 `code: 0` 也可能部分失败，检查成功数、失败数、`failures` 和 `warnings` 后再汇报。
