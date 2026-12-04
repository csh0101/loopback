# B 方向图标实现证据

源码基线：`cindy/epic-engelbart` @ `a3000c7` 加本次 PR 的未提交改动（PR #3 工作区）。证据 manifest 记录 `sourceTree e1dc2a67…`（只含已跟踪文件）、`sourceDirty=true`、`sourceWorktreeFingerprint`（含未跟踪品牌 PNG 的内容哈希）、`designCurrentHash`。品牌 PNG 在本 PR 里是新增的未跟踪文件，所以生成证据时只能靠 worktree 指纹追溯。`check-icon-evidence.py` 按 manifest 里的 `sourceDirty` 标记报告：标记为 true 就输出一条 WARN 并改为核对指纹存在，这个标记写在证据里，**提交后不会消失**，它说明的是“证据在提交前的工作区生成”，不是当前工作区脏。

Worker A 的早期证据（2026-12-04 12:08，动态字母版）已移到 `logs/worker-a-2026-12-04T12/`，不再代表当前实现。

## 可审阅入口

- 四个 Agent 品牌图 + 飞书在生产 28pt 的样子：`evidence/gallery-connected.png`；离线：`gallery-offline.png`。
- 尺寸矩阵（同一生产组件 16／20／24／28／32／48pt，深浅背景）：`evidence/icon-matrix-{dark,light}-{window,1x,2x}.png`。`window` 是窗口服务器截图（本机 1 倍屏，真实窗口）；`1x`／`2x` 是 `layer.render(in:)` 离屏渲染，**2x 不是真实 2 倍屏截图**。
- 28pt 状态行（正常／离线／选中／禁用／错误）在每张矩阵底部。
- 路由选中／未选中／离线：`route-selected.png`、`route-unselected.png`、`route-offline.png`。
- 真实窗口交叉验证：`evidence/crosscheck/`（cua-driver 对 route-selected 场景 harness 窗口的独立截图，与自截 `route-selected.png` 逐像素相同；`pixel-compare.txt` 里另外两行是同一张 cua 图与 unselected/offline 自截的比较，只是跨场景差异，不是交叉验证）。
- 逐张视觉结论：`visual-observations.json`；放大裁切：`evidence/crops/`。
- App 图标：`evidence/app-icon/`（16–512px，来自隔离构建的 `.app` 经 `NSWorkspace.icon(forFile:)`）。
- current HTML 对照：`evidence/html/current/`。
- 完整尺寸、状态、方法与 PNG SHA-256：`evidence/manifest.json`、`evidence/app-icon/app-icon-metadata.json`。
- 运行日志：`logs/`（入库副本去掉了 ANSI 控制符和行尾空白，原始日志在 `dist/icon-brand-b/worker-b/`）。

## 生产设置窗口覆盖（全部来自生产 `SettingsWindowController` + 合成模型，窗口服务器实际截屏）

| 场景 | 文件 | 证明内容 |
|---|---|---|
| 正常画廊 | `gallery-connected.png` | 飞书品牌鸟 + Cindy／Claude Code／Codex／Dsh 四个品牌图，28pt；CI 机器人（未知智能体）回退字母卡；Codex 在基础夹具里是离线灰 |
| 画廊离线 | `gallery-offline.png` | Cindy 也灰化：黑方块变灰、红标变浅灰，形状仍在但对比最弱 |
| 来源错误 | `gallery-error.png` | 飞书品牌不变，黄色“需要处理” + 「处理」按钮 |
| 未配置 | `gallery-unconfigured.png` | “可添加”里的飞书品牌图 +「连接」 |
| 即将支持禁用 | `gallery-disabled.png` | 滚到底，五行 0.55 透明，字母卡 |
| stale | `gallery-stale.png` | 从顶部截，内容区整体禁用降透明 |
| 飞书详情 | `feishu-detail.png` | 头部品牌图、“已连接” badge；返回入口完整 |
| 飞书错误详情 | `feishu-detail-error.png` | 品牌图不变，“需要处理” badge |
| 智能体离线详情 | `agent-detail-offline.png` | 灰化 Cindy 品牌图 + “离线”/“连接中断” |
| 路由选中 | `route-selected.png` | Cindy 外层选中底板、实心端口、详情条 |
| 路由未选中 | `route-unselected.png` | 无底板、无实心端口、无详情条 |
| 路由离线 | `route-offline.png` | Codex 选中 + 离线叠加 |

## Worker B 逐张视觉结论（2026-12-04）

- 四个 Agent 在生产 28pt 下全部是正式品牌图，彼此可区分（Cindy 黑方块红标、Claude Code 橙色星芒、Codex 结形、Dsh 鲸鱼），没有一个是通用字母卡；字母卡只剩给未知智能体／来源的回退。
- 16pt（真实 1x）：Cindy 红标可见；Codex 剩轮廓可认；Claude Code 星芒糊成橙点但颜色独特；Dsh 鲸鱼只剩小黑团，最弱。生产不用 16pt；离屏 2x 下 16pt 全部清晰。
- 离线去色后 Cindy 的红标变成略浅灰，是四个里对比最弱的一个，放大能认、原尺寸偏弱——这是“只去色不重绘”的既定设计，记为观察，不是实现偏差。
- 选中由外层蓝色底板 + 实心端口表达；禁用 0.55 透明仍带色；错误由黄色文字和按钮表达；stale 整区禁用。
- 真实窗口交叉验证：cua-driver 对 harness 进程窗口的截图与自截 `route-selected.png` 逐像素相同（meanAbsDiff 0.00）。

## 尺寸与资源

- 生产调用 28pt；`SettingsAgentBrandIcon` 只按规范化 `ClientView.name` 取图，未知回退 `SettingsLetterIcon`。
- 四个品牌 PNG 来源、尺寸、SHA-256 与许可边界：`docs/ASSETS.md`、`app/Sources/LoopbackApp/Resources/Brand/AgentAssets.json`。Dsh 来自本机正式签名安装包，不再等待用户素材；公开分发仍需各品牌许可。
- 构建后的 `Loopback_LoopbackApp.bundle` 里五张 PNG 与源码哈希逐一相同；`.app` 的 `codesign --verify --deep --strict` 通过。
- `check-icon-evidence.py`：110 项 PASS / 0 FAIL，另有一条 WARN 说明证据来自提交前的工作区（manifest `sourceDirty=true`，WARN 随证据持久存在，见上）。

## 实际执行的命令

```sh
scripts/icon-evidence.sh                                   # build → IconSnapshotHarness → build-app --no-install → app-icon → HTML → check-icon-evidence
python3 scripts/check-icon-resources.py
python3 scripts/validate-design-current.py --bundle dist/icon-brand-b/opendesign-current.html
LOOPBACK_CHECK_LOG="$PWD/dist/icon-brand-b/worker-b/check-sh.log" scripts/check.sh
scripts/build-app.sh --no-install
```

所有构建输出留在当前 worktree 的 `dist/`；没有安装、替换或重启当前 App／daemon，没有连接真实飞书或读取 Secret。

## 剩余限制

- 本机 1 倍屏；没有真实 Retina 截图。
- 设置窗口固定深色；浅色矩阵只验证图标背景边界。
- 没有真实飞书连接／错误、增强对比度截图；所有来源和客户端状态是合成 fixture。
- 基础夹具里 Codex 始终离线，“正常画廊”里 Codex 是灰的；这是夹具设定。
- 画廊智能体仍沿用既有“已连接 · 离线”文案。
- 公开站点或签名安装包里的图片不等于附带商标授权；当前只按个人自用、非商业审阅，不合并、不发布。
