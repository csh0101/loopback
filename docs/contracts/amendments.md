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

## 主控裁决（AM-002，2026-12-01，合并 P00 后）

依据：P00 实现者的 23 条申请、P00 评审的意见与 4 组复核项。结论已同步写入 SPEC.md（相关章节注有 AM-002），以下为准。

| 申请 | 裁决 | 结论 |
|---|---|---|
| P00-01 | 同意 | `tasks.claim` 增加可选参数 `lease`；它与该事项当前的有效租约匹配时，原样返回（§6.5.1）。 |
| 租约重放（复核项 3） | 新规定 | `tasks.claim` 和 `tasks.track` 的幂等记录里，MUST NOT 保存租约明文，结果中的 `lease` 字段置空后再存。用同一个 `request_id` 重放时，服务轮换租约：签发新租约，旧租约以 `reissued` 结束，返回新租约。CLI 只在没收到响应时才会重放，所以拿到新租约的仍是同一个调用方。`Lease.end_reason` 增加 `reissued`（§4.1.6、§5.6、§5.9）。 |
| P00-02 | 修改后同意 | `hello` 结果增加 `instance_id`。降级模式下读不到时为 `null`，此时 CLI MUST NOT 读写凭据，提示「回环服务处于降级模式」并以退出码 2 结束（§6.5.5、§7.1）。 |
| P00-03、复核项 2 | 修改后同意 | `subscribe` 先回 `{ok:true,result:{}}`，再推事件；快照事件的 `seq` 等于 `rev`。同一个事务产生的多条增量**共享同一个 `seq`**：事务之间严格递增，事务之内相等，按推送顺序依次应用。客户端只能丢弃 `seq ≤ rev` 的事件，不得按“`seq ≤ 上一条`”来丢（§6.6、§6.7）。 |
| P00-04 | 同意 | 可撤销动作返回 `{undo_token, cursor}`；`reopen`、`answer`、`undo` 返回 `{cursor}`（§6.5.4）。 |
| P00-05 | 修改后同意 | “变更方法”以 `protocol.Methods` 的 `Mutation` 标记为准。`agents.heartbeat`、`feishu.test`、`data.export`、`debug.test_item` 不算变更；heartbeat 的节流落库不推进 `event_cursor`；token 匹配的重复注册属于只读分支。 |
| P00-06 | 同意 | 通知新增类别 `summary`，用于免打扰汇总、合并摘要和离开期间汇总，没有单独的开关，遵循各自的触发条件（§12.2）。 |
| P00-07 | 同意 | `hello.client.kind` 取 `app` 或 `cli`，只说明是哪种客户端，不决定身份。 |
| P00-08、P00-22、复核项 1 | 同意 | 凭据文件格式为 `{version:1,instances:{<instance_id>:{<name>:{kind,token,client_id,credential_gen}}}}`。`clients.register` 的所有成功结果 MUST 带 `credential_gen`；`token` 只在新建和重新发放时返回；`error.details` 为空时省略（§6.3、§7.1）。 |
| P00-09 | 修改后同意 | 带了无效或已作废的 token，调用 `hello`、`status` 时按匿名处理；调用 `clients.register` 时按“token 不匹配”的分支处理（名字已存在则返回 `CLIENT_NAME_TAKEN`，否则按新注册）；调用其他方法时返回 `UNAUTHENTICATED`（§6.3、§5.10）。 |
| P00-10 | 驳回 | 退出码保持 §7.3。`ARTIFACT_*` 等错误仍为 10；Skill 的退出码表补一行：「退出码 10 且 `error: ARTIFACT_*`：检查文件后重新提交」（§8.2）。 |
| P00-11 | 同意 | 从 `eligible()` 里删除 `not item.test`；Item 不设 `test` 字段（§4.1.1、§5.8）。 |
| P00-12 | 同意 | 视图投影（ItemView、TaskView、ClientView、SourceView）归 P03 的 `core/visibility.go`（接口 `core.Views`）；`eligibility_label` 调用 P07 的 `Eligibility.Label`。 |
| P00-13 | 同意 | 服务日志（JSON Lines、轮转、脱敏、SDK 日志适配器）归 P02，文件为 `server/internal/platform/logging.go`（PACKAGES 已更新）。 |
| P00-14 | 同意 | `cmd/**` 仍归 P00。P15 合入时，由主控在 `cmd/loopbackctl/main.go` 补空导入；各服务包落地后，`cmd/loopbackd` 的接线也由主控在两波之间调整。P17 通过自己的 Info.plist 里的 `NSPrincipalClass` 接入。 |
| P00-15 | 同意 | handler 文件的归属以 `rpc/dispatch.go` 的 `Owners` 表为准。 |
| P00-16 | 同意 | 追认 P00 创建 `internal/sources`（§9.1 契约，冻结）和 `internal/sources/feishu` 的桩。P16 不改父包；§3.5 的分层约束同样适用于父包。 |
| P00-17 | 同意 | 固定 `modernc.org/sqlite` v1.36.0、`go-toml/v2` v2.2.4。升级时须一并复核 `go` 指令的版本。 |
| P00-18 | 同意 | 完整规模的测试函数用 `TestFull_` 前缀；`check.sh` 用 `-skip '^TestFull_'` 跳过它们。 |
| P00-19 | 修改后同意 | 跨波次接缝可以使用中性的空实现。第 2 波结束后，主控把 e2e 切到真实实现，并用测试确认没有任何中性实现残留在生产接线里（重点检查幂等、通知、撤销）。 |
| P00-20 | 修改后同意 | `items.reply_source` 不走 §5.6 的幂等缓存，改由 `Outbound`（`id=request_id`）去重：`request_id` 不能为空；同一 id 对应的事项或正文指纹不一致时返回 `BAD_REQUEST`；重复请求按记录状态返回，`cursor` 取当前值（§9.7）。 |
| P00-21 | 新规定 | T13、T14、T24、T6b 发生时，本轮未挂接的成果先标为 `orphaned`（不可再用于提交），过了撤销窗口（`undo.window_ms` 加 60 秒）才物理删除。撤销 T14、T24 时，这些成果恢复为 `committed`（§5.7、§13.3）。 |
| P00-23 | 同意 | 已记入 docs/IMPLEMENTATION.md 的平台结论；`check.sh` 只对 TestingMacros 的编译错误做有限次重试。 |
| 测试文件归属（复核项 4） | 新规定 | 每个包可以在自己拥有的目录里新建 `*_test.go`。对于只拥有某个目录下部分文件的包，也可以新建与自有文件同名前缀的 `<名字>_test.go`，以及 `testdata/<包 ID>/**`。Swift 包的测试放在 `app/Tests/LoopbackAppTests/<目录名>/**`（PACKAGES meta.rules 已更新）。 |

上方“待主控处理”和“P00 骨架复核待裁决项”两张表中的条目，均已在本表结清。

## 主控裁决（AM-003，2026-12-01，合并 P04 后）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P04-1 回退目录样例 | 同意 | 新增 `server/testdata/paths/socket_dir/*.json`（`config.SocketDirCase`），与纯解析的 PathCase 分开读取，说明见 `server/testdata/paths/README.md`。P06 按这份说明做双端对照。 |
| P04-2 路径键 | 同意 | `paths.data_dir`、`paths.socket`、`paths.config_dir` 只取环境变量或默认值；写在 `config.toml` 里视为配置错误（§14.1 补注）。 |
| P04-3 分块行长 | 修改后同意 | 一块成果编码后的整行 = base64(块) + 信封其余部分。信封其余部分的上界定为 4096 字节（`config.ChunkLineReserve`），要求 `Base64Len(chunk_bytes) + 4096 ≤ rpc.max_line_bytes`。收发两端仍按实际序列化后的字节数执行行长限制（§14.1 补注）。 |
| P04-4 与复核阻断项：降级时的锁与监听地址 | 新规定 | 见下方“诊断通道”。 |
| P04-5 收藏表情 | 采纳评审意见 | 用飞书官方的 `emoji_type` 枚举（`config` 包内置列表）校验；空串表示尚未挑定（O-7）。 |
| P04-6 防溢出上限 | 采纳评审意见 | 只保留 MiB 换算字节、秒换算 Duration 所需的可证明上界；去掉 `rate.*` 的 int32 上限。 |
| P04-7 只读键 | 同意 | `settings.patch` 里只读键带了与当前相同的值，视为未修改，予以接受。 |

### 诊断通道（降级时的锁与监听地址）

正常情况下的锁和 socket 都不变：锁为 `<data_dir>/loopbackd.lock`，socket 为 §14.1 解析出的路径。下面两种情况里，正常 socket 不能安全使用，服务改用诊断通道：

1. `data_dir` 不可用（无法创建，或不是本用户所有、权限不是 0700）；
2. 需要用回退目录，但回退目录没通过 lstat 校验。

规则：

- 诊断目录为 `/tmp/loopback-<uid>-diag/`，按回退目录同样的规则校验（本用户、0700、不是符号链接），不存在时创建。
- 诊断目录下放两个文件：锁 `loopbackd.lock`，socket `d.sock`。
- 诊断 socket 上只响应 `hello` 和 `status`：`mode=degraded`，`degraded_reason` 写明原因和相关路径；其他方法一律返回 `STORAGE_UNAVAILABLE`。
- 诊断目录本身也不安全时，服务把原因写到 stderr（LaunchAgent 的 StandardErrorPath，与 `/tmp/loopback-<uid>-diag.stderr.log` 两处都写，前一处不可写就跳过），以退出码 78 退出。launchd 按 ThrottleInterval（10 秒）重试。
- 客户端（App、CLI）连正常 socket 失败（ENOENT 或 ECONNREFUSED）时，再试一次诊断 socket：
  - 诊断 socket 有响应：App 显示降级原因；CLI 输出「回环服务处于降级模式：<原因>」，退出码 2。
  - 诊断 socket 也连不上：按“服务未运行”处理。
- 落实分工：
  - P02：服务端两种 socket 的绑定与诊断模式；绑定前在持锁状态下校验目录；
  - P05：CLI 端的探测；
  - P06：App 端的探测；
  - 主控：`cmd/loopbackd` 的接线与集成测试。

## 主控裁决（AM-004，2026-12-01，合并 P05 后）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P05-1 诊断 socket 写进 SPEC | 已处理 | 见 AM-003。 |
| P05-2 本地错误没有错误码 | 采纳评审意见 | CLI 使用专用显示码：`CLI_UNAVAILABLE`、`CLI_SOCKET_DENIED`、`CLI_SERVER_IDENTITY`、`CLI_SERVICE_DEGRADED`、`CLI_OUTCOME_UNKNOWN`、`CLI_CREDENTIALS_WRITE`。它们出现在 stderr 首行和 `--json` 的 `error.code` 里，不进入协议错误码枚举；`ExitError.Code` 的冻结语义不变（§7.3 补表）。P15 编写 Skill 时，按显示码写退出码处理表。 |
| P05 评审：register 丢响应 | 确认 | `clients.register` 不走幂等缓存，所以丢了响应不能重放，CLI 报 `CLI_OUTCOME_UNKNOWN`，由用户在设置里「重新发放凭据」恢复（与 §6.3 一致）。 |

## 主控裁决（AM-005，2026-12-01，P02 交付后）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P02-1 `HelloResult.instance_id` 无法为 null | 同意，由主控修改冻结接口 | Go 端改为 `InstanceID *string`（必填，可为 null），Swift 端改为 `@Nullable var instanceID: String?`；新增金样例 `methods/hello@degraded.json`；CLI 用 `derefInstanceID` 处理 null。P02 的 `helloWire` 临时改写在合并 P02 时删除。 |
| P02 其余 7 条 | 第 1 波结束后统一裁决 | go.mod 整理、CLI 的 uid 校验与分层、F20 与 CLIENT_REJECTED、降级时的错误优先级、请求 id 长度、连接计数口径、cmd/loopbackd 接线。 |

## 主控裁决（AM-006，2026-12-01，第 1 波收尾）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P02-1 x/sys 直接依赖 | 已处理 | 合并 P02 时已执行 go mod tidy。 |
| P02-2 cli 依赖 platform | 驳回 | P05 已在 cli 内自行完成服务端 uid 校验，保持 §3.5 分层不变。 |
| P02-3 被拒绝的客户端 | 同意 | 被拒绝客户端的 token 与已移除的一样视为作废：调用 hello、status、register 时按匿名处理，调用其他方法返回 UNAUTHENTICATED（F20）。CLIENT_REJECTED 只由 clients.register 对已被拒绝的名字返回（§5.10、§6.8 补注）。 |
| P02-4 降级时的错误优先级 | 同意 | 降级模式下（包括诊断通道），第 1 级检查之后，除 hello、status 外一律返回 STORAGE_UNAVAILABLE，早于身份检查（§5.10 补注）。 |
| P02-5 请求 id 长度 | 修改后同意 | 信封的 `id` 不超过 128 个 UTF-8 字节；超出时返回 BAD_REQUEST（field=id），回复的 id 为空串。这条只约束信封 id，不改变 params.request_id 的规则（§6.2 补注）。 |
| P02-6 连接计数 | 采纳评审意见 | 认证前按对端 pid 计数，认证后按 client_id 计数（UI 算一个整体），每个最多 16 个；总连接数上限为 min(进程 fd 软上限的一半, 1024)，其中为通过 bundle 校验的 App 预留最多 16 个（§17.8 补注）。 |
| P02-7 cmd/loopbackd 接线 | 交给 I1 | 见 PACKAGES 新增的集成包 I1。 |
| P01-1 心跳节流落库 | 采纳评审意见 | 使用可选接口 `store.PresenceWriter.TouchLastSeen(ctx, clientID, at)`：走单写通道，只更新 last_seen_at，不推进 cursor，不产生事件。 |
| P01-2 无法访问数据文件 | 同意，交给 I1 | store 新增 `ErrUnavailable`（权限不足、目录不可访问等非损坏原因），`cmd/loopbackd` 据此给出降级原因「无法访问数据目录」。 |
| P01-3 作废成果的删除时机 | 同意，交给 I1 | store 的 Artifact 行增加 `OrphanedAt`（迁移 v3）。P09 按 `OrphanedAt + undo.window_ms + 60 秒` 物理删除，撤销时清空。 |
| P06-4 行长上限 | 修改后同意 | `rpc.max_line_bytes` 只约束服务端接收；服务端发出的每一行 MUST NOT 超过协议默认值 1 MiB（实际上限取两者较小值）。App 固定使用 1 MiB（§6.1、§14.1 补注；rpc 的改动交给 I1）。 |

## 主控裁决（AM-007，2026-12-01，I1 交付后）

| 申请 | 裁决 | 结论 |
|---|---|---|
| I1-1 `Artifact.OrphanedAt` 读写不到 | 同意，交给 I1 评审 | 由 I1 评审修改 `store/tx.go`（主控授权，越出 I1 的 owns）：`artifactCols` 加 `orphaned_at`，`scanArtifact`、`InsertArtifact`、`UpdateArtifact` 一并读写（nil 写 NULL）；补一个“设置、读回、清空”的往返测试。 |
| I1-2 `feishu.Options` 没有日志字段 | 同意，交给 P16 | P16 在 `feishu.Options` 增加 `Logger *platform.SDKLogger`，并用它调用飞书 SDK 的 WithLogger；loopbackd 只需补一行传参。第 3 波之前飞书适配器不运行，不影响现有功能。 |
| I1-3 补登实现取舍 | 已处理 | 已写入 `docs/IMPLEMENTATION.md` §2：`LOOPBACK_DIAG_DIR` 仅供测试；正常 socket 无法绑定时走诊断通道；`d.sock` 无法绑定时以 78 退出，诊断通道被占用时以 0 退出。 |
| I1-4 `rpc.ErrDiagBusy` | 同意，交给 I1 评审 | `BindDiag` 在诊断锁被占用时返回 `rpc.ErrDiagBusy`；loopbackd 改用 `errors.Is` 判断，去掉 `diagHeldElsewhere` 的二次探测。 |
| I1-5 迁移时磁盘写满的原因丢失 | 同意，交给 I1 评审 | `store/migrate.go` 改用 `%w` 同时包装 `ErrMigration` 和 `mapErr(err)`，让 `ErrFull` 能被识别，降级原因显示“磁盘已满”。 |
| I1-6 数据目录权限不是 0700 | 保持现状 | 不自动收紧，直接走诊断通道，由用户手动修正（安全优先）；已登记到 IMPLEMENTATION.md。SPEC 与 AM-003 不改。 |

## 主控裁决（AM-008，2026-12-01，P03 交付后）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P03-1 协议缺少 `reissued` | 同意，由主控修改冻结接口 | `protocol.LeaseReissued = "reissued"`，Swift `LeaseEndReason.reissued`，金样例 `enums.json` 同步。P03 评审删除 `core.LeaseReissued`，改用协议常量。 |
| P03-2 撤销时无法恢复作废的成果 | 同意，由主控修改冻结接口 | `core.ArtifactHooks.DropUnattached` 的语义改为“标为 orphaned”；新增 `RestoreOrphaned(ctx, tx, item, claimGen) error`：P09 实现，P08 在撤销 T13、T14、T23、T24、T6b 时调用。`artifacts.Service` 先放一个未实现的占位。 |
| P03-3 `tasks.progress` 的 step 从几开始 | 同意 | `step` 取 `Step.index`，从 0 开始（§6.5.1 补注）。P15 写 Skill 示例时与之一致。 |
| P03-4 收回、移除、不需要处理后的未回答问题 | 同意 | 只有 T12 和 T10 撤回；T13、T14、T23、T24 不撤回，遗留问题在下一次 ask 或 submit 时撤回；`ItemView.question` 只在等待输入时非空（§5.3 补注）。 |
| P03-5 T20 与 T23 的 executor | 同意 | T20：有成果但 executor 为空时回到 `pending`，回到 `pending` 时不清空 executor；T23 保留 executor（§5.3 表格补注）。 |
| P03-6 `SourceView.feishu` 的字段来源 | 同意 | 从 `Source.config` 的同名键读取：`app_id`、`secret_set`、`bot_name`、`tenant_name`、`owner_label`、`pairing_active`；输出 config 时过滤键名含 secret、token、password 的项（§6.4 补注）。P16 按这些键名写入。 |
| P03-7 approval 通知意图由谁登记 | 同意 | 由 `Transitions.RaiseAlert` 在首次产生 `CLIENT_APPROVAL` 时登记（collapse_key `approval:<client_id>`），P12 不再重复登记。`SOURCE_*` 的 blocked 意图仍由 `Sources.SetStatus`（P14）登记。 |
| P03-8 提醒的 origin，removed 的客户端 | 同意 | 提醒的 `channel_label` 为「系统提醒」，来源类提醒取该来源的 source_id、source_type，`CLIENT_APPROVAL` 的 source_type 按客户端类型取 agent 或 cli（§8.4 补注）。ClientView 遇到 removed 时兜底为 rejected；ClientRef.removed 在 removed，或已批准后被拒绝时为 true。 |
| P03-9 `tracked_open_count` 的口径 | 同意 | 按有效状态 `in_progress`、`waiting_input`、`awaiting_review` 计数，搁置中的按 resume_state 计（§6.4 补注）。 |

## 主控裁决（AM-009，2026-12-01，I1 评审后）

| 申请 | 裁决 | 结论 |
|---|---|---|
| I1 评审：两个数据目录配置同一个显式 socket 路径 | 同意，交给 I1 评审 | `rpc.bindSocket` 发现同名 socket 时先短超时拨号：拨通说明正在被使用，不删除，返回 `rpc.ErrSocketInUse`，loopbackd 改走诊断通道（原因「无法绑定 socket：socket 正被另一个进程使用」）；ECONNREFUSED 才视为残留并删除（§16 F7 补充）。拨号与删除之间的极短竞态不处理，登记为残留风险。 |

## 主控裁决（AM-010，2026-12-01，P03 评审后）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P03 评审：撤销时什么情况下恢复作废的成果 | 同意，交给 P08 | 先释放（T13 或 T14）、再在 `pending` 上标为不需要处理（T24）时，两次动作的 claim_gen 相同。撤销 T24 时 MUST 按动作前的快照判断：快照里有有效租约，才恢复租约并调用 `RestoreOrphaned`；快照是 `pending` 时只恢复事项本身，不复活前一次释放时作废的成果。P08 补“释放 → 不需要处理 → 撤销”的回归测试。 |
| P03 评审：评审基线缺少 `OrphanedAt` | 已处理 | I1 已先于 P03 合入 impl/v1（迁移 v3、字段读写与往返测试）。P08、P09 联调时核对文件保留与恢复。 |

## 主控裁决（AM-011，2026-12-01，P09 交付后）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P09-1 待删除文件没有生产调用方 | 同意，交给 P10、P13 | 计时器每次巡检的写事务成功提交后，调用成果服务的 `DeletePendingFiles(ctx)`（timers 内定义可选接口 `interface{ DeletePendingFiles(context.Context) error }`，用类型断言调用）。P13 的清除全部数据与保留期清理，在提交后同样调用一次。先提交、后删文件的顺序不变。 |
| P09-2 commit 校验失败后配额要等 1 小时才释放 | 选 (a) | 不新增“提交写入同时报错”的机制。§6.5.2 补注：校验失败的上传在过期前仍占配额；CLI 收到 `ARTIFACT_INVALID` 后用新的 `artifacts.begin` 重新上传，最多重试一次（P15 落实）。 |
| P09-3 脚本、SVG、HTML 的打开策略 | 同意 | §17.5 补注：`public.script` 族、`public.svg-image`、`public.html` 即使属于白名单类型的子类型，也只提供「在访达中显示」；服务端用静态 UTI 表，不调用系统 UTType。 |
| P09-4 登记实现取舍 | 已处理 | 已写入 `docs/IMPLEMENTATION.md` §2。 |

## 主控裁决（AM-012，2026-12-01，P15 交付后）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P15-1 `next --wait` 断线重连 | 同意 | §7.1 补注：整条命令一个 `request_id`，总时长内用逐字节相同的参数反复重发，每次客户端超时为剩余时长加 10 秒；总时长用完仍不确定时报 `CLI_OUTCOME_UNKNOWN`。服务端（P07 的等待循环、P08 的幂等）处理带 `wait_s` 的 claim 时，每一轮都在写事务里重新查幂等记录，同一个 key 不会领走两件事项。 |
| P15-2 全局参数会吞掉以 `-` 开头的值 | 不改冻结的 root.go，写进规则 | §7.1 补注：以 `-` 开头的参数值 MUST 写成 `--name=value`。Skill 已改用 `--lease=<租约>`；P15 评审核对所有带值参数都支持 `--name=value`。 |
| P15-3 带 task_id 的 tasks.wait 缺少 after_cursor | 定为必填 | 带 `task_id` 时 `after_cursor` 必填，缺少时返回 `BAD_REQUEST`（field=after_cursor）（§6.5.1 补注，P07 落实）。CLI 已在本地要求 `--task` 必须带 `--after`。 |
| P15-4 领取后没有 cursor | 同意 | `tasks next`、`tasks claim`、`tasks track` 在 `TASK=`、`LEASE=` 之前加一行 `CURSOR=<n>`，最后两行仍固定为 `TASK=`、`LEASE=`（§7.2 补注，交给 P15 评审）。Skill 里写明领取后可直接 `tasks wait --task --after <CURSOR>`。 |

## 主控裁决（AM-013，2026-12-01，P10 交付后）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P10-1 计时器日志没有进入服务日志 | 同意，由主控在合并 P10 时接线 | `server/cmd/loopbackd/run.go` 在 `timers.New(...)` 之后调用 `tm.SetLogger(r.log)`。 |
| P10-2 摘要到期由谁判断 | 由 P11 负责 | `NotifyTicker.Tick(tx, now)` 在每个巡检周期调用；`next_digest_at` 的到期判断与推进由 P11 在 Tick 里完成，直接使用 `timers.DigestSchedule(loc, freq)` 的 Due/Advance（已处理时间回拨）。notify 可以导入 timers；timers 只通过接口依赖 notify，不构成循环。 |
| P10-3 作废成果到期后的物理删除 | 已由 P09 实现 | P09 的 `ExpireUploads` 同时处理过期上传和到期的作废成果；StoredPath 为数据目录内的绝对路径。 |
| 主控补充：谁来物理删除文件 | 只有一个删除方 | 待删除文件的物理删除只由成果服务的 `DeletePendingFiles` 完成，计时器在巡检事务提交后调用它（AM-011）。计时器自己不再直接删除待删除表里的文件，交给 P10 评审去掉重复的删除路径；P09 评审核对 `DeletePendingFiles` 只删除 `<data_dir>/artifacts`、`uploads` 之内的路径，判断前先解析符号链接。 |

## 主控裁决（AM-014，2026-12-01，合并 P15 时）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P15 评审：§7.2 只有 tasks next 写了 CURSOR= | 同意 | §7.2 的 `tasks claim`、`tasks track` 行补注：输出同 `tasks next`。方法结果带 `cursor` 已由“所有变更方法结果带 cursor”（AM P00-05）覆盖，方法表不另改。 |
| P15 评审：冻结的 `cli.EmitTask`、`EmitTaskLease` 不转义 | 由主控标为弃用 | 两个方法加 `Deprecated` 注释，指向 commands 包的安全输出；它们只剩 cli 自身的测试在用，基础层下次开放变更时删除。 |
| P15 评审：transport 内部重试与命令层重连的时长计算 | 保持现状 | `next --wait`、`tasks wait` 的总时长在命令层计算；transport 在一次 Call 内部的发送前退避和重放共用这次 Call 的截止时间。已登记到 IMPLEMENTATION.md。 |
| 主控：CLI 主程序空导入 | 已处理 | `cmd/loopbackctl/main.go` 已补 `_ ".../internal/cli/commands"`（AM-002 P00-14）。 |

## 主控裁决（AM-015，2026-12-01，P13 交付后）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P13-1 loopbackd 接线 | 同意，由主控在合并 P13 时接线 | `pol.SetPusher(rpc.NotifyPusher(c))`；日志文件存在时 `rpc.DataClearLogPurge = r.logFile.Purge`；`slog.SetDefault(r.log)`。启动时不调用 `core.RetentionPass`，见下一条。 |
| P13-2 保留期清理由谁调度 | 只由 P10 负责 | PACKAGES 把“保留期的持久化调度”分给 P10，P10 已实现：启动时执行一次，之后每天本地 03:30，状态存在 `next_retention_at`。P13 在 `core/datalife.go` 里另写了一套（`RetentionDue`、`RunRetentionIfDue`、`RetentionPass`、`NextRetentionAt`、`RetentionSpec`、`RetentionDays`），两套共用同一个 Meta 键，交给 P13 评审删除。`core.DataLife` 只负责归档、导出与清除全部数据。 |
| P13-3 反向操作撤销的 inverse 格式 | 同意 | `route_add`、`route_remove`：`{source_id, client_id}`，动作没有改变任何东西时另带 `noop:true`，撤销时什么都不做；`set_accepting`：`{accepting: 动作前的值}`。P08 的 `Undo.Apply` 按此执行。 |
| P13-4 notify 的 seq | 同意 | §6.6 补注：取 max(意图的 seq, 该订阅已发出的最大 seq, rev+1)。 |
| P13-5 快照范围 | 同意 | §6.6 补注：快照不含已解决的提醒；SourceView 包含 `status=removed`，由 App 隐藏；`data.clear` 后服务断开全部订阅，App 重新订阅。 |
| P13-6 snapshot.meta 可能超出行长 | 限制客户端列表，不分片 | `clients` 包含全部 pending、approved，以及最近更新的 50 条 rejected、expired；仍超长时，先从最旧的 log 开始裁剪（§6.6 补注）。交给 P13 评审落实。 |
| P13-7 活动记录 500 条上限没有执行 | 同意，交给 P13 评审 | `store` 的 `AppendEventLog` 在同一事务里删除第 500 条之前的记录（主控授权 P13 评审修改 `server/internal/store/tx.go` 中的这一处，并补测试）。 |

## 主控裁决（AM-016，2026-12-01，P07 交付后）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P07-1 claim 带 task_id 时暂停与看不到的先后 | 同意 | 以 §5.10 为准：先查可见性（NOT_FOUND），再查暂停（SERVICE_PAUSED）；§18.3 补注。 |
| P07-2 登记实现取舍 | 已处理 | 六项已写入 `docs/IMPLEMENTATION.md` §2。 |
| P07-3 资格公式有两份 | 同意，交给 P07 评审 | P07 评审把 P03 的 `EligibleByRule`（`core/visibility.go`）改为委托 P07 的同一份实现，或删除这条退路，只保留一份公式（主控授权修改 visibility.go 的这一处）；E-01..E-03 与 P03 的测试都要通过。 |
| P07-4 next --wait 查幂等记录的键 | 确认 | P08 按 `(Principal.IdemKey(), request_id)` 把成功结果与可缓存的错误写入 `store.IdempotencyRecord`；Uncached 的错误不写记录（与 core/api.go 的约定一致，已通知 P08）。 |

## 主控裁决（AM-017，2026-12-01，P10 评审后）

| 申请 | 裁决 | 结论 |
|---|---|---|
| 主控更正：保留期为“永久”时清理什么 | 以 §13.4 原文为准 | 主控在 AM-015 后给 P10 评审的补充说明里，误写成“保留期为 forever 时不删任何东西”。正确规则：`forever` 只表示不删已闭环的 done 事项（连同时间线、Exchange、Submission、成果文件）；7 天前的 resolved 提醒、30 天前的活动记录、24 小时前的幂等记录与 agent_events、过期的撤销记录与上传残留、7 天前的通知意图，任何保留期设置下都照常清理。已交 P10 评审改回。 |
| P10 评审：通知意图最多 1000 条 | 待 P10 评审确认 store 能否表达 | 能表达就由每日清理执行；不能，就由 P11 在登记意图时裁剪。 |
| P10 评审：摘要调度的补做 | 交给 P11 | P11 在 `DigestSchedule.Due` 返回需要补做（repair）时只 Advance、不投递；摘要频率变更时重新计算 next_digest_at。 |

## 主控裁决（AM-018，2026-12-01，P08 交付后）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P08-1 撤销暂停服务时无法判断冲突 | 同意，补充 AM-015 | `set_accepting` 的 inverse 改为 `{accepting: 动作前的值, applied: 动作后的值}`，动作没有改变时另带 `noop:true`。Apply 只在当前值等于 `applied` 时恢复为 `accepting`，否则返回 `UNDO_CONFLICT`。P13 评审按此登记，P08 评审按此实现 Apply。 |

## 主控裁决（AM-019，2026-12-01，合并 P13 时）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P13 评审：客户端没有 updated_at | v1 保持现状 | 不新增迁移；按 P13 评审的近似排序（created_at、approved_at、last_seen_at、offline_since、已解决审批提醒的时间中最新的一个）。已登记到 IMPLEMENTATION.md。 |
| P13 评审：订阅 hub 按 Core 全局登记、无法注销 | v1 保持现状 | 生产进程只有一个 Core；登记为残余风险。 |
| AM-015 P13-1 loopbackd 接线 | 已处理 | `pol.SetPusher(rpc.NotifyPusher(c))`、`rpc.DataClearLogPurge = f.Purge`、`slog.SetDefault(l)`。保留期清理由计时器负责，启动时不另外调用。 |

## 主控裁决（AM-020，2026-12-01，P12 交付后）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P12-1 重新发放码的明文会进幂等记录 | 同意 P12 的做法 | `clients.reissue`、`feishu.pairing_code` 不走 §5.6 幂等缓存：同一个 request_id 重放时，重新生成码并作废旧码（§5.6 补注）。`protocol.Methods` 的标记不改；处理函数不把 request_id 交给 Mutator，结果仍要带 cursor（P12 评审核对）。P16 的 pairing_code 用同一条规则。 |
| P12-2 两个 pending 客户端显示名相同、先后都被同意 | 同意时再查一次 | 同意时若已有显示名相同（不区分大小写）的已批准客户端，返回 `BAD_REQUEST`（field=display_name）（§6.5.4 补注，交给 P12 评审）。 |
| P12-3 T22 文案 | 同意 | 增加「接入请求已过期」「接入记录已移除」（§5.3 补注，交给 P12 评审）。 |
| P12-4 登记实现取舍 | 已处理 | 八项已写入 `docs/IMPLEMENTATION.md` §2。 |
| P12-5 移除命令行来源时没有调用 Sources.SetStatus | 后合并的一方核对 | P12 与 P14 谁后合并，谁的评审核对两者效果一致；如果 SetStatus 在 removed 时还有其他副作用，就改为调用 `c.Sources.SetStatus`。sources.remove 调用 Clients.Remove 时用 ui 或系统身份。 |

## 主控记录（合并 P12 时）

| 事项 | 结论 |
|---|---|
| P12 评审：移除命令行来源的副作用 | 按 AM-020 P12-5，由后合并的 P14 的评审核对 `Sources.SetStatus` 与 P12 的 detach 效果一致，并补“来源移除后再报告”和通知的回归测试。 |
| P12 评审：`store.ClientByName` 同毫秒记录的排序 | v1 保持现状：P12 在业务层另查仍被拒绝的名字，已有确定性回归测试。存储层以后如果调整按名字查询的优先级，可以去掉这层补查。 |

## 主控裁决（AM-021，2026-12-01，P11 交付后）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P11-1 推送队列没人启动 | 同意，由主控在合并 P11 时接线 | `pol.SetLogger(r.log)`，并在 loopbackd 里用 wg 启动 `pol.Run(ctx)`。`pol.SetPusher(rpc.NotifyPusher(c))` 已在合并 P13 时接上。 |
| P11-2 OnUIConnect 由谁调用 | 交给 P11 评审 | P13 已合并，由 P11 评审在 `rpc/subscribe.go` 里补一处调用（主控授权）：本连接注册为最新的 notify 推送目标、并发出 snapshot.end 之后，调用 `notifyUIConnected(ctx, env)`，出错只记日志；不在提交回调里调用，也不在持有订阅表锁时调用。同时核对 `PushNotify` 不阻塞。 |
| P11-3 免打扰汇总的计数口径 | 同意 P11 的做法 | 与 §12.4 “仍然相关”同口径（§12.3 补注），免打扰期间的 blocked 不会被静默丢弃。 |
| P11-4 登记实现取舍 | 已处理 | 已写入 `docs/IMPLEMENTATION.md` §2，含“推送后标记失败会重投一次”的已知残余。 |

## 主控裁决（AM-022，2026-12-01，合并 P14 时）

| 申请 | 裁决 | 结论 |
|---|---|---|
| P14 评审：同一毫秒内两次进入不同异常，blocked 的 collapse_key 可能相同 | 允许合并 | 这种情况极少见，合并成一条通知可以接受；不加转换序号。 |
| P14 评审：客户端的 display_name、letter 可能带双向控制符 | 同意，交给集成包 I2 | `core.NormalizeText`（core/timeline.go，§4.2 正规化）统一去掉 Unicode Bidi_Control，所有入口和视图一起生效；补测试；已存的数据在视图投影时同样处理。 |
| P14 评审：P11 合并后验证没有过时推送 | 交给 I2 | 用真实通知策略验证“来源 auth_failed → 移除来源 → App 重连”，不会推送已经解决的 blocked 通知。 |

## 主控记录（AM-023，2026-12-01，第 3 波开工前）

| 事项 | 结论 |
|---|---|
| App 各部分之间的接缝 | 主控新增冻结文件 `app/Sources/LoopbackApp/AppEnvironment.swift`：`AppEnvironment`（model、client、`isPopoverPinned`、`openSettings`、`closePopover`、`startService`）与 `SettingsSection`（五个分区）。另建占位视图，由各包实现并保留签名：`Shell/ShellBannerView(env:)`、`Shell/ShellStatusBarView(env:openArchive:)`（P17），`Popover/PopoverRootView(env:)`（P18），`Settings/SettingsRootView(env:section:)`（P19），`Notifications/NotificationBridge.start(env:)`（P20）。分工：外壳（P17）负责 NSApplication、菜单栏图标、NSPopover 与设置窗口的承载、横幅与状态栏；P18 负责 Popover 里的全部内容，并把横幅放在内容区顶部、状态栏放在底部。 |

## 主控记录（AM-024，2026-12-01，飞书包开工前）

| 事项 | 用户决定 | 落地 |
|---|---|---|
| O-1 群聊消息权限 | 本租户的管理员可以批准「接收群聊中的所有消息」 | P16 按完整群消息规则实现，不采用只能接收 @机器人 的降级路径；权限清单和实际审批结果仍在真机联调时核对。 |
| O-7 默认收藏表情 | 🔥 火 | `feishu.favorite_emoji` 默认值为飞书官方枚举 `Fire`（区分大小写，不是 `FIRE`）；设置页显示「🔥 火」，仍允许用户修改。 |

## 主控裁决（AM-025，2026-12-01，第 3 波首批回报）

| 申请 | 裁决 | 落地 |
|---|---|---|
| P16-1 SDK 的 ws 依赖缺少 go.mod/go.sum 条目 | 同意，仅限必要间接依赖 | P16 可在 server/go.mod、server/go.sum 补入飞书 SDK ws 实际需要的 `github.com/gogo/protobuf v1.3.2`、`github.com/gorilla/websocket v1.5.0` 及其校验和；不得升级其他依赖，完成后回报 diff 摘要。 |
| P17 构建脚本的 `$VERSION）` 在默认 locale 下被误读 | 同意 | P17 可把 scripts/build-app.sh 中该处改为 `${VERSION}`，并分别用默认 locale 与 LC_ALL=C 构建验证；不做其他脚本改动。 |
| P18 终端模板的 session_id 以短横线开头会被 CLI 当成选项 | 同意现有 App 防护，补齐两端一致性 | §8.3 明确 claude-code/codex 的 session_id 首字符不得为 `-`；P18 补 App 回归，I2 作为集成缺陷补 CLI 与服务端校验及测试。 |
| P18 来源重新授权需定位具体卡片；跨窗口提示条缺接缝 | 接受，留到第 4 波装配 | 主控在 P19 开工前扩展设置导航和共享提示条接缝；本轮不改 AppEnvironment，P18 暂保持现状。 |
| I2：X-04 把回答、打回意见列为不得入库/导出，与业务模型冲突 | 同意，属于规格笔误 | X-04 改为：秘密与凭据不得入库/日志/导出；回复正文只存哈希且不写日志/导出；回答和打回意见可按业务定义入库与导出，但不写服务日志。I2 按此核对测试。 |

## 主控记录（AM-026，2026-12-01，P17 评审合并后）

| 事项 | 裁决 | 后续归属 |
|---|---|---|
| P17 评审发现 `LoopbackConnection.readToken` 直接按路径读完整文件 | 确认存在，需修复 | 在下一轮集成修复中改为安全打开：拒绝符号链接，按文件描述符核对普通文件、本用户属主、0600 权限与长度上限；F17 重读仍走同一安全入口。补软链接、目录、FIFO、权限、属主/长度及正常轮换测试。 |
| 设置窗口关闭后，焦点应回到 Popover 的「设置」按钮 | 接受 | P18 评审与第 4 波装配时联验；优先用现有 SwiftUI focus 接缝，不为此新增跨包通知。 |
| P17 真实登录项、跨应用点击与 VoiceOver | 不视为已验收 | 保留到 RI-2 与第 5 波真机联调，当前只确认临时文件系统、离屏 AppKit 与构建测试通过。 |

## 主控记录（AM-027，2026-12-01，I2 收尾后）

| 事项 | 裁决 | 落地 |
|---|---|---|
| I2：Skill 未说明终端会话 ID 的前导短横线规则 | 同意 | 主控已在 `skill/loopback-tasks/SKILL.md` 与内嵌副本同步写明：Claude Code / Codex 的 ID 以 `-` 开头时省略 `resume`；C-07 继续保证逐字节一致。 |
| I2：配对码与回复正文成功路径的 X-04 覆盖依赖 P16 | 接受为后续集成门槛 | P16 合并后，把真实配对码加入 TestE2E09Plaintext 的秘密集合，并确认真实 Outbound 成功行只有正文哈希；不能把当前 INTERNAL 路径算作这部分已验收。 |
| AM-026 的 Swift ui.token 安全读取 | 立即处理 | 派出独立 `i3-token` 集成修复，只改 LoopbackConnection 及 LoopbackClientTests；与 I2 评审并行。 |

## 主控记录（AM-028，2026-12-01，P17/P18 合并集成）

| 问题 | 处理 |
|---|---|
| P17 与 P18 各自新增了同名文件 `PopoverController.swift`，且同名类型属于不同层；单独检查时都通过，合并后 SwiftPM 拒绝重复文件名，随后也会发生类型冲突 | 外壳侧文件与类型改名为 `ShellPopoverController.swift` / `ShellPopoverController`，同步 AppShell 与 ShellTests；P18 的 PopoverController 不变。行为与冻结接缝不改，合并后重跑完整检查与 App 构建。 |

## 主控裁决（AM-029，2026-12-01，P16 实现回报）

| 申请 | 裁决 | 落地 |
|---|---|---|
| P16：飞书 SDK 脱敏日志尚未注入 | 同意主控接线 | 主控在 P16 集成分支把 `cmd/loopbackd/run.go` 的 feishu.Options 接上 `Logger: r.feishuSDKLog`，随 P16 一并评审后合并；P16 缺省时的丢弃型脱敏 logger 仍用于测试。 |
| P16：§9.7 的时间线保存回复前 30 字，与 X-04 禁止正文落盘冲突 | 以不保存正文为准 | `item.reply_sent` 只记录「你回复了来源」，不保存正文或摘录；Outbound 仍只存正文哈希。 |
| P16：App 需要展示待确认的换绑请求 | 使用现有 config，不扩冻结类型 | P19 从 `SourceView.config.pending_owner_open_id` / `pending_owner_label` 读取并展示确认，调用 `feishu.confirm_owner`；帮助文字注明表情回应不补齐。 |
| P16：从未观测且历史接口未返回根消息的话题回复无法补齐 | 接受平台限制 | 记入实现说明与真机联调边界；不得声称所有历史话题都能补齐。 |

## 主控裁决（AM-030，2026-12-01，P16 独立评审后）

| 事项 | 裁决 | 落地 |
|---|---|---|
| P16 评审新增 `LOOPBACK_FEISHU_BASE_URL` | 追认为仅测试入口 | 只在同时设置 `LOOPBACK_DIAG_DIR` 时生效，值必须是 http(s) 地址；用于让真实 loopbackd 连接本地假飞书。生产 LaunchAgent 不设置这两个变量。 |
| P16 的 go.mod/go.sum 尚未 tidy | 同意在集成分支整理 | 执行 `go mod tidy`，不升级任何版本；允许把测试直接使用的 gorilla/websocket 移到直接依赖，并补全模块哈希。整理后重跑完整检查与三轮 e2e。 |
| 配对码使用飞书消息 create_time 与本地时间窗比较 | 记为已知限制 | 本机时钟与飞书时间偏差超过 10 分钟时，新码可能被拒绝；不会误绑。第 5 波观察实际表现，如需修改再单独裁决。 |
| 非话题群根消息的回复会新建话题 | 接受 | 符合“群消息在原话题里回复”的产品意图；由真机联调确认展示。 |

## 主控记录（AM-031，2026-12-01，第 4 波开工前）

| 接缝 | 冻结约定 |
|---|---|
| 来源精确定位 | `AppEnvironment.openSettings` 改为 `(SettingsSection, String?) -> Void`，第二个参数是可选 source_id；`settingsSourceID` 给 P19 定位卡片。P18 的来源警告与重新授权传入事项的来源 ID，普通设置入口传 nil。 |
| 跨窗口提示条 | `AppEnvironment.toasts` 持有唯一 `AppToastCenter`；Popover 使用这份状态，P19 设置窗口与 P20 屏幕浮层也读取它。动作仍为 `.undo(token)` / `.view(item)`，由 P18 经 `toastAction` 执行；查看时先关闭设置，再回到 Popover 详情。 |
| 提示条位置 | 外壳维护 `isPopoverOpen` / `isSettingsOpen`；P20 仅在两个窗口都未打开时显示屏幕右上浮层。`closeSettings` 用于跨窗口「查看」。 |

## 主控裁决（AM-032，2026-12-01，P20 实现回报）

| 事项 | 裁决 | 落地 |
|---|---|---|
| 通知点击时两个窗口都未打开，无法展示事项详情 | 同意增加接缝 | `AppEnvironment.openPopover` 由外壳赋值为显示 Popover；P20 的通知点击在两个窗口都未开时调用，再经 `toastAction(.view)` 进入详情。 |
| UN delegate 在服务启动 Task 内注册过晚 | 确认并修正 | `NotificationBridge.start(env:)` 移到 AppShell.start 的同步路径，在 applicationDidFinishLaunching 返回前注册。 |
| macOS 没有 `hiddenPreviewsBodyPlaceholder` | 接受平台事实 | §12.1 改为不在类别中启用隐藏预览时的标题/副标题，占位由系统决定；不声称能自定义「回环有新事项」。 |
| 通知权限被拒绝时是否 ack | 同意 ack | 用户明确关闭系统通知后不再反复重推；应用内提示条照常显示，§12.1 已写明。 |
| 状态栏与 Popover 的 VoiceOver 标签 | 修正 | 状态栏归档按钮改为「查看已闭环事项」；Popover 承载视图增加「回环」标签，P20 的无障碍目录同步。 |

## 主控裁决（AM-033，2026-12-01，P19/P20 合并集成）

| 申请 | 裁决 | 落地 |
|---|---|---|
| P20 评审：请求权限发生系统错误时不能显示「系统通知已关闭」 | 同意 | P19 的生产设置钩子改读 `NotificationPermissionStatus.shared`，调用其 refresh/openSystemSettings；新增 `.requestFailed` 状态与「无法请求通知权限，请重新打开回环后再试」提示。真正 denied 才显示「系统通知已关闭」。 |
| P19 AR-1：清除确认框的 N 无法从快照得到完整总数 | 不扩协议，去掉数字 | §11.9 的确认文案改为「将删除全部事项…」，不展示不可靠的 N；Counts 与金样例不变。 |
| P19 AR-2：ClientView 增加 similar_to，避免 App 复刻相似名规则 | 暂不扩协议 | 两端当前使用同一规则并有测试；后续若调整规则，必须同步服务端与 SettingsSimilarName。 |
| P19-1 `scope_degraded` 没有服务端检测 | 留到真机联调 | 设置页只在 config.scope_degraded=true 时展示降级文案；当前不伪造检测，P21 核对真实权限后再决定是否增加实现。 |
| P19 的无障碍标签在 P20 分支尚未合并 | 立即补联验 | CR-4 目录为 P19 的设置、路由、通知标签补 sourceMarker，AccessibilityAuditTests 合并后对所有包执行且无差异。 |

## 主控记录（AM-034，2026-12-01，RI-1 集成缺陷 D-RI1-1）

真机联调发现：详情页、已闭环、快速记录面板里按 Esc，整个 Popover 直接收起。原因是外壳 `Shell/ShellPopoverController.swift` 的 `NSEvent` 本地 keyDown 监听对 Esc 一律 `close` 并吞掉事件，P18 的 `handleKey(.escape)` 收不到。§11.2、§11.7 的条文不变，这里只定由谁处理 Esc：

| 接缝 | 冻结约定 |
|---|---|
| `AppEnvironment.popoverEscape: () -> Bool` | P18 的 `PopoverController(env:)` 把它赋值为 `handleKey(.escape)`：按确认框 → 面板 → 详情或归档 → 根列表逐层返回，只在根列表且未固定时经 `closePopover` 收起。返回 true 表示事件已消费；固定时在根列表、发送中的面板忽略 Esc 时也返回 true。 |
| 外壳的 Esc 监听 | 只接 Popover 窗口里的 Esc（keyCode 53），先调用 `popoverEscape`；返回 true 就吞掉事件，否则原样放行给响应链。外壳不再自己 `close`，也不依赖 SwiftUI 没有焦点时是否触发 `onExitCommand`。点击外部收起、「固定」时不收起仍由外壳负责（§11.2）。 |

`PopoverNavigation.escape(pinned:)` 是唯一的逐层规则，外壳不另写状态判断。`popoverEscape` 弱引用控制器：同一环境再次创建 `PopoverController` 时后者的赋值覆盖前者，Esc 只走最新的控制器；控制器已释放时返回 false，外壳把事件放行给响应链。协议、Go 端与其他业务代码不改。测试：ShellTests 用离屏窗口构造 Esc 事件，证明监听把事件交给 `popoverEscape` 且外壳不自己收起，并验证生产接线（根列表经 `closePopover` 收起、固定时不收起）与新旧控制器替换、释放后的行为；PopoverTests 的 `escapeSequence` 经 `handleKey(.escape)` 走完确认框 → 面板 → 详情/归档 → 收起，并覆盖固定与「回到 X」确认框。真机回归由 P21 统一做。

## 主控记录（AM-036，2026-12-01，AM-035 真机回归后）

| 问题 | 处理 |
|---|---|
| Esc 收起后的约 0.5 秒关闭动画里，`popover.isShown` 仍为 true，菜单栏点击被 toggle 当成再次关闭，重开被吞掉 | `toggle` 仅在 `isShown && !isClosing` 时关闭，否则进入现有的 show/reopenRequested 路径。新增真实 Popover 回归，在关闭动画中调用 toggle 并等待迟到通知，断言 Popover、打开状态与监听都恢复。由 P21 再按真实菜单栏验证。 |

## 主控记录（AM-037，2026-12-02，P21 飞书真机联调后）

真机接入真实飞书应用时发现两处缺陷（`docs/IMPLEMENTATION.md` §3.5 的 D-P21-1、D-P21-2）。冻结接口不改，只改实现与 `SourceView.config` 的键（沿用 AM-029「使用现有 config，不扩冻结类型」）。

| 问题 | 处理 |
|---|---|
| D-P21-1：`platform/secrets.go` 用 `security login-keychain -d user` 定位登录钥匙串，macOS 27.0.1 上这条命令对 `-d user/common/dynamic/system` 一律退出码 1 且无输出，于是永远走 0600 文件退路，SPEC §9.4.1 / AM-001 说的「写进登录钥匙串」没有发生 | 依次尝试 `login-keychain -d user`、`login-keychain`（无参数）、`default-keychain -d user`，取第一条成功且为单个合法绝对路径、不含控制字符的输出；三条共用一次 15 秒预算；全部失败才走文件退路。argv 仍不含秘密（`-X` 十六进制经 `-i` 标准输入）。假 runner 测试覆盖首选失败后回退成功、全部失败、非法输出、密钥只进标准输入、文件退路的权限与恢复；真实只读实测见 IMPLEMENTATION.md §3.5。合入 §9.4.1。 |
| D-P21-2：卡片「所属企业」一直显示「—」，界面读 `SourceView.config.tenant_name`，服务端从不写 | 企业名来自 `GET /open-apis/tenant/v2/tenant/query` 的 `tenant.name`，scope 为 `tenant:tenant:readonly`。适配器在拨长连接前查询、onReady 后落库；失败保留旧名并记状态，不影响来源状态或提醒。用户确认机器人已开通权限，但当前线上版本 1.0.0 的生效 scope 集合仍没有该项，记为平台状态矛盾，可能新增权限尚未发布生效，不要求用户重复开通。活动记录改为「应用缺少权限，或新增权限的版本尚未发布」。换 App ID 清名；假 HTTP 覆盖成功、失败、恢复与换 App。合入 §11.9。 |

## 主控记录（AM-038，2026-12-02，AM-037 升级后来源回不到 ok）

升级到含 AM-037 的构建后，飞书来源一直停在 `disconnected`（每次拨号「SDK connected → 0.27 秒后 disconnected」，按退避重试，无 warn/error 日志，无 `auth_failed`）。用同版本 SDK、同一密钥写临时探针，长连接一秒内就绪并保持，说明凭据、网络、飞书侧都正常。根因：第一条群消息（12:00）进入已知群索引后，每次连接就绪的补齐都要调历史接口 `GET /im/v1/messages?container_id_type=chat`，应用身份实测返回 230027「access denied for this bot operation」（应用没有「获取群组中所有消息」权限）；`feishuChatDenied` 只认 230002/230073/231203，于是补齐错误被当成致命错误，`onReady` 调 `cancel()` 取消连接，永远到不了 `ok`。12:00 之前能 ok 是因为已知群为 0、补齐不发请求；旧构建只要重连一次也会同样卡死，与 AM-037 无关。

| 问题 | 处理 |
|---|---|
| D-P21-3：补齐被拒（230027）取消整条长连接，来源永远 `disconnected` | `feishuChatDenied` 纳入 230027，按「该群历史暂时不可读」走现有路径：记 gap（待补起点等于当前水位）与活动记录「飞书有群聊历史暂时无法读取」，水位不动、不算已完整补齐，连接继续进入 `ok`；其他错误码仍按补齐失败处理（取消连接、退避重连）。补齐上限与水位规则不变，不需要新权限、不改协议。回归：`TestAM038HistoryDeniedKeepsConnection`（230027 → ok、一次补齐、gap 在水位、一条活动记录；未知码 → 仍失败）；e2e `TestE2E10FeishuHistoryDeniedKeepsConnection`（真实 loopbackd 对本地假飞书：已知群 + 230027 → 重连后回到 ok，3 秒内不再新建连接或补齐）。去掉修复时两组测试都复现真机现象。合入 §9.4.3。 |

独立对抗式评审（2026-12-02）：修复成立，不需要改协议或权限。补了三项：`feishuChatDenied` 的边界用 `TestAM038ChatDeniedClassification` 表驱动固定（230027 的 HTTP 400/200 都算拒绝；token 类错误码、HTTP 401/403、限流 99991400/429、参数错误 230001、未启用机器人 230006、网络与无效响应都不算，230027 也不是 auth_failed）；`TestAM038DeniedThenGrantedBackfillsFromGap` 验证 gap 在权限恢复后的下一次连接真的补上（ref_key 去重、不重复计数、水位不倒退、gap 清掉）；e2e 假飞书的 230027 改回 HTTP 400 并用 sqlite 核对 gap 等于水位、水位消息不变。§9.4.3 的措辞按飞书官方错误码表校准（230027 = Lack of necessary permissions，HTTP 400）。评审看到但未改的既有行为（从 gap 补齐时「已补齐 N 条」偏大、每次重连被拒都再记一条同名活动记录且不带群名、被拒时状态文案不提示）记在 IMPLEMENTATION.md §3.7，是否走变更由主控决定。

## 主控记录（AM-035，2026-12-01，RI-1 第二轮：D-RI1-1 未固定 Popover 在 Esc 退层后仍被关闭）

真机复测（含 AM-034 的构建）：固定时详情 → 列表、面板关闭都正常；未固定时在详情、归档、快速记录面板按 Esc，导航退了一层，Popover 随即也关闭；根列表 Esc 收起正常。本轮在 Mac 上显示真实 Popover 并实际派发事件做了实验，查到三件事：

1. `.transient` 的 NSPopover 自己会把到达 Popover 窗口的 Esc 当成关闭请求：Esc 没有被任何响应者消费时，`_NSPopoverWindow` 调用 `popoverShouldClose`，返回 true 就关闭。App 失活也走这条路。所以只要 Esc 落到窗口上，P18 退层之后 Popover 就会被关掉。
2. AM-034 的本地监听本来能吞掉 Esc，但它可能不在。`close()` 之后关闭动画还没结束（`isShown` 仍为 true，约 0.5 秒）就再次 `show` 时，AppKit 会先补发上一次关闭的 `popoverDidClose`，再执行那次 show。旧实现在 `popoverDidClose` 里无条件拆监听并把 `isPopoverOpen` 置 false，于是 Popover 显示着却没有监听，Esc 直接进入窗口（第 1 条）。
3. `PopoverRootView` 还保留着 `onExitCommand`，是第二条 Esc 入口。真实 run loop 下监听返回 nil 后事件不会再派发；但监听不在时，SwiftUI 这条会处理 Esc，窗口自身的那条也可能处理，两条路互不知情。一次按键只能有一条路。

§11.2、§11.7 的条文不变，这里冻结由谁处理：

| 接缝 | 冻结约定 |
|---|---|
| `ShellPopoverController` 的 `NSPopover.behavior` | 固定 `.applicationDefined`。NSPopover 不再自己处理 Esc、外部点击、App 失活；`popoverShouldClose` 删除。 |
| 外部点击与失活 | 外壳安装本地监听（keyDown 与鼠标按下）和全局鼠标监听，并观察 `NSApplication.didResignActiveNotification`：鼠标按下落在 Popover 窗口之外，或 App 失活，且未固定，就 `close()`；事件照常派发（与 `.transient` 一致，第一次点击不会被吞）。「固定」时两者都不收起。 |
| Esc 唯一入口 | 本地监听只接 Popover 窗口里的 Esc，调用 `popoverEscape`，返回 true 就吞掉。`PopoverRootView` 删除 `onExitCommand`，SwiftUI 响应链不再处理 Esc。即使 Esc 落到窗口（监听放行、控制器已释放），`.applicationDefined` 也保证不会关闭。 |
| 监听生命周期 | `show()` 与 `popoverDidShow` 都安装监听（幂等）；`close()` 标记关闭中，期间再 `show` 记为重新打开；`popoverDidClose` 属于上一次关闭时不拆监听、不改 `isPopoverOpen`，下一轮 run loop 再确认是否真的已隐藏。 |
| `applyPinned` | 保留给 `AppShell` 的 §11.2 接线，不再切换 behavior；「固定」只在收起时读取。P17 可在后续清理中删掉这个调用。 |

测试：ShellTests 新增真实事件路径测试（套件 `ShellPopoverEventTests`，串行），用真实的 `ShellPopoverController` 与 `PopoverRootView` 显示 Popover，经 `NSApp.sendEvent` 派发 Esc 和鼠标事件，等待动画，断言 `isShown`、`isPopoverOpen`、监听是否安装、`popoverEscape` 与 `closePopover` 的调用次数。这套进程里监听返回 nil 后事件仍会派发到窗口（比真机 run loop 更严），所以「单次 Esc 只处理一次」是被真正执行过的。对 AM-034 的旧实现装回对应行为跑同一组测试：未固定退层、快速重新打开、监听放行三组失败，固定与外部点击两组通过，与真机现象一致。真机回归仍由 P21 统一做。

### RI1 第二轮独立评审（2026-12-01，针对 c7c8899）

实现本身没有发现问题：`.applicationDefined`、外部点击 / App 失活收起、「固定」不收、监听随 show / popoverDidShow 幂等安装、迟到的 `popoverDidClose` 不拆监听、`onExitCommand` 删除，逐项核对与变异验证都成立。评审改的是测试与两处表述：

1. **AM-035 的测试会让 swift-testing 进程提前退出，`check.sh` 仍显示 ok。** 原测试用 `NSApp.postEvent` + `NSApp.nextEvent(matching: .any)` + `NSApp.sendEvent` 手动泵事件。只要某个测试派发过一次 Esc，它一结束进程就以 0 退出（`swift_task_asyncMainDrainQueue` → `exit(0)`，不是 AppKit 的 `terminate:`），后面的测试不再运行也没有 `Test run with …` 汇总行。基线复现：全量只有 `48 tests` 一条汇总，LoopbackApp 测试包（应为 104 个）没有汇总行，多个套件没有 `passed` 行；跳过这 5 个测试则汇总完整（99 tests / 8 suites）。最小化定位：两个只显示 Popover 的测试正常，两个各派发一次 Esc 的测试必现；直接 `NSApp.sendEvent` 构造好的事件（不 `postEvent`/`nextEvent`）就正常。修法：事件直接 `sendEvent`，等待改为 `Task.sleep` 让出主执行器（动画与 `popoverDidClose` 照常推进，`isShown` 变 false 的同一时刻监听已拆），每个测试结束前收起 Popover；全量 3/3 稳定通过，106 tests / 9 suites。
2. **这组测试必须串行。** 外壳的本地监听和 `didResignActiveNotification` 是进程级的，并行时会互相收起对方的 Popover（复现：`isShown` 变 false、`stateAtStaleClose` 为 false）。放进单独的 `@Suite(…, .serialized)` 后 3/3 通过。
3. **补了两个回归**：App 失活（Cmd-Tab、点其他 App）未固定收起、固定不收——测试进程里不能真的切 App，直接发 `didResignActiveNotification`；打开动画未结束就收起，之后不会残留「打开」状态与监听（AppKit 不会补发迟到的 `popoverDidShow`，已验证）。其他 App 里的点击走全局监听，进程内无法模拟（全局监听只收其他进程的事件，合成事件会真的点到用户桌面），这一条只做了代码核对。
4. **变异验证**（装回旧行为跑同一组测试）：`.transient` + `popoverShouldClose` + `onExitCommand` 三件一起 → 未固定退层、快速重开、监听放行三组失败；只装回 `onExitCommand` → 同样三组失败（一次按键退两层，`closes` 多 1）；只装回 `.transient` + `popoverShouldClose` → 只有 `behavior == .applicationDefined` 断言失败；只装回旧的监听生命周期 → 只有快速重开失败；去掉鼠标按下处理与失活观察 → 外部点击与失活两组失败。
5. **表述修正**：根因 1（`.transient` 把到达窗口的 Esc 当关闭请求）在测试进程里复现不了——这里 `NSApp.isActive` 为 false、Popover 窗口 `isKeyWindow` 为 false，`_NSPopoverWindow` 那条路走不到，所以「Esc 到达窗口也不关闭」在测试里只能证明当前实现没有这条路，证明不了旧实现有。这条根因以作者的 Mac 实验为准；`.applicationDefined` 本身是无害的保险，由 `behavior` 断言钉住。

## 主控记录（AM-039，2026-12-04，应用与连接器图标方向 B）

| 事项 | 用户决定 | 落地 |
|---|---|---|
| 图标方向 | 最新唯一选择为 B「飞书品牌图形」；此前误选 A 未下发实施。2026-12-04 验收又指出四个 Agent 图标都不对，动态字母方案按用户意见撤回 | App 使用 B 的浅色底板、深色回环和蓝色箭头；飞书使用品牌图形；Cindy、Claude Code、Codex、Dsh 按规范化 `ClientView.name` 使用 `docs/ASSETS.md` 登记的品牌 PNG（Claude Code、Codex 为通用产品图标，不是专属子产品图标；Dsh 来自签名安装包，公开分发许可未核实），只有未知智能体保留动态字母回退；不混入 A 的玻璃字母方案。 |
| 飞书素材边界 | 个人自用、非商业；不对外发布、分发或做品牌背书；优先官方可使用素材，不从本机 Lark.app 无来源提取 | `docs/ASSETS.md` 记录 Lark 官方站点及 CDN URL、700×700 原图和 SHA-256；只创建审阅 PR，不合并或发布；公开分发前重新核对品牌指南和素材许可。 |
| 素材边界 | 品牌素材只限个人自用、非商业审阅；不对外发布、分发或做品牌背书 | 四个 Agent 品牌图来源、SHA-256 与许可边界登记在 `docs/ASSETS.md` 与 `AgentAssets.json`；公开发行或分发前必须分别取得 Lark／Anthropic／OpenAI／DeepSeek 品牌许可并重新核对 Cindy 商标条款。 |
| 状态与菜单栏 | 保持 design/current 的深色玻璃；补齐尺寸和已有状态证据；不改菜单栏 | 28pt 浅色图标卡、品牌图 + 未知回退字母卡、离线去色降透明、外层选中和整行禁用；错误不改写品牌；`ShellIcon` 资源与几何不变。设计变更见 `design/current/changes/AM-039.md`。 |

## 主控记录（AM-040，2026-12-03，同名多会话 Skill 工作流）

| 事项 | 用户决定 | 落地 |
|---|---|---|
| 同名多会话的默认工作流与 CR-2 合同 | 保留现有“同名 Agent + 每任务租约”模型，不引入独立 Worker 身份或 Agent pool；提交后可直接 `tasks next`，领取后先工作，等回答/验收用短超时并可切换，每任务独立保存 `TASK=`、`LEASE=`、`CURSOR=` | 修订 §8.1 的 description 与 §8.2 新增 2b；同步两份 Skill。只改 Skill 合同与文案，不改协议、数据库、UI 路由或服务端逻辑。 |
| 结果未知的恢复边界 | 采用 Lead 汇总的保守恢复规则 | `mine`/`held_by_me` 只有 `client_id` 粒度，不能证明会话归属；只能按当前会话自己的领取记录、任务编号和会话信息恢复，无法确定就不 `takeover`，交由用户释放或明确处理。明确不采用“2 分钟内 + `progress_rev=0` + 无计划”作为充分接管条件，不加入启发式恢复。 |

## 主控记录（AM-041〔暂名〕，2026-12-06，Folo 研究流程 W0 冻结）

依据：`docs/specs/folo-research-workflow/SPEC.md` §3.2、§4、§7.3、§8、§9.6、§13、§16.2–16.3。本条只冻结 W0 的线上类型、Go 接口、错误顺序、v4 空壳和合成合同样例；不表示 W1–W4 已实现，也不改变真实 Folo API、凭据与上游更新/删除语义仍为 `OPEN` 的事实。

### AM-041.1 协议增量

协议仍为 v1，只增不改。方法总数从 60 增至 64，错误码集合不变。

| 接口 | 冻结签名与约束 |
|---|---|
| `hello` | 参数 `client.features?: string[]`，结果 `features?: string[]`；旧请求和旧服务响应都可以缺省 |
| `subscribe` | 参数从 `{}` 改为可选 `{features?: string[]}`；缺省或空数组都表示未声明 |
| `research.list` | `{}` → `{candidates: ResearchCandidateSummary[], total_count, truncated}`；`{candidate_id}` → `{candidate: ResearchCandidateDetail, total_count, truncated}`，两种结果必须恰取其一 |
| `research.launch` | `{request_id, candidate_id, expected_version, question, decision, assign_to:{kind:"agent",client_id}, skill, external_sources?, acknowledge_source_limit?}` → `{item_id, cursor}`；UI、变更、幂等，不受暂停领取约束 |
| `research.ignore` | `{request_id, candidate_id, expected_version}` → `{cursor}`；UI、变更、幂等 |
| `folo.pause` | `{request_id, paused:boolean}` → `{cursor}`；UI、变更、幂等，不扩展 `sources.pause/remove` |
| `research.changed` | `{candidates: ResearchCandidateSummary[], total_count, truncated}`，只带摘要并整表替换；不新增 `snapshot.research`，快照仍是四步 |
| `snapshot.meta` | 新增可选 `research_candidates?: ResearchCandidatesSnapshot`；只在声明能力的订阅连接出现 |
| 视图 | `ItemView.research?`、`TaskView.research?`；`SourceType`/`SourceViewType` 增 `folo`；`untrusted_fields` 增 `research.sources`；固定来源 `src_folo` |
| 时间线 | 只在 `data` 增键：`item.created` 的 `candidate_id/favorites/duplicates/sources_used/sources_omitted`，`item.accepted` 的 `round/artifacts[{id,sha256}]`；不新增 `TimelineType` |

视图字段严格按 SPEC §4.2–4.3：`ResearchSourceView{key,title,url,author_label,published_at,favorited_at}`；摘要为 `{id,title,version,favorite_count,duplicate_count,first_seen_at,last_added_at}`；详情平铺摘要并增加 `favorites`、`sources_omitted`；简报固定 `schema_version=1`。`favorite_count` 是组内去重收藏数，`favorites` 只投影最早 `research.max_sources_per_task` 条，`sources_omitted=favorite_count-favorites.length`。

### AM-041.2 能力协商与过滤合同

- 连接有效能力为 `hello.client.features ∩ hello.result.features`，订阅再与 `subscribe.features` 求交；任一缺失即未声明，不得跨连接补齐。`core.Principal.Features` 是这条连接的投影，`protocol.IntersectFeatures` 是去重且保持声明顺序的纯函数。
- W0 只提供字段、纯交集函数和合同测试；`connState`、服务端 hello 结果、CLI hello 声明和下列过滤均在 W1 接线，App 的运行时声明在 W2 接线。
- 未声明 `research` 的 UI 连接：过滤 `src_folo`、研究事项的快照/事件/归档/计数、`items.get` 与全部 UI 动作、`status.sources`、候选摘要与 `research.changed`；研究通知和来源通知不选它为推送目标，未投递意图不 `pushed`、不启动 60 秒确认，研究意图的 ack 为 no-op。
- 免打扰、digest、离开期间汇总先路由再按目标连接合并；同一合格连接仍一条，研究数量与标题只计入声明连接，不同目标可以各一条。研究部分无合格连接时留待下次。
- `snapshot.meta.log`、`log.appended`、`log.tail` 都按内部 `event_log.research=1` 过滤，limit 在过滤后计算，可见条数可少于 limit；全局 500 条不按可见性分类保留，`LogLine` 线上结构不变。
- 未声明 `research` 的 Agent/source 连接：`tasks.list` 不列研究事项；claim/next/wait 跳过；get/release/plan/progress/update/ask/submit 与 artifacts 对研究事项或其上传均 `NOT_FOUND`。旧连接不能靠保存的 ID 继续读写；已持有研究事项时由同身份新 CLI 或用户 UI 释放，不自动收租约。
- `research.*`、`folo.*`：匿名沿现有优先级 `UNAUTHENTICATED`；已认证但未声明能力为 `METHOD_NOT_FOUND`；声明后非 UI 身份为 `FORBIDDEN`。
- 客户端未知枚举值的宽松解码仅为纵深防御，不替代服务端过滤。`data.export` v3 对旧 App 的明确失败仍是已知限制，W0 不改导出版本。

### AM-041.3 错误优先级

`research.launch` 在既有第 1–6 级之后执行：候选查找 `NOT_FOUND` → 超来源上限且未确认 `BAD_REQUEST(field=acknowledge_source_limit, reason=source_limit)` → `INVALID_STATE`（`details.state`，launched 另带 `item_id`）→ `VERSION_CONFLICT` → Agent `NOT_ELIGIBLE` → 原子写入。来源上限检查位于状态和版本之前，但不得早于候选不存在。`research.ignore` 没有来源上限分支，其余顺序相同。

研究提交只对 `research_json` 非空的事项追加：先检查 `summary` 的「未验证项：」行，缺失 `BAD_REQUEST(field=summary, reason=unverified_line_missing)` 且不挂接成果；再挂接成果并调用 `ResearchArtifactValidator`。失败为 `ARTIFACT_INVALID`，`details.reason` 闭集为：`memo_missing`、`memo_multiple`、`citations_missing`、`citations_unreadable`、`citations_too_large`、`citations_invalid_json`、`citations_schema`、`citations_item_mismatch`、`citations_round_mismatch`、`citations_bad_entry`、`citations_key_duplicate`、`citations_unknown_f_key`、`citations_external_forbidden`。失败事务整体回滚。

### AM-041.4 Go 接口与事务归属

```go
// internal/sources
 type RawFavorite struct { FoloRef, Title, AuthorLabel, URL string; PublishedAt, FavoritedAt *time.Time }
 type FetchResult struct { Favorites []RawFavorite; NextCursor string; HasMore bool }
 type CandidateSource interface {
     Adapter
     Fetch(ctx context.Context, cursor string, limit int) (FetchResult, error)
 }

// internal/core
 type ResearchSubmission struct { ItemID protocol.Id; Round int; Brief protocol.ResearchBriefView; Artifacts []*store.Artifact }
 type ResearchArtifactValidator interface {
     Validate(ctx context.Context, tx store.WriteTx, in ResearchSubmission) error
 }
 // Transitions 增加（W0 为 not implemented 骨架）
 LaunchResearch(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ResearchLaunchParams) (*store.Item, error)
 IgnoreResearch(ctx context.Context, tx store.WriteTx, p Principal, in *protocol.ResearchIgnoreParams) error
```

`CandidateSource.Fetch` 的空游标表示从头拉取，超时只由 core 派生的 `ctx` 控制；适配器只解码和映射，不规范化、去重、聚合、写库或回写 Folo。校验器不读 Markdown 正文、不验证事实、不抓取 URL。

`internal/store` 新增独立的 `ResearchReader`、`ResearchReadTx`、`ResearchWriteTx`，现有 `ReadTx/WriteTx` 方法集不变，W1 的实际事务通过类型断言提供扩展。扩展包含候选/收藏的查、列、写，按 `folo_ref`/`dedup_key` 查找，候选计数，`EventLogFiltered(limit, includeResearch)`，`AppendResearchEventLog(at,text)`，非托管 Meta 删除及 `ClearResearchData`。`ChangeSet.ResearchCandidates` 供 W1 生成摘要事件；`EventLogEntry.Research` 仅为内部标记。

### AM-041.5 迁移 v4 空壳

`SchemaVersion=4`。v4 只执行 SPEC §8.4 的 DDL：两张 STRICT 表及索引、`items.research_json`、`event_log.research INTEGER NOT NULL DEFAULT 0`。旧行的简报保持 NULL、活动标记保持 0；迁移前仍生成 v3 一致备份，旧二进制遇 v4 拒绝写入。

W0 **没有**把 `research_json` 接入现有事项 SQL，没有实现候选 SQL、`ClearResearchData`、`AppendResearchEventLog`、`EnsureBuiltin(src_folo)`、导出 v3 或 `data.clear` 清单。这些属于 W1，完成前不得把 v4 空壳用于生产数据迁移。普通事项、租约、恢复、通知和清除行为保持原样。

### AM-041.6 归属、金样例与退出门

- `PACKAGES.json` 的 P00 owns 已登记新增协议/骨架/测试与合成样例路径；`rpc/dispatch.go Owners` 为四个方法登记 `handlers_research.go` 的 W1 归属，W0 不创建可调用的研究 handler。
- 金样例新增 `ResearchSourceView`、摘要、详情、简报、快照/事件数据、研究 `ItemView/TaskView/Origin/SourceView/TimelineEvent`、四个方法及 `hello@research`、`subscribe@research`、`research.changed`；既有 `snapshot.meta.json` 和 `enums.json` 只做兼容增补。Go 与 Swift 都必须解析并重新序列化。
- 假事件源合同样例位于 `server/testdata/sources/folo/`，只含 `example.test` 合成数据；`TestAM041SyntheticFoloFetchContract` 只校验解码、字段映射和接口签名，不代表适配器或真实连接已实现。
- W0 退出门：AM 与 SPEC §4/§8 逐条对齐；`scripts/check.sh` 通过；金样例双端一致；合成合同样例经 Lead 评审。实际结果记录在 `docs/specs/folo-research-workflow/W0-REVIEW.md`，未执行的检查不得写为通过。
- W1 只有在用户确认后才开工；W1 仍须完成存储事务、候选域、过滤、mock 适配器、校验器实现及其对抗式评审。W0 不开始这些工作，不 push、merge 或发 PR，默认保留未提交改动。

### AM-041.7 W1 实施记录（2026-12-06）

W1 已按 F1 → F2 → F3 完成：

- F1：事项简报、候选/收藏事务、研究活动标记、清除清单和导出 v3 已接入；普通事项与撤销恢复保持兼容。
- F2：收藏规范化/去重/聚合、同步游标与暂停、`research.list/launch/ignore`、`ResearchArtifactValidator`、研究提交校验、验收时间线、连接能力过滤、通知路由与汇总、CLI hello/研究输出均已实现。
- F3：仅合成 mock 适配器与接线；五个静态键、`EnsureBuiltin(src_folo)`、同步状态/退避、`folo.pause`、`status` 与快照来源已接入。真实 Folo API、凭据和上游语义仍为 `OPEN`。
- 分层适配：`CandidateSource`、`RawFavorite`、`FetchResult` 与候选状态/错误分类移到无内部依赖的 `protocol` 合同层，`internal/sources` 保留原类型别名；`core` 不再直接依赖 `sources`，`scripts/layering.sh` 通过。
- 验证：W1 定向 `-race` 测试和 `scripts/check.sh` 全部通过；完整日志为 `/tmp/loopback-w1-check.log`。独立反方评审首轮提出 W1-01/02/03，修订后复核全部关闭；实际评审者为已有 Orca Worker「独立反方评审」，模型 `pi / deepseek-flash`。
- 已知限制：生产 App UI 接线留到 W2；旧 App 读取导出 v3 的失败仍是明确限制；真实 RA/RI、真实成果预览和遗留并发故障注入未执行。W2 技术准入已满足，但尚未开始 W2，等待用户确认。

### AM-041.8 W2 实施记录（2026-12-06）

W2 已完成 F4（App Popover 与客户端）和 F5（设置与连接器）的生产接线，未进入 W3：

- F4：候选折叠分组与真实计数、候选卡更新标记、发起 Sheet（版本冻结、冲突重绘、超限确认、执行配置折叠与无 Agent 恢复）、研究问题/决策/时间线、成果来源区与最近 3 轮、旧轮只读、保存副本、导出引用、结构化打回、上下键序列与 VoiceOver 标签均已接入。
- F5：Folo 卡片、最近同步、`folo.pause`、旧服务能力门禁、导出 v2/v3 校验已接入。真实凭据与测试连接明确保持不可用，不使用真实数据。
- 客户端：hello 与 subscribe 都声明 `research`；默认 `JSONDecoder` 保留闭集校验，App 的 `RPCChannel` 显式启用宽松解码保留未知枚举原值，仅作纵深防御，不替代服务端按连接过滤。
- 验证：完整 `swift test` 208 项通过；`scripts/check.sh` 输出 `check: all passed`。反方评审（已有 Orca Worker「独立反方评审」，`pi / deepseek-flash`）的 2 条重要问题与 8 条建议均已修订或记录；详见 `docs/specs/folo-research-workflow/W2-REVIEW.md`。
- 证据与限制：八组合成场景截图在 `docs/specs/folo-research-workflow/w2-evidence/`，commit 标为 `7ee9449-dirty-w2`。Quick Look 实际渲染因当前主机的测试进程提前退出而为 NOT_RUN，HEAD 基线可复现；RA/RI、真实成果预览、真实保存面板交互和遗留并发故障注入未执行，留给 W4 或独立任务。
- 所有改动保持未提交；未 push、merge 或创建 PR。W3 需用户再次明确确认后才开始。

### AM-041.9 W3 文档同步与 W4 隔离验收（2026-12-07）

- W3：`design/current/changes/AM-041.md` 四节、两份 Skill 的「研究任务」一节、根 SPEC §8.2 第 10 项与 CR-2 十项要求已同步；`IMPLEMENTATION.md` 补齐实现选择、v4 升级/回滚说明和 CR-F-1～8 记录。设计静态校验 64 项通过，bundle 69 项通过，C-07 通过。
- `folo` 保留名已补齐：agent/source 注册均返回 `BAD_REQUEST(field=name)`，由 `TestAM041FoloReservedClientName` 与既有保留名表驱动回归覆盖。
- W4 隔离验收：生产 App 在隔离库上实际渲染 Quick Look 合成 Markdown 正文；`TestAM041W4RollbackRestoresV3` 验证 v3→v4 备份、旧二进制拒绝 v4、恢复 v3 后研究表消失而旧事项保留；完整 e2e、Swift 209 项和 `scripts/check.sh` 全部通过。
- 真实 Folo：PASS（只读拉取与最小候选链路）。官方 CLI 初次只读请求成功；已实现仅调用官方 CLI 的 `Real` 适配器（默认关闭，`LOOPBACK_FOLO_REAL=1` 显式启用）；本机早期 live 测试因 `api.folo.is` TLS 间歇重置失败（记录保留），MBP 在 `b9ea52e` 复跑只读测试 PASS（3.55s），本机隔离实例真实收藏→候选链路 PASS（1 条收藏→1 条 new 候选，source=ok，游标持久化）。限流/恢复、多收藏聚合、上游更新/删除语义仍未验证。保存副本/导出引用已由用户在隔离 App 人工完成并核对通过（0600、内容/结构与事项状态不变）；RI-R3、真实设备验收、遗留并发故障注入仍未完成。
- 详细逐项状态与证据见 `docs/specs/folo-research-workflow/W4-REVIEW.md` 与 `docs/specs/folo-research-workflow/w4-evidence/`。所有改动保持未提交，未 push/merge/PR。
