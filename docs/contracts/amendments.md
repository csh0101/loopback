# 变更申请与处理记录

规格定稿（v2）之后，对冻结接口或规格条款的修改一律记在这里：编号、来源、内容、处理结果、日期。

| 编号 | 来源 | 内容 | 处理 | 日期 |
|---|---|---|---|---|
| AM-001 | 第 0a 波平台探针 | App 安装位置要求；后台服务禁用的检测方法；Secret 存储选 `/usr/bin/security`；关闭 O-5、O-6，收窄 O-2 | 已合入 SPEC §3.6、§9.4.1、B.3 D-50、B.4 | 2026-12-01 |

## 待主控处理（第 0b 波 P00 提出，2026-12-01）

以下是骨架冻结时遇到的规格空白或矛盾。P00 已按“建议”一栏实现（标注“已按此实现”），等待主控确认后合入 SPEC 或改回。

| 编号 | SPEC | 问题 | 建议 |
|---|---|---|---|
| P00-01 | §6.5.1、§5.6、§18.3 | 持有者再次 `tasks.claim` 要“返回原租约”，但服务只存租约哈希，签名里也没有 `lease` 参数 | `tasks.claim` 增加可选参数 `lease`；带上且匹配当前有效租约时原样返回（已按此实现） |
| P00-02 | §6.5.5、§7.1 | CLI 凭据按 `<instance_id>/<name>` 存，但没有任何方法返回 `instance_id` | `hello` 结果增加 `instance_id`（已按此实现） |
| P00-03 | §6.6 | `subscribe` 成功时是否先回一个成功信封没写；快照事件信封的 `seq` 取值没写 | 先回 `{"ok":true,"result":{}}`，再推事件；快照事件的 `seq` 等于 `rev`（已按此实现） |
| P00-04 | §6.5.4 | `items.assign/take_over/release/accept/dismiss/wake/reopen/answer/reject/snooze` 的结果没写 | 可撤销动作（T4、T5、T14、T15、T16、T17、T18/T19、T24）返回 `{undo_token, cursor}`；`reopen`、`answer`、`undo` 返回 `{cursor}`（已按此实现） |
| P00-05 | §6.2、§6.5 | “所有变更方法结果带 cursor”，但哪些方法算变更没有列表 | 以 `protocol.Methods` 的 `Mutation` 标记为准：`artifacts.*`、`notify.ack`、`clients.register`（不走幂等）、`feishu.pairing_code` 等算变更；`agents.heartbeat`、`feishu.test`、`data.export`、`debug.test_item` 不算（已按此实现） |
| P00-06 | §12.2、§12.3、§12.4 | 免打扰结束汇总、合并摘要、离开期间汇总三种通知没有类别名 | 增加类别 `summary`（已按此实现） |
| P00-07 | §6.5.5 | `hello` 的 `client.kind` 取值没写 | `app`（Loopback.app）、`cli`（loopbackctl）（已按此实现） |
| P00-08 | §7.1 | 凭据文件只规定了按实例和名字存 `{token, client_id, credential_gen}` | `{"version":1,"instances":{"<instance_id>":{"<name>":{"kind","token","client_id","credential_gen"}}}}`，金样例 `server/testdata/protocol/cli/credentials.json`（已按此实现） |
| P00-09 | §6.3、§6.8、§16 F17 | 带无效或已作废的 token 调用匿名可用的方法（`hello`、`status`、`clients.register`）时，返回 `UNAUTHENTICATED` 还是按匿名处理没写 | 按匿名处理；受限方法仍返回 `UNAUTHENTICATED`。这样凭据过期时 `loopbackctl status` 仍可用（slice 已按此实现，正式实现由 P02 决定） |
| P00-10 | §7.3 | `ARTIFACT_INVALID`、`ARTIFACT_TOO_LARGE` 是智能体提交时的常见错误，却落在退出码 10；`SOURCE_UNAVAILABLE`、`UNDO_*`、`SEND_*` 也是 10 | 照表实现（未列出的一律 10）；建议把 `ARTIFACT_*` 归入 1 或 4，并在 Skill 退出码表里说明 |
| P00-11 | §5.8 | `eligible()` 里有 `not item.test`，但测试事项从不建事项（M-31） | 从公式里删掉 `item.test`；`store.Item` 没有这个字段 |
| P00-12 | PACKAGES | 协议视图投影（ItemView、TaskView、ClientView、SourceView）没有归属文件 | 归 P03 的 `core/visibility.go`（接口 `core.Views`），`eligibility_label` 调 P07 的 `Eligibility.Label` |
| P00-13 | PACKAGES、§15 | 服务日志（JSON Lines、按大小轮转、脱敏、SDK 脱敏适配器）没有归属包 | 新增 `internal/platform/logging.go` 归 P02，或新增 `internal/logging` 包 |
| P00-14 | PACKAGES | `cmd/**` 归 P00，但 P15 落地 `internal/cli/commands` 后，`cmd/loopbackctl/main.go` 需要加一行空导入；各服务落地后 `cmd/loopbackd` 的接线也可能要调整 | 由主控在波次之间补；或把 `cmd/**` 的后续修改权交给对应包 |
| P00-15 | PACKAGES | 几个方法的 handler 文件归属在 PACKAGES 里不明确 | `items.reply_source` → `handlers_feishu.go`（P16）；`items.artifact_path` → `handlers_artifacts.go`（P09）；`routes.*`、`service.*`、`settings.*`、`data.*`、`debug.test_item`、`log.tail` → `handlers_items.go`（P13）。完整表见 `server/internal/rpc/dispatch.go` 的 `Owners` |
| P00-16 | PACKAGES | P00 的 owns 是 `server/internal/*/doc.go`，匹配不到 `server/internal/sources/feishu/{doc,api}.go`；另外 §9.1 的适配器契约放在新建的父包 `internal/sources` | 确认这两处由 P00 创建；`internal/sources/api.go` 之后归 P16 |
| P00-17 | §3.4、go.mod | `go 1.23` 指令下，`modernc.org/sqlite` v1.37 起要求 `go 1.23.0` 或更高 | 固定 `modernc.org/sqlite v1.36.0`、`go-toml/v2 v2.2.4`；升级驱动需要同时改 go 指令 |
| P00-18 | §19、§20.1 | “不含 `full_`”的完整规模测试命名没有约定 | 测试函数名用 `TestFull_` 前缀，`check.sh` 用 `-skip '^TestFull_'` 跳过 |
| P00-19 | 附录 E | 冻结接口的空实现一律报 not implemented，会让较早波次的包测试不了跨波次的接缝 | core 的 `Undo`（Snapshot/Record）、`Eligibility.Label`、`Waits.OnCommit`、`Clients.OnCommit`、注入的 `Notifier`、`ArtifactHooks`、`Presence` 用中性空实现；`Mutator` 的空实现是不带幂等的基本执行器 |
| P00-20 | §5.6、§9.7、§18.11 | `items.reply_source` 带 `request_id`，但它的两阶段发送无法放进一次同事务幂等；Outbound 记录本身就按 `request_id` 去重 | `items.reply_source` 不走 §5.6 幂等缓存，由 Outbound 记录承担（`protocol.Methods` 里 `Idempotent=false`，已按此实现） |
| P00-21 | §5.7、§6.5.2、§13.3 | 撤销 T14、T24 会让原租约恢复有效，但 T14、T24 已经删除了这一轮未挂接的成果，智能体手里已 commit 的 `artifact_id` 随之失效 | 二选一：撤销窗口（8 秒）内推迟删除，撤销时一并恢复；或明确写“撤销后需重新上传”，并在 `restored` 唤醒时说明 |
| P00-22 | §6.2、§6.3 | 示例里 `details`、`token` 都写出来了，但没说是否可缺省 | `error.details` 为空时省略；`clients.register` 的 `token` 只在新建和重新发放凭据时返回，“token 匹配、返回当前状态”时省略（已按此实现，Swift 端按可选解码） |
| P00-23 | §19.1、工具链 | 只有 Command Line Tools 时，`swift test` 编译测试目标偶发 “plugin for module 'TestingMacros' not found”（同一份代码约一半概率失败，`--build-system native` 则完全找不到 Testing） | `check.sh` 先 `swift build --build-tests`，只在遇到这条错误时重试（最多 6 次），再 `swift test --skip-build`；记入 `docs/IMPLEMENTATION.md` 平台结论 |

## P00 骨架复核待裁决项

| 关联 | 待裁决内容 | 骨架状态 |
|---|---|---|
| P00-02、P00-08、P00-22 | CLI 丢失本地凭据后按码重新发放，无从推导服务端 credential_gen。建议将它列为 clients.register 所有成功结果的必填字段。降级且未能打开数据库时 hello 的 instance_id 也无法从库中读取，此时不得读写以空串为实例的凭据。 | Go、Swift、slice 和金样例已补 credential_gen。 |
| P00-03、§6.7 | 一笔事务可同时产生 item、counts、notify 事件，三者的 seq 均等于同一 cursor。建议写明事务间递增、事务内允许相等；订阅者保留快照边界 rev，逐帧应用同一 seq 的不同增量。 | 现有事件结构可表达，无需增加事件编号。 |
| §5.6、§5.9 | claim/track 结果含明文租约，直接持久化成功 JSON 会绕过“服务只存哈希”。主控需指定可跨重启原样重放、同时满足租约存储约束的方案。 | 未选择密钥保管或协议变更方案。 |
| P00-13、P00-14、P00-16、PACKAGES | P15 的 commands 目录尚不存在，主控需在 P15 落地时补 CLI 主程序空导入。P17 可直接在自己的 Info.plist 用 NSPrincipalClass 指定自己的应用类。P02、P04（platform 部分）、P05、P07、P08、P12、P13、P14 等包的精确 owns 没覆盖对应测试文件；P17、P20 也无独立测试路径。 | Owners 表覆盖所有 RPC；主控仍需分配日志、测试文件及跨包接线责任。 |
