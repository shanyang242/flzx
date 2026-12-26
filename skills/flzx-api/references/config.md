# 面板设置

管理设置需要管理员，接口为 JSON POST；公开配置只暴露允许匿名读取的项目。

| 路径 | 请求体与返回 |
|------|--------------|
| `/api/v1/config/list` | `{}`，仅返回当前允许的配置项，排除签名密钥与已下线配置 |
| `/api/v1/config/get` | `{"name":"app_name"}`，按当前权限读取一项 |
| `/api/v1/public/config/get` | `{"name":"app_name"}`，只能读取公开键 |
| `/api/v1/config/update` | 字符串到字符串的映射，只发送本次要修改的键 |
| `/api/v1/config/update-single` | `{"name":"app_name","value":"FLZX"}` |
| `/api/v1/flow/statistics` | `{}`，管理员的流量统计 |

更新示例：

```json
{"app_name":"FLZX","ip":"https://panel.example.com"}
```

常用键：

- `ip`：节点实际连接的面板地址，仅支持 HTTPS/WSS 加密连接（未写协议时默认补全 `https://`），禁止填写明文 `http://` 或 `ws://`。
- `app_name`、`app_logo`、`app_favicon`：站点品牌。图片上传有类型与大小校验，不能直接当作文件路径写入。
- `app_bg_image`、`app_bg_image_light`、`app_bg_image_dark`：背景配置。
- `captcha_enabled`、`cloudflare_site_key`、`cloudflare_secret_key`：验证码设置。只在用户要求改变认证方式时修改，不能为了自动登录擅自停用。

配置值均为字符串，例如开关使用 `"true"` / `"false"`。先查询现值再修改指定键，不用整个配置快照覆盖。普通用户仅允许通过 `/api/v1/config/get` 读取显式白名单内的公开界面项与 `forward_compact_mode`；面板地址、分组偏好和敏感键仅限管理员；尊重接口拒绝结果，不导出密钥或完整敏感配置。

写入未注册的配置键会被拒绝。批量更新只有在全部键和值通过校验后才会提交。

## Telegram 登录通知、运维通知和每日流量报告

仅限管理员网页会话，以下接口均使用 JSON POST。渠道独立于常规配置，密钥不会通过查询接口返回。请管理员在面板直接填写密钥，不在对话或脚本里索取。

| 路径 | 用途 |
|---|---|
| `/api/v1/notification/telegram/get` | 传 `{}`，返回配置和 `configured`（已存密钥）、`lastTestAt`（毫秒）、`lastTestResult` |
| `/api/v1/notification/telegram/save` | 完整提交 `revision`、`enabled`、`chatId`（字符串）、`topicId`（正整数或 0）、`success`、`failure`、`threshold`（1–30）、`windowMinutes`（1–60）、`cooldownMinutes`（1–1440）。`token` 省略或空值保留，替换时填写新值。清除用 `clearToken: true` 并关闭渠道 |
| `/api/v1/notification/telegram/test` | 提交当前 `revision`，向已保存渠道发送一条模拟消息 |
| `/api/v1/notification/telegram/test-report` | 提交当前 `revision`，立即向已保存渠道推送实际全站用量和所选排行，可能包含用户名、隧道名和规则名。先保存日报时区。手动测试不占用自动推送次数 |

`get` 返回 `alerts`，`save` 可一并提交完整对象。省略整个对象保留已有设置，提交对象时请带齐五个布尔值。各项默认关闭，需要渠道 `enabled` 为真才推送。

| `alerts` 字段 | 触发条件 |
| --- | --- |
| `nodeOffline` | 曾经连接的服务器持续离线满 2 分钟 |
| `nodeRecovery` | 离线满 2 分钟后恢复，可独立于离线提醒开启 |
| `trafficAbnormal` | 在线服务器持续出现计量异常满 5 分钟 |
| `realmFailure` | 应运行的 Realm 自动重试后仍连续上报运行失败 |
| `quotaExhausted` | 用户总配额或隧道配额耗尽，主控新触发转发暂停 |

`get` 返回 `dailyReport`，`save` 可一并提交完整对象。整个字段省略时保留现有日报设置。

```json
{
  "dailyReport": {
    "enabled": false,
    "time": "08:00",
    "timeZone": "Asia/Shanghai",
    "users": true,
    "tunnels": true,
    "forwards": true,
    "limit": 5
  }
}
```

- `time` 用 24 小时制 `HH:mm`。`timeZone` 为 IANA 时区名，未配置时为空，前端首次填写浏览器时区。自动推送需要渠道和日报的 `enabled` 都为真。
- `users` 控制昨日计费流量排行。`tunnels`、`forwards` 控制当前规则累计原始字节数的两项排行，隧道按规则归属汇总。`limit` 为 5、10、20 或 0（全部），各榜排除零流量。只有管理员时省略用户排行和规则所属用户名。
- 两个测试接口仅在管理员明确请求相应测试时调用，共享 10 秒冷却。保存或测试遇到 409 先重新读取渠道，避免覆盖其他页面的修改。登录通知只针对管理员登录事件，日报统计所有用户。
