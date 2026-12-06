# W0 冻结与骨架评审记录

日期：2026-12-06
执行：Lead 单 agent，`pi / glm-5.4 / digua-4d42a9e9`
供应位置：`b244b1563579cd3cb29db0cc4d404c5b4c6beac2cb60a0ad9a1f126cba43ae36`（已验证的 Mac Mini）
依据：`docs/specs/folo-research-workflow/SPEC.md` §16.2 W0、§16.3 退出门，AM-041。

## 1. 范围结论

W0 只完成冻结合同、双端协议类型、Go 接口、错误优先级骨架、迁移 v4 空壳和合成假事件源样例。没有新增 Worker，没有访问真实 Folo，没有读取或输出真实凭据，没有开始 W1–W4，也没有 push、merge 或 PR。

以下内容**尚未实现**，不能写成已完成：

- `research.*`、`folo.*` 的可调用 handler，服务端 hello 能力结果、连接状态保存和按连接过滤；
- 候选/收藏 SQL、简报的现有事项 SQL 读写、`AppendResearchEventLog`、`ClearResearchData`；
- `EnsureBuiltin(src_folo)`、五个静态配置键、导出 v3、`data.clear` 新清单、客户端保留名；
- mock/真实 Folo 适配器、`ResearchArtifactValidator` 实现、CLI hello 声明与研究输出；
- App 候选分组、发起 Sheet、设置卡片、运行时能力声明和候选模型应用；
- RA-1…RA-10、RI-R1…RI-R3 及真实成果预览/并发故障验收。

`research.changed` 已能双端解码，但 W0 的 App 快照模型只做兼容忽略；候选模型在 W2 才接入，不是界面功能已交付。

## 2. 冻结内容与追溯

| W0 要求 | 实际落点 | 结论 |
|---|---|---|
| AM-041 与 SPEC §4/§8 对齐 | `docs/contracts/amendments.md` 新增协议、能力、错误、接口、迁移和归属六节 | 完成 |
| 双端协议与金样例 | Go `protocol/research.go`，Swift `Protocol/Research.swift`；类型、方法、事件和信封样例 | 完成，双端往返一致 |
| 能力协商 | 三处可选 `features`、`Principal.Features`、`IntersectFeatures` 纯函数与缺省组合测试 | 合同完成；连接接线留 W1/W2 |
| 错误优先级 | `CheckResearchLaunchCandidate` 及表驱动测试，固定 NOT_FOUND → 来源上限 → 状态 → 版本 | 完成 |
| `CandidateSource` | `internal/sources/api.go`；`Start/Stop/Status/Fetch(ctx,cursor,limit)` 与 `RawFavorite/FetchResult` | 接口完成，未实现适配器 |
| `ResearchArtifactValidator` | `core/api.go` 声明；`ResearchSubmission` 不含 Summary | 接口完成，实现留 W1 |
| store 候选事务接口 | `store/research.go` 的 `ResearchReader/ResearchReadTx/ResearchWriteTx` 与内部标记 | 接口完成，SQL 留 W1 |
| `Transitions` 发起方法 | `LaunchResearch`、`IgnoreResearch`；现有实现与 stub 均显式返回 not implemented | 骨架完成 |
| 迁移 v4 空壳 | 两张 STRICT 表、索引、简报表列、活动标记；旧行默认 NULL/0，外键级联测试 | 完成空壳，不用于生产迁移 |
| 假事件源合同样例 | `server/testdata/sources/folo/`，仅 `example.test` 合成数据 | Lead 评审通过，非真实 API |
| owns 与 Owners | `docs/plan/PACKAGES.json`、`rpc/dispatch.go` | 完成；handler 明确标为 W1 归属 |

## 3. 合成合同样例评审

Lead 逐项核对：

- `fetch-page.json` 可严格解码为两条收藏，`next_cursor="opaque:page-2"`、`has_more=true`。
- 字段能映射到 `RawFavorite`；空 URL、缺失发布时间与空作者有覆盖。
- URL 只使用保留域名 `example.test`，没有端点猜测、token、Cookie 或真实收藏内容。
- 空游标、`NextCursor` 不透明、`HasMore` 和 `Fetch(ctx,cursor,limit)` 签名与 AM-041 一致。
- 样例 README 明确禁止把合成样例当作真实连接、RA 或 RI 证据。

这是 W0 单 agent 的 Lead 评审，不是独立反方评审；没有为满足流程而虚构另一个评审者。W1 的对抗式评审仍按后续波次执行。

## 4. 实际检查

1. 定向 Go 合同检查：`go test -count=1 -run 'TestAM041|TestGolden' ./internal/protocol ./internal/core ./internal/sources ./internal/store`，通过。
2. 迁移与旧合同检查：`go test -count=1 -run 'TestAM041|TestI1_MigrationV3OrphanedAt|TestD|TestI1' ./internal/store ./internal/protocol ./internal/core ./internal/sources ./internal/rpc`，通过。
3. Swift 金样例：`swift test --filter GoldenTests`，17 项通过；新增 `ResearchProtocolTests` 另有 5 项通过。
4. 真实进程导出/清除与隐私回归：`go test -count=1 -run 'TestE2E07ExportClear|TestE2E09Plaintext' -v ./e2e`，通过。
5. 完整检查：`LOOPBACK_CHECK_LOG=/tmp/loopback-w0-check.log scripts/check.sh`，gofmt、go vet、全量 Go `-race`、分层、图标资源、Swift 构建与测试全部通过，末行 `check: all passed`。

检查中修正了两处 W0 兼容问题：旧订阅测试的参数类型改为 `SubscribeParams`；e2e 的 v2 迁移夹具先移除 v4 表/列再移除 v3 字段。修正后完整检查通过，没有跳过失败测试。

本轮没有运行真实 Folo、真实备忘录验收或 RA/RI；这些仍是 `[OPEN]`/待验证，不属于 W0 的通过范围。

## 5. 文件与兼容性复核

- 根 `SPEC.md` 未修改，原 Folo SPEC 的 SHA-256 仍为 `47545aee918fb9b7455d3868e5bb150a3ce096b3b5bcc5146c2a3cd4d34c4530`。
- `app/Sources/LoopbackApp/**`、`server/internal/config/**`、`design/current/**` 未修改；生产 UI、设置和普通任务行为未变。
- 旧 hello/subscribe 请求仍可缺省 `features`；旧快照和旧事件金样例继续往返。新增枚举、方法、视图和快照字段均为兼容增量。
- v4 迁移前仍生成 v3 一致备份；既有事项 `research_json` 为 NULL，既有活动 `research=0`，事项删除时候选和收藏的外键级联已验证。
- `PACKAGES.json` 可解析；协议与假事件源 JSON 均可解析；`git diff --check` 无诊断。

## 6. W1 准入

W0 的技术退出门已满足：AM 已登记、金样例双端一致、合成合同样例经 Lead 评审、完整检查通过。W1 尚未开工，需用户确认后才能进入；W1 仍需完成存储、候选域、过滤、mock 适配器、校验器实现及自己的对抗式评审。真实 Folo 接口与凭据继续按 `OPEN` 处理，不得阻塞合成合同，也不得伪造真实验收。
