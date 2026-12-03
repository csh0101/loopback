# 第一批 12 场景证据：截图覆盖与视觉对齐分开记

commit `09d01b8` · design/current 内容哈希 `721344c75240a1fd` · 生成 2026-12-03T16:09:00+00:00 · 视口 Popover 372×424、设置 760×520（旧原型 720×520 仅历史对照）

## 1. 截图覆盖（三类来源是否截到、像素尺寸是否正确）

**覆盖 PASS 只说明截到了且尺寸对，不代表视觉对齐。**

| 场景 | 目标 | App 自截 1:1 | App cua 互证 | HTML current | HTML 旧原型 | 场景附注 |
|---|---|---|---|---|---|---|
| `popover-list` | popover | PASS 372×424 | PASS 398×450 | PASS 372×424 | PASS 372×424 |  |
| `popover-detail-awaiting-review` | popover | PASS 372×424 | PASS 398×450 | PASS 372×424 | PASS 372×424 |  |
| `popover-sheet-snooze` | popover | PASS 372×424 | PASS 398×450 | PASS 372×424 | PASS 372×424 |  |
| `settings-connectors` | settings | PASS 760×520 | PASS 760×552 | PASS 760×520 | PASS 720×520 |  |
| `settings-agents` | settings | PASS 760×520 | PASS 760×552 | PASS 760×520 | PASS 720×520 |  |
| `settings-notifications` | settings | PASS 760×520 | PASS 760×552 | PASS 760×520 | PASS 720×520 |  |
| `popover-list-executor-offline` | popover | PASS 372×424 | PASS 398×450 | PASS 372×424 | NOT_RUN 旧原型没有这个状态（演示数据/渲染分支不存在），只作历史对照，不伪造 | 展开进行中行 |
| `popover-detail-rework` | popover | PASS 372×424 | PASS 398×450 | PASS 372×424 | NOT_RUN 旧原型没有这个状态（演示数据/渲染分支不存在），只作历史对照，不伪造 | 详情滚到底 |
| `popover-detail-third-party-unassigned` | popover | PASS 372×424 | PASS 398×450 | PASS 372×424 | NOT_RUN 旧原型没有这个状态（演示数据/渲染分支不存在），只作历史对照，不伪造 |  |
| `popover-detail-artifact-missing` | popover | PASS 372×424 | PASS 398×450 | PASS 372×424 | NOT_RUN 旧原型没有这个状态（演示数据/渲染分支不存在），只作历史对照，不伪造 |  |
| `popover-list-connection-not-running` | popover | PASS 372×424 | PASS 398×450 | PASS 372×424 | NOT_RUN 旧原型没有这个状态（演示数据/渲染分支不存在），只作历史对照，不伪造 |  |
| `settings-agents-routing` | settings | PASS 760×520 | PASS 760×552 | PASS 760×520 | PASS 720×520 | 选中态 NOT_RUN（AX 树空，按不到头像）；AX 树已落盘 ax-tree.txt（1 行） |

合计：App 12 PASS / 0 FAIL / 0 NOT_RUN；cua 互证 12 PASS；HTML current 12/12；旧原型 7 PASS、5 NOT_RUN；尺寸不符 0。

## 2. 视觉对齐（App 自截 vs HTML current）— 脚本不判定

像素差没有阈值，`compare/<scene>.app-vs-current.diff.txt` 只是数据；逐场景结论由人工看 `compare/<scene>.png`（自截 | HTML 当前 | 旧原型）判定，见联合复核。R 通道差集中在右下红色光晕区，是材质与渐变位置差异。

| 场景 | 视觉对齐 | App vs HTML 像素差（meanAbsDiff R/G/B，>24 的像素占比） | fixture 差异（App vs HTML） |
|---|---|---|---|
| `popover-list` | 未判定（无阈值） | 372x424 meanAbsDiff R=21.05 G=2.90 B=4.32，pixelsWithDelta>24=14.00% | 事项 ID：App ['task_010', 'task_011', 'task_012', 'task_013', 'task_014', 'task_015'] vs HTML ['task_021', 'task_022', 'task_023', 'task_024']；列表事项数：App 7 vs HTML 4 |
| `popover-detail-awaiting-review` | 未判定（无阈值） | 372x424 meanAbsDiff R=21.17 G=2.73 B=4.22，pixelsWithDelta>24=16.17% | 事项 ID：App ['task_010', 'task_011', 'task_012', 'task_013', 'task_014', 'task_015'] vs HTML []；列表事项数：App 7 vs HTML 0；详情事项：App task_010 vs HTML task_021；HTML 详情状态行文案：「等待验收 · Cindy」 |
| `popover-sheet-snooze` | 未判定（无阈值） | 372x424 meanAbsDiff R=10.85 G=2.00 B=2.34，pixelsWithDelta>24=10.18% | 事项 ID：App ['task_010', 'task_011', 'task_012', 'task_013', 'task_014', 'task_015'] vs HTML []；列表事项数：App 7 vs HTML 0；详情事项：App task_010 vs HTML task_021；HTML 详情状态行文案：「等待验收 · Cindy」 |
| `settings-connectors` | 未判定（无阈值） | 760x520 meanAbsDiff R=18.31 G=5.96 B=5.12，pixelsWithDelta>24=22.76% | 事项 ID：App ['task_010', 'task_011', 'task_012', 'task_013', 'task_014', 'task_015'] vs HTML []；列表事项数：App 7 vs HTML 0 |
| `settings-agents` | 未判定（无阈值） | 760x520 meanAbsDiff R=20.70 G=6.82 B=7.61，pixelsWithDelta>24=31.80% | 事项 ID：App ['task_010', 'task_011', 'task_012', 'task_013', 'task_014', 'task_015'] vs HTML []；列表事项数：App 7 vs HTML 0 |
| `settings-notifications` | 未判定（无阈值） | 760x520 meanAbsDiff R=22.09 G=5.30 B=3.79，pixelsWithDelta>24=17.99% | 事项 ID：App ['task_010', 'task_011', 'task_012', 'task_013', 'task_014', 'task_015'] vs HTML []；列表事项数：App 7 vs HTML 0 |
| `popover-list-executor-offline` | 未判定（无阈值） | 372x424 meanAbsDiff R=17.00 G=3.12 B=4.42，pixelsWithDelta>24=12.34% | 事项 ID：App ['task_010', 'task_014'] vs HTML ['task_031', 'task_032', 'task_033']；列表事项数：App 2 vs HTML 3 |
| `popover-detail-rework` | 未判定（无阈值） | 372x424 meanAbsDiff R=20.13 G=2.71 B=4.33，pixelsWithDelta>24=14.02% | 事项 ID：App ['task_010', 'task_011', 'task_012', 'task_013', 'task_014', 'task_015'] vs HTML []；列表事项数：App 7 vs HTML 0；详情事项：App task_013 vs HTML task_032；HTML 详情状态行文案：「等待 Cindy 返工（第 2 轮）」 |
| `popover-detail-third-party-unassigned` | 未判定（无阈值） | 372x424 meanAbsDiff R=21.15 G=2.86 B=4.23，pixelsWithDelta>24=15.92% | 事项 ID：App ['task_010', 'task_011', 'task_012', 'task_013', 'task_014', 'task_015'] vs HTML []；列表事项数：App 7 vs HTML 0；详情事项：App task_012 vs HTML task_034；HTML 详情状态行文案：「等待你指派」 |
| `popover-detail-artifact-missing` | 未判定（无阈值） | 372x424 meanAbsDiff R=21.26 G=2.64 B=4.20，pixelsWithDelta>24=15.73% | 事项 ID：App ['task_010', 'task_011', 'task_012', 'task_013', 'task_014', 'task_015'] vs HTML []；列表事项数：App 8 vs HTML 0；详情事项：App task_017 vs HTML task_035；HTML 详情状态行文案：「等待验收 · Cindy」 |
| `popover-list-connection-not-running` | 未判定（无阈值） | 372x424 meanAbsDiff R=14.62 G=2.71 B=4.09，pixelsWithDelta>24=23.08% | 事项 ID：App ['task_010', 'task_011', 'task_012', 'task_013', 'task_014', 'task_015'] vs HTML ['task_021', 'task_022']；列表事项数：App 7 vs HTML 2 |
| `settings-agents-routing` | 未判定（无阈值） | 760x520 meanAbsDiff R=24.65 G=4.61 B=3.41，pixelsWithDelta>24=43.47% | 事项 ID：App ['task_010', 'task_011', 'task_012', 'task_013', 'task_014', 'task_015'] vs HTML []；列表事项数：App 7 vs HTML 0 |

合计：未判定 12（没有阈值，不写 PASS/FAIL）。

## 2b. 布局与可读性（人工逐张看 compare 图的结论，不是像素级）

reviewer `Worker B (em5lthmmecbnclbzlweevcke)`，查看时间 2026-12-03T16:06–16:14Z，观察时 design/current 哈希 `721344c75240a1fd`。FIXED = 本轮修复生效；OK = 可读；FAIL = 仍有布局缺陷；PARTIAL = 部分修复。

| 场景 | 布局/可读性 | 看到的 | 仍不同/待修 |
|---|---|---|---|
| `popover-list` | FIXED | 工具栏只剩图标，三按钮文字不叠；底栏只剩归档图标，不裁切。四组列表可读，无重叠。与上一轮一致，本轮复核无回归。 | fixture 不同（HTML 每组 1 件 vs App 3/2/1/1）；行内直接显示「完成 稍后」「指派」而 App 悬停才出现（形态差异）；右下红光晕比 App 更饱和。 |
| `popover-detail-awaiting-review` | FIXED | 「飞书 · 产品群」与「查看原始消息」有间距；「打回修改 / 标记完成」在 424px 视口内可见；底栏不裁切。无回归。 | fixture 不同（onboarding-plan.html vs checklist.md）；HTML 多一层「‹ 回环 事项详情」导航行（形态差异）。 |
| `popover-sheet-snooze` | FIXED | 面板不透出背后文字；× 关闭；三项（10 分钟后 / 1 小时后 / 明天）与 App 一致；底栏不露半截。无回归。 | 选项时间是 fixture 静态值（22:11），App 是真实计算（00:08）；HTML 面板背后没有 App 那层遮罩变暗（材质差异）。 |
| `settings-connectors` | OK | 布局一致、无重叠；搜索框、筛选 chips、已连接/即将支持分组可读。无回归。 | fixture：已连接 3 vs App 4；多一个「可添加 0」空态；「管理」是文字链不是描边按钮（形态差异）。 |
| `settings-agents` | FIXED | 待批准、事件路由、Cindy 详情条、本地任务服务、接入 Skill 五个区块纵向排列，不重叠、无溢出。本轮这页的路由图也画出 2 条连线（该 fixture 2 条路由），「本地任务服务」开关改为蓝色胶囊。 | HTML 默认显示 Cindy 详情条（App 要选中才出现）；「同意」是蓝底实心（App 是描边）；多一个页标题「智能体接入」和「智能体 2」计数（形态差异）。 |
| `settings-notifications` | FIXED | 两张卡不叠、标题不重印。开关形态已全部对齐：8 个都是 38×22 胶囊 track + 18×18 thumb——开 = 蓝底 thumb 右移 16px（6 个）；关（合并完成摘要）= 灰底 thumb 在左；禁用（等待的人回复时通知）= 与关同形且 input.disabled=true，图里明显更暗。实测见 measurements。 | 免打扰时间是纯文本框，App 带步进器（形态差异）；HTML 多一个页标题「通知」。 |
| `popover-list-executor-offline` | OK | 「执行者离线 · 任务已保留」、展开步骤当前步空心、进度条、「正在核对第 2 项」都可见，语义与 App 一致。无回归。 | fixture：HTML 多「需要你 0」空态和一条返工行；HTML 没有「查看详情」链接。 |
| `popover-detail-rework` | FIXED | 与 App 一样滚到底：打回意见「补上回滚步骤」、上一轮成果 checklist.md、时间线（领取 → 提交 → 打回）、「我自己处理 / 指派给…」都可见；状态文案「等待 Cindy 返工（第 2 轮）」。无回归。 | 「轮次 第 2 轮」在视口上方被滚过（App 的滚动位置能看到轮次）；HTML 没有缺文件的 deploy.sh（fixture 差异）。 |
| `popover-detail-third-party-unassigned` | FIXED | 与 App 一样滚到底：领取规则「这条来自第三方，需要你指派后才会交给智能体。」两行完整可见、不再被底边裁切；执行者「尚未指派」、时间线、复制领取命令、不需要处理、「我自己处理 / 指派给…」都可见。状态行「等待你指派」（I-11）。 | fixture：标题、来源（飞书 · 供应商群 vs CI 机器人）、时间不同。 |
| `popover-detail-artifact-missing` | OK | checklist.md 红字「成果文件缺失」加「成果文件缺失，无法打开」提示；「打回修改 / 标记完成」可见。无回归。 | fixture：HTML 缺的是 checklist.md，App 缺的是 deploy.sh；App 行内有「打开成果 / 回复来源 / 稍后」，HTML 在视口内没有。 |
| `popover-list-connection-not-running` | FIXED | 横幅「本地任务服务未运行 / 启动服务」加置灰的保留列表（stale），与 App 的 0.55 透明度呈现对齐；notRunning 与保留列表同窗口。无回归。 | HTML 横幅多一个警告三角；fixture 数量不同。 |
| `settings-agents-routing` | FIXED | 上一轮的 FAIL 已修：3 条贝塞尔连线可见——手动记录→Cindy、飞书→Cindy（选中飞书端口，线高亮蓝色）、CI 机器人→Codex；起止落在端口中心（实测 distance 0.0），全部在 viewBox 内，不再越过智能体列或穿过其他行；每条 getBBox 非零、getTotalLength 110 / 118.5 / 118.5。布局可读，飞书端口选中态（蓝色实心）可见。实测见 measurements。 | fixture：HTML 3 来源 3 智能体（含 Claude Code）vs App 3 来源 2 智能体。App 侧选中态仍 NOT_RUN（AX 树空）。 |

合计：FIXED 9、OK 3、PARTIAL 0、FAIL 0、NOT_REVIEWED 0。

## 3. 已知限制

- 截图覆盖 ≠ 视觉对齐。覆盖只证明三类来源都截到且尺寸正确。
- App 与 HTML 是两套独立合成数据（上表“fixture 差异”列），对照图只能比布局与组件形态，不能逐项比内容；`scenes.json` 的 `fixture.pointer` 只登记 HTML 一侧。
- cua-driver 对 NSPopover 取景与自截不同（箭头在框内、内容下移约 17pt、边角透明），Popover 以自截为准，cua 只互证设置窗口。复算：`compare/_self-vs-cua.txt`、`compare/_self-vs-cua-popover-list.png`。
- 旧原型 720×520 只作历史对照；它没有的 5 个状态 NOT_RUN。
- `settings-agents-routing` 选中态 App 侧 NOT_RUN：进程内 AX 树为空（`app/ax-tree.txt`），不改生产代码。
