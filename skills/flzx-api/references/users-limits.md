# 用户、配额与限速

除自身套餐外，本页管理操作均需管理员，使用 JSON POST。

## 普通用户

| 路径 | 请求体 |
|------|--------|
| `/api/v1/user/list` | `{}` |
| `/api/v1/user/create` | 用户配置，创建的是普通用户 |
| `/api/v1/user/update` | `id` 和用户配置 |
| `/api/v1/user/delete` | `{"id":1}` |
| `/api/v1/user/reset` | `{"id":1}`，重置该用户流量 |
| `/api/v1/user/package` | `{}`，当前用户自身套餐，普通用户可读 |

创建示例，账号密码和配额由用户要求决定：

```json
{"user":"example-user","pwd":"用户提供的密码","status":1,"expTime":0,"flow":100,"flowMiB":102400,"flowResetTime":1,"num":10,"tunnelIds":[1]}
```

`pwd` 至少 6 位；更新时留空表示不改密码。`user` 是用户名字段，不是登录接口使用的 `username`。`tunnelIds` 是替换整个隧道授权集合；只修改配额时不要顺带发送一个不完整的授权列表。

配额含义：

- `flow` 为 GiB，正数 `flowMiB` 为 MiB 且优先；二者都为 `0` 表示不限制流量。
- `expTime` 为到期毫秒时间戳，`0` 表示不过期。
- `num` 为规则数上限，`0` 表示不限制。
- `flowResetTime` 为每月重置日 `0–28`，`0` 表示不自动重置。
- `status` 为 `1` 启用、`0` 禁用。禁用、到期或超额会影响转发，不能以恢复单条转发绕过配额。

更新用户需保留完整的配额、到期和规则数配置，不能把省略字段造成的 `0` 当作维持原值。

通过 `/api/v1/user/update` 的 `tunnelIds` 移除授权后，原规则保留并停用，原监听进入清理队列。恢复规则前要先重新授权。独立调用 `/api/v1/tunnel/user/remove` 会同时删除对应规则。两种方式都会在节点重连时重试未完成的清理。

## 隧道独立授权

| 路径 | 请求体 |
|------|--------|
| `/api/v1/tunnel/user/list` | `{"userId":1}` |
| `/api/v1/tunnel/user/assign` | `userId`、`tunnelId` 及下方配置 |
| `/api/v1/tunnel/user/update` | 授权记录的 `id` 及下方配置 |
| `/api/v1/tunnel/user/remove` | `{"id":授权记录ID}` |
| `/api/v1/tunnel/user/tunnel` | `{}`，当前用户可用线路 |

授权配置为 `flow`、`flowMiB`、`num`、`expTime`、`flowResetTime`、`status`、`speedId`。注意授权记录的 `id` 与 `tunnelId` 不同，更新前先查询 `/list`。

设置 100 GiB、10 条规则、每月 1 日重置并绑定限速规则的示例：

```json
{"userId":1,"tunnelId":2,"flow":100,"flowMiB":102400,"num":10,"expTime":0,"flowResetTime":1,"status":1,"speedId":3}
```

用户全局和隧道独立配额同时生效；其中任何一层停用、到期或超额都可能阻止转发。更新时保留未修改的限速和配额，`speedId: 0` 用于明确取消限速绑定。

## 限速规则

- `/api/v1/speed-limit/list`：`{}`。
- `/api/v1/speed-limit/create`：`{"name":"100M","speed":100,"status":1}`。
- `/api/v1/speed-limit/update`：`id`、`name`、`speed`、`status`。
- `/api/v1/speed-limit/delete`：`{"id":1}`；使用中的规则会被拒绝删除，先按用户意图解除绑定。
- `/api/v1/speed-limit/tunnels`：`{}`，查询可分配的启用隧道。

`speed` 是整数 Mbps，范围 `1–1000000`，不是 MB/s 或字节/秒。创建规则后通过用户隧道授权的 `speedId` 绑定；先核对线路是否使用支持限速的 GOST 引擎。下发警告不等于节点配置已完成同步。
