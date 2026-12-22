# FLZX 发布步骤

1. 确认本次变更的兼容范围。在 `doc/changelog.md` 添加版本、日期和升级说明，涉及节点重启时标明影响。不同组件共用一个数字版本号时，用带组件前缀的标签区分各节。脚本优先读取与完整标签同名的一节。
2. 将代码和更新日志合入 `main`，检查对应提交的 CI。打开 [Build and Push Images](https://github.com/shanyang242/flzx/actions/workflows/docker-build.yml)，选择 `main`、数字版本号和发布范围。也可以直接推送下表格式的 Git 标签。两种触发方式选一种即可。
3. 检查 GitHub Release 附件和 GHCR 的 Linux AMD64、ARM64 镜像。正式环境需要另行[更新容器或节点](../doc/guide/upgrade.md)。

| 范围 | Git 标签格式 | 构建镜像 | 发布附件 |
| --- | --- | --- | --- |
| `frontend` | `frontend-X.Y.Z` | 前端 | 面板 Compose |
| `backend` | `backend-X.Y.Z` | 后端 | 面板 Compose |
| `agent` | `agent-X.Y.Z` | Agent | 两种架构的二进制、安装脚本及各自的 SHA256 文件 |
| `full` | `X.Y.Z` | 三个组件 | 上述所有附件 |

单独发布只为选定镜像添加数字标签。只有完整发布才会更新三个镜像的 `latest` 和 GitHub 的最新版本入口。不同组件可以使用相同数字，完整版本需选择三个组件均未使用的数字。首次建库先发完整版本，再使用单独的前端或后端发布。

单发前端或后端时，下载的 Compose 以最近完整版本作为另一端的默认版本。后端镜像默认固定该完整版本的 Agent 标签和安装脚本摘要。若要更换 Agent，请按[节点安装指南](../doc/guide/agent.md)同时指定标签与校验值。

## 本地检查

在仓库根目录使用 Node.js 22、Bash 及 Git 执行 `node --test .github/scripts/release.test.mjs`。测试使用临时文件和模拟二进制，不会发布镜像。工作流先扫描所选组件的两个架构，再统一添加标签。若创建 Release 失败但镜像已发布，先核对摘要，从失败的任务重试，避免覆盖已分发的镜像。
