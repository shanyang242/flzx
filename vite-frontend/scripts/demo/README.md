# 在线演示检查

在线演示使用 `src/demo/index.ts` 和 `src/demo/fixtures.json` 在浏览器中模拟 API，不连接真实后端。

`check.mjs` 由 GitHub Actions 调用，检查管理员和普通用户的现有页面。页面报错、跳回登录页或请求缺少的模拟接口时，CI 会失败。

修改页面接口时，同步维护 `src/demo/fixtures.json`；新增页面时，同步维护 `check.mjs` 中的页面列表。旧版多内核、订阅和监控功能的数据生成脚本已移除。
