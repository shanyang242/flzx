# 隧道

普通用户只调用 `POST /api/v1/tunnel/user/tunnel` 查询已授权线路。以下隧道管理接口需要管理员。

| 路径 | 请求体 |
|------|--------|
| `/api/v1/tunnel/list` | `{}` |
| `/api/v1/tunnel/get` | `{"id":1}` |
| `/api/v1/tunnel/create` | 完整线路配置 |
| `/api/v1/tunnel/update` | `id` 加完整线路配置 |
| `/api/v1/tunnel/diagnose` | `{"tunnelId":1}` |
| `/api/v1/tunnel/batch-redeploy` | `{"ids":[1,2]}`，结果分为 `successCount`、`pendingCount`（缺省 0）、`failCount`，离线入口见 `warnings` |
| `/api/v1/tunnel/update-order` | `{"tunnels":[{"id":1,"inx":0}]}` |
| `/api/v1/tunnel/delete-preview` | `{"id":1}`，查询关联转发 |
| `/api/v1/tunnel/delete` | `{"id":1}`，按普通删除流程处理 |
| `/api/v1/tunnel/delete-with-forwards` | `{"id":1,"action":"replace","targetTunnelId":2}`，或明确授权的 `action: "delete_forwards"` |
| `/api/v1/tunnel/batch-delete-preview` | `{"ids":[1,2]}` |
| `/api/v1/tunnel/batch-delete-with-forwards` | `ids`、`action` 和替换时的 `targetTunnelId` |

可用线路和 `/api/v1/user/package` 的 `tunnels` 列表返回 `portRanges`，即所有入口服务器允许端口的交集。每段为包含两端的 `{"min":30000,"max":30010}`，单个端口的两端相等。空数组表示没有共同端口。非空时保留兼容字段 `portRangeMin` 和 `portRangeMax`，其中可能夹有不可用的端口。实际空闲情况以保存时校验为准。

## 线路结构

- 仅支持单跳端口转发（`type: 1`），由节点侧 `realm` 内核承载，至少配置一个入口服务器。`type: 2`（多跳加密隧道）已移除，提交会被拒绝。
- `inNodeId` 是入口节点对象数组，不是单个数字；每个节点对象传入 `nodeId`（可选 `strategy`，默认 `"round"`）。
- 创建/重部署前检查所需节点是否在线，所选节点的端口范围是否可用。修改入口节点可能重下发关联转发并清理移除节点上的旧配置。

端口转发示例：

```json
{"name":"入口端口转发","type":1,"flow":1,"trafficRatio":1,"inNodeId":[{"nodeId":1}]}
```

更新时先 `/get`，保留未变更的入口节点、状态、IP 偏好和计费配置。不要只发送 `id` 和名称。

## 计费与删除

这里的 `flow` 为计费模式，`1` 单向、`2` 双向；`trafficRatio` 在 `0–100`，默认 `1`，`0` 表示不计费。与用户配额中以 GiB 为单位的 `flow` 分开处理。

删除隧道时，面板会记录关联转发的节点和原服务标识。节点离线或清理失败时，上线和定时任务会重试。删除请求成功后，离线节点可能仍在等待清理。

使用 `replace` 时，目标授权和名额按每条规则的所属用户核对。迁移失败时保留源隧道，返回失败明细。成功迁移后，清理失败的旧监听也会进入重试队列。

删除前调用预览。用户要求保留规则时用 `replace` 并确认目标线路的权限、端口和配置兼容；用户明确要求连规则一起删除时才用 `delete_forwards`。预览结果有未明确处置的关联转发时，先明确处理方式。
