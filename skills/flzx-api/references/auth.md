# 认证与错误处理

## 浏览器来源

默认允许同源请求。跨域部署时在后端 `FLZX_ALLOWED_ORIGINS` 列出额外的 HTTPS 页面来源，按协议、主机和端口匹配。HTTP 预检和实际请求均校验 `Origin`，未获准时返回 HTTP 403，JSON 的 `code` 为 `403`。WebSocket 在升级时使用相同规则。节点继续使用独立密钥。

## 用户认证

新版只为网页创建会话。旧版脚本在 `Authorization` 中使用的原始 JWT 已停用。受保护接口仅收到 JWT 时返回业务码 `401`，混用网页标识与该请求头会返回 HTTP 403。管理员 WebSocket 在升级前核对来源、会话和权限，拒绝 JWT 请求头和旧版首帧认证。切勿复制用户的会话凭据或代收验证器密钥。

## 网页登录

先 `POST /api/v1/captcha/check`，请求体 `{}`。`data` 为 `0` 表示未启用验证码，为 `1` 表示已启用。启用时用户在网页完成验证。

`POST /api/v1/user/login`：

```json
{"username":"用户提供的账号","password":"用户提供的密码","captchaId":"仅在需要时填写"}
```

如果 `data.requireTotp` 为 `true`，当前只通过了密码校验。使用刚收到的 `challenge` 和用户本次提供的 6 位动态码或未使用的恢复码，在 180 秒内提交 `POST /api/v1/user/login/totp`，请求体为 `{"challenge":"本次验证标识","code":"本次验证码"}`。每次请求最多尝试 5 次。失效返回 `410`，请重新开始登录。需要验证码时等待用户输入，勿收集设置密钥、复制二维码或留存验证码。不要将第一步的成功响应当作已登录。

登录和第二步验证均要求页面来源和网页请求标识。完成后 `data` 包含 `userId`、`name`、`role_id`、`expiresAt`、`requirePasswordChange`，不返回用户令牌。`requirePasswordChange` 为真时先在网页修改账号和密码，然后重新登录。

`POST /api/v1/user/updatePassword` 要求全部填写：

```json
{"newUsername":"新用户名","currentPassword":"当前密码","newPassword":"新密码","confirmPassword":"同一新密码"}
```

新用户名去除首尾空白后须为 1 至 100 个 Unicode 字符。超过此长度的旧用户名在 4096 个 UTF-8 字节以内可登录，但必须先修改账号密码。更长的用户名需要管理员协助。

`newPassword` 至少包含 6 个 Unicode 字符，UTF-8 编码不超过 72 字节，不能全是空白字符。原样提交密码，包括首尾空格。密码变更后重新登录，不继续沿用旧会话。

会话绑定登录时校验的凭据版本。改密后重新登录，旧会话在 HTTP 和管理端 WebSocket 校验时失效。改密期间若另一请求先修改了凭据，可能返回业务码 `401` 或 `409`，不要自动重放改密请求。

## 网页会话与个人设置

- Web 端发送 `X-FLZX-Browser: 1`、浏览器生成的允许来源和 Cookie，使用 POST 请求。网页登录完成后只返回账号摘要及到期时间，服务端设置 `__Host-flzx` Cookie。会话最长 24 小时，管理员连续 30 分钟无交互即失效。网页 WebSocket 使用 `/system-info?type=0&session=1`。
- 以下路径均在 `/api/v1/` 下，仅接受本人网页会话。强制改密期间仅开放会话摘要、活动、退出和改密。所有时间戳均为毫秒，`expiresIn` 为秒。

| 路径 | 请求及用途 |
|---|---|
| `session/current`、`session/list` | `{}` 获取身份及设备。设备标识不能用来登录 |
| `session/activity` | `{}` 仅用户交互时更新活动时间 |
| `session/logout`、`session/logout-all` | `{}` 退出本机或全部网页设备 |
| `session/revoke` | `{"deviceId":"列表中的设备标识"}`，仅限自己的设备 |
| `totp/status` | `{}` 查询是否启用 |
| `totp/begin` | `password` 必填，换机时还需 `code`。返回 5 分钟有效的 `challenge` 和供前端本地绘制二维码的 `uri` |
| `totp/cancel` | `challenge`，作废本次绑定 |
| `totp/confirm` | `challenge` 和新验证器的 `code`，成功后仅此一次返回 `recoveryCodes` |
| `totp/disable` | `password` 和原动态码或恢复码 `code` |

绑定、换机或关闭验证器会轮换本机 Cookie 并撤销其他设备的会话。Agent 的独立鉴权不变。

## 登录 IP 统计

管理员使用网页会话提交 `POST /api/v1/login/stats`。请求体 `{}` 默认最近 24 小时。可选 `from` 和 `to` 为 Unix 毫秒，最多 30 天，`ip` 为精确的 IPv4 或 IPv6，`result` 可选 success、failure、limited、captcha、expired、system，`page` 从 1 开始，每页 100 个 IP。返回 `from`、`to`、`hasMore` 和 `rows`，每行有 `ip`、以上六类次数、`lastAt` 毫秒时间。筛选结果后只汇总匹配的事件。登录成功以网页会话落库为准，等待 TOTP 不计数。

## 权限

- 管理员：登录返回 `role_id: 0`。
- 普通用户：可读 `/api/v1/user/package`、`/api/v1/tunnel/user/tunnel`，可管理自己的转发及修改自己的账号密码。
- 服务器、隧道、用户、全局流量统计和设置管理需要管理员。资源不存在和权限不足不通过猜测其他 ID 反复尝试解决。

## 返回值与重试

响应形如 `{"code":0,"msg":"操作成功","ts":毫秒时间戳,"data":...}`；`data` 可以省略。

| code | 处理 |
|------|------|
| `0` | 检查结果、警告和批量失败明细 |
| `401` | 会话无效、过期、账号停用或密码已变更，请在网页重新登录 |
| `403` | 权限不足、尚未完成首次强制改密或配置访问被拒绝；停止该操作 |
| `429` | 登录并发或近 5 分钟内的失败次数达到限制，停止并发尝试，稍后再试 |
| `-1` | 参数或业务校验失败；按 `msg` 修正实际问题 |
| `-2` | 后端错误；报告信息并核对已提交的写入结果 |

读取通常设置 30 秒超时；下发节点、迁移和诊断可按需要提高至 120–300 秒。遇到网络超时先查询结果，不自动重放写请求。
