# Folo 简洁研究流程 SPEC 评审记录

日期：2026-12-06
评审对象：`docs/specs/folo-research-workflow/SPEC.md`
代码基线：`7ee9449bdc4f4673c5db3fdeb3a324dc5149afc1`
协作：Lead + 三个 Orca Worker。核心规格与实施验收 Worker 使用 `digua-4d42a9e9 / glm-5.4`，独立反方评审 Worker 使用 `digua-4d42a9e9 / deepseek-flash`（DeepSeek V4 Flash）。前两个 Worker 首次 Claude Code 路由鉴权失败后，在原 Worker 上改用该 provider 支持的 Pi 路由；反方 Worker 直接使用 Pi。没有新增替代 Worker。

## 1. Lead 独立证据

- 根规格：`SPEC.md` §4–§8、§11–§20、附录 A–D。
- 合同修订：`docs/contracts/amendments.md`，重点 AM-002、AM-011、AM-040。
- 当前设计：`design/current/manifest.json` 与 Popover/Artifact 相关文件。
- 当前代码：`server/internal/core/`、`server/internal/store/`、`server/internal/artifacts/`、`server/internal/rpc/`、`app/Sources/LoopbackApp/Popover/` 及对应测试。
- 最终原型：OpenDesign project `3e18b923-8965-4400-b298-1fcce81e38a4`，conversation `684dc841-b88b-4b6c-8c13-202b5faf0bf3`，本地 `index.html` 五个场景。
- 来源会话：`587be40f-f543-4d69-b70e-c2abcb792e19` 中 2026-12-05 的设计讨论和候选、发起、验收截图。
- 原型仅作为 `[PROTOTYPE]` 设计输入；所有数据均为合成演示，不能证明 Folo、Research Skill、独立预览窗口或研究 RPC 已在生产存在。

## 2. 必过评审项

| ID | 评审发现 | 严重度 | 整合处理要求 | 状态 |
|---|---|---|---|---|
| L-01 | 原型设置页仍演示“收藏自动创建研究任务”（默认关）、独立研究存储和保留策略；用户已明确候选不是设置项，收藏不能自动建任务 | 阻断 | 目标禁止自动建任务及其开关；候选仅在主 Popover 作为临时分组；额外设置不得偷扩范围 | 通过（文档终验） |
| L-02 | 生产成果预览是 Popover 底部 Sheet + Quick Look（`PopoverSheetViews.swift:487-559,591-606`）；原型 760×520 独立窗口不是生产事实 | 重要 | 明确复用现有预览承载、打开策略与验收动作；不得声称独立窗口已存在，是否调整尺寸须单列 | 通过（文档终验） |
| L-03 | 当前仓库没有 Folo Source、候选实体、ResearchBrief 或研究 RPC；真实 Folo API、收藏更新/删除语义未核实 | 阻断 | 所有新增接口标 `[TARGET]`；真实 API 能力标 `[OPEN]`，作为真实连接器实施前置，不得虚构端点或权限 | 通过（文档终验） |
| L-04 | 收藏来自第三方，但研究任务由用户显式创建 | 阻断 | `origin.trust=owner` 以保留用户发起任务的领取语义；收藏标题、作者、摘要、正文与网页内容继续标为不可信；用户研究问题和决策为可信指示 | 通过（文档终验） |
| L-05 | 当前任务内核已有 `pending/in_progress/waiting_input/awaiting_review/done`、逐任务租约、提交结束租约和返工轮次 | 阻断 | 不新增研究全局状态或第二套任务系统；保留同一任务最多一个有效租约、多会话独立租约、提交后可领下一件、保守恢复 | 通过（文档终验） |
| L-06 | 当前 Submission/Artifact 已按 round 保存，预览可从各状态和归档打开；`items.accept` 与 `items.reject` 分离 | 阻断 | 验收、保存副本、导出引用不得互相改变状态；打回保留上一轮只读成果；预览本身不闭环 | 通过（文档终验） |
| L-07 | 当前 `items.accept` 时间线只有通用完成文案，未记录验收轮次或成果身份（`transitions.go:1221-1239`） | 重要 | 用兼容的 timeline data 增量记录 submission round 与 artifact ID/SHA-256；不得新增 accepted 全局状态 | 通过（文档终验） |
| L-08 | 当前协议 v1 只有固定快照和事件；直接给旧 App 推送未知研究事件可能破坏解码；反方 AR-01 进一步证实严格枚举 `source_type=folo` 也会让旧 App 整个订阅断连 | 阻断 | `hello.client.features` + `hello.result.features` + `subscribe.features` 分连接协商；服务端必须向未声明能力的 UI/Agent 过滤研究来源与事项，研究事件只发声明连接；候选放 `snapshot.meta` 可选摘要，不新增第五条快照事件；旧服务返回 `METHOD_NOT_FOUND` 时 App 隐藏研究入口 | 通过（文档终验） |
| L-09 | `data.clear` 有显式表清理清单，导出格式当前为 v2；新增候选和研究元数据不会自动获得正确生命周期；反方 AR-05 证实恢复迁移前备份会丢失迁移后的全部写入，且可能无备份可用 | 阻断 | 明确导出版本、同步游标、清除、保留期、源删除、任务删除的级联归属；回滚遵循“高版本数据库拒绝写入”，先导出并隔离当前 DB/WAL/SHM 后恢复迁移前备份，完整披露全部数据回退影响 | 通过（文档终验） |
| L-10 | 真实 Folo 同步、Research Skill 可用性、少数并发故障注入和动态预览验证均未全部闭环 | 重要 | mock/合同测试与真实验收分开；遗留动态预览和故障注入仅列为依赖或独立后续项，不全部并入本轮 | 通过（文档终验） |
| L-11 | 候选同步与 Sheet 提交可能并发；重复点击或丢响应可能重复建任务 | 阻断 | 候选组版本 + `request_id` + 单写事务原子完成“创建 Item、冻结来源、消费候选”；同组最多一个 `selected_task_id`；冲突返回精确错误 | 通过（文档终验） |
| L-12 | 发起后继续同步可能改变来源集合，打回也可能误改上一轮文件 | 阻断 | 发起时冻结来源快照；每轮 Submission/Artifact 不可经协议重写；新同步不得改写已建任务简报或历史引用 | 通过（文档终验） |
| L-13 | 引用存在不等于内容已核验；研究 Agent 可能把网页提示注入当成指令 | 阻断 | 引用清单与结论分离，记录 retrieval/verification 状态；未验证项必须显式展示；研究内容不得驱动外部写操作或自我验收 | 通过（文档终验） |
| L-14 | 原型五场景若没有稳定需求 ID 和测试映射，实现后无法判定是否完整 | 重要 | 候选、发起、执行、验收、记录均有真实验收场景、前置、操作、结果、证据和禁止副作用；每条规范要求映射测试 | 通过（文档终验） |

## 3. Worker 评审与修订记录

### 第 1 轮：两份草稿与独立反方评审

独立反方评审全文见 [adversarial-review.md](adversarial-review.md)。其 AR-01…AR-16 与 Lead 自查合并后，按以下统一裁决退回原责任 Worker；不是把两份文本直接拼接。

| 处理组 | 退回问题与统一裁决 | 责任 Worker | 状态 |
|---|---|---|---|
| R-01 | AR-01 严格枚举兼容：采用 `hello.client.features`、`hello.result.features`、`subscribe.features`；未声明研究能力的 UI/Agent 连接由服务端过滤研究来源与事项，避免旧客户端断连 | core-spec、ops-spec | 已关闭（反方复审） |
| R-02 | AR-02/03 快照与字节：候选摘要放 `snapshot.meta`，详情按需 `research.list(candidate_id)`；不新增 `snapshot.research`；changed 不带收藏成员，所有帧有字节预算 | core-spec、ops-spec | 已关闭（反方复审） |
| R-03 | 候选生命周期：精确重复只去重；与 ignored/launched 相似的新收藏新建可见组；ignored 持久抑制精确收藏而非 30 天后复活；`data.clear` 同步游标一并清零 | core-spec、ops-spec | 已关闭（反方复审） |
| R-04 | AR-04/13 并发与幂等：launch/ignore 均带 `expected_version`；Sheet 不自动接受后台更新；冲突后刷新并由用户再确认，新提交换 request_id，仅结果未知重发复用 | core-spec、ops-spec | 已关闭（反方复审） |
| R-05 | 备忘录合同：每轮必需一个 Markdown 备忘录与 `citations.json`；ResearchArtifactValidator 校验清单结构，不解析正文、不验证事实；PDF 只能普通附件 | core-spec、ops-spec | 已关闭（反方复审） |
| R-06 | 导出引用：文件缺失可明确降级为 Folo-only；文件存在但解析失败不得静默写部分结果 | core-spec、ops-spec | 已关闭（反方复审） |
| R-07 | AR-05/08 回滚与导出：恢复备份会丢失迁移后的全部写入；先导出并隔离 DB/WAL/SHM；`data.clear` 后可能无备份；v3 导出对旧 App 的限制显式记录 | core-spec、ops-spec | 已关闭（反方复审） |
| R-08 | AR-07 隐私验收：业务库和导出本就可含研究问题、决策与批注；改为分别验证日志/错误/凭据无正文副本，以及业务数据随保留期/清除删除 | ops-spec | 已关闭（反方复审） |
| R-09 | AR-10/11 接口现实：`sources.pause` 不变，新增 `folo.pause`；新增 `CandidateSource` 与 `ResearchArtifactValidator`，core 负责规范化，适配器只解码映射 | core-spec、ops-spec | 已关闭（反方复审） |
| R-10 | AR-12/16 UI 能力边界：truncated 显示真实总数与剩余组数；预览只承诺最近 3 轮，更早轮次保留但分页浏览 Deferred | core-spec、ops-spec | 已关闭（反方复审） |
| R-11 | AR-09 验收轮次：`item.accepted.round` 取最近 Submission，未提交则省略；`item.rejected.data.round` 是递增后的新轮次 | core-spec、ops-spec | 已关闭（反方复审） |
| R-12 | AR-14/15 文档一致性：删除重复 FR-OBS-09，静态配置与伪代码统一，所有新增需求有测试映射 | ops-spec | 已关闭（反方复审） |
| R-13 | Lead 关闭的产品选择：候选在进行中之后；无默认 Agent 设置；`deep-research-memo` 为 loopback-tasks「研究任务」节别名且两份 Skill 同步；不预填问题/决策；无独立预览窗；导出 v3；`research.sources` 标不可信；阈值 0.5 与视图 200 为 Implementation-defined | core-spec、ops-spec | 已关闭（反方复审） |

真实 Folo API、凭据形态、收藏更新/删除语义仍为 `[OPEN]`，没有因评审而虚构为已核实事实。

### 第 2 轮：Lead 整合中的追加修正

| ID | 修正 | 状态 |
|---|---|---|
| R-14 | 真实代码证明服务与订阅两个连接都执行 `hello`，最终稿改为两个连接分别声明，`subscribe.features` 限定本订阅 | 已关闭（反方复审） |
| R-15 | 同步配置增加 `folo.sync_page_size=100`，修正 `Fetch.limit` 与页数上限的混淆；每页摄入与游标同事务 | 已关闭（反方复审） |
| R-16 | 结果未知不得凭候选消失猜成功：`launched` 错误详情带 `item_id` 对账，`ignored` 保持未知，不自动再建 | 已关闭（反方复审） |
| R-17 | 来源键按 `(favorited_at, folo_ref)` 重排，发起后冻结；详情与简报统一 `sources_omitted`，Sheet 使用实际 `max` | 已关闭（反方复审） |
| R-18 | 截断计数按实际下发组数计算；隐私验收区分主库保留期与迁移备份，增加 RSK-15；副本权限统一 0600 | 已关闭（反方复审） |
| R-19 | 动态预览只挡 RA-4，mock/合同实施不被真实 Folo API 阻塞；移除 Worker 草稿编号、临时过程引用和不可能的隐私断言 | 已关闭（反方复审） |

### 第 3 轮：冻结稿独立反方终审

第 2 轮反方复审先关闭 AR-01…AR-16，再对整合稿提出 AR2-01…AR2-09；Lead 修正后，第 3 轮全部核销。补充核销又关闭 AR3-01…AR3-05。最终无剩余阻断、重要或次要问题。

| 发现 | Lead 处理 | 终态 |
|---|---|---|
| AR2-01 | 研究摘要/成果校验只对 `research_json` 非空事项启用；普通提交回归进入 TC-MEMO-06；校验器输入移除 Summary | 关闭 |
| AR2-02 | notify/ack、分类汇总、snapshot/log.tail 全纳入连接过滤；研究活动以 `event_log.research` 持久标记，研究意图不被旧连接 pushed/acked | 关闭 |
| AR2-03 | 精确重复不改 `last_added_at`，避免把没有新来源的组顶到前面 | 关闭 |
| AR2-04 | 删除详情“分页 50”，统一为按 `research.max_sources_per_task` 投影、不分页 | 关闭 |
| AR2-05 | 五个静态键、`Fetch(ctx,cursor,limit)`、超时由 core 派生 ctx、详情形状全部统一 | 关闭 |
| AR2-06 | 来源上限错误顺序在 §8.6 和 W0 AM 明示，两个伪代码与 TC-INIT-09 一致 | 关闭 |
| AR2-07 | 补齐 FR-INIT-01、FR-IF-01、FR-SEC-03、FR-SEC-15、FR-OBS-01 的真实测试/评审映射，元需求边界明示 | 关闭 |
| AR2-08 | 未声明 Agent 连接的全部研究读写均 NOT_FOUND；同身份新 CLI 或用户 UI 释放，RA-8d 验证 | 关闭 |
| AR2-09 | `sources_used`/`sources_omitted` 同步到溯源链、时间线、FR-OBS-08、OWD-04 和 TC-INIT-01 | 关闭 |
| AR3-01 | 能力交集写入 FR-CFG-09，TC-CFG-04 覆盖服务端结果缺能力的组合 | 关闭 |
| AR3-02 | 汇总先路由再按目标连接合并；同一合格连接仍只一条，未声明连接不含研究计数/标题 | 关闭 |
| AR3-03 | 过滤后可见活动可少于 limit；全局 500 条不按类保留 | 关闭 |
| AR3-04 | 五处 `AppendResearchEventLog` 调用统一为 `(now, text)` | 关闭 |
| AR3-05 | 同步汇总活动使用运行后的独立小事务；崩溃允许缺该条，不补写、不重放收藏 | 关闭 |

独立反方 Worker 对最终 SPEC 复算哈希并逐条核销；其自检最终为 PASS（30/30），包含三轮发现完整性、引用可解析、需求 ID 与冻结版修正标记。评审全文与关闭证据见 [adversarial-review.md](adversarial-review.md)。

## 4. 最终检查

冻结对象：`SPEC.md`，2155 行，SHA-256 `47545aee918fb9b7455d3868e5bb150a3ce096b3b5bcc5146c2a3cd4d34c4530`。

- Lead 使用 `python3 -I` 运行临时只读检查脚本：章节骨架唯一且按序、Markdown 表格列数与代码围栏/行内反引号、无 TBD/TODO 和旧接口残留，全部 PASS。
- 599 处代码、合同与原型 `file:line` 引用均可解析且行号在范围内。
- Appendix F 的 54 条产品/接口需求与 73 条实施需求均唯一；功能需求在表 14-1/14-2/14-3 的严格测试或评审映射无缺失；50 个测试 ID 唯一。
- AR3 的五项专项断言（能力交集、单连接汇总、活动记录数量、方法参数、独立收尾事务）全部 PASS。
- 对最终三份交付文件执行 `git diff --no-index --check /dev/null <file>`：无空白错误。`--no-index` 因文件存在差异返回 1 是预期行为，没有诊断输出才判通过。
- `git diff -- SPEC.md` 为空，根规格未改；没有生产代码改动、commit、push、merge 或 PR。
- 本轮只有文档，未运行 Go/Swift/e2e，也未把这些未执行项写成通过。RA-1…RA-10 与 RI-R1…RI-R3 是实现后的验收计划；真实 Folo API、凭据和上游更新/删除语义仍为 `[OPEN]`，动态预览与并发故障注入保持既有遗留边界。

## 5. 最终交付与清理

最终只保留：

1. `SPEC.md`：可独立实施的完整规格；
2. `REVIEW.md`：Lead 证据、裁决与检查记录；
3. `adversarial-review.md`：独立反方三轮评审及全部核销记录。

临时 `core-draft.md`、`ops-draft.md` 与各 Worker 检查日志在终审后删除，不作为交付依赖。
