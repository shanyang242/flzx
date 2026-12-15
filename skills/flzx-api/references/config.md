# 面板设置

管理设置需要管理员，接口为 JSON POST；公开配置只暴露允许匿名读取的项目。

| 路径 | 请求体与返回 |
|------|--------------|
| `/api/v1/config/list` | `{}`，返回配置键值映射 |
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

- `ip`：节点实际连接的面板地址，包含用户选择的协议。无协议地址默认使用 TLS；明确需要明文连接时填写 `http://`，不自行降级。
- `app_name`、`app_logo`、`app_favicon`：站点品牌。图片上传有类型与大小校验，不能直接当作文件路径写入。
- `app_bg_image`、`app_bg_image_light`、`app_bg_image_dark`：背景配置。
- `captcha_enabled`、`cloudflare_site_key`、`cloudflare_secret_key`：验证码设置。只在用户要求改变认证方式时修改，不能为了自动登录擅自停用。
- `github_proxy_enabled`、`github_proxy_url`：发布资源下载代理。

配置值均为字符串，例如开关使用 `"true"` / `"false"`。先查询现值再修改指定键，不用整个配置快照覆盖。普通用户仅允许通过 `/api/v1/config/get` 读取显式白名单内的公开界面项与 `forward_compact_mode`；面板地址、代理、分组偏好和敏感键仅限管理员，某些系统管理键始终不可读或不可改；尊重接口拒绝结果，不导出密钥或完整敏感配置。

订阅统计接口 `/api/v1/open_api/sub_store` 禁止在 URL 查询串中传递 `pwd`，应使用 `POST` JSON/表单请求体或 HTTP Basic Auth 认证。
