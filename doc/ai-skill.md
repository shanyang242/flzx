# FLZX AI Skill

`flzx-api` 是 FLZX 自己的 API 操作技能。安装后，可以用自然语言让支持技能的 AI 工具查询和管理面板。

技能源码位于 [`skills/flzx-api`](https://github.com/shanyang242/flzx/tree/main/skills/flzx-api)，包含 `SKILL.md`、界面元数据，以及认证、服务器、隧道、转发、用户与配额、设置六份 API 参考。

## 支持的操作

| 功能 | 权限范围 |
|------|----------|
| 查询自身套餐、可用隧道和转发 | 当前登录用户 |
| 创建、修改、暂停、恢复和诊断转发 | 普通用户仅能操作自己的规则 |
| 管理服务器、生成节点安装命令 | 管理员 |
| 管理端口转发隧道、入口服务器和计费配置 | 管理员 |
| 管理用户、独立配额和隧道授权 | 管理员 |
| 修改面板设置 | 管理员 |

技能使用面板现有权限，不会因为由 AI 调用而获得额外权限。生成安装命令与在目标服务器执行安装是两个独立操作。

## 安装技能

在已下载的 FLZX 仓库根目录执行，把完整 `flzx-api` 文件夹复制到技能目录。Codex 使用 `CODEX_HOME/skills`；未设置 `CODEX_HOME` 时使用用户目录下的 `.codex/skills`。

### Linux / macOS

```bash
mkdir -p "${CODEX_HOME:-$HOME/.codex}/skills"
cp -R skills/flzx-api "${CODEX_HOME:-$HOME/.codex}/skills/"
```

### Windows PowerShell

```powershell
$flzxSkillRoot = if ($env:CODEX_HOME) {
    Join-Path $env:CODEX_HOME 'skills'
} else {
    Join-Path $env:USERPROFILE '.codex\skills'
}
New-Item -ItemType Directory -Force -Path $flzxSkillRoot | Out-Null
Copy-Item -LiteralPath '.\skills\flzx-api' -Destination $flzxSkillRoot -Recurse
```

其他工具按其技能加载方式引用整个目录。安装后按所用工具的方式重新加载技能；技能名称是 `flzx-api`。

## 配置面板连接

向当前调用环境提供以下变量：

| 变量 | 含义 |
|------|------|
| `FLZX_BASE_URL` | 面板地址，例如 `https://panel.example.com`，不含 `/api/v1` |
| `FLZX_TOKEN` | 已有会话的原始 JWT，可代替账号密码 |
| `FLZX_USERNAME` | 需要登录时使用的账号 |
| `FLZX_PASSWORD` | 需要登录时使用的密码 |

例如，在 Linux / macOS 的当前终端设置连接与账号：

```bash
export FLZX_BASE_URL="https://panel.example.com"
export FLZX_USERNAME="your-username"
export FLZX_PASSWORD="your-password"
```

Windows PowerShell 使用：

```powershell
$env:FLZX_BASE_URL = 'https://panel.example.com'
$env:FLZX_USERNAME = 'your-username'
$env:FLZX_PASSWORD = 'your-password'
```

以上是示例值，使用时换成实际地址和凭据。这些变量是技能调用方的输入约定，不是面板容器必须的环境变量。凭据不要写入技能文件或版本控制；技能不会自动套用其他面板的账号配置。

面板启用验证码时，需要有效会话或先完成验证码验证。明确使用 HTTP 测试环境时填写 `http://`；TLS 失败不会自动降级为明文连接。

## 使用示例

- “使用 `$flzx-api` 列出我的可用隧道和转发。”
- “使用 `$flzx-api` 查询服务器在线状态。”
- “使用 `$flzx-api` 暂停名称为测试线路的这条转发。”
- “使用 `$flzx-api` 为这个用户授权指定隧道并设置 100 GiB 月流量配额。”

技能先查询真实资源与 ID，再按用户给定的范围操作；出现同名资源或目标不明确时，会先补齐信息。

## API 约定

脚本使用面板已有的接口和账号权限。网页登录使用服务端会话，不能从浏览器存储中复制令牌。脚本登录时不要附加浏览器的 Origin 或 Sec-Fetch-Site 请求头。升级后请重新获取 API 令牌。

账号启用动态验证码后，密码校验通过时会返回 `requireTotp` 和 `challenge`。在 3 分钟内向 `/api/v1/user/login/totp` 提交本次 `challenge` 和用户提供的动态码或一次性恢复码 `code`，验证通过才会签发 JWT。请勿将二维码、设置密钥或恢复码保存在脚本中。

管理接口使用 JSON POST，`Authorization` 直接放 JWT，不加 `Bearer`。响应 `code: 0` 才表示成功；批量操作还需要检查失败明细和节点警告。超时后先核对状态，避免重复创建或删除。

用户权限和配额说明见 [用户与配额](./guide/users.md)；具体请求字段以技能包中的对应 API 参考为准。
