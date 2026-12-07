# W2 实施与评审记录（AM-041〔暂名〕）

日期：2026-12-06。范围仅为 SPEC §16.2 的 W2（F4 Popover/客户端 + F5 设置/连接器）。不进入 W3，不处理真实 Folo、真实用户库或真机验收。

## 1. 结论

W2 生产 UI 接线完成，反方评审提出的 2 条重要问题和 8 条建议均已修订或明确记录。最终 `swift test` 为 208 项通过，`scripts/check.sh` 末行 `check: all passed`。

Quick Look 实际渲染仍为 **NOT_RUN**：当前主机上 `QLPreviewView` 初始化会让 Swift Testing 进程提前 `exit(0)`，在独立 HEAD 基线副本也复现。成果截图因此展示真实的“成果文件缺失”状态与验收操作，不展示备忘录正文；这项限制不写成通过。

## 2. 运行时与边界

- 实际执行：`pi / glm-5.4 / digua-4d42a9e9`，供应设备为已验证的 Mac Mini。未切模型，未改全局配置。
- 未新建 Worker。反方评审复用已有 Orca Worker「独立反方评审」（`aubwaujhi6rx5tful4iinp6u`，`pi / deepseek-flash`）。
- 只使用合成数据、离线发送器和测试进程；未访问真实 Folo、真实 Loopback 库、真实凭据，未重启真实 App/daemon。
- 所有改动保持未提交；未 push、merge 或创建 PR。根 `SPEC.md` 与冻结 Folo SPEC 均未修改，SPEC SHA-256 仍为 `47545aee918fb9b7455d3868e5bb150a3ce096b3b5bcc5146c2a3cd4d34c4530`。

## 3. 用户可见结果

- 主 Popover 在「进行中」之后显示可折叠的「研究候选」分组，默认折叠；头部使用真实 `total_count`，截断时说明剩余组数。处理完当前候选后，后续候选随 `research.changed` 进入视图。
- 候选卡有「发起研究」和「忽略」。发起才创建任务；忽略不创建任务。版本比用户上次看到的大时，卡片标「有更新」；打开 Sheet 或点击按钮后清除。
- 发起 Sheet 展示候选、去重、来源与超限提示。研究问题和决策不预填；创建时携带打开时的 `expected_version`、Agent、Skill 与外部来源选择，超限时显式带 `acknowledge_source_limit=true`。
- 执行配置默认只显示推荐 Agent 的图标、显示名、在线状态和 Skill；高级选项才显示 Agent 选择器、锁定的「决策备忘录」和外部来源开关。没有已批准 Agent 时，提示先去设置并禁用创建按钮。
- 任务详情显示研究问题、要做的决策、Folo 来源数、轮次与验收/打回时间线。
- 成果预览显示来源区和「来源存在不等于内容已核验」，支持最近 3 轮切换。旧轮只读，隐藏验收、打回和回到 Agent；保存副本、导出引用、验收是三个独立动作。
- 打回面板提供结构化原因芯片，反馈以「原因：…」开头，再接批注。
- 设置 › 连接器增加 Folo 卡片：状态、最近同步、暂停/恢复（`folo.pause`）。真实凭据入口和测试连接明确显示为尚未核实、仅使用合成 mock 数据。
- App 的 hello 与订阅都声明 `research`；服务端不返回该能力时，候选分组、发起入口和 Folo 卡片都隐藏。导出校验接受 v2 与 v3。

## 4. 反方评审与修订

评审者：Orca Worker「独立反方评审」，`pi / deepseek-flash`，只读。首轮结论为“需小修后可交付，无阻断，2 条重要 + 8 条建议”。

| 编号 | 发现 | 修订与证据 |
|---|---|---|
| W2-01（重要） | 执行配置未按 §5.5 折叠，缺交付格式和无 Agent 恢复 | 默认显示图标+显示名+推荐+Skill；高级选项内才显示 Picker、交付格式和外部来源。无 Agent 时显示提示与「打开设置」。新增 `researchLaunchRecovery` 测试与 `popover-research-launch-config` 截图 |
| W2-02（重要） | 卡片缺「有更新」，忽略冲突被静默吞掉 | 增加按候选记录的版本基线、强制更新标记；忽略冲突提示「候选刚刚有了新变化，请确认后再忽略」。新增 `researchCandidates`、`researchIgnoreConflict` 测试 |
| 建议 3 | 来源行缺收藏时间 | 发起 Sheet 与成果预览都显示「作者 · 收藏时间」；无作者时只显示时间 |
| 建议 4 | `INVALID_STATE` 文案与已有任务恢复不足 | launch/ignore 映射「这个候选已经处理过了」「这个候选已经不存在了」；launch 的 `details.item_id` 提供「打开已有任务」。新增 `researchLaunchRecovery` 测试 |
| 建议 5 | 头部与两个按钮不在 ↑/↓ 序列，Sheet 返回焦点键不匹配 | 新增 `listFocusSequence` 与 `noteFocus`，按头部→卡片→发起→忽略移动；Sheet 返回实际的 `qa.<id>.发起研究`。新增 `researchKeyboardSequence` 测试 |
| 建议 6 | 超限确认、轮次路径、只读截图与保存副本断言不足 | 新增 `acknowledge_source_limit=true` 测试、`researchRoundSwitchResolvesPaths`、旧轮只读截图。保存副本不弹真实保存面板；0600/quarantine/不改事项由纯文件操作与不可用路径测试覆盖，面板交互仍见 NOT_RUN |
| 建议 7 | 证据 SPEC 引用错误 | 修正为 §5.3、§5.5、§7.4–7.7 |
| 建议 8 | 截图 commit 不可复现、launch 版本记录过早 | 截图统一标 `7ee9449-dirty-w2`；`candidateVersion` 改为加载完成后记录 |
| 建议 9 | 研究时间线非单调 | 修正第 1 轮提交、打回、第 2 轮提交、验收的相对时间；截图按时间升序 |
| 建议 10 | 枚举闭集与宽松解码的边界不清 | 默认 `JSONDecoder` 仍严格拒绝非法值；App 的 `RPCChannel` 显式使用 `LoopbackDecoder.make()` 保留未知原值并标 `isKnown=false`，只作纵深防御。新增两条解码路径测试 |

额外修正：已验收事项切到旧轮时，不再误显示“第 N 轮尚未提交”；该提示只用于返工中的 `pending/in_progress`。

最终复核：同一 Orca Worker 确认 W2-01/W2-02 均关闭，8 条建议均已落实，未引入新的阻断或重要问题；W2-REVIEW 无实质性过度声称。复核另指出的详情 SPEC 引用与旧注释也已修正。

## 5. 测试与检查

- 完整 Swift：`swift test`，**208 项通过**，日志 `/tmp/loopback-w2-swift-test-final.log`。
- 总检查：`./scripts/check.sh`，gofmt、go vet、全量 Go `-race`、分层、图标、Swift 构建与测试全部通过，日志 `/tmp/loopback-w2-check.log`。
- 一次完整 Swift 运行中，既有 `A-01: item.removed 与 client/source/routes 增量` 出现瞬时失败；单测重跑 3/3 通过，随后完整 208 项与 `check.sh` 均通过。记录为既有测试的偶发时序问题，未修改该测试。
- AccessibilityAuditTests 无差异；`validate-design-current.py` 属于 W3，本轮未运行。

## 6. 截图证据

目录：`docs/specs/folo-research-workflow/w2-evidence/`。所有场景都使用生产 SwiftUI 组件、生产控制器和合成模型；commit 标记为 `7ee9449-dirty-w2`，不声称可由纯 HEAD 复现。

| 场景 | 文件 | 说明 |
|---|---|---|
| 候选分组 | `popover-research-list/popover-research-list.popover.png` | 折叠组展开、候选卡与计数 |
| 发起 Sheet | `popover-research-launch/popover-research-launch.popover.png` | 候选、问题、决策、固定创建按钮 |
| 执行配置 | `popover-research-launch-config/popover-research-launch-config.popover.png` | 推荐 Agent、Skill、折叠的高级选项 |
| 任务详情 | `popover-research-detail/popover-research-detail.popover.png` | 研究行、轮次、成果、验收/打回时间线 |
| 结构化打回 | `popover-research-reject/popover-research-reject.popover.png` | 原因芯片与修改意见 |
| 成果预览 | `popover-research-artifacts/popover-research-artifacts.popover.png` | 来源区、文件不可用、保存副本/导出引用/验收 |
| 旧轮只读 | `popover-research-artifacts-readonly/popover-research-artifacts-readonly.popover.png` | 第 1 轮只读，无验收/打回/回到 Agent |
| Folo 设置 | `settings-folo/settings-folo.settings.png` | 已连接、最近同步、暂停、mock 限制 |

## 7. 未执行与剩余风险

- **NOT_RUN**：Quick Look 实际渲染。证据：`baseline-quicklook-hang.log` 与当前实现同样在 `QLPreviewView` 初始化时退出；没有把占位图或文件缺失状态写成预览通过。
- **NOT_RUN**：真实 NSSavePanel 的“保存副本/导出引用”点击与真实 Quick Look 窗口交互。文件权限、quarantine、JSON 结构、解析失败不写文件已有单元测试；面板本身未自动化。
- **NOT_RUN**：RA/RI、真实成果预览、真实设备验收、遗留并发故障注入。这些属于 W4 或单独任务。
- **OPEN**：真实 Folo API、鉴权、分页/限流、上游更新/删除语义。设置卡片明确显示凭据与测试连接不可用。
- 既有 A-01 增量测试有过一次偶发时序失败；重跑与最终全量通过，仍建议后续单独观察。

## 8. W3 入口条件

W2 的技术出口已满足：F4/F5 接线、Swift 测试、反方修订、截图与 NOT_RUN 标记齐全。进入 W3 前需要用户明确确认，并保持以下边界：

1. W3 只做 `design/current/changes/AM-041.md` 四节、两份 Skill 的「研究任务」一节与根 SPEC §8.2/CR-2 同步、`IMPLEMENTATION.md` 的实现选择与升级说明。
2. `scripts/validate-design-current.py` 与 C-07 逐字节一致检查在 W3 执行；W2 没有提前写成通过。
3. 不把真实 Folo、RA/RI 或 Quick Look 的 NOT_RUN 带入 W3 冒充完成；真机验收仍留给 W4，且需用户在场。
