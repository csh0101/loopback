# 当前可编辑设计快照（design/current）

## 1. 这份文件是什么

`design/current/` 是 Loopback 当前 SwiftUI 客户端的设计源，用于让设计者和 OpenDesign 继续编辑布局、组件和状态。它不是第二套产品规格，不改变协议、权限、数据库或运行行为，也不替代真实窗口截图。

四类内容的边界如下：

| 内容 | 以什么为准 |
|---|---|
| 行为、状态、文案和验收 | `SPEC.md` 及其 amendments |
| 当前客户端实际呈现 | SwiftUI 源码、生产窗口控制器和真实窗口证据 |
| 早期视觉和交互方向 | 根目录 `index.html`，只读 |
| 当前可编辑设计 | `design/current/` |
| 已接受的设计变更 | `design/current/changes/` 中经 Lead 批准的变更包 |

基线提交是 `09d01b80f07af761d22490224c2311bb1764502c`，实现分支是 `cindy/design-current-v1`。

## 2. 文件和视口

- `design/current/index.html`：场景入口。
- `design/current/components.css`：组件结构，只消费 token，不保存像素证据。
- `design/current/tokens.json`、`tokens.css`：从 SwiftUI 调色板、尺寸、玻璃背景和散落硬编码生成的视觉值。`index.html` 的旧 CSS 只作参照。
- `design/current/states/index.json`：合成 fixture。`states/index.js` 是同一数据的浏览器/Node 副本。
- `design/current/resources/agents.js`：从生产 `AgentAssets.json` 生成的四个 Agent PNG 数据 URL；`tools/sync_agent_icons.py` 是生成入口。
- `design/current/js/app.js`：12 个场景的 HTML 渲染器和本地审阅交互；Agent 品牌映射只使用规范化 `ClientView.name`，未知智能体保留动态字母。
- `design/current/scenes.json`：每个场景的 SPEC/SwiftUI 来源、fixture、视口、截图方式、HTML 标记和覆盖状态。
- `design/current/manifest.json`：组件映射、来源 commit、校验入口、已知差异和证据边界。
- `design/current/changes/README.md`：设计变更包格式。

生产 Popover 是 **372×424**。生产设置内容区是 **760×520**，侧栏 **168**。早期原型设置是 720×520、侧栏 188，只用于单独的历史对照，不能替代生产证据。

## 3. 第一批 12 个场景

1. `popover-list`
2. `popover-detail-awaiting-review`
3. `popover-sheet-snooze`
4. `settings-connectors`
5. `settings-agents`
6. `settings-notifications`
7. `popover-list-executor-offline`
8. `popover-detail-rework`
9. `popover-detail-third-party-unassigned`
10. `popover-detail-artifact-missing`
11. `popover-list-connection-not-running`
12. `settings-agents-routing`

这些场景在设计源中都有 fixture 和 HTML 渲染器。真实截图状态由 Worker B 单独记录；本目录不把定义完成写成视觉验收完成。特别是 `popover-list-connection-not-running`，若 harness 不能把 notRunning 横幅和保留列表放在同一窗口，证据应保持 NOT_RUN，不能用已连接列表替代。

## 4. 校验入口

在 worktree 根目录运行：

```sh
python3 design/current/tools/build_tokens.py
python3 scripts/validate-design-current.py
```

校验包括：

- token 的 JSON/CSS 值一致，且来源行仍含有对应 Swift 字面值或原型参考值；
- `components.css` 只引用已定义 token，不夹带裸颜色；
- 12 个场景、manifest、fixture 指针和生产/原型视口一致；
- 等待验收、返工、第三方未指派、成果缺失、离线、未运行和待批准等语义正确；
- HTML 资源、重复 ID、场景链接和无网络/无秘密扫描；
- Node 对状态脚本和渲染脚本做语法检查，并实际渲染 12 个场景、核对 HTML 标记；
- 路由先提供合法数值坐标，布局后再按端口 `getBoundingClientRect` 重算端点和 `viewBox`；校验明确拒绝 path `d` 中的 `%`；
- 真实变更包的四节、AM 引用和 JSON Patch 格式，以及临时合法/非法样例自检。

静态标记存在不等于内容在视口内可见。可见性最终由 Worker B 的重截和逐张图像复核证明；静态检查只负责防止已知的结构、文案和坐标错误。rework 与 third-party 的 HTML 场景会和 App 证据一样滚到底部，保证打回意见/领取规则和指派操作进入视口；标题和状态行仍保留在 DOM 中。

该入口不运行 GUI、截图、完整共享 Swift 构建或 `scripts/check.sh`。这些由 Worker B 和后续独立复核负责。

## 5. 导入 OpenDesign 的最短操作

1. 生成单文件稿件。以下路径是示例，也可以输出到 Lead 指定的 receipts 目录：

   ```sh
   python3 scripts/validate-design-current.py --bundle <输出目录>/opendesign-current.html
   ```

   脚本会把 `tokens.css`、`components.css`、`resources/agents.js`、`states/index.js` 和 `js/app.js` 内联到一个 HTML 中，并检查体积不超过 **1 MiB**。四个 Agent 与飞书都以数据 URL 嵌入，不请求外网。Cindy 使用同仓库 `apps/mobile/assets/icon.png` 的 1024×1024 索引色 PNG（504,432 bytes，SHA-256 `f954fa4b955bdb828f0c18745123175d9244f5a0337091ddf51e7922f08ecc42`）作为**仅 OpenDesign 预览、不是生产主图**；生产仍保留 1024×1024 RGBA 原字节，不压缩、不替换。不要把旧 `index.html` 整份交给模型重写。

2. 用 OpenDesign 的建稿能力读取该单文件 HTML（`opendesign_new`，`title` 加 `html`）。后续用 `opendesign_context` 读取当前稿件和批注；需要写回时使用 `opendesign_update` 并带上 `expectedRevision`。工具参数和能力以调用时的实时插件清单为准。

3. 设计结束后，把结果整理为 `design/current/changes/AM-<编号>.md` 和可选的 `.tokens.json`，附改前/改后证据、SPEC 条款和验收标准。OpenDesign 输出不直接写仓库。

4. Lead 批准变更包后，才修改 SwiftUI、SPEC 和 `design/current/`，再重新生成真实客户端证据。没有变更包时，不做双向自动同步。

## 6. 设计源与证据分离

`design/current/` 只保存可编辑源、合成状态和校验定义。以下内容不放在这里：

- 真实窗口截图、HTML 截图、三栏对照图；
- `windows.json`、像素差异指标、颜色取样和对比度结果；
- 服务日志、测试输出、运行中的数据库或凭据；
- OpenDesign 自动生成的完整回写文件。

这些证据由 Worker B 放在 `dist/design-current-v1/` 或 Lead 的 receipts 目录。`manifest.json` 只记录预期的证据位置和 NOT_RUN 状态，不冒充已经生成的证据。

## 7. 当前证据与未覆盖项

第一批证据已经生成，入口是 `dist/design-current-v1/README.md`、`evidence/09d01b8/manifest.json` 和 `coverage.md`，精简副本（12 张对照图、manifest、coverage、人工观察记录与关键日志）随 `artifacts/design-current-v1/` 入库。联合复核对第一轮 HTML 判定视觉对齐 FAIL 后，Worker A 做了两轮修复，Worker B 完整重截（`design/current` 内容哈希 `721344c75240a1fd`），Worker B 与独立复核分别逐张看图：布局/可读性 FIXED 9、OK 3、FAIL 0；截图覆盖 App 自截、cua 互证与 HTML current 各 12/12，尺寸等于生产视口。像素级对齐没有阈值，仍是 NOT_JUDGED；这些结论不是「12/12 视觉通过」。

`settings-agents-routing` 的 Agent 选中子状态仍为 NOT_RUN（进程内 AX 树为空），旧原型另有 5 个状态 NOT_RUN。系统材质、字体光栅、标题栏、Quick Look、系统权限和真实外部链接仍需真实环境复核。第二批场景（其余表单、全部系统提醒、连接禁用/版本不匹配、归档、快速记录、回复来源等）尚未纳入这 12 个场景。像素阈值未凭空设定，`scenes.json` 中保留为 null，等待设计侧根据现有像素差数据人工确定。App 与 HTML 的合成 fixture 是两套独立数据，对照图只比布局与组件形态，不作为内容一致性证据。

完整 Swift 构建和共享检查已由联合独立复核运行并通过，不属于 Worker A 的静态校验入口。

## 8. AM-039 图标变更

用户已选择 B 方向。App 图标的可编辑主稿在 `app/Resources/AppIcon.svg`；连接器与智能体的卡片 token、飞书品牌引用和路由状态已同步到当前设计源。动态字母表示已接入 Agent 的方案已撤回，四个 Agent 现在使用可追溯正式图标；Cindy 使用 makecindy/cindy commit `8457cd23932e1aa1ff59e932f00f135d82dd2018` 的 `icon-master-1024.png`（1024×1024 RGBA 8-bit PNG，SHA-256 `bd2ba6074d010fc0682ebbd3a812a5d914a062401fd7e7423e518d5c15637989`），用户 60×60 图仅作视觉对照，未做 AI 放大；Claude Code 和 Codex 明确采用各自通用产品图标，Dsh 使用本机 DeepSeek 官方签名安装包内的图标，当前不需要用户再补图。素材来源及个人自用、非商业边界见 `docs/ASSETS.md`，变更包见 `design/current/changes/AM-039.md`。

第一批 12 场景的既有证据保持原状，不回写旧截图；旧 mark-dark 阶段的 Cindy 观察不再作为当前验收结论。新增生产窗口与尺寸矩阵由 `app/Tests/LoopbackAppTests/Shell/IconSnapshotHarness.swift` 生成，Worker B 需要重截 Cindy 相关矩阵和场景。官方 1024px 源图不等于所有显示尺寸都清晰，人物头像的小尺寸辨识度必须逐张看图。OpenDesign 单文件导出会把生产品牌 PNG 内嵌到 HTML；OpenDesign 不会自动回写设计源。
