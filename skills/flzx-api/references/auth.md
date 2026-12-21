# 认证与错误处理

## 浏览器来源

默认允许同源请求。跨域部署时在后端 `FLZX_ALLOWED_ORIGINS` 列出额外的 HTTPS 页面来源，按协议、主机和端口匹配。HTTP 预检和实际请求均校验 `Origin`，未获准时返回 HTTP 403，JSON 的 `code` 为 `403`。WebSocket 在升级时使用相同规则。命令行客户端和 Agent 无需补发 `Origin`，仍需按接口提供凭据。

HTTP 继续使用原始 JWT 作为 `Authorization` 值。改密后，旧令牌访问受保护接口返回业务码 `401`。管理员 WebSocket 使用旧令牌在请求头鉴权时握手返回 HTTP 403，在首帧鉴权时以 `4401` 关闭。已有连接在下次心跳复核时断开，周期为 15 秒。

## 登录

连接参数由调用方提供：`FLZX_BASE_URL`、`FLZX_TOKEN`，或 `FLZX_USERNAME` / `FLZX_PASSWORD`。这些是技能的输入约定，不是后端容器要求的环境变量。

先 `POST /api/v1/captcha/check`，请求体 `{}`。`data` 为 `0` 表示未启用验证码，为 `1` 表示已启用。启用时使用用户提供的有效 `captchaId` 或现有会话；不尝试绕过验证。

`POST /api/v1/user/login`：

```json
{"username":"用户提供的账号","password":"用户提供的密码","captchaId":"仅在需要时填写"}
```

如果 `data.requireTotp` 为 `true`，当前只通过了密码校验。使用刚收到的 `challenge` 和用户本次提供的 6 位动态码或未使用的恢复码，在 180 秒内提交 `POST /api/v1/user/login/totp`，请求体为 `{"challenge":"本次验证标识","code":"本次验证码"}`。每次请求最多尝试 5 次。失效返回 `410`，请重新开始登录。需要验证码时等待用户输入，勿收集设置密钥、复制二维码或留存验证码。不要将第一步的成功响应当作已登录。

脚本登录完成后的 `data` 包含 `token`、`name`、`role_id`、`requirePasswordChange`。不要输出 `token`。如果 `requirePasswordChange` 为 `true`，后端会拦截除 `/api/v1/user/updatePassword` 之外的所有受保护接口（返回 `code: 403`），需先由用户提供新的非默认用户名与密码完成修改并重新登录。

`POST /api/v1/user/updatePassword` 要求全部填写：

```json
{"newUsername":"新用户名","currentPassword":"当前密码","newPassword":"新密码","confirmPassword":"同一新密码"}
```

新用户名去除首尾空白后须为 1 至 100 个 Unicode 字符。超过此长度的旧用户名在 4096 个 UTF-8 字节以内可登录，但必须先修改账号密码。更长的用户名需要管理员协助。

`newPassword` 至少包含 6 个 Unicode 字符，UTF-8 编码不超过 72 字节，不能全是空白字符。原样提交密码，包括首尾空格。密码变更后重新登录，不继续沿用旧会话。

新签发的令牌绑定登录时校验的凭据版本。改密后重新登录，旧令牌在 HTTP 和管理端 WebSocket 校验时失效。改密期间若另一请求先修改了凭据，可能返回业务码 `401` 或 `409`，不要自动重放改密请求。

## 网页会话与个人设置

- 脚本沿用原始 JWT，请勿添加网页专用请求头、Origin 或 Sec-Fetch-Site。升级后旧版 JWT 失效，新脚本令牌有效期为 7 天。登录保护适用于两种方式。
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

绑定、换机或关闭验证器会轮换本机 Cookie 并撤销其他设备和旧 JWT。Agent 的独立鉴权不变。

## 权限

- 管理员：登录返回 `role_id: 0`。
- 普通用户：可读 `/api/v1/user/package`、`/api/v1/tunnel/user/tunnel`，可管理自己的转发及修改自己的账号密码。
- 服务器、隧道、用户、全局流量统计和设置管理需要管理员。资源不存在和权限不足不通过猜测其他 ID 反复尝试解决。

## 返回值与重试

响应形如 `{"code":0,"msg":"操作成功","ts":毫秒时间戳,"data":...}`；`data` 可以省略。

| code | 处理 |
|------|------|
| `0` | 检查结果、警告和批量失败明细 |
| `401` | 会话无效、过期、账号停用或密码已变更；有凭据时重新登录一次 |
| `403` | 权限不足、尚未完成首次强制改密或配置访问被拒绝；停止该操作 |
| `429` | 登录并发或近 5 分钟内的失败次数达到限制，停止并发尝试，稍后再试 |
| `-1` | 参数或业务校验失败；按 `msg` 修正实际问题 |
| `-2` | 后端错误；报告信息并核对已提交的写入结果 |

读取通常设置 30 秒超时；下发节点、迁移和诊断可按需要提高至 120–300 秒。遇到网络超时先查询结果，不自动重放写请求。

## Node.js 请求示例

以下示例只查询转发；凭据通过环境提供，JSON 交给序列化器处理，不拼接进 JSON 或打印认证响应。

```javascript
const base = process.env.FLZX_BASE_URL?.replace(/\/+$/, "");
if (!base) throw new Error("请提供 FLZX_BASE_URL");
let token = process.env.FLZX_TOKEN || "";

async function post(path, body, authenticated = true) {
  const response = await fetch(base + path, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      ...(authenticated ? { Authorization: token } : {}),
    },
    body: JSON.stringify(body),
    redirect: "error",
    signal: AbortSignal.timeout(30000),
  });
  if (!response.ok) throw new Error(`HTTP ${response.status}`);
  const result = await response.json();
  if (result.code !== 0) throw new Error(result.msg || `code=${result.code}`);
  return result.data;
}

if (!token) {
  if (!process.env.FLZX_USERNAME || !process.env.FLZX_PASSWORD)
    throw new Error("请提供 FLZX_TOKEN 或账号密码");
  if ((await post("/api/v1/captcha/check", {}, false)) === 1)
    throw new Error("已启用验证码，请使用有效会话或先完成验证");
  const session = await post("/api/v1/user/login", {
    username: process.env.FLZX_USERNAME,
    password: process.env.FLZX_PASSWORD,
  }, false);
  if (session.requireTotp)
    throw new Error("账号已启用动态验证码，请完成第二步登录并使用本次获取的 FLZX_TOKEN");
  if (!session.token) throw new Error("登录未返回令牌");
  token = session.token;
}

const rows = await post("/api/v1/forward/list", {});
console.log(rows.map(({ id, name, tunnelId, status }) => ({ id, name, tunnelId, status })));
```
