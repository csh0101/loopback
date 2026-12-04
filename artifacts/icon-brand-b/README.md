# B 方向图标实现证据

源码基线：`cindy/epic-engelbart` @ `e004e21` 加本次 PR 的未提交改动（PR #3 工作区：Worker A 的 Cindy 官方头像替换 + Worker B 的 harness/脚本/证据）。证据 manifest 记录 `sourceTree e1dc2a67…`（只含已跟踪文件）、`sourceDirty=true`、`sourceWorktreeFingerprint`（含未跟踪品牌 PNG 的内容哈希）、`designCurrentHash`。品牌 PNG 在本 PR 里是新增的未跟踪文件，所以生成证据时只能靠 worktree 指纹追溯。`check-icon-evidence.py` 按 manifest 里的 `sourceDirty` 标记报告：标记为 true 就输出一条 WARN 并改为核对指纹存在，这个标记写在证据里，**提交后不会消失**，它说明的是“证据在提交前的工作区生成”，不是当前工作区脏。

Worker A 的早期证据（2026-12-04 12:08，动态字母版）已移到 `logs/worker-a-2026-12-04T12/`，不再代表当前实现。本目录的图是 2026-12-04 17:36（manifest `finishedAt 09:36:32Z`；17:13 版与它逐像素相同）用新 Cindy.png 重跑的结果。

## 可审阅入口

- 四个 Agent 品牌图 + 飞书在生产 28pt 的样子：`evidence/gallery-connected.png`；离线：`gallery-offline.png`。
- **Cindy 前后对比**（旧 e004e21 mark-dark vs 新官方头像，同一生产组件，只换 `Cindy.png`）：`cindy-before-after/`——Cindy 行 16–48pt（真实窗口 1x 深／浅、离屏 2x）、16pt 与 28pt 的 ×8 放大、28pt 状态行、10 个场景的左前右后；“前”的原图和 manifest 在 `cindy-before-after/before-e004e21-mark-dark/`。
- 尺寸矩阵（同一生产组件 16／20／24／28／32／48pt，深浅背景）：`evidence/icon-matrix-{dark,light}-{window,1x,2x}.png`。`window` 是窗口服务器截图（本机 1 倍屏，真实窗口）；`1x`／`2x` 是 `layer.render(in:)` 离屏渲染，**2x 不是真实 2 倍屏截图**。
- 28pt 状态行（正常／离线／选中／禁用／错误）在每张矩阵底部。
- 路由选中／未选中／离线：`route-selected.png`、`route-unselected.png`、`route-offline.png`。
- 真实窗口交叉验证：`evidence/crosscheck/`（cua-driver 按 harness 进程 pid 截 route-selected 场景窗口，与自截 `route-selected.png` 逐像素相同；`pixel-compare.txt`）。只有这一个场景做了交叉验证。
- 逐张视觉结论：`visual-observations.json`；放大裁切：`evidence/crops/`。
- App 图标：`evidence/app-icon/`（16–512px，来自隔离构建的 `.app` 经 `NSWorkspace.icon(forFile:)`）。
- current HTML 对照：`evidence/html/current/`。
- 完整尺寸、状态、方法与 PNG SHA-256：`evidence/manifest.json`、`evidence/app-icon/app-icon-metadata.json`。
- 运行日志：`logs/`（入库副本去掉了 ANSI 控制符和行尾空白，原始日志在 `dist/icon-brand-b/worker-b/`）。

## 生产设置窗口覆盖（全部来自生产 `SettingsWindowController` + 合成模型，窗口服务器实际截屏）

| 场景 | 文件 | 证明内容 |
|---|---|---|
| 正常画廊 | `gallery-connected.png` | 飞书品牌鸟 + Cindy／Claude Code／Codex／Dsh 四个品牌图，28pt；CI 机器人（未知智能体）回退字母卡；Codex 在基础夹具里是离线灰 |
| 画廊离线 | `gallery-offline.png` | Cindy 头像去色：红底变中灰、脸浅灰、头发深灰，轮廓同正常态 |
| 来源错误 | `gallery-error.png` | 飞书品牌不变，黄色“需要处理” + 「处理」按钮 |
| 未配置 | `gallery-unconfigured.png` | “可添加”里的飞书品牌图 +「连接」 |
| 即将支持禁用 | `gallery-disabled.png` | 滚到底，五行 0.55 透明，字母卡 |
| stale | `gallery-stale.png` | 从顶部截，内容区整体禁用降透明 |
| 飞书详情 | `feishu-detail.png` | 头部品牌图、“已连接” badge；返回入口完整 |
| 飞书错误详情 | `feishu-detail-error.png` | 品牌图不变，“需要处理” badge |
| 智能体离线详情 | `agent-detail-offline.png` | 灰化 Cindy 头像 + “离线”/“连接中断” |
| 路由选中 | `route-selected.png` | Cindy 外层选中底板、实心端口、详情条 |
| 路由未选中 | `route-unselected.png` | 无底板、无实心端口、无详情条 |
| 路由离线 | `route-offline.png` | Codex 选中 + 离线叠加 |

## Worker B 逐张视觉结论（2026-12-04，Cindy 换官方头像后）

- 生产 28pt 下四个 Agent 彼此可区分：Cindy 红底人物头像、Claude Code 橙色星芒、Codex 结形、Dsh 鲸鱼；字母卡只剩给未知智能体（CI 机器人）和来源回退。
- Cindy 人物／黑猫按尺寸（真实窗口 1x，深色）：48pt 人物可辨、黑猫只是黑影；32pt 脸和头发可辨；**28pt（生产）能认出是“红底人物头像”，黑猫不可辨**；24／20pt 只剩头发与肤色的色块；**16pt 是红底上的一团深色加一块浅斑，不放大认不出是人**，比 mark-dark 16pt 的清晰折角标明显弱。16pt 不是生产尺寸。离屏 2x 下 48pt 才看得到黑猫眼睛，16pt@2x 仍只是色块。
- 离线去色后：红底变中灰、脸浅灰、头发深灰，轮廓与正常态一致，仍认得出是同一头像，比旧 mark-dark 的灰标好认；选中 = 外层蓝色底板；禁用 0.55 透明；错误由黄色文字和按钮表达；stale 整区降透明后红色隐约可见。
- 素材结构：官方原图全不透明、四角直角（圆角和白底板由生产组件裁切），红色铺到底板内缘；旧 mark-dark 自带圆角黑方块内嵌一圈，所以新图在列表里更“满”更抢眼。这是素材差异，不是渲染错误。
- 其他三个 Agent 与飞书未变：真实窗口矩阵的飞书／Codex／Claude Code／Dsh 四行与 e004e21 证据逐像素相同；12 个场景相对 e004e21 的差异全部落在 Cindy 图标的 22×22 像素框内（feishu-detail 两张完全相同）；源码 PNG、`AgentAssets.json` 非 Cindy 条目、`agents.js` 三个 Agent 的 `src`、构建包内 PNG 哈希都没变。
- 真实窗口交叉验证：cua-driver 对 harness 进程窗口（pid 限定）的截图与自截 `route-selected.png` 逐像素相同（meanAbsDiff 0.00）。
- **OpenDesign 预览 ≠ 生产原图**：生产 `Cindy.png` 是官方 1024×1024 RGBA、1,542,691 bytes（SHA bd2ba607…）；稿件用的 `design/current/resources/cindy-opendesign-preview.png` 是同仓库移动端图标，1024×1024 索引色、504,432 bytes（SHA f954fa4b…），只为把单文件稿件压到 1 MiB 内。两者整图像素差 meanAbsDiff ≈1.8/255（调色板量化），28pt 下看不出差别；预览不在 App bundle 里。

## 尺寸与资源

- 生产调用 28pt；`SettingsAgentBrandIcon` 只按规范化 `ClientView.name` 取图，未知回退 `SettingsLetterIcon`。
- 四个品牌 PNG 来源、尺寸、SHA-256 与许可边界：`docs/ASSETS.md`、`app/Sources/LoopbackApp/Resources/Brand/AgentAssets.json`。Dsh 来自本机正式签名安装包，不再等待用户素材；公开分发仍需各品牌许可。
- 构建后的 `Loopback_LoopbackApp.bundle` 里五张 PNG 与源码哈希逐一相同；`.app` 的 `codesign --verify --deep --strict` 通过。
- `check-icon-evidence.py`：152 项 PASS / 0 FAIL（含“截图非空白”、前后对比来源、小尺寸看图已记录、交叉验证目标检查），另有一条 WARN 说明证据来自提交前的工作区（manifest `sourceDirty=true`，WARN 随证据持久存在，见上）。
- `check-icon-resources.py` 78 PASS / 0 FAIL；`validate-design-current.py --bundle` 69 PASS / 0 FAIL / 2 NOT_RUN（GUI 与 check.sh 两项由本目录的日志补上）；`SettingsIconTests` 4 tests 通过；`scripts/check.sh` 全部通过（Go 16 包、Swift 53 + 136 tests，含 P17 外壳 Popover 真实事件路径 23 tests）；P17 单独重跑一次也通过。Worker A 16:42 那次 P17 的 8 个 issue 没有复现——当时显示器已休眠（17:05 查到 `CGDisplayIsAsleep=true`，HID 空闲 68 分钟），与项目已知“显示器关闭时 Popover 事件测试稳定失败”一致；未在显示器休眠下重新复现，所以这是环境推断，不是已证实的根因。
- 观察到一次异常：显示器处于休眠（`CGDisplayIsAsleep=true`）时重跑，窗口服务器把 760×520 的窗口报成 744×509，部分截图内容为空，尺寸检查抓到 16 项 FAIL。**“休眠导致窗口出现动画不收尾、截图被缩小”是对这一次现象的环境推断，没有做对照实验证实根因。**无论原因如何，harness 现在给自己的窗口关掉出现动画并核对窗口服务器 bounds，`check-icon-evidence.py` 会判空白图；本次最终证据是在显示器唤醒后截的，`logs/regeneration-identical.log` 记录重跑前后 18 张 PNG 逐像素相同。

## 实际执行的命令

```sh
scripts/icon-evidence.sh                                   # build → IconSnapshotHarness → build-app --no-install → app-icon → HTML → check-icon-evidence（显示器须是唤醒状态）
scripts/cindy-before-after.sh dist/icon-brand-b/worker-b/before   # 用旧 PNG 构建后跑 harness 的输出目录 → cindy-before-after/ 与 evidence/crops/
python3 scripts/check-icon-resources.py
python3 scripts/validate-design-current.py --bundle <receipts>/loopback-cindy-avatar-rework-v1/worker-a/opendesign-current.html
cd app && swift test --skip-build --filter SettingsIconTests
scripts/check.sh                                           # 完整输出在 LOOPBACK_CHECK_LOG，入库副本 logs/check-sh-full.log
```

所有构建输出留在当前 worktree 的 `dist/`；没有安装、替换或重启当前 App／daemon，没有连接真实飞书或读取 Secret。

## 剩余限制

- 本机 1 倍屏；没有真实 Retina 截图。
- 设置窗口固定深色；浅色矩阵只验证图标背景边界。
- 没有真实飞书连接／错误、增强对比度截图；所有来源和客户端状态是合成 fixture。
- 基础夹具里 Codex 始终离线，“正常画廊”里 Codex 是灰的；这是夹具设定。
- 画廊智能体仍沿用既有“已连接 · 离线”文案。
- 公开站点或签名安装包里的图片不等于附带商标授权；当前只按个人自用、非商业审阅，不合并、不发布。
