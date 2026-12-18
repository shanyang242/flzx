# 用户与配额

除自身套餐外，本页管理操作均需管理员，使用 JSON POST。

## 普通用户

| 路径 | 请求体 |
|------|--------|
| `/api/v1/user/list` | `{}` |
| `/api/v1/user/create` | 用户配置，创建的是普通用户 |
| `/api/v1/user/update` | `id` 和用户配置 |
| `/api/v1/user/delete` | `{"id":2}`，仅可删除普通用户 |
| `/api/v1/user/reset` | `{"id":1}`，重置该用户流量 |
| `/api/v1/user/package` | `{}`，当前用户自身套餐，普通用户可读 |

删除用户时，账号、授权、转发及相关计量记录在同一事务内删除。若返回 `code=0` 且 `data.warnings` 包含提示，账号已经删除，部分节点仍待清理。向用户转达警告，面板会自动重试节点清理，无需再次调用删除接口。

创建示例，账号密码和配额由用户要求决定：

```json
{"user":"example-user","pwd":"用户提供的密码","status":1,"expTime":0,"flow":100,"flowMiB":102400,"flowResetTime":1,"num":10,"tunnelIds":[1]}
```

`user` 去除首尾空白后须为 1 至 100 个 Unicode 字符。用户管理使用 `user`，登录使用 `username`。`tunnelIds` 会替换整个隧道授权集合。只修改配额时不要顺带发送一个不完整的授权列表。

新设或修改的 `pwd` 至少包含 6 个 Unicode 字符，UTF-8 编码不超过 72 字节，不能全是空白字符。密码中的首尾空格会保留。更新时省略 `pwd` 或传空字符串表示不改密码。

配额含义：

- `flow` 为 GiB，正数 `flowMiB` 为 MiB 且优先；二者都为 `0` 表示不限制流量。
- `expTime` 为到期毫秒时间戳，`0` 表示不过期。
- `num` 为规则数上限，`0` 表示不限制。
- `flowResetTime` 为每月重置日 `0–28`，`0` 表示不自动重置。
- `status` 为 `1` 启用、`0` 禁用。禁用、到期或超额会影响转发，不能以恢复单条转发绕过配额。

更新用户需保留完整的配额、到期和规则数配置，不能把省略字段造成的 `0` 当作维持原值。

通过 `/api/v1/user/update` 或 `/api/v1/tunnel/user/update` 将已到期的 `expTime` 改为未来时间或 `0` 时，面板会重新检查因到期暂停的规则。账号续期检查该用户的规则，授权续期只检查对应隧道。账号、授权、隧道状态和流量配额都满足条件时才恢复，手动暂停的规则保持暂停。节点离线或下发失败时会重试，更新成功后仍需通过 `/api/v1/forward/list` 核对实际同步状态。

通过 `/api/v1/user/update` 的 `tunnelIds` 移除授权后，原规则保留并停用，原监听进入清理队列。恢复规则前要先重新授权。独立调用 `/api/v1/tunnel/user/remove` 会同时删除对应规则。两种方式都会在节点重连时重试未完成的清理。

## 隧道独立授权

| 路径 | 请求体 |
|------|--------|
| `/api/v1/tunnel/user/list` | `{"userId":1}` |
| `/api/v1/tunnel/user/assign` | `userId`、`tunnelId` 及下方配置 |
| `/api/v1/tunnel/user/update` | 授权记录的 `id` 及下方配置 |
| `/api/v1/tunnel/user/remove` | `{"id":授权记录ID}` |
| `/api/v1/tunnel/user/tunnel` | `{}`，当前用户可用线路 |

授权配置为 `flow`、`flowMiB`、`num`、`expTime`、`flowResetTime`、`status`。注意授权记录的 `id` 与 `tunnelId` 不同，更新前先查询 `/list`。

设置 100 GiB、10 条规则、每月 1 日重置的示例：

```json
{"userId":1,"tunnelId":2,"flow":100,"flowMiB":102400,"num":10,"expTime":0,"flowResetTime":1,"status":1}
```

用户全局和隧道独立配额同时生效；其中任何一层停用、到期或超额都可能阻止转发。更新时保留未修改的配额字段。限速功能及 `/api/v1/speed-limit/*` 接口已移除。
