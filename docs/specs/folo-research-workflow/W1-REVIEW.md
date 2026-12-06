# W1 实施、测试与评审记录

日期：2026-12-06
执行：Lead 单 agent，`pi / glm-5.4 / digua-4d42a9e9`
供应位置：`b244b1563579cd3cb29db0cc4d404c5b4c6beac2cb60a0ad9a1f126cba43ae36`（已验证的 Mac Mini）
依据：Folo SPEC §16 W1、AM-041，以及 W0 的冻结合同。

## 1. 实际实现

### F1 存储与迁移

- `items.research_json` 接入现有事项读写；撤销快照中的 JSON `null` 视为非研究事项，避免恢复普通事项时误判。
- 候选、收藏的 SQL 读写、按 `folo_ref`/`dedup_key` 查找、列表、计数、更新、删除、Meta 游标与清除全部接入。
- `AppendResearchEventLog`、`EventLogFiltered`、内部 `research` 标记与 `ChangeSet.ResearchItems` 接入；普通活动记录保持原样。
- `data.clear` 删除全部候选、收藏和两个同步 Meta 键；launched 候选继续由外键级联随事项删除。
- 导出升为 v3：包含全部状态候选、收藏、同步游标/时间和 `items[].research`，不包含正文或凭据。

### F2 候选与研究域

- 收藏规范化：标题/作者截断、http(s) URL 白名单与去重键规范化、非 http(s) 链接置空。
- `folo_ref` 精确去重；`dedup_key` 在 new/ignored/launched 组上的抑制语义按 SPEC 执行；同页去重、相似标题聚合和 `ord` 重排已实现。
- `research.list` 两种形态、真实 `total_count`、200 组截断、详情来源上限与 `sources_omitted`。
- `research.launch`：参数校验、来源上限确认顺序、Agent 资格、简报冻结、候选消费、事项创建与时间线原子完成；`research.ignore` 带版本校验。
- `ResearchArtifactValidator`：Markdown 数量、`citations.json` 存在/大小/UTF-8/JSON、schema、item/round、键、重复、F 键归属和外部来源限制；不读取 Markdown 正文、不验证事实、不抓取 URL。
- 研究提交先检查「未验证项：」行，再挂接成果并调用校验器；失败不产生 Submission。
- `items.accept` 时间线记录最近 Submission 的轮次与成果身份。
- 能力协商：hello 声明按连接保存，subscribe 再次求交；CLI hello 声明 `research`，研究事项输出研究块。
- 按连接过滤覆盖：快照、增量、归档、计数、items.get/UI 动作、status、Agent 全部读写路径、研究通知/ack、离开期间汇总、活动日志和客户端持有/跟踪计数。
- 通知汇总先分普通/研究意图，再按目标连接合并；没有合格研究连接时不把研究意图或其汇总标为 pushed。

### F3 mock 与接线

- `internal/sources/folo.Mock` 实现 `CandidateSource`，只访问显式配置的本地合成地址；无地址时保持 unconfigured，不访问网络。
- `LOOPBACK_FOLO_BASE_URL` 仅在同时设置 `LOOPBACK_DIAG_DIR` 时生效，且必须是 http(s) 地址。
- 五个静态键已登记并校验：同步间隔、请求超时、页大小、最大页数、研究来源上限。
- `EnsureBuiltin(src_folo)`、同步循环、暂停/恢复、错误状态和退避、来源快照与 `status` 已接线。
- mock 错误区分鉴权、无效响应和临时故障；凭据读取仍没有真实实现，不读取真实账号或秘密。

## 2. 实际检查

1. 完整检查：`LOOPBACK_CHECK_LOG=/tmp/loopback-w1-check.log scripts/check.sh`，结果 `check: all passed`。包含 gofmt、go vet、全量 Go `-race`、分层、图标资源、Swift 构建与 194 项 Swift 测试。
2. W1 定向 `-race`：候选摄入/聚合/快照、发起/忽略/验收、提交校验顺序、连接过滤、通知路由与 ack、迁移/清除/导出、mock 合同、CLI hello/研究输出，全部通过。
3. 真实测试进程回归：`TestE2E04Undo`、`TestE2E07ExportClear`、`TestE2E09Plaintext` 通过；未重启真实 App/daemon，未在本机真实 Loopback 数据库上执行 v4 迁移。
4. `scripts/layering.sh` 通过。候选合同类型放到无内部依赖的 `protocol`，`sources` 保留原类型别名，避免 `core -> sources` 的违规依赖。
5. JSON 解析、`git diff --check` 和根 SPEC 未改检查通过。

检查中修正的问题：撤销恢复普通事项时 JSON `null` 被误判为研究简报；旧测试替身缺少 `ListItems`；研究汇总未投递时不应推进 dropped 事务；候选合同造成的分层违规。均已修正后重跑通过。

## 3. 对抗式评审

评审者：已有 Orca Worker「独立反方评审」，实际模型 `pi / deepseek-flash`（DeepSeek V4 Flash），只读评审，不承担实现，不新增 Worker。

首轮发现 1 个阻断、2 个重要问题，均已由 Lead 修正：

| 发现 | 修订与证据 |
|---|---|
| W1-01 研究汇总只分不合 | 新增 `SameTarget` 目标判断；普通/研究意图指向同一订阅时，在离开期间、digest、DND 汇总生成阶段合并为一条，不再分别投递。新增 `TestAM041SameTargetCombinesResearchAndOrdinarySummary` 与 `TestAM041SeparateTargetsKeepDistinctSummaries`。 |
| W1-02 同步收尾覆盖暂停 | `finishSync` 与 `syncError` 写回前检查 paused/unconfigured/removed；新增 `TestAM041PauseDuringSyncIsNotOverwritten`，覆盖成功收尾与错误路径。 |
| W1-03 退出门测试缺口 | 新增 `TestFoloBaseURLFrom`、`TestAM041CandidateViewTruncatesAt200`、`TestAM041CandidateSummaryAndDetailByteBudget`；分别覆盖测试地址门控、200 组截断/真实计数、200×20 摘要与详情字节预算。 |

次要项处理：未声明连接的 feature 检查移到 Validate 首行；重复 `citations.json` 改用闭集内 `citations_invalid_json`，标题只要求字符串；`go mod tidy` 将 `golang.org/x/text` 列为直接依赖；归档在分页前过滤研究事项；「未验证项：」冒号后为空不再通过。候选详情/快照的逐组 SQL 和聚合全量扫描记为性能风险，未声称已优化。

首轮完整检查日志为 `/tmp/loopback-w1-check.log`；修订后再次运行完整检查，结果仍为 `check: all passed`。

状态：复核完成。评审者逐条核销 W1-01/02/03，未发现新的阻断或重要问题；另定向运行 4 组 `-race` 测试确认修订通过。首轮完整检查日志为 `/tmp/loopback-w1-check.log`。

复核后的次要项处理：修正本文的依赖说明；补充 digest、DND 同目标合并用例，以及 `hub.SameTarget` 在“旧 App + 新 App”订阅组合下的 RPC 集成用例。

已知行为与后续记录：
- 合并汇总标记为研究意图；若之后合格连接消失，合并中的普通事项也会随研究一起等待合格连接，不会降级混入旧 App 汇总。这是有意的隐私取舍。
- 重复 `citations.json` 当前使用闭集内的 `citations_invalid_json`；后续如需精确语义，可通过 AM 增加 `citations_multiple`。
- 候选详情/快照逐组读取收藏、聚合扫描全部 new 候选，已记录为性能风险，未声称优化。

最终完整检查仍为 `check: all passed`。

## 4. 未完成与限制

- 没有进入 W2：生产 Popover、设置卡片、App 运行时 hello/subscribe 声明、候选模型应用、导出校验接受 v2/v3 均未实现。
- 旧 App 读取新服务导出 v3 的明确失败仍是已知限制，不能静默省略研究数据。
- 真实 Folo API、凭据形态、分页限流、上游更新/删除语义仍为 `OPEN`；本轮只有合成 mock 和合同测试。
- RA/RI、真实成果预览、真实账号连接和遗留并发故障注入均未执行，不写成通过。
- 为 NFKC 标题规范化引入 `golang.org/x/text v0.3.3`；`go mod tidy` 后列为直接依赖，未升级其他依赖。

## 5. W2 准入

W1 的实现和自动化退出门已满足；独立反方复核已关闭 W1-01/02/03，未发现新的阻断或重要问题，W2 技术准入满足。当前不开始 W2，等待用户确认。
