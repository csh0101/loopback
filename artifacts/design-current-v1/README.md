# design/current 第一批证据（精简入库副本）

这个目录是 `dist/design-current-v1/` 证据的精简副本，和 `design/current/` 的可编辑设计源分开存放。完整证据（App 原样窗口图、cua 截图、HTML 来源截图、隔离的 Swift 构建目录）体量大且可重新生成，留在 worktree 的 `dist/design-current-v1/`，不入库。

## 来源

- 被测基线：`cindy/design-current-v1` @ `09d01b80f07af761d22490224c2311bb1764502c`。设计源 `design/current/` 在本 commit 里是 Worker A 二次修复后的版本，内容哈希 `721344c75240a1fd`（`manifest.json`、`logs/html-scenes.json`、`visual-observations.json` 三处一致；哈希算法见 `scripts/prototype-shots.sh`）。
- App 截图：`app/Tests/LoopbackAppTests/Shell/UISnapshotHarness.swift` 用生产 `ShellPopoverController` / `SettingsWindowController` 开真窗口，模型来自 `UISnapshotFixtures.swift`（`server/testdata/protocol` 金样例解码后改字段，不含真实用户数据，不连服务）。内容区 372×424 / 760×520 由 `CGImage.cropping` 裁出。
- HTML 截图：`scripts/prototype-shots.sh` 用 ego-browser 打开 `file://` 的 `design/current/index.html?scene=<id>`，CDP `Page.captureScreenshot` 按元素框裁切，scale 1；旧 `index.html` 只作历史对照（设置 720×520）。
- 机器：Mac mini `d-roboticsdeMac-Mini-3.local`，macOS 27.0.1，1920×1080 1 倍屏。整条流水线：`scripts/ui-evidence.sh --cua-all`。
- 独立复核：`logs/review/` 是联合复核重跑的 `scripts/check.sh`、`scripts/validate-design-current.py`（含 `--bundle`）和逐项检查日志。

## 目录

| 路径 | 内容 |
|---|---|
| `compare/<scene>.png` | 12 张三栏对照图：App 自截 ｜ HTML 当前稿 ｜ 旧原型（旧原型尺寸不同时不拼，设置页只有两栏） |
| `compare/<scene>.app-vs-current.diff.txt` | App 自截 vs HTML 当前稿的逐像素差统计，**只是数据**，没有阈值 |
| `manifest.json` | 每场景的截图覆盖、像素差、fixture 差异、NOT_RUN 与限制；每张图的尺寸、裁切框、缩放、sha256、方法 |
| `coverage.md` | 12 场景矩阵：截图覆盖（脚本判定）、视觉对齐（脚本不判定）、布局/可读性（人工逐张看图）、已知限制 |
| `visual-observations.json` | Worker B 逐张看图的记录；`measurements` 里有路由连线端点和开关胶囊的 DOM 实测 |
| `logs/ui-evidence.log` | 整条流水线日志 |
| `logs/harness-run.log`、`logs/harness-scenes.json`、`logs/ax-tree.txt` | harness 自截运行日志、每场景元数据（commit、窗口号、内容框、缩放、动作、fixture）、路由场景的进程内 AX 树转储（只有一行 `AXGroup |`，即树为空） |
| `logs/harness-cua-run.log` | cua-driver 互证那一轮的 harness 日志 |
| `logs/html-scenes.json`、`logs/prototype-shots.log`、`logs/prototype-shots.stdout` | HTML 来源每场景记录（URL、选择器、尺寸、design/current 哈希）与脚本输出 |
| `logs/swift-build-1.log` | 隔离目录里 `-load-plugin-library` 直载 TestingMacros 的构建结果（第 1 次即成功） |
| `logs/review/check-sh.log` | 联合复核完整跑 `scripts/check.sh` 的日志（exit 0） |
| `logs/review/validate-design-current.log`、`validate-bundle.log` | 联合复核重跑静态校验（56 PASS / 0 FAIL / 2 NOT_RUN）与 OpenDesign bundle |
| `logs/review/final-checks.log` | 联合复核逐项检查：范围、空白、脚本语法、tokens 确定性、哈希一致性、12 张图逐张结论 |

`manifest.json` 里 `capture.*.file` 写的是 `app/…`、`app-cua/…`、`html/current/…`、`html/prototype/…`，这些路径相对于 `dist/design-current-v1/evidence/09d01b8/`，**不在本目录**；本目录只保留 `compare/`。sha256 与 dist 里的原文件一致，可用 `scripts/ui-evidence.sh` 重新生成后核对。

## 怎么读结论

两件事分开看：

1. **截图覆盖**（脚本判定，PASS）：App 自截 12/12、cua 互证 12/12、HTML 当前稿 12/12 都是生产视口（Popover 372×424、设置 760×520）；旧原型 7/12，另 5 个状态它本来就没有，记 NOT_RUN。
2. **视觉对齐**：像素级 **NOT_JUDGED**——没有阈值，`*.diff.txt` 只是数据。布局与可读性由人逐张看 `compare/*.png` 判定：Worker A 二次修复后 **FIXED 9、OK 3、FAIL 0**（工具栏/底栏不再溢出，设置页区块不重叠，sheet 不透底，返工与第三方详情滚到底、关键操作可见，路由 3 条连线落在端口中心）。联合复核独立再看一遍 12 张，结论一致。这不是「12/12 视觉通过」。

## 已知差异与未覆盖

- App 与 HTML 用的是两套独立合成 fixture（`UISnapshotFixtures.swift` vs `design/current/states/index.json`）：同一场景的事项 ID、标题、来源、数量不同，`manifest.json` 的 `fixtureDivergence` 逐场景登记。对照图只能比布局与组件形态，不能当内容一致性证据。
- App 侧 `settings-agents-routing` 的「选中智能体」子状态 NOT_RUN：harness 进程不是 bundle App，进程内 AX 树为空（`logs/ax-tree.txt`），不改生产代码、不做像素点击。HTML 侧选中态可见。
- 旧原型 5 个状态 NOT_RUN（执行者离线、返工、第三方未指派、成果缺失、服务未运行）。
- 材质（`ultraThinMaterial` vs `backdrop-filter`）、字体光栅、系统标题栏 vs 自绘、免打扰时间控件形态、行内按钮形态等差异保留，见 `design/current/manifest.json` 的 `knownDifferences` 与 `coverage.md` §3。
- 没有验收/闭环任何任务，没有上传成果，没有真实 Quick Look，没有连接真实飞书或读取真实 Secret。

## 边界

- 本目录不含 `.build/`、App 原样窗口图全集、cua 截图全集、HTML 来源单图、数据库、凭据、token、租约或真实用户内容。入库前已对全部文本做模式扫描并与本机真实 token/lease 值精确比对，无泄漏。
- 日志里的 `/Users/d-robotics/...` 是生成机器的本机路径，不是秘密。
- 重新生成：`scripts/ui-evidence.sh --cua-all --session <tag>`（约 7 分钟，需要桌面与 cua-driver）；静态校验：`python3 scripts/validate-design-current.py`。
