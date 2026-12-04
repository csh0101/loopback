# Loopback 当前设计快照

`current/` 是当前 SwiftUI 客户端的可编辑设计源，不是新的产品规格，也不是运行中的客户端。早期 `index.html` 保持只读，只作为历史视觉和交互参考。

## 目录

- `current/index.html`：场景入口，链接 token、组件 CSS 和渲染脚本。
- `current/tokens.json` / `tokens.css`：从真实 SwiftUI 与散落硬编码提取的视觉值。由 `current/tools/build_tokens.py` 生成，不手改。
- `current/components.css`：组件结构与布局，只引用 token，不保存截图或指标。
- `current/states/index.json`：12 个场景的合成 fixture；`index.js` 是同一数据的浏览器/Node 副本。
- `current/resources/agents.js`：由生产 `AgentAssets.json` 同步的四个 Agent PNG 数据 URL，不联网，也不在设计源保存截图。
- `current/js/app.js`：按场景渲染 Popover 和设置窗口，包含路由端口选择等本地审阅交互；Agent 图标只按规范化 client name 选择。
- `current/scenes.json`：场景、SPEC/SwiftUI 来源、视口、截图方式、HTML 标记和覆盖状态。
- `current/manifest.json`：组件来源、生产/原型视口、校验入口、已知差异和证据边界。
- `current/changes/`：设计变更包格式；OpenDesign 输出不直接进入仓库。

## 直接查看

用静态文件服务器打开本目录，然后访问 `index.html?scene=popover-list`。所有 12 个场景可通过页面顶部选择器切换，也可用 `window.__scene(id)` 切换。直接双击文件也能渲染，因为状态数据通过 `states/index.js` 加载，不依赖 fetch。

生产画布是 Popover 372×424、设置内容区 760×520、侧栏 168。历史原型 720×520 只用于单独对照。

## 重新生成和校验

```sh
python3 design/current/tools/build_tokens.py
python3 design/current/tools/sync_agent_icons.py
python3 scripts/validate-design-current.py
```

校验不运行 GUI、截图或完整 Swift 构建。真实截图、像素尺寸和阻塞记录由 Worker B 写入 `dist/design-current-v1/`，不混入本目录。第一批证据已在两轮修复后完整重截（`design/current` 内容哈希 `721344c75240a1fd`）：截图覆盖 12/12，布局/可读性逐张人工看图 FIXED 9、OK 3、FAIL 0；像素级对齐仍 NOT_JUDGED（无阈值），旧原型 5 个状态与 App 侧路由选中态仍 NOT_RUN。精简副本随 `artifacts/design-current-v1/` 入库。

## OpenDesign

先运行：

```sh
python3 scripts/validate-design-current.py --bundle dist/design-current-v1/opendesign-current.html
```

该命令把本地 CSS/JS 内联为一份 HTML，便于作为单个组件设计稿导入。四个 Agent PNG 已在 `resources/agents.js` 中以数据 URL 形式内嵌，飞书 PNG 在导出时内嵌，整份稿件不依赖外网。也可以把 `--bundle` 输出到 Lead 指定的 receipts 目录。导入后只返回设计稿和批注；接受的设计必须先写成变更包，不能自动回写仓库。
