# Folo 研究流程 SPEC · 反方评审（第 1 轮）

Status: 独立反方评审 v1（2026-12-06）
代码基线：`integration/d6671b4-mbp`，HEAD `7ee9449bdc4f4673c5db3fdeb3a324dc5149afc1`
评审身份：反方 Worker。本文件不写替代草稿，不修改 `SPEC.md`、`REVIEW.md`、`core-draft.md`、`ops-draft.md`、任何代码或模型配置。

## 0. 覆盖范围、版本钉定与读法

| 材料 | 本轮定稿依据的版本 | 说明 |
|---|---|---|
| `docs/specs/folo-research-workflow/core-draft.md` | **1057 行，sha256 `d5e2fc41…`（评审期间未变）** | 全文审查；本稿的行号以它为准 |
| `docs/specs/folo-research-workflow/ops-draft.md` | **875 行，sha256 `92523a4f…`** | Worker 2 在评审期间连续修订（835 → 853 → 857 → 875 行，行数不变时内容也变过），并已吸收本评审的多数发现。**因为它仍在变动，对它的引用一律用章节与条目 ID（如 `§15.7 RA-7`、`FR-OBS-11`）定位，不用行号**；core-draft 在评审期间未变，仍按行号引用 |
| `docs/specs/folo-research-workflow/REVIEW.md`（L-01…L-14） | 已读 | 作为判据，不评审其本身 |
| 整合稿 `docs/specs/folo-research-workflow/SPEC.md` | **仍只有 109 行骨架目录** | **本轮未审整合稿**；Lead 交付后需另做一轮复审 |

读法说明：整合稿的 §4–§8 会以 `core-draft.md` 为底稿，§9–§17 以 `ops-draft.md` 为底稿。因此**只被 ops 修好、core 仍是旧写法的条目，依然会以“照 core 抄”的方式进入整合稿**——这类条目保留为发现，并在“状态”里写明“ops 已修，core 未修”。已经两边都修好的条目不再重复，集中列在 §3 的“已吸收”表里。

严重度：**阻断**＝照稿实施会产出不可用系统；**重要**＝可实施但会产生兼容、数据、验收或流程缺陷；**次要**＝局部错误或缺失，修法明确。
状态：**已证实**（有代码或合同证据，不做实验也能判定）／**需验证**（有具体怀疑点但缺运行证据）。

---

## 1. 阻断（1 条）

### AR-01 旧 App 遇到新枚举值会整体断连，core 稿仍写着“旧 App 不受影响”

- 严重度：阻断（已证实）
- 状态：**ops 已修（`FR-CFG-13`、`OP-21`），core 未修**
- 位置：`docs/specs/folo-research-workflow/core-draft.md:34`（G-6“旧 App、旧服务不受影响”）、`:849`（“旧 App 的 `subscribe({})` 不带能力……`ItemView`、`TaskView` 的可选字段被忽略”）；对照已修版本 `docs/specs/folo-research-workflow/ops-draft.md` §9.6 FR-CFG-13、§13.10、附：未决项 OP-21
- 证据：`app/Sources/LoopbackClient/Protocol/Enums.swift:52-57`（`SourceType` 只有 manual/cli/feishu/agent）、`app/Sources/LoopbackClient/Protocol/Enums.swift:288-292`（`SourceViewType` 只有 manual/cli/feishu）、`app/Sources/LoopbackClient/Protocol/Types.swift:67`（`Origin.sourceType: SourceType`）、`app/Sources/LoopbackClient/Protocol/Types.swift:725`（`SourceView.type: SourceViewType`）、`app/Sources/LoopbackClient/Connection/RPCChannel.swift:204-214`（事件解码失败即 `throw malformedLine`，订阅连接随之关闭）、`SPEC.md:612`（“MUST 忽略未知字段”只覆盖字段）、`SPEC.md:319`（`Source.type` 取值域）
- 失败场景：这两处枚举在 Swift 里是 `String` 原始值的严格 `Codable`，未知值抛 `dataCorrupted`；`RPCChannel.handleLine` 把它当畸形行抛出，连接关闭。服务升级并写入 `src_folo` 之后，旧 App 收到 `snapshot.meta`（`sources[].type="folo"`）就断连重试，界面长期停在“本地任务服务未运行”；只要存在一件研究事项，`origin.source_type="folo"` 会让 `snapshot.items`、`items.get` 一起失败。这不是“少一个研究入口”，是整个列表不可用，REVIEW L-08 因此不成立。能力协商只挡“研究事件”，挡不住 `snapshot.meta` 里那行来源——它对所有订阅者都发。ops 已经承认“枚举值不是字段”，但 core 的 §8 没有这条。
- 建议修法：整合稿必须采用 ops 的 `FR-CFG-13`，并给出唯一裁决（客户端把未知枚举解码成 nil 并保留原字符串，或服务端对未声明能力的连接过滤 `src_folo` 与研究事项）。同时改 `SPEC.md:228`、`:319`、`:708` 的取值域、`server/internal/protocol/decode.go:143`、`:157` 的 `wireEnums` 与双端金样例；RA-8a 必须留下一条“只换服务、不换 App”的真机证据。

---

## 2. 发现（重要 7 条，次要 8 条）

### AR-02 `snapshot.research` 会打破 §6.6 的四步快照序列，core 稿仍把它写成第五条快照事件

- 严重度：重要（已证实）
- 状态：**ops 已改（`OP-19`：放进 `snapshot.meta` 可选字段），core 未改**
- 位置：`docs/specs/folo-research-workflow/core-draft.md:718`（“在 `snapshot.meta` 之后、`snapshot.end` 之前发出”）；对照 `docs/specs/folo-research-workflow/ops-draft.md` §13.10、附：未决项 OP-19
- 证据：`SPEC.md:815-820`（快照固定四步，`snapshot.end` 为第 4 步）；`server/internal/rpc/subscribe_test.go:57-62`（`applySnapshot` 断言 `evs[len-2] == snapshot.meta`，否则 `bad snapshot framing`）
- 失败场景：按 core 插入第五种快照片段，现有 `applySnapshot` 与所有复用它的用例立刻失败；§6.6 未授权这一步，core 的 AM 清单只写“两个事件”，没写“改快照序列”。旧 App 本身能容忍未知事件名（`app/Sources/LoopbackClient/Model/SnapshotAccumulator.swift:81-88`），但不能容忍严格测试与 §6.6 被悄悄改掉。
- 建议修法：整合稿采用 ops 的 OP-19——候选放 `snapshot.meta` 的可选字段，序列不变，能力协商只控制“发不发这个字段”；若坚持新事件，就必须在 AM 里显式改 §6.6 与 `subscribe_test.go` 的断言。

### AR-03 候选事件没有字节预算，core 稿的“整表替换”会撞 1 MiB 行上限

- 严重度：重要（已证实）
- 状态：**ops 已加（`FR-OBS-11`、`F45`、`TC-ERR-04`），core 未加**
- 位置：`docs/specs/folo-research-workflow/core-draft.md:348`（I-R-8 只限 200 组）、`:719`（“整表替换”）；对照 `docs/specs/folo-research-workflow/ops-draft.md` §10.1 FR-OBS-11、§11.2 F45、§14.2 TC-ERR-04
- 证据：`SPEC.md:597`（“必须分页或分片……MUST NOT 发出超限的行”）、`SPEC.md:838`（订阅缓冲溢出即断开）、`server/internal/protocol/events.go:31-32`（既有预算：每片 200 条、512 KiB）
- 失败场景：`ResearchCandidateView` 每组携带全部成员来源（`favorites[]`），成员数没有上界（相似标题不断并入，`docs/specs/folo-research-workflow/core-draft.md:380-388`）。200 组 × 每组十余条来源 ×（标题 ≤120 + 作者 ≤80 + URL + 时间）即可超过 1 MiB。超限时服务端要么发不出这一行，要么让订阅断开，而且每次同步提交都会重放一次。
- 建议修法：整合稿采用 ops 的形态——`research.changed` 只带组摘要，来源由 `research.list({candidate_id})` 按需取并限长；快照里的候选分片沿用 200 条/512 KiB，并保留 `TC-ERR-04` 的 200 组 × 20 来源测试。

### AR-04 发起失败后的 `request_id` 生命周期，core 稿仍然缺；按 core 的写法会把用户锁在面板里

- 严重度：重要（已证实）
- 状态：**ops 已加（`FR-ERR-03` 末句），core 未加**
- 位置：`docs/specs/folo-research-workflow/core-draft.md:491`（“`retryable=false` 的错误也被缓存”）、`:749`（“提交用最新值”）、`:880`（冲突后“用最新数据重画，不清草稿”）；对照 `docs/specs/folo-research-workflow/ops-draft.md` §11.3 FR-ERR-03、§11.2 F30/F31
- 证据：`server/internal/core/idempotency.go:99-142`（不可重试错误与幂等记录同事务提交）、`server/internal/core/idempotency.go:144-148`（同 `request_id` 但参数指纹不同 → `BAD_REQUEST(field=request_id)`）、`server/internal/protocol/errors.go:50`（`VERSION_CONFLICT` 为 `retryable=false`）
- 失败场景：Sheet 打开后一组相似收藏并入 → 点创建 → `VERSION_CONFLICT`（已按 `request_id` 缓存）→ 按 prompt“重画、不清草稿”再点创建。若沿用同一 `request_id`，`expected_version` 变了 → 指纹不符 → `BAD_REQUEST(request_id)`，用户被困在同一张面板里；core 的 §8.6 只写了 `VERSION_CONFLICT` 的文案，没写换 id。
- 建议修法：把 ops 的那句写进整合稿的 §5.7 与 §8.2——“每次点创建生成新 `request_id`，只有结果未知时才复用”，并在 §8.6 与 RA-2 负向路径里点名这条。

### AR-05 回滚的数据影响被低估：恢复迁移前备份等于回到迁移时点；core 的步骤还缺 WAL/SHM

- 严重度：重要（已证实）
- 状态：**两稿都仍低估**
- 位置：`docs/specs/folo-research-workflow/core-draft.md:854`（“回滚会丢失 v4 期间产生的候选与研究事项，其余数据不受影响”、“App 回滚不需要额外步骤”）；`docs/specs/folo-research-workflow/ops-draft.md` §11.2 F35、§16.4 RSK-03
- 证据：`SPEC.md:1551-1553`（迁移前 `VACUUM INTO` 备份、只留 3 份）、`SPEC.md:1583-1589`（`data.clear` 删除全部备份）、`SPEC.md:1543`（WAL 与外键开启）、`server/internal/store/migrate.go:383-396`（备份文件名与时机）、`server/internal/store/purge.go:116-134`
- 失败场景：v4 迁移后正常运行一周，期间产生普通任务、问答、提交与验收记录；按 RSK-03 恢复迁移前备份 → 这一周的所有数据消失（不只是候选与研究事项），`artifacts/` 下无记录的成果文件会在下次启动对账按 F14 被删除。core 的步骤没有删 `-wal`/`-shm`，直接替换 `.db` 会把新库残留的 WAL 叠到旧库。用户若在回滚前做过 `data.clear`，备份已被删除，回滚路径根本不存在。
- 建议修法：写成“迁移前备份是迁移时点的快照，回滚＝回到那个时点，迁移后的一切都会丢”，把“回滚前先 `data.export`”列为前置步骤；补删 `loopback.db-wal`、`-shm`；在 Appendix C 加“`data.clear` 会删除迁移备份，清除后不能再回滚”。

### AR-06 `data.clear` 之后的同步游标只有 ops 写了，core 缺；按 core 的 §8.4 会让历史收藏永不重现

- 严重度：重要（已证实）
- 状态：**ops 已写（`F40`、`TC-PERS-02`），core 未写**
- 位置：`docs/specs/folo-research-workflow/core-draft.md:421`（“之后适配器重新同步时，这些收藏会重新成为 `new` 候选”）、`:835`（清除清单只加两张新表）；对照 `docs/specs/folo-research-workflow/ops-draft.md` §11.2 F40
- 证据：`SPEC.md:1590`（`data.clear` 保留 Meta）、`server/internal/store/purge.go:116-134`（`ClearAll` 明确保留 Meta，`next_item_seq` 在其中）
- 失败场景：core 没写游标存哪里。最自然的落点是 Meta（会被 `ClearAll` 保留），于是清除后适配器从旧游标继续增量同步 → 历史收藏永远不会再成为候选，与 core §5.4 的“重新成为 `new` 候选”相反，用户也看不出区别。
- 建议修法：整合稿明确游标是 `folo_sync_state` 表（或 Meta 里带前缀的键），写清写入事务与 `data.clear` 的删除项，并保留 ops 的“清除 → 重新同步 → 收藏回来”测试。

### AR-07 RA-7 与 DoD-16 的隐私断言不可满足：研究问题就是事项标题，打回批注就是 `rework_feedback`

- 严重度：重要（已证实）
- 状态：**ops 仍未改**
- 位置：`docs/specs/folo-research-workflow/ops-draft.md` §15.7 RA-7、§17.4 DoD-16；对应设计要求见 `docs/specs/folo-research-workflow/core-draft.md:484-486`（`title=研究问题`、`summary=决策`）、`:187`（打回原因与批注存 `items.rework_feedback`）
- 证据：`SPEC.md:221`（`title` 落 `items.title`）、`SPEC.md:241`（`rework_feedback` 1–1000 字符，落库）、`SPEC.md:1584-1587`（导出含 `items` 与时间线）、`server/internal/core/datalife.go:176-186`（`ExportItem` 内嵌 `ItemView`）
- 失败场景：对数据目录做全文检索必然命中 `items.title`、`items.research_json`、`items.rework_feedback`，RA-7 永远 FAIL；为了让它通过，只能把断言放宽，隐私门槛随之失效。
- 建议修法：拆成两条可自动化的断言——(a) 服务日志、活动记录、错误信息、凭据文件里没有研究问题/决策/收藏标题与 URL/打回批注的副本；(b) `items.*` 与 `research_json` 的存续是设计要求，改为验证“随事项删除与保留期消失”（导出前后对比 + 清理后查询）。

### AR-08 导出升 `version:3` 会让未升级或已回滚的 App 导出失败，而 core 说“App 回滚不需要额外步骤”

- 严重度：重要（已证实）
- 状态：**ops 已写（W2 接受 2 和 3），core 未写**
- 位置：`docs/specs/folo-research-workflow/core-draft.md:834`、`:854`；对照 `docs/specs/folo-research-workflow/ops-draft.md` §11.4 FR-ERR-07、§16.2 的 W2 条目、附：未决项 OP-15
- 证据：`app/Sources/LoopbackApp/Settings/SettingsExport.swift:35-45`（`expectedVersion = 2`，精确比对，不等就抛 `invalidDocument`）、`SPEC.md:1579-1582`（导出格式冻结为 `version:2`）
- 失败场景：只回滚 App（core 说无需额外步骤）或服务端先升级时，用户点“导出全部数据” → 分片拼完后校验失败 → 导出整体不可用，而这正是 `data.clear` 之前最需要备份的时刻。
- 建议修法：把“App 校验接受 2–3”写成 W0/W2 的硬性条目（属于只增不改），Appendix C 记一条“导出格式升版必须与 App 同步发版”；RA-5 增加一次“App 未升级时导出”的负向期望。

### AR-09 `items.accept` 允许从 `todo` 验收，core 的 `data.round` 可能指向一个从未提交的轮次

- 严重度：次要（已证实）
- 状态：**ops 已改（`data{round: 最近一次 Submission 的轮次…}`），core 未改**
- 位置：`docs/specs/folo-research-workflow/core-draft.md:662`、`:703`（`data.round` 等于被验收轮次）；对照 `docs/specs/folo-research-workflow/ops-draft.md` §13.5
- 证据：`server/internal/core/transitions.go:1223-1224`（`Accept` 的前置状态是 `awaiting_review` **或** `todo`）、`:1229-1233`（时间线文案与 `nil` data）
- 失败场景：研究事项在 `pending` 时用户点「我自己处理」→ `todo` → 「标记完成」→ 写入 `item.accepted{round:1, artifacts:[]}`，但第 1 轮从未提交。导出后读记录的人会以为第 1 轮有成果却丢了；`round>1` 的 `todo` 事项同样。
- 建议修法：整合稿采用 ops 的写法（记录最近一次 Submission 的轮次，从未提交时省略），并加“无成果验收”的文案。

### AR-10 `sources.pause` 对内置来源不可用，core 仍把它当既有行为的扩展

- 严重度：次要（已证实）
- 状态：**ops 已提（`OP-20`），core 未改**
- 位置：`docs/specs/folo-research-workflow/core-draft.md:287`、`:725`（§8.5 冲突表）；对照 `docs/specs/folo-research-workflow/ops-draft.md` §9.4、附：未决项 OP-20
- 证据：`server/internal/core/sources.go:329-354`（`Pause` 先调 `requireCLISource`）、`server/internal/core/sources.go:398-407`（只接受 `src_cli_` 前缀）、`SPEC.md:800`（“用于命令行来源”）、`server/internal/protocol/methods.go:74`（`feishu.pause` 是独立方法）
- 失败场景：按 core 实现要在 `sources.pause` 里绕过 `requireCLISource`，等于给一个只服务 CLI 来源的 UI 方法开双语义分支；两稿合并后容易出现“设置页有暂停按钮、后端没有对应方法”。
- 建议修法：照 `feishu.pause` 的先例新增 `folo.pause`（或 `research.set_sync`），保留 `sources.pause` 的 CLI 语义；列入 AM 与 P-04 表驱动权限测试。

### AR-11 “按现有 `sources.Adapter` 契约拉取收藏”不成立；core 对“谁做规范化”也自相矛盾

- 严重度：次要（已证实）
- 状态：**两稿都未把它写进 AM**
- 位置：`docs/specs/folo-research-workflow/core-draft.md:114`（§3.2“按 `sources.Adapter` 契约（`server/internal/sources/api.go:62-76`）拉取收藏……规范化后交给 core”）、`:389`（§5.2“适配器交付的是规范化前的字段，core 负责规范化”）；`docs/specs/folo-research-workflow/ops-draft.md` §13.1（伪代码里的 `adapter.Fetch(...)`）
- 证据：`server/internal/sources/api.go:62-67`（`Adapter` 只有 `Start`/`Stop`/`Status`）、`SPEC.md:1052-1071`（唯一入站形态是 `InboundMessage`，交给 core 规则引擎建事项）
- 失败场景：现有适配器是推式的，唯一消费者是“建事项”的规则引擎，没有“拉取游标”“产出候选”的位置。照 core 的说法“按现有契约”实施会卡在契约层；“适配器只能产出候选、不能产出事项”（B-1）需要一条新的 core 入口，而这条接口与 `PACKAGES.json` 归属都没在 AM 里登记。
- 建议修法：在 AM 里登记 `CandidateSource` 接口（`Start/Stop/Status/Fetch(cursor, limit)`）与 core 的 `Research.Ingest` 入口，写进 W0/W1 的 owns；统一表述为“适配器只做协议解码与字段映射，规范化、去重、聚合在 core”。

### AR-12 超过 200 组时的 `truncated` 没有 UI 表现，也没有 UI 测试

- 严重度：次要（已证实）
- 位置：`docs/specs/folo-research-workflow/core-draft.md:348`（`truncated=true`）；`docs/specs/folo-research-workflow/ops-draft.md` §11.2 F41、§13.2、§14.2 TC-CAND-05
- 证据：两份草稿都没有 `truncated=true` 时的界面文案；TC-IF 组里也没有一条覆盖截断
- 失败场景：候选超过 200 组时，用户看不到的候选既没被删除也没有任何提示，分组头部计数与真实数量不一致，用户会以为收藏丢了。
- 建议修法：在 §5.3 定义 `truncated=true` 的表现（例如“研究候选 200+，还有更多未显示”），补一条 TC-IF 用例。

### AR-13 `research.ignore` 没有 `expected_version`，与发起的并发语义不对称

- 严重度：次要（已证实）
- 位置：`docs/specs/folo-research-workflow/core-draft.md:716-717`（`launch` 带 `expected_version`，`ignore` 不带）、`:523`（R2 只写“`version+1`”）；`docs/specs/folo-research-workflow/ops-draft.md` §13.4
- 证据：同一节里 `launch` 明确用候选 `version` 做比较并交换，`ignore` 只校验 `state=new`
- 失败场景：用户点「忽略」时，若该组刚并入一条新收藏（来源列表已变），忽略仍然成功——用户是在“没看到最新内容”的情况下把它丢掉；反过来，若组刚被发起，`ignore` 得到 `INVALID_STATE` 而不是版本冲突，文案也不对。
- 建议修法：`ignore` 也带 `expected_version`，或在响应里回传 `version`，让两条变更方法用同一套并发约定。

### AR-14 `ops-draft.md` 里 `FR-OBS-09` 定义了两次

- 严重度：次要（已证实）
- 位置：`docs/specs/folo-research-workflow/ops-draft.md` §10.1 与 §10.4（两处都以“FR-OBS-09：”开头定义，措辞不同）
- 证据：全文只有这一处需求 ID 被定义两次（其余 FR 均为引用），两处措辞不同
- 失败场景：整合后“每条 FR 至少映射一个测试”（FR-TEST-03）与 DoD 清单会指向两个不同条目，评审时无法判断测的是哪一条。
- 建议修法：删掉 §10.4 那条，只保留 §10.1；顺带补上缺失的 `FR-SEC-04` 编号。

### AR-15 `ops-draft.md` 的算法与风险表仍把 `folo.*` 键当成已存在，与它自己 §9.3 的 `[OPEN]` 冲突

- 严重度：次要（已证实）
- 位置：`docs/specs/folo-research-workflow/ops-draft.md` §9.3 表 9-1（全部标 `[OPEN]`）、§13.1 的 `adapter.Fetch(persisted_cursor, folo.max_sync_pages, timeout)`、§12.4 FR-LEASE-06；`docs/specs/folo-research-workflow/core-draft.md:1032`（“目前不得出现 `folo.*` 键”）
- 证据：同稿 §9.3 明说“Lead 定稿前不得出现 `folo.*` 键”，伪代码却直接引用键名
- 失败场景：整合时若照抄 §13.1，实现者会去加 `folo.max_sync_pages` 配置项，而 core 与 REVIEW 都要求“未核实前不加键”，两边打架。
- 建议修法：伪代码改用常量名（如 `maxSyncPages`），旁注“若 OP-14 采纳则读配置键”。

### AR-16 轮次切换只列最近 3 轮，多轮返工后第 1 轮无法回看，与“每轮保留只读快照”的说法不完全一致

- 严重度：次要（已证实）
- 位置：`docs/specs/folo-research-workflow/core-draft.md:652`（“分段控件……只列 ItemView 带的最近 3 轮”）、`:350`（I-R-10 保留每轮）、`:1018-1024`（场景 5 只走 2 轮）
- 证据：`server/internal/core/visibility.go:257`（`tx.Submissions(item.Seq, 3)`，只取最近 3 轮）
- 失败场景：第 4 轮返工时，用户无法在预览里回看第 1 轮（协议根本没带），而 §7.6 与 I-R-10 说“每轮成果保留为只读快照”；RA-5 只走两轮，验收不会发现。REVIEW L-06 的要求是“打回保留上一轮”，所以这是表述与能力的错位，不是数据丢失。
- 建议修法：把措辞收窄为“可回看最近 3 轮，更早的轮次用「用默认应用打开」”，或给 `items.get` 加可选的轮次分页参数（需要 AM）。

---

## 3. 评审期间已吸收的发现（不再作为问题提出）

Worker 2 在评审期间连续修订了 `ops-draft.md`，下列问题在 **875 行版本**里已有对应条目，Lead 整合时直接采用即可；此处只做登记，不重复展开。

| 原发现 | 已在 ops-draft.md 落地的位置 | 备注 |
|---|---|---|
| 候选数据模型与 core 冲突（组 vs 单条、`regroup` 重算组号） | §0.4 A-1…A-8、§13.1–13.2 | 已按“组 + 成员”对齐 |
| `content_trust` 两稿相反、且把用户问题标成不可信 | §12.1 FR-SEC-03、§12.2 FR-SEC-09 | 已是 `content_trust=owner` + `research.sources` |
| `launched` 候选级联删除 vs 永久墓碑 | §11.2 F44、§11.4 FR-ERR-05 | 已统一为级联删除 |
| 采集第三方摘要与去重键哈希 | §12.2 FR-SEC-08 | 已改为不存摘要、`dedup_key` 用规范化 URL |
| RA-2 把“预填研究问题/决策”写成通过标准 | §15.3 | 已改为“问题和决策为空” |
| 验收缺“旧 App + 新服务”与“能力关闭” | §15.7 RA-8a–RA-8c | 三条负向场景已补齐 |
| 枚举兼容没有方案 | §9.6 FR-CFG-13、附：未决项 OP-21、§16.4 RSK-12 | 方案交给 Lead 裁决，缺口已被承认 |
| 候选事件无字节预算 | §10.1 FR-OBS-11、§11.2 F45、§14.2 TC-ERR-04 | 已给出组摘要 + 分片方案 |
| `request_id` 生命周期缺定义 | §11.3 FR-ERR-03 末句 | 已写“每次点创建生成新 id” |
| Skill 改动的第二份内嵌副本 | §9.7 FR-CFG-10、§16.2 W3、§17.1 DoD-08 | 两份副本与 C-07 都已写入 |
| `items.accept` 从 `todo` 验收的轮次 | §13.5 | 已改为“最近一次 Submission 的轮次” |
| “暂停同步”没有对应方法 | 附：未决项 OP-20 | 已建议新增 `folo.pause` |

---

## 4. 审查过的材料（只列实际读过的）

| 材料 | 用途 |
|---|---|
| `docs/specs/folo-research-workflow/core-draft.md` 全文 1057 行 | 逐节核对 |
| `docs/specs/folo-research-workflow/ops-draft.md` 全文（评审期间 835/853/857/875 四个版本，以 875 行定稿） | 逐节核对 + 差异复核 |
| `docs/specs/folo-research-workflow/REVIEW.md`、`SPEC.md`（109 行骨架） | 必过项与骨架编号 |
| 根 `SPEC.md` §1、§4.1、§5.4、§5.6、§5.8、§5.9、§6.1–§6.8、§8、§9.1、§13、§17.6、§19.9–§19.12 | 合同判据 |
| `docs/contracts/amendments.md` AM-002、AM-037、AM-040 附近 | 幂等与多会话合同 |
| `server/internal/core/{transitions,visibility,idempotency,leases,eligibility,sources,clients,datalife,undo}.go` | `[CURRENT]` 断言与交互 |
| `server/internal/store/{db,migrate,purge,api,tx}.go` | 迁移、备份、清除、外键、租约索引 |
| `server/internal/protocol/{types,methods,events,errors,decode}.go`、`rpc/{subscribe_test,dispatch,subscribe}.go` | 协议域、枚举、快照序列 |
| `server/internal/sources/api.go`、`server/internal/skilltext/{api.go,api_test.go,SKILL.md}` | 适配器契约、Skill 内嵌副本 |
| `app/Sources/LoopbackClient/Protocol/{Enums,Types,Events,Envelope}.swift`、`Model/{LoopbackSnapshot,SnapshotAccumulator}.swift`、`Connection/{RPCChannel,LoopbackAppClient}.swift` | 客户端解码与兼容性 |
| `app/Sources/LoopbackApp/Popover/{PopoverRows,PopoverController,PopoverSheetViews}.swift`、`Settings/SettingsExport.swift` | 分组顺序、预览、导出校验 |
| `design/current/manifest.json`、`docs/IMPLEMENTATION.md` §3.2/§3.8 | 画布尺寸、遗留验证 |
| 原型 `…/projects/3e18b923…/index.html` 抽查 20 余处引用 | `[PROTOTYPE]` 溯源 |
| `docs/plan/PACKAGES.json` `meta.rules`、`waves[].packages[].owns` | 归属与变更申请规则 |

## 5. 已检查、未发现问题的项（实际查过）

| 检查项 | 结论与证据 |
|---|---|
| 时间线 `data` 加键是否可行 | 可行。`server/internal/protocol/types.go:356-360`（`TimelineData` 为 `map[string]any`，注释写明“其余键自由”） |
| 未知事件名是否会打断旧 App | 不会。`app/Sources/LoopbackClient/Protocol/Events.swift:272-273`、`:315`（`.unknown` 分支）、`app/Sources/LoopbackClient/Model/SnapshotAccumulator.swift:81-88`（装配期间缓冲/忽略）。这只覆盖事件名，不覆盖 AR-01 的枚举值 |
| 撤销验收是否留下假的验收记录 | 不会。`server/internal/core/undo.go:239-245` 的 `restore` 会先 `DeleteTimelineByCursor` 删掉该动作事务追加的时间线事件 |
| 提交后是否即可领下一件 | 成立。`server/internal/core/transitions.go:1099`（`Leases.End(..., LeaseSubmitted)`）、`skill/loopback-tasks/SKILL.md:51-57`、AM-040 |
| 同一任务最多一个有效租约 | 成立。`server/internal/core/leases.go:22-41` 与唯一索引 `server/internal/store/tx.go:934-936`；多会话各持不同租约与两稿一致 |
| 同 `request_id` 重放返回同一结果 | 成立，但只在本轮幂等记录保留期内（`SPEC.md:1571` 为 24 小时）。两稿没写窗口，属表述不严，不构成缺陷（候选状态本身也挡重复发起） |
| 无路由且 `trust=owner` 时任一已批准智能体可领 | 成立。`server/internal/core/eligibility.go:64-81`；与两稿的“释放后可被任一已批准智能体领取”一致 |
| 迁移前备份文件名与回滚路径 | 对得上。`server/internal/store/migrate.go:378-396`、`SPEC.md:1551-1553`（保留 3 份）；数据影响问题见 AR-05 |
| 外键级联是否可用 | 可用。`server/internal/store/db.go:69`（`foreign_keys(1)`），`server/internal/store/purge.go:7` 的显式子表清单与级联并存 |
| 候选是否可能进入 `Counts`/菜单栏数字 | 不会。`server/internal/protocol/types.go:503-509`（`Counts` 只有四个事项分组）、`SPEC.md:371`（I-8）；与两稿的 I-R-1 一致 |
| `research.*` 只给 UI 身份是否有现成落点 | 有。`server/internal/protocol/methods.go:155-199` 的登记表与 `SPEC.md:650` 权限矩阵；表驱动测试 P-04 已存在 |
| 原型“收藏自动创建研究任务”开关与研究存储设置 | 两稿拒绝采纳是对的。原型确有该开关与 `~/Loopback/Research`、保留策略下拉（`index.html:979`、`:988-991`） |
| 原型独立预览窗是否被误当生产事实 | 没有。两稿都明确复用 Popover 底部 Sheet（`app/Sources/LoopbackApp/Popover/PopoverSheetViews.swift:490-606`），仅把 760×520 当 `[PROTOTYPE]` |
| 打回是否改上一轮成果 | 不会。`server/internal/core/transitions.go:1251-1291` 只改事项字段；成果按 `artifacts/<item_id>/r<round>/` 分目录（`server/internal/artifacts/files.go:40-42`） |
| 去重“先查后插”是否有并发写坏风险 | 本轮没有。单写通道（`server/internal/store/db.go:38`、`:311-318`）使同事务内“查 `folo_ref` → 插行”串行 |
| 活动记录与日志是否已有脱敏层 | 有。`server/internal/platform/logging.go:107-158`；两稿的“不记研究问题/决策/标题/URL”可落在同一层 |
| 两稿第一轮的四处冲突 | 已解决，见 §3 |

## 6. 本轮未覆盖

- 整合稿 `docs/specs/folo-research-workflow/SPEC.md` 仍只有骨架：**本轮没有审它**。Lead 合并后需再审一遍，重点看 AR-01…AR-08 这八条在整合稿里是否被“照 core 抄”写回旧版。
- `ops-draft.md` 在 875 行之后若继续改动，本稿对它的行号会偏移；语义结论不受影响，但需用 §3/§2 的条目名重新对齐。定稿时的哈希是 `92523a4f…`；引用用章节与条目 ID，不用行号。
- Folo 真实 API 的行为：两稿都标 `[OPEN]`，我按“未核实”对待，没有当缺陷；但 AR-11 指出适配器接口层还有一个“拉取式来源”的空白要先定。
- 并发故障注入与真机动态预览（`docs/IMPLEMENTATION.md:203`、`:338`）：未复现，沿用两稿的“遗留验证”定位。

---

# 第 2 轮 · 整合稿复审（2026-12-06）

## 2.0 版本、读法与结论摘要

| 项 | 内容 |
|---|---|
| 对象 | `docs/specs/folo-research-workflow/SPEC.md`（整合稿，已不是两份草稿拼接） |
| Lead 告知的版本 | 2116 行，sha256 `bbe3e305…` |
| 本轮实际读取 | **Lead 本轮指定并以文件名复算确认的版本：sha256 `ace028cc…`，2127 行。** 本稿的全部 9 条都在该版本上逐条重跑过（引文匹配 + §14 映射解析 + 十项核查）。评审早期文件曾在数小时内换过十余次哈希（`bbe3e305`…`862b473d`），其中两处是我准备报告的项被就地修掉（`FR-OBS-12` 的剩余组数公式、§13.3 的 `acknowledge_source_limit`），另有 `RA-7` 追加了迁移备份与主库保留期的区分（见 §2.6）。**对整合稿自身的引用一律用「章节 + 条目 ID + 引文」定位，不写行号**；只有根 `SPEC.md` 与代码给行号。 |
| 结论 | 第 1 轮 AR-01…AR-16 **全部关闭**（16/16，AR-08 转为写明的已知限制）。本轮新发现 9 条：**阻断 1、重要 1、次要 7**。没有一条是重提旧争论。 |
| 未覆盖 | 没有修改任何文件；没有跑测试或起服务；真实 Folo API 仍是 `[OPEN]`；第 1 轮未覆盖的真机预览与并发故障注入仍不在本轮范围。 |

## 2.1 阻断（1 条）

### AR2-01 §7.3 的「未验证项」检查没有限定“有简报的事项”，按字面实现会拦掉所有普通提交

- 严重度：阻断（已证实）
- 位置：整合稿 §7.3「提交校验」第一句：「`tasks.submit` 先检查提交说明是否含以「未验证项：」开头的一行；缺失返回 `BAD_REQUEST`（`field=summary`、`details.reason=unverified_line_missing`），不得挂接成果。」
- 证据：同一段后一句才写“再对**有简报的事项**调用 `ResearchArtifactValidator`”，说明主体本应限定；其余三处都限定了：§12.1 FR-SEC-16「**研究提交** MUST 先检查」、§13.11 `submit_research`「`if item.research_json 存在且 summary 不含…`」、§7.1 与 Appendix F 的 FR-MEMO-01「**对有简报的事项**，每一轮研究提交 MUST 恰好包含」。代码侧 `tasks.submit` 对任何 `kind=task` 都可用（`server/internal/core/transitions.go:1056-1114`），而整合稿 §14 的 TC-EXEC-01 要求“研究事项的提交与普通事项逐项一致”。
- 失败场景：实现者照 §7.3 第一句写校验（那是该节唯一给出错误码与字段的地方），所有**普通**任务的提交都会因说明里没有「未验证项：」行而被 `BAD_REQUEST` 拒绝：手动记录交给智能体的事项、飞书来源事项、自登记事项全部提交失败，RA-9（RI-3 回归）与既有提交测试一起红。研究场景的验收发现不了，因为研究提交本来就带这一行。
- 建议修法：把第一句改成「**对有简报的事项**，`tasks.submit` 先检查……」，并在 TC-MEMO-06 增加“普通事项提交不受影响”的断言。改动很小，但它是本轮唯一会打断主流程的问题。

## 2.2 重要（1 条）

### AR2-02 按连接过滤的清单漏了 `notify` 与活动记录，B-10「看不到任何研究数据」不成立

- 严重度：重要（已证实）
- 位置：整合稿 §8.5「服务端过滤（必需项）」的 UI 与 Agent 两条；承诺见 §2.3 的 B-10 与 §13.10 的过滤清单
- 证据：清单逐项列了 `snapshot.items`、`item.upserted`、`item.removed`、`counts`、`items.archive`、`snapshot.meta.sources`、`source.upserted`、`snapshot.meta.research_candidates`、`research.changed`、`items.get`、`items.artifact_path`、`items.*` 动作、`status.sources`，**没有 `notify`，也没有 `snapshot.meta.log` / `log.appended` / `log.tail`**。根规格的 `Notify` 带 `title`（`SPEC.md:731`：`type Notify = { id; category; item_id; title; body }`），`notify` 推给“最近建立的那一个 UI 订阅”（根规格 §6.6）；`snapshot.meta` 的 `log` 是最近 100 条活动记录（根规格 §6.6），而研究流程会写三条带 “Folo” 的活动文案（整合稿 §8.4 末条）。
- 失败场景：只剩旧 App 连接时，研究事项进入 `awaiting_review` 会生成 `review` 通知意图，旧 App 收到 `notify`，标题正是用户写的研究问题，点进去 `items.get` 返回 `NOT_FOUND`——一条点不开的通知；同一连接的 `log` 与 `log.appended` 还会显示「Folo 收藏已进入研究候选：N 条」「task_NNN 已创建（Folo 研究）」。这与 B-10「没有声明 research 的连接看不到任何研究数据」以及 RSK-12「逐路径断言」冲突，TC-CFG-06 的断言列表同样没覆盖这两条路径。
- 建议修法：二选一并写清：(a) `notify` 与 `log` 一并按连接过滤——同时说明被过滤的通知意图如何 ack/过期（根规格的 notify 有 ack 语义，否则会反复补推）；(b) 明确“通知与活动记录不算研究数据”，把 B-10 收窄成“看不到研究事项、候选与来源”，并在 TC-CFG-06 增加两条断言（旧 App 收不到研究事项的 notify、活动记录里没有 Folo 文案）。

## 2.3 次要（7 条）

### AR2-03 重复收藏并入 `new` 组时，`last_added_at` 改不改，两处写法相反

- 严重度：次要（已证实）
- 位置：整合稿 §5.2 的 ingest 第 3 步（「组是 new → `duplicate_count += 1`、`version += 1`；不新增收藏行；**`last_added_at` 不变**」）与 §13.1 的 `ingest` 伪代码（「`c.duplicate_count += 1; c.version += 1; c.last_added_at = now`」）
- 证据：同一份规格的两处实现描述；视图排序与截断都按 `last_added_at` 降序（§4.2 视图类型、I-R-8、F41）
- 失败场景：两种实现给出不同的候选顺序；`truncated=true` 时被裁掉的组也不同。按 §13.1 的写法，只有重复、没有新来源的组会被顶到最前，把真正有新内容的组挤出 200 条窗口。计数类测试发现不了这种差异。
- 建议修法：统一为“重复到达不改 `last_added_at`”（与 §5.2 一致，也符合“最近一次新增来源”的语义），删掉 §13.1 伪代码里的 `c.last_added_at = now`。

### AR2-04 表 16-2 还留着「单组详情的默认分页大小（50）」，与本规格“详情不分页、上限 20”冲突

- 严重度：次要（已证实）
- 位置：整合稿 §16.3 表 16-2 的一行：「单组详情的默认分页大小（50） | FR-OBS-11」
- 证据：§4.2 的 `ResearchCandidateDetail` 只有 `favorites`（最早 max 条）与 `sources_omitted`，没有游标；§8.1 的 `research.list({candidate_id})` 写明“只取与发起冻结相同的最早 `research.max_sources_per_task` 条”；表 9-1 的默认值是 20；FR-OBS-11 同样写“最多投影 `research.max_sources_per_task` 条”。全文没有“50”这个值的来源。
- 失败场景：实现者按表 16-2 把“分页大小 50”登记进 `IMPLEMENTATION.md` 并实现分页，详情就返回 50 条，而发起冻结与 Sheet 的确认提示都按 20 条——用户确认的条数与看到的条数不一致；若实现成“每页 50、无下一页”，还会静默丢掉中间的来源。
- 建议修法：删除该行，或改成「单组详情上限 = `research.max_sources_per_task`（默认 20），超出时只给 `sources_omitted`」。

### AR2-05 静态键从四个加到五个后，多处仍写“四个键”；`Fetch` 的签名与调用处也仍不一致

- 严重度：次要（已证实）
- 位置：三处并列的残留：(a) 表 9-1 现在有五个键（含 `folo.sync_page_size`，默认 100），DoD-02 与 Appendix B 的 DR-F-16 仍写“四个键”（§14.2 的 TC-CFG-01 与表 16-2 已在我最后一次核对前改成“五个键”）；(b) §12.4 FR-LEASE-06 末句仍是「（常量，或表 9-1 被采纳后的键）」，而 §9.3 已写“按裁决 5 采纳”；(c) §3.2 冻结接口是 `Fetch(ctx, cursor string, limit int) (FetchResult, error)`，§5.2 的同步表写 `CandidateSource.Fetch(cursor, limit)`，§13.1 的伪代码写 `adapter.Fetch(cursor, folo.sync_page_size, folo.request_timeout_seconds)`——三处的参数个数与含义各不相同，且都没有说清超时由谁派生。
- 证据：§8.4 的静态键段落、§9.3 表 9-1、FR-CFG-05 都已按五个键表述（“表 9-1 的五个键 MUST 在 `config.Static` 里登记”），上述四处没有跟上；`Fetch` 的三处签名见 §3.2、§5.2、§13.1。
- 失败场景：`TC-CFG-01` 只测四个键，新增的 `folo.sync_page_size` 没有默认值/范围/降级测试；实施者按 §12.4 的旧括注把它当常量，`status` 里就看不到越界报告。`Fetch` 三处不一致会让 W0 冻结的接口与 W1 的实现对不上（编译期才发现），而超时归属会同时影响 F25 的退避与 `last_event_at`。
- 建议修法：把 DoD-02 与 DR-F-16 的“四个键”改成“五个键”；删掉 FR-LEASE-06 的“常量，或…”括注，改成“由 `folo.max_sync_pages` 限制”；统一 `Fetch(ctx, cursor string, limit int)`，在 §3.2 写清“超时由 core 用 `folo.request_timeout_seconds` 派生 `ctx`，适配器只遵守 `ctx`”，§13.1 改成 `adapter.Fetch(ctx, cursor, folo.sync_page_size)` 并改用 `batch.Favorites` / `batch.HasMore` / `batch.NextCursor`；§13.2 的详情形状改成 `{candidate: ResearchCandidateDetail, total_count, truncated}`。

### AR2-06 `acknowledge_source_limit` 的 `BAD_REQUEST` 排在第 12 级之后，与 §5.10 及 §8.6 的“完全沿用”声明不一致

- 严重度：次要（已证实）
- 位置：整合稿 §5.7 的 `launch` 伪代码（`INVALID_STATE`、`VERSION_CONFLICT`、`NOT_ELIGIBLE` 都检查完，才判 `cand.favorite_count > max` 并返回 `BAD_REQUEST(field=acknowledge_source_limit)`）与 §8.6 首句（「错误优先级**完全沿用** §5.10」）；根规格 §5.10（`SPEC.md:555-572`）第 5 级是“参数：`BAD_REQUEST`”，第 12 级才是状态/版本
- 证据：参数级 `BAD_REQUEST` 在根规格里是第 5 级，这条却排在业务检查（第 7、11、12 级）之后；§8.6 又声明“完全沿用”，没把它列为例外
- 失败场景：一个既超来源上限、版本又过期的请求，按 §5.10 应返回第 5 级的 `BAD_REQUEST`，按 §5.7 返回第 12 级的 `VERSION_CONFLICT`。客户端脚本若按“先处理冲突再补确认”写逻辑，行为取决于实现顺序；严格按 §5.10 写的表驱动优先级测试会与 §5.7 的实现互相打架。
- 建议修法：把这条检查前移到状态/版本检查之前（读到候选就判 `favorite_count`），并在 §5.7 或 §8.6 注明“这是 §5.10 顺序的已知偏差，随 AM 记录”；不要继续在别处声称“完全沿用”。

### AR2-07 需求追溯仍有缺口：5 条实质需求在 §14 没有测试或评审映射

- 严重度：次要（已证实）
- 位置：整合稿 §14.1 FR-TEST-03（「每条 FR 在表 14-1 里至少映射一个测试，或在表 14-2 里映射一个代码评审项；没有映射的 FR 不得进入 DoD」）；缺口项：Appendix F 的 FR-INIT-01、FR-IF-01，以及 FR-SEC-03（§12.1）、FR-SEC-15（§12.3，0600 权限）、FR-OBS-01（§10.1）
- 证据：把 §14 的表格按“需求列 / 映射列”解析后，Appendix F 的 54 条里 `FR-INIT-01`、`FR-IF-01` 没有任何测试或 CR 映射；实现类 FR 里 `FR-SEC-03`、`FR-SEC-15`、`FR-OBS-01` 同样没有（TC-INIT-01 的映射列只有 FR-INIT-05/06/07/08 与 FR-OBS-08；TC-SEC-01 的是 FR-CFG-08/FR-SEC-06/FR-SEC-10；CR-F-1 的是 FR-OBS-02/FR-SEC-11）。`DoD-13` 提到 FR-SEC-03，但 DoD 不是 FR-TEST-03 认可的映射位置。另外 FR-TEST-02/03/07、FR-WAVE-01/02/04、FR-ERR-08/09、FR-LEASE-08、FR-ACC-01 也没有映射，规则本身没给“元需求”留豁免。
- 失败场景：按 FR-TEST-03 自查会判这几条“不得进入 DoD”，于是要么漏掉真实要求（0600 文件权限没有任何测试，回归时最容易被改回 0644），要么临时把规则解释成“元需求豁免”，追溯就失去意义；这也让本轮核查表第 10 条“所有需求均有映射”不成立。
- 建议修法：TC-SEC-01 或 TC-MEMO-04 加“副本与导出文件 0600”的断言；TC-INIT-01 的映射列补 FR-SEC-03；CR-F-1 的映射列补 FR-OBS-01；FR-INIT-01、FR-IF-01 在表 14-2 各加一行（TC-IF-02、TC-INIT-02/09）；并在 FR-TEST-03 里显式写“元需求（FR-TEST/FR-WAVE/FR-ACC/FR-ERR-08/09/FR-LEASE-08）由各自的 DoD 条目核对，不适用本条”。

### AR2-08 已领取的研究事项若只剩未声明的连接，会既看不见也释放不了；规格没写这条恢复路径

- 严重度：次要（已证实；场景少见但无法自愈）
- 位置：整合稿 §8.5「服务端过滤（必需项）」的 Agent 条（只列 `tasks.list`、`tasks.claim`、`tasks.get`、`tasks.wait`，没有 `tasks.release`/`plan`/`progress`/`ask`/`submit`）、§6.3 第 7 条（「租约不超时；服务不会自动收回」）、§6.5 的“让智能体自己放弃 = `tasks.release`（T13）”
- 证据：能力按连接记（§8.5、TC-CFG-06 明确“同一客户端一条连接声明、另一条不声明时后者仍被过滤”），租约按 `client_id` 记（根规格 §5.9）；`tasks.release` 需要看得到这件事项，未声明连接同样得 `NOT_FOUND`，没有任何自助路径。
- 失败场景：智能体用新 CLI 领到研究事项后，会话改用旧版 CLI（或只剩旧版连接）继续跑：`tasks.get`、`tasks.wait`、`tasks.release` 全部 `NOT_FOUND`，事项仍 `in_progress`、租约一直有效、`awaiting_review` 永远不到来；用户侧没有任何提示，只能在 UI 里手动「释放回待领取」或「不需要处理」。
- 建议修法：在 §8.5 加一句“已领取的研究事项对未声明连接不可见；若该客户端没有声明 `research` 的连接，只能由用户在 UI 释放或标记不需要处理”，并在 RA-3 或 RA-8a 加一步验证（未声明 CLI 尝试 release → `NOT_FOUND` → UI 释放 → 新 CLI 重新领到）。

### AR2-09 新增的 `sources_used` / `sources_omitted` 只落在 §4.6 与伪代码里，时间线表、溯源链、需求与单向门清单都没跟上

- 严重度：次要（已证实）
- 位置：整合稿 §4.6 的 `item.created` 行（「新增 `reason:"folo_research"`、`candidate_id`、`favorites:N`（组内去重收藏总数）、`duplicates:M`、`sources_used:K`、`sources_omitted:J`」）与 §5.7/§13.3 的 `timeline(item.created, …, data{… sources_used=len(sources), sources_omitted})`；未跟上的四处：§7.7 的时间线表（只写 `data.favorites`、`data.duplicates`）、§4.5 的溯源链（只写 `data.candidate_id`/`favorites`/`duplicates`）、§10.4 FR-OBS-08（只列 `reason`/`candidate_id`/`favorites`/`duplicates`）、Appendix C 的 OWD-04（键名清单只列 `reason`、`candidate_id`、`favorites`、`duplicates`、`round`、`artifacts`）
- 证据：全文 `sources_used` 只出现 3 次（§4.6 表、§5.7 伪代码、§13.3 伪代码），时间线表与需求条目里都没有；`§14.2` 的 TC-INIT-01 对 `item.created` 只写“`data.reason` 等”，没有断言这两个键。OWD-04 自称“键名一次定好”，恰恰漏了本次新增的两个。
- 失败场景：实现者按 §7.7 与 FR-OBS-08 写时间线与导出，`sources_used`/`sources_omitted` 就不会出现在用户数据里；而 §4.6 与伪代码要求写入。两个“权威描述”打架，测试也只会断言 `reason`，冲突要等到某次导出比对或时间线审阅时才发现。若实现者按 §4.6 写入、验收按 §7.7 核对，RA-5 的证据清单会判“多出未知键”。
- 建议修法：把这两个键同步到 §7.7 的时间线表、§4.5 的溯源链、FR-OBS-08（“`data` 带 `reason`、`candidate_id`、`favorites`、`duplicates`、`sources_used`、`sources_omitted`”）与 OWD-04 的键名清单；TC-INIT-01 的断言从“`data.reason` 等”改成逐键列出（含 `sources_used + sources_omitted = favorites` 的关系）。

## 2.4 第 1 轮发现的关闭情况（AR-01…AR-16）

| 第 1 轮 | 状态 | 整合稿的落点 | 备注 |
|---|---|---|---|
| AR-01 旧 App 撞新枚举值 | **关闭** | §8.5「能力协商与按连接过滤」、FR-CFG-13、§9.6、RA-8a/8c、TC-CFG-06、RSK-12 | 服务端过滤是 MUST，宽松解码只作辅助；`data.export` 的 v3 失败作为已知限制写明。残留见 AR2-02 |
| AR-02 `snapshot.research` 第五条快照事件 | **关闭** | `snapshot.meta.research_candidates` 可选字段（§8.1、OWD-13、OP-19） | 快照仍是四步，`server/internal/rpc/subscribe_test.go:57-62` 的 framing 断言不再被打破 |
| AR-03 候选事件无字节预算 | **关闭** | 摘要/详情分离、FR-OBS-11、F45、TC-ERR-04、§8.1「帧预算」 | 摘要裁剪 + `total_count` 保持真实总数 |
| AR-04 `request_id` 生命周期 | **关闭** | §11.3「版本与 `request_id` 的生命周期」、§5.7、TC-INIT-09 | 明确“每次点创建新 id，只有结果未知才复用” |
| AR-05 回滚数据影响 | **关闭** | §8.5「回滚」五步、RSK-03、OWD-11、CR-F-8 | 明确“迁移后的全部写入都会丢”，步骤含隔离 db/wal/shm |
| AR-06 `data.clear` 后的同步游标 | **关闭** | Meta 键 `folo.sync.cursor`/`synced_at`、I-R-12、§8.4 清除清单、TC-CAND-07 | 键只有两个；AR2-05 另指出新增页大小键的计数残留 |
| AR-07 RA-7 隐私断言不可满足 | **关闭** | RA-7 拆成日志类检索与业务数据存续两条（裁决 10）、DoD-17；最新版另加了“主库随保留期消失、旧迁移备份可继续存在、`data.clear` 才删全部备份/WAL/日志”的区分与 RSK-15 | 不再要求“数据库找不到研究问题”，也不再暗示保留期会重写备份 |
| AR-08 导出 v3 与 App 只认 v2 | **关闭（转为已知限制）** | §8.4 已知限制、§8.5、RA-10、RSK-13、OWD-05 | 明确“不靠静默省略数据迁就旧 App”，可接受 |
| AR-09 `accept` 从 `todo` 的轮次 | **关闭** | §4.6/§7.7/§13.5：`round` 取最近一次 Submission，从未提交时省略；TC-MEMO-02 | 与 `items.accept` 允许 `todo` 的现状一致 |
| AR-10 `sources.pause` 对内置来源不可用 | **关闭** | 新增 `folo.pause`，`sources.pause` 语义不变（§4.5、§8.1、§9.4、OP-20、DR-F-22） | 走了 `feishu.pause` 的先例 |
| AR-11 适配器契约无拉取入口 | **关闭** | `sources.CandidateSource`（§3.2 W0 清单、FR-WAVE-05、FR-CAND-09、CR-F-6） | 签名与参数残留见 AR2-05 |
| AR-12 `truncated` 无界面 | **关闭** | FR-OBS-12、FR-CAND-13、§5.3、TC-IF-04、DoD-21 | 剩余组数公式已改成“`total_count` − 实际下发组数” |
| AR-13 `ignore` 无 `expected_version` | **关闭** | §5.7 的 `ignore` 伪代码、§8.1 签名、TC-INIT-06、DR-F-20 | 与 `launch` 同一套并发约定 |
| AR-14 `FR-OBS-09` 重复定义 | **关闭** | 全文只剩一处定义（裁决 11） | — |
| AR-15 伪代码引用 `folo.*` 键 | **关闭** | 表 9-1 的键由裁决 5 采纳，§13 开头明确“就是表 9-1 的键” | 计数与括注残留见 AR2-05 |
| AR-16 只列最近 3 轮 vs “每轮保留” | **关闭** | §7.4 明说“只列最近 3 轮”、§12.3 不再声称能回看更早轮次、DEF-16、OP-23 | 措辞已收窄到与能力一致 |

## 2.5 本轮实际核查过的十项（Lead 指定）

以下十项都在 `ace028cc…`（2127 行）上重新核对过一遍；结论与首次核查一致，只有第 10 项仍为“不完全成立”。

| # | Lead 的说法 | 核查结果 |
|---|---|---|
| 1 | 两个连接都执行 `hello`，`subscribe.features` 只限定本订阅 | **成立**。`LoopbackConnection.connect` 在连接建立时就 `hello`（`app/Sources/LoopbackClient/Connection/LoopbackConnection.swift:136-189`，含 `HelloParams(client:)`），`LoopbackAppClient` 的服务连接与订阅连接都走它（`app/Sources/LoopbackClient/Connection/LoopbackAppClient.swift:199-220`）；§8.5 与 §13.10 的表述与代码一致，并明确“不跨连接记忆” |
| 2 | 未声明连接由服务端过滤；`research.*` 未声明 → `METHOD_NOT_FOUND`，声明但非 UI → `FORBIDDEN` | **成立**（过滤清单有缺口，见 AR2-02）。匿名优先 `UNAUTHENTICATED`（§8.5、§8.6）与根规格 §5.10 第 1–2 级一致；`METHOD_NOT_FOUND` 只用于“已认证但未声明”，不会盖住身份错误 |
| 3 | `research.list` 详情只含最早 max 条与 `sources_omitted`，无 offset 分页 | **成立**。§4.2 的 `ResearchCandidateDetail` 没有游标字段，§8.1 与 FR-OBS-11 一致；残留的“50 分页”只在表 16-2，见 AR2-04 |
| 4 | 先查 `summary` 未验证项返回 `BAD_REQUEST`，再挂接并做 `citations.json` 校验 | **成立**（§7.3、§13.11、FR-SEC-16 三处顺序一致）。但 §7.3 第一句缺“有简报的事项”的限定，见 AR2-01 |
| 5 | 回滚披露全部写入影响 | **成立**。§8.5「回滚」与 RSK-03 都写“迁移之后写入的全部事项、问答、提交与验收记录都会丢”，并给了先导出、停服务、隔离 db/wal/shm 的步骤 |
| 6 | F30 仅凭 `launched` + `item_id` 对账，`ignored` 不猜成功 | **成立**。F30 写明“`research.list` 返回 `INVALID_STATE(state=launched,item_id=X)` 时打开 X，不新建”“候选为 `ignored` 时结果保持未知……MUST NOT 自动新建或忽略”，不变量写明“不凭‘候选消失’猜成功” |
| 7 | 真实 Folo API 仍 `[OPEN]`；mock 不被真实 API 阻塞；动态预览只挡 RA-4 | **成立**。§3.5、OP-01、OP-02 保持 `[OPEN]`；W1 的 F3 明确“先实现 mock 与接线，真实适配器另需 G0'，不得阻塞其他 mock/合同包”；§16.1 与 §16.4 写“G0 只阻塞 RA-4 的真实预览验收，不阻塞 W0–W3” |
| 8 | 保存副本/导出权限统一 0600 | **成立**。FR-SEC-15（0600 + quarantine）、§13.7 `saveCopy`（0600）、表 16-2、OP-06 已关闭；全文没有 0644 残留。缺测试映射，见 AR2-07 |
| 9 | Meta 游标只有 `folo.sync.cursor`/`folo.sync.synced_at` | **成立**。全文只有这两个键（§4.1、§5.2、§8.4、§9.1、I-R-12、F40、TC-CAND-07 一致） |
| 10 | 所有 Appendix F 需求与实施 FR 都有测试映射 | **不完全成立**。Appendix F 的 54 条里 `FR-INIT-01`、`FR-IF-01` 未映射；实现类 FR 里 `FR-SEC-03`、`FR-SEC-15`、`FR-OBS-01` 等也未映射，见 AR2-07 |

## 2.6 本轮未覆盖

- 没有复跑 `scripts/check.sh`、Go/Swift 测试，也没有起服务或 App：整合稿是文档，本轮做的是文档级复核。
- 真实 Folo API 与真机验收（RI-R1…R3）、并发故障注入（L-2…L-5）、G0 真机预览：仍按 §14.4/§15.8 的“待验证”处理，本轮没有制造替代证据。
- 本轮判定以 Lead 指定的 `ace028cc…`（2127 行）为准：9 条都在该版本上逐条重跑过（12 处引文匹配、§14 映射解析、十项核查），此前十余次哈希变动只用于观察“哪些项被就地修掉”，不作为结论依据。若后续还有改动，请按条目 ID 与引文复核，先看 AR2-01 与 AR2-02（结构性表述）。
- Lead 本轮列出的新增/变化项（五个静态键、`sources_omitted`、F30 对账、`ord` 重排与冻结、`sources_used`/`sources_omitted`、`truncated` 剩余数、0600、RA-7 区分备份、RSK-15）我逐项看了：除 §2.3 的 AR2-05、AR2-09 指出的传播缺口外，其余都自洽；F30、RA-7、RSK-15 三处的写法比草稿更严格，没有发现新问题。

---

# 第 3 轮 · 冻结候选稿终审（2026-12-06）

## 3.0 对象与结论

| 项 | 内容 |
|---|---|
| 对象 | `docs/specs/folo-research-workflow/SPEC.md` |
| 版本 | **sha256 `da153068…`，2155 行**（Lead 声明在本轮完成前不再改动；本稿行号只对该版本有效） |
| 核对方式 | 文件哈希复算 → 逐条读 AR2-01…09 的修正位置 → 独立解析 §14 映射表与 Appendix F → 抽查 Lead 声明的机器检查 → 对新增机制（能力交集、研究通知/活动记录过滤、`event_log.research`）做一致性扫描 |
| 结论 | **无剩余阻断/重要问题。** 第 2 轮的 9 条全部关闭（含证据位置见 §3.1）。本轮只剩 5 条次要问题（§3.2），都不影响合同可实施性。 |
| 未覆盖 | 没有生产代码可跑，因此没有执行任何测试；真实 Folo API 仍 `[OPEN]`；真机验收（RA-1…RA-10、RI-R1…R3）不在文档评审范围。 |

## 3.1 AR2-01…AR2-09 核销（逐条，附本版本证据位置）

| 第 2 轮 | 状态 | 本版本的证据 | 核实要点 |
|---|---|---|---|
| AR2-01 §7.3 校验外溢到普通提交 | **关闭** | §7.3 首句（`docs/specs/folo-research-workflow/SPEC.md:725`）：**只有 `research_json` 非空的研究事项**才追加本节校验，普通事项完全沿用现有 `tasks.submit`；`ResearchSubmission{ItemID, Round, Brief, Artifacts}` 已移除 `Summary`（`docs/specs/folo-research-workflow/SPEC.md:144`）；§13.11 的调用同步（`docs/specs/folo-research-workflow/SPEC.md:1475-1477`）；TC-MEMO-06 增加“普通事项不带「未验证项：」和 `citations.json` 的既有提交照常成功”（`根 SPEC.md:1530`）；DR-F-25 记录该裁决（`docs/specs/folo-research-workflow/SPEC.md:1894`） | 三处口径一致：需求（FR-MEMO-01/FR-SEC-16）、伪代码（§13.11）、测试（TC-MEMO-06）。校验器不再接触 `summary`，与“摘要行由 core 检查”的分工一致 |
| AR2-02 过滤漏 `notify` 与活动记录 | **关闭** | §8.5 过滤清单加入 `notify/ack`、`snapshot.meta.log/log.appended/log.tail`（`docs/specs/folo-research-workflow/SPEC.md:968-975`）；迁移 v4 增加 `event_log.research`（`docs/specs/folo-research-workflow/SPEC.md:937`）；§10.2 定义 `AppendResearchEventLog`、既有通用活动记录同样标记、`limit` 与快照 100 条都在过滤后计算（`docs/specs/folo-research-workflow/SPEC.md:1129-1134`）；研究意图规则（`docs/specs/folo-research-workflow/SPEC.md:973`）；TC-CFG-06（`docs/specs/folo-research-workflow/SPEC.md:1504`）、RA-8a（`docs/specs/folo-research-workflow/SPEC.md:1704`）、CR-F-3（`docs/specs/folo-research-workflow/SPEC.md:1583`）、DoD-07（`docs/specs/folo-research-workflow/SPEC.md:1805`）、OWD-16（`docs/specs/folo-research-workflow/SPEC.md:1951`）、DR-F-26（`docs/specs/folo-research-workflow/SPEC.md:1895`） | 标记是持久列而不是按文案猜；无合格订阅时意图保持 `pending/held_dnd/held_digest`、不 `pushed`、不启动 60 秒、不 `dropped`，与根规格 §12.3/§12.4 的状态机对得上；旧 App 对新 App 之后才投递的意图也有 RA-8a 覆盖 |
| AR2-03 重复到达时 `last_added_at` | **关闭** | §5.2 第 3 步“`last_added_at` 不变”（`docs/specs/folo-research-workflow/SPEC.md:422`）；§13.1 伪代码“`last_added_at` 不变；只有真正新增收藏才改变排序”（`docs/specs/folo-research-workflow/SPEC.md:1291`）；TC-CAND-01 断言排序语义（`docs/specs/folo-research-workflow/SPEC.md:1506`） | 两处实现描述已一致，且与“按 `last_added_at` 降序/裁剪”的视图规则自洽 |
| AR2-04 表 16-2 的“分页 50” | **关闭** | 表 16-2 改为“单组详情上限 = `research.max_sources_per_task`（默认 20），不分页，超出只给 `sources_omitted`”（`docs/specs/folo-research-workflow/SPEC.md:1761`）；§13.2 的详情形状统一为 `{candidate: ResearchCandidateDetail, total_count, truncated}`（`docs/specs/folo-research-workflow/SPEC.md:1304`） | 与 §4.2 的 `ResearchCandidateDetail`、§8.1 的签名、FR-OBS-11 三处一致，全文不再出现“50 分页” |
| AR2-05 静态键计数、`FR-LEASE-06` 括注、`Fetch` 三处不一致 | **关闭** | 全文“四个键”为 0，表 9-1 与 TC-CFG-01、表 16-2、DoD-02、DR-F-16、OP-14 都是“五个键”（`docs/specs/folo-research-workflow/SPEC.md:1071`、`:1499`、`:1762`、`:1800`、`:1885`、`:1921`）；FR-LEASE-06 固定为 `folo.max_sync_pages`（`docs/specs/folo-research-workflow/SPEC.md:1256`）；`Fetch(ctx, cursor, limit)` 统一（`docs/specs/folo-research-workflow/SPEC.md:143`、`:443`、`:1273`），§13.1 用 `page.Favorites`/`page.NextCursor`/`page.HasMore`（`docs/specs/folo-research-workflow/SPEC.md:1276-1282`） | 超时归属也写清了：core 用 `folo.request_timeout_seconds` 派生 `ctx`，适配器只遵守 `ctx`（`docs/specs/folo-research-workflow/SPEC.md:1272`），与 §3.2 的“适配器只解码和映射”一致 |
| AR2-06 来源上限错误的优先级 | **关闭** | §8.6 首段把它登记为 §5.10 的**唯一明确扩展**：候选不存在先 `NOT_FOUND`，候选存在但超限未确认时在 `INVALID_STATE`/`VERSION_CONFLICT`/资格检查**之前**返回 `BAD_REQUEST(reason=source_limit)`（`docs/specs/folo-research-workflow/SPEC.md:1015`）；§5.7 与 §13.3 两个伪代码同名同序（`docs/specs/folo-research-workflow/SPEC.md:539-542`、`:1321-1322`）；TC-INIT-09 断言“同时旧版本+超限未确认时返回 `BAD_REQUEST(source_limit)` 而不是 `VERSION_CONFLICT`”（`docs/specs/folo-research-workflow/SPEC.md:1520`）；W0 的 AM 记录该顺序（`docs/specs/folo-research-workflow/SPEC.md:1735`、`:1750`） | 这是把偏差“登记成规则”而不是假装符合 §5.10，处理方式正确；测试覆盖了冲突优先级 |
| AR2-07 需求追溯缺口 | **关闭** | FR-TEST-03 明确规则只覆盖功能 FR，元需求（`FR-TEST-*`/`FR-WAVE-*`/`FR-ACC-*`/`FR-ERR-08`/`FR-ERR-09`/`FR-LEASE-08`）由 TC-ACC-01、分波评审与 DoD 核对（`docs/specs/folo-research-workflow/SPEC.md:1489`）；FR-INIT-01、FR-IF-01 进入表 14-2；FR-SEC-03 进 TC-INIT-01 映射列（`docs/specs/folo-research-workflow/SPEC.md:1512`）；FR-SEC-15 进 TC-MEMO-04（0600 + quarantine，`docs/specs/folo-research-workflow/SPEC.md:1528`）；FR-OBS-01 进 TC-SEC-01 与 CR-F-1（`docs/specs/folo-research-workflow/SPEC.md:1505`、`:1581`） | 我独立解析 §14 的 14-1/14-2/14-3 后，Appendix F 的 54 条全部有映射（0 缺失）；未映射的只剩 FR-TEST-03 明文豁免的元需求 |
| AR2-08 已领取但只剩旧连接 | **关闭** | §8.5 的 Agent 条把所有读写路径统一为 `NOT_FOUND`（含 `release`/`plan`/`progress`/`update`/`ask`/`submit` 与 `artifacts.*`，`docs/specs/folo-research-workflow/SPEC.md:970-971`）；新增“旧 Agent 的恢复边界”：声明能力的新 CLI 可用同一身份继续，或用户在 UI 释放/不需要处理（`docs/specs/folo-research-workflow/SPEC.md:975`）；RA-8d 覆盖这条人工恢复路径（`docs/specs/folo-research-workflow/SPEC.md:1707`） | 与租约按 `client_id` 记、能力按连接记的既有合同一致；`artifacts.*` 也纳入，堵住了“凭旧上传 ID 续写”的缝 |
| AR2-09 `sources_used/omitted` 未传播 | **关闭** | §4.5 溯源链、§4.6 表、§7.7 时间线表、FR-OBS-08、OWD-04、TC-INIT-01 六处都带上两键，并断言 `sources_used + sources_omitted = favorites`（`docs/specs/folo-research-workflow/SPEC.md:347`、`:355`、`:802`、`:1145`、`:1939`、`:1512`） | 与 §5.7/§13.3 的写入、FR-INIT-09 的 `schema_version` 一致；OWD-04“键名一次定好”的清单也补齐了 |

补充核查（Lead 本轮另加）：**有效能力 = `hello.client.features ∩ hello.result.features`，订阅再 ∩ `subscribe.features`，任一缺失视为未声明**——写在 §8.5（`docs/specs/folo-research-workflow/SPEC.md:967`），与 FR-CFG-09 的三处声明、§13.10 的过滤伪代码一致；DR-F-25/DR-F-26 两条新裁决记录在 Appendix B（`docs/specs/folo-research-workflow/SPEC.md:1894-1895`）。这条规则本身没有语义问题（旧服务无 `features` → 交集为空 → 行为等同未声明），但它没有对应的需求 ID 与测试，见 AR3-01。

## 3.2 仍然成立的问题（5 条，全部次要）

### AR3-01 能力交集规则只写在 §8.5 的说明段，没有需求 ID，也没有测试

- 严重度：次要（已证实）
- 位置：`docs/specs/folo-research-workflow/SPEC.md:967`（「连接的有效能力是 `hello.client.features ∩ hello.result.features`；订阅连接再与 `subscribe.features` 求交，任一缺失都视为未声明」）
- 证据：全文 `∩` 只出现这一处；FR-CFG-09（`docs/specs/folo-research-workflow/SPEC.md:1091-1096`）只描述三处声明与“不跨连接记忆”，FR-CFG-13（`docs/specs/folo-research-workflow/SPEC.md:1096-1102`）的过滤规则只按“是否声明”分支，都没有交集语义；TC-CFG-04（`docs/specs/folo-research-workflow/SPEC.md:1502`）测三处声明、`METHOD_NOT_FOUND` 与旧服务形态，TC-CFG-06（`docs/specs/folo-research-workflow/SPEC.md:1504`）测声明/未声明与不跨连接记忆，没有一条构造“客户端声明了 research，但 `hello.result.features` 不含 research”的组合。
- 失败场景：这条 MUST 级行为的唯一实现依据是一段说明文字。实现者若把“连接声明”直接当有效能力（不读 `hello.result.features`），在“新 App + 服务端功能被关掉/降级”的组合下仍会显示研究入口并发起 `research.*`，得到 `METHOD_NOT_FOUND` 之后才隐藏——这正是交集规则要避免的抖动。测试矩阵也不会发现，因为没有任何用例让 `result.features` 缺席。
- 建议修法：把交集写进 FR-CFG-09（一句话：“有效能力取三方交集”），并在 TC-CFG-04 或 TC-CFG-06 增加一个用例：测试钩子让 `hello.result.features` 为空/不含 `research`，断言 `research.list` 得 `METHOD_NOT_FOUND`、UI 隐藏入口、Agent 看不到研究事项。

### AR3-02 两类汇总“分别生成标题列表”，与根规格“只投一条 / 合并成一条”冲突

- 严重度：次要（已证实；与根合同冲突）
- 位置：`docs/specs/folo-research-workflow/SPEC.md:973`（「免打扰汇总、digest、离开期间汇总按普通与研究两类分别选连接、计数和生成标题列表，MUST NOT 把研究事项的数量或标题混入发给未声明连接的汇总」）
- 证据：根规格 §12.3（`根 SPEC.md:1530`）规定「摘要时间落在免打扰期间时，推迟到免打扰结束，与免打扰汇总合并成一条」；§12.4（`根 SPEC.md:1536`）规定「仍然相关的意图超过 1 条时，**只投一条**「离开期间：N 件事项需要你」」。本规格按“两类分别生成标题列表”，当同一个声明了 `research` 的连接同时承载两类意图时，字面上会生成两条汇总。
- 失败场景：新 App 离线一段时间后重连，待处理既有普通事项又有研究事项：按本规格会收到两条「离开期间」汇总（一条普通、一条研究），而根规格承诺一条；如果实现按“合并成一条”写，测试又可能按“两类分别计数”断言，两边对不上。用户侧表现为同一次重连收到两条语义重复的系统通知。
- 建议修法：补一句路由规则——“同一合格连接同时承载两类时合并为一条汇总（研究条目的数量与标题只在这条合格连接上计入）；只有研究那部分找不到合格连接时才留待下次，不得并入普通汇总”。这样既保住根规格的“一条”，也保住 B-10 的“不向未声明连接泄漏”。

### AR3-03 活动记录“limit 在过滤后计算”与根规格的全局 500 条保留，需要说明可见条数不是保证

- 严重度：次要（需确认）
- 位置：`docs/specs/folo-research-workflow/SPEC.md:1133`（「`limit` 和快照最近 100 条都在过滤后计算」）与 `docs/specs/folo-research-workflow/SPEC.md:951`（`event_log.research=1` 的记录「沿用活动记录 30 天/500 条清理」）；根规格 §15（`根 SPEC.md:1654`）是“最多保留 500 条，写入新记录的同一事务里删除更早的记录”
- 证据：存储层仍是全局 500 行上限（本规格没有改保留策略），过滤发生在读路径。若研究记录占满 500 行，未声明连接即使请求 `limit=500` 也只能看到很少几条。
- 失败场景：该用户研究活动频繁时，旧 App 的活动记录页可能几乎空白——这本身可以接受，但规格没有说明这是预期行为；若实现或验收把“在过滤后计算”理解成“旧 App 仍能看到 500 条”，就会得出“必须按类保留”的结论，从而改动根规格的保留策略（需要 AM），而本规格并未登记这条冲突。
- 建议修法：在 §10.2 或 §8.4 补一句“过滤后最多返回 `limit` 条，可能少于 `limit`；存储上限仍按根规格的全局 500 条，不按类保留”。若产品希望旧 App 始终有 500 条可见记录，则要显式提出“按可见性分别保留”并走 AM。

### AR3-04 `AppendResearchEventLog(at, text)` 的冻结签名与五处单参调用不一致

- 严重度：次要（已证实）
- 位置：`docs/specs/folo-research-workflow/SPEC.md:145`（store 接口「新增 `AppendResearchEventLog(at, text)`」）与 `docs/specs/folo-research-workflow/SPEC.md:559`、`:569`、`:1284`、`:1338`、`:1355`（全部只传文案）
- 证据：现有同类方法是 `AppendEventLog(at time.Time, text string)`（`server/internal/store/tx.go:1827`），所以冻结签名取两参是合理的；但本规格所有调用点都只传一个参数，实现者要么改签名、要么在每个调用点补时间，两种都会与 §3.2 冻结接口对不上。
- 失败场景：W0 按 §3.2 冻结 `(at, text)`，W1/W2 按 §13.1、§5.7 写单参调用 → 编译期才发现；若实现者改签名取 `(text)` 内部取 `now`，则冻结接口与 AM 记录不一致，评审时会被判“改了冻结接口”。
- 建议修法：二选一并统一——把接口改成 `AppendResearchEventLog(text string)`（内部取 `now`，与调用点一致），或把五处调用补成 `(now, text)`。

### AR3-05 同步收尾的活动记录放在独立事务，与 §5.2“写在运行的最后一个事务里”不一致

- 严重度：次要（已证实）
- 位置：`docs/specs/folo-research-workflow/SPEC.md:445`（同步运行表：「活动记录……写在运行的最后一个事务里」）与 `docs/specs/folo-research-workflow/SPEC.md:1284`（§13.1：「`writer.run_tx(AppendResearchEventLog("Folo 收藏已进入研究候选：N 条"))`」——循环结束后的独立事务）
- 证据：`added_total` 在循环内累加，收尾事务在循环之后单独提交；两者都在规格里，但一个说“最后一个事务”，一个另起事务。
- 失败场景：如果最后一个成功页提交后、收尾事务前进程崩溃，本轮的活动记录丢失（下一次运行从已推进的游标继续，不会再补这条），而按 §5.2 的写法不会丢。这类差异只会出现在崩溃路径，测试很难覆盖，但它决定了 `added_total` 的生命周期与事务边界。
- 建议修法：二选一并写明——在 `page.HasMore == false` 的那一页把活动记录并入同一事务（此时 `added_total` 已确定），或把 §5.2 的措辞改成“运行结束后由独立事务写一条，崩溃时允许丢失”。

## 3.3 对 Lead 机器检查的独立抽验（不重复其结论，只列我实际跑过的）

| 检查 | 方法 | 结果 |
|---|---|---|
| Appendix F 全量映射 | 解析 §14 的 14-1（映射列）/14-2/14-3/14-4/14-5 表格，与 Appendix F 的 54 条对照 | 54/54 有映射；未映射项只剩 FR-TEST-03 明文豁免的元需求（FR-TEST-*、FR-WAVE-*、FR-ACC-*、FR-ERR-08/09、FR-LEASE-08） |
| 测试 ID 唯一 | 正则统计 `TC-[A-Z]+-\d+` | 50 个，全部唯一 |
| 代码围栏配对 | 统计代码围栏行数 | 44 个，偶数，无未闭合围栏 |
| 旧接口/旧数值残留 | 搜索 `0644`、`四个键`、`分页大小（50）`、`persisted_cursor`、`batch.hasMore`、`for fav in batch` | 全部为 0 |
| 需求定义与 Appendix F 索引 | 对照“正文定义的 FR”与 Appendix F 的 54 条 | Appendix F 中的 ID 在正文都有定义；实现类 FR 不重复列入 Appendix F（与“54 条核心 + 73 条实施需求”的分工一致） |
| 本轮新增键的传播 | 搜索 `sources_used`/`sources_omitted`/`event_log.research`/`∩` | 前三个按设计多处于场；`∩` 只有 1 处，已记为 AR3-01 |
| 代码引用可解析 | 抽查本稿引用的代码路径 | `server/internal/store/tx.go:1827`（`AppendEventLog` 签名）、`transitions.go`、`visibility.go`、`enums/types` 等均存在 |

## 3.4 本轮未覆盖

- 没有生产实现可跑：本轮没有执行 `scripts/check.sh`、Go/Swift 测试或任何 e2e；上面所有结论都来自文档与既有代码的静态核对。
- 真实 Folo API（OP-01/OP-02）、真机验收（RA-1…RA-10、RI-R1…R3）、并发故障注入（L-2…L-5）、G0 动态预览：仍按“待验证”处理，本轮没有制造替代证据。
- 本稿只对 `da153068…` 负责：若冻结后仍有提交，请按条目 ID 复核；AR2 系列与 AR3-01…05 都以本章节与 §2 的定位为准。

---

## 第 3 轮补充核销（AR3-01…AR3-05）

对象：`docs/specs/folo-research-workflow/SPEC.md`，**sha256 `47545aee…`，2155 行**（Lead 声明本轮回复前不再改动）。以下行号只对该哈希有效。

**结论：5 条全部关闭，无剩余阻断/重要/次要问题。** 复算哈希一致；除下列五处修正外，先前 63 个锚点抽查全部仍成立（含 `:144`、`:725`、`:967`、`:1504`、`:1894`、`:1895`、`:1951`、`:1704`、`:1707`），未发现修正带来的回归。

| 原发现 | 状态 | 本版本证据 | 核实要点 |
|---|---|---|---|
| AR3-01 能力交集无需求 ID/测试 | **关闭** | FR-CFG-09 正文加入「有效能力取 `hello.client.features ∩ hello.result.features`；订阅连接再与 `subscribe.features` 求交，任一缺失都视为未声明」（`SPEC.md:1095`）；TC-CFG-04 改为「测试钩子让客户端声明了 `research`、但 `hello.result.features` 为空/不含它，此时 UI 隐藏入口、`research.list` 得 `METHOD_NOT_FOUND`、Agent 看不到研究事项；旧服务返回形态同样隐藏入口，服务恢复能力后不依赖另一连接记忆」（`SPEC.md:1502`） | 需求、接口说明（§8.5 `:967`）、测试三处口径一致；钩子覆盖了当初缺失的“客户端声明、服务端不认”组合 |
| AR3-02 两类汇总与根规格“一条”冲突 | **关闭** | §8.5 改为「先分别选择普通与研究意图的目标连接，再按目标连接生成：同一合格连接同时承载两类时仍只生成一条，合计数量与标题列表都放入这一条；研究条目的数量与标题只在声明能力的连接计入……若两类目标连接不同，可以各生成一条；研究部分没有合格连接时留待下次，不得并入普通汇总」（`SPEC.md:973`）；§13.10 同步（`SPEC.md:1450`）；冲突表同步（`SPEC.md:1002`）；TC-CFG-06 同步（`SPEC.md:1504`）；OWD-16 同步（`SPEC.md:1951`） | 根规格“合并成一条/只投一条”在“同一合格连接”这一情形下恢复成立；不同目标连接分离是显式可选路径，不再与根合同冲突；未声明连接仍不含研究计数/标题 |
| AR3-03 过滤后 limit 与全局 500 的语义 | **关闭** | §10.2 明确「`limit` 和快照最近 100 条都在过滤后计算；过滤后最多返回所请求条数，可能更少。存储上限仍是全局 500 条，不按可见性分类保留，也不为旧连接额外补回历史记录」（`SPEC.md:1133`）；TC-CFG-06 同步「可见条数可少于 limit、全局 500 条不按类保留」（`SPEC.md:1504`） | 不再有“保证 500 条可见”的误读空间，也不需要改根 §15 的保留策略 |
| AR3-04 `AppendResearchEventLog` 签名不一致 | **关闭** | 五处调用全部改为 `(now, text)`：`SPEC.md:559`、`:569`、`:1284`、`:1338`、`:1355`；冻结签名仍是 `(at, text)`（`SPEC.md:145`） | 与现有 `AppendEventLog(at time.Time, text string)`（`server/internal/store/tx.go:1827`）同形，W0 冻结接口无需再改 |
| AR3-05 收尾活动记录的事务归属 | **关闭** | §5.2 改为「一次运行结束后的独立小事务写一条……它只是观测记录，不与收藏/游标同事务：收尾前崩溃或该小事务失败时允许缺这一条，下次运行不补写、不因此重放已提交收藏」（`SPEC.md:445`）；§13.1 的独立收尾事务与注释同步（`SPEC.md:1284`）；TC-CAND-07 增加「收尾前崩溃允许缺本次汇总活动记录，下次不补写、不重放收藏」（`SPEC.md:1545`） | 两处措辞与实现路径统一；“可丢、不补写、不重放”是明确语义，不再是模糊的“最后一个事务” |

**核查范围**：复算哈希与行数 → 逐条读上述五处修正及其同步点（§8.5、§10.2、§13.1、§13.10、冲突表、OWD-16、TC-CFG-04/06、TC-CAND-07）→ 对 24 个“行号 + 期望内容”锚点做回归（含未修改的关键位置）→ 搜索是否引入新的旧写法残留。没有生产代码可跑，未执行测试；真实 Folo API 与真机验收仍不在本轮范围。
