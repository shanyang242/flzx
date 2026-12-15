# 隧道

普通用户只调用 `POST /api/v1/tunnel/user/tunnel` 查询已授权线路。以下隧道管理接口需要管理员。

| 路径 | 请求体 |
|------|--------|
| `/api/v1/tunnel/list` | `{}` |
| `/api/v1/tunnel/get` | `{"id":1}` |
| `/api/v1/tunnel/create` | 完整线路配置 |
| `/api/v1/tunnel/update` | `id` 加完整线路配置 |
| `/api/v1/tunnel/diagnose` | `{"tunnelId":1}` |
| `/api/v1/tunnel/batch-redeploy` | `{"ids":[1,2]}` |
| `/api/v1/tunnel/update-order` | `{"tunnels":[{"id":1,"inx":0}]}` |
| `/api/v1/tunnel/delete-preview` | `{"id":1}`，查询关联转发 |
| `/api/v1/tunnel/delete` | `{"id":1}`，按普通删除流程处理 |
| `/api/v1/tunnel/delete-with-forwards` | `{"id":1,"action":"replace","targetTunnelId":2}`，或明确授权的 `action: "delete_forwards"` |
| `/api/v1/tunnel/batch-delete-preview` | `{"ids":[1,2]}` |
| `/api/v1/tunnel/batch-delete-with-forwards` | `ids`、`action` 和替换时的 `targetTunnelId` |

可用线路和 `/api/v1/user/package` 的 `tunnels` 列表返回 `portRanges`，即所有入口服务器允许端口的交集。每段为包含两端的 `{"min":30000,"max":30010}`，单个端口的两端相等。空数组表示没有共同端口。非空时保留兼容字段 `portRangeMin` 和 `portRangeMax`，其中可能夹有不可用的端口。实际空闲情况以保存时校验为准。

## 线路结构

- `type: 1`：端口转发，至少一个入口服务器。
- `type: 2`：隧道转发，至少一个入口和出口；可在 `chainNodes` 配置中间跳。
- `engine` 默认为 `gost`；`realm` 只用于受支持的端口转发。不要把 realm 用于 `type: 2` 或限速功能。
- `inNodeId`、`outNodeId` 都是节点对象数组，不是单个数字。`chainNodes` 是“每一跳的节点数组”组成的数组。
- 节点对象支持 `nodeId`、`protocol`、`strategy`、`connectIp`；出口和中间节点的服务端口由后端分配并校验。
- 创建/重部署前检查所需节点是否在线，所选节点的端口范围是否可用。修改线路可能重下发关联转发。

端口转发示例：

```json
{"name":"入口端口转发","type":1,"engine":"gost","flow":1,"trafficRatio":1,"inNodeId":[{"nodeId":1,"protocol":"tls","strategy":"round"}]}
```

两端隧道示例：

```json
{"name":"入口到出口","type":2,"engine":"gost","flow":1,"trafficRatio":1,"inNodeId":[{"nodeId":1,"protocol":"tls","strategy":"round"}],"outNodeId":[{"nodeId":2,"protocol":"tls","strategy":"round"}],"chainNodes":[]}
```

更新时先 `/get`，保留未变更的入口、出口、中间跳、引擎、状态、IP 偏好和计费配置。不要只发送 `id` 和名称。

## 计费与删除

这里的 `flow` 为计费模式，`1` 单向、`2` 双向；`trafficRatio` 在 `0–100`，默认 `1`，`0` 表示不计费。与用户配额中以 GiB 为单位的 `flow` 分开处理。

删除隧道时，面板会记录关联转发的节点和原服务标识。节点离线或清理失败时，上线和定时任务会重试。删除请求成功后，离线节点可能仍在等待清理。

使用 `replace` 时，目标授权和名额按每条规则的所属用户核对。迁移失败时保留源隧道，返回失败明细。成功迁移后，清理失败的旧监听也会进入重试队列。

删除前调用预览。用户要求保留规则时用 `replace` 并确认目标线路的权限、端口和配置兼容；用户明确要求连规则一起删除时才用 `delete_forwards`。预览结果有未明确处置的关联转发时，先明确处理方式。
