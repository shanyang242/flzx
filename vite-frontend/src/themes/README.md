# FLZX 默认主题

面板使用一套默认配色，可在「设置 → 外观」选择浅色、深色或跟随系统。桌面侧栏的快捷按钮可以直接切换浅色和深色。

- `src/styles/globals.css` 中的 `:root` 和 `.dark` 定义配色。修改颜色时同步检查两种模式。
- `src/styles/tailwind-theme.pcss` 将变量映射为 Tailwind 语义类，需由 `globals.css` 导入。
- `index.html` 在首次绘制前设置根元素的 `.dark` 类。`context.tsx` 接管后监听系统配色变化，使用 `flzx:theme` 保存当前浏览器的模式偏好。
- `src/App.tsx` 根据实际显示模式选择背景图。未设置单独壁纸时使用默认背景。
