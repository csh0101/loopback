# Implementation Notes

记录 SPEC 中 Implementation-defined 项的实际选择，以及平台探针和真机联调的结论。

## 1. 平台结论（第 0a 波 RI-0，2026-12-01）

环境：Mac mini（Apple Silicon），macOS 27.0.1；只装了 Command Line Tools（没有 Xcode），Swift 6.4；Go 1.27.4（Homebrew）。
探针代码：`probe/`；脚本：`scripts/probe-platform.sh`。探针留下的 LaunchAgent、钥匙串测试项、临时 App 都已清理。

| 项目 | 结果 | 结论 |
|---|---|---|
| CLT 下编译 AppKit + SwiftUI + UserNotifications + ServiceManagement | 通过（`swift build` debug 与 release） | 不需要 Xcode。有一条无害的链接器警告：找不到 `CommandLineTools/Developer/Library/Frameworks` 搜索路径 |
| swift-testing（`import Testing`） | `swift test` 通过 | Swift 测试统一用 swift-testing |
| ad-hoc 签名的 App bundle（`codesign -s -`） | 可以运行；菜单栏图标和 SwiftUI 视图都正常 | 可行 |
| 通知授权：App 放在 `/tmp` | `requestAuthorization` 直接报错 `UNErrorDomain Code=1 "Notifications are not allowed for this application"`，没有弹出授权框 | **App 必须安装到 `~/Applications` 或 `/Applications`，并在 LaunchServices 登记** |
| 通知授权：App 在 `~/Applications`，并用 `lsregister -f` 登记 | 不再直接报错，请求一直等待用户回应（20 秒内没有回调）。App 退出后再查，状态变为 `denied`（1）；探针期间没人在屏幕前操作 | 能进入系统的授权流程。“允许后通知能正常显示”留到 RI-1，由用户在场验证 |
| `SMAppService.mainApp`（ad-hoc，`~/Applications`） | 注册后 `status=enabled`（1），撤销后 `notRegistered`（0） | 可以用它实现 App 开机启动，关闭 O-6 |
| LaunchAgent：bootstrap、强杀后自动拉起、kickstart | 都正常；`kill -9` 后约 10 秒（ThrottleInterval）被拉起 | 按 §3.6 的 plist 实现 |
| 被禁用的检测（用 `launchctl disable` 模拟） | `bootstrap` 返回 `rc=5 Input/output error`；`launchctl print-disabled gui/<uid>` 中有 `"<label>" => disabled` | 检测方法：bootstrap 失败时，再查 print-disabled。在“系统设置 › 登录项”里关掉的情况是否表现一致，留到 RI-2 验证 |
| 钥匙串：经 `/usr/bin/security` 读写 | 前台写、读正常；重新编译出的新二进制也能直接读到，不弹框；作为 LaunchAgent 在后台读也正常 | 关闭 O-5，选方案 (b)。每次调用设 15 秒超时，超时视为 `secret_unavailable` |
| Unix socket 放在 `~/Library/Application Support/<App>/run/…` | 路径 78 字节，可以绑定；权限 0600；客户端能连上 | 默认路径可用；超长时的回退规则不变 |
| `swift test`（只有 CLT，第 0b 波发现） | 编译测试目标时，约一半概率报 `plugin for module 'TestingMacros' not found`，同一份代码时好时坏；改用 `--build-system native` 则完全找不到 Testing | `check.sh` 先执行 `swift build --build-tests`，只在出现这条错误时重试（最多 6 次），再执行 `swift test --skip-build` |

### 1.1 由此对 SPEC 的修改（变更 AM-001）

- §3.6：App MUST 安装到 `~/Applications`（开发构建）或 `/Applications`，安装后用 `lsregister -f` 登记。`scripts/build-app.sh` 和 `install-dev.sh` 负责做这一步。
- §3.6：后台服务被禁用的检测方法按上表写定。
- §9.4.1 与 D-50：App Secret 经 `/usr/bin/security` 存进登录钥匙串（服务名 `dev.loopback.feishu`），只由 `loopbackd` 调用；失败时的退路仍是 0600 文件。
- B.4：关闭 O-5、O-6。O-2 改为“基本可行，剩 RI-1、RI-2 两处真机确认”。

## 2. Implementation-defined 选择

（随实现补充，每项写明对应的 SPEC 章节。）

| 章节 | 选择 | 来源 |
|---|---|---|
| AM-003 诊断通道 | 环境变量 `LOOPBACK_DIAG_DIR` 仅供测试使用，用来覆盖 `/tmp/loopback-<uid>-diag`；必须是规范的绝对路径，否则按诊断目录不安全处理（退出码 78） | I1 |
| AM-030 飞书测试地址 | `LOOPBACK_FEISHU_BASE_URL` 仅供测试，只在同时设置 `LOOPBACK_DIAG_DIR` 时生效；必须是 http(s) 地址。用于让真实 loopbackd 连接本地假飞书，生产 LaunchAgent 不设置这两个变量 | P16 评审 |
| AM-003 诊断通道 | 正常 socket 无法绑定（例如路径上是同名普通文件，F7 规定不删除它）时，也改走诊断通道，原因写「无法绑定 socket：…（路径）」 | I1 |
| AM-003 诊断通道 | 诊断目录合规、但 `d.sock` 无法绑定（例如它是普通文件）时，与诊断目录不安全一样以 78 退出；诊断通道已被另一个实例占用时以 0 退出 | I1 |
| AM-003 数据目录 | 已存在、但权限不是 0700 的数据目录不会被自动收紧，直接走诊断通道，由用户手动修正（安全优先） | I1，主控确认 |
| §3.6 ui.token | 已存在的 `ui.token` 必须是本用户所有、权限恰为 0600 的普通文件，否则进入降级；不修正也不覆盖。文件为空时，原子地重新生成 | I1 |
| §16 F5 有序关闭 | SIGTERM/SIGINT：停止接受连接 → 等进行中的请求返回（写事务完整提交或回滚）→ 停止计时器和来源（最多等 10 秒）→ 关闭数据库 → 释放锁 → 以 0 退出 | I1 |
| §6.5.2 artifacts.chunk | `offset` 不等于已接收字节数时返回 `BAD_REQUEST`（field=offset，details.received）；超出声明大小返回 `ARTIFACT_INVALID` | P09 |
| §6.5.2 编号 | `upload_id` 为 `upl_<ULID>`，`artifact_id` 为 `art_<同一个 ULID>`；commit 改名后事务回滚时，重试 commit 会校验已落盘的文件并补写记录 | P09 |
| §13.3 存储路径 | `StoredPath` 存绝对路径；启动对账时按当前数据目录改写，数据目录移动后不会误删 | P09 |
| §13.3 路径安全 | 以数据目录为锚逐级打开目录，按文件描述符读写、加隔离属性、改名与删除；拒绝非普通文件和有多个硬链接的文件；只删除 `artifacts/`、`uploads/` 之内的路径 | P09 评审 |
| §13.3 清理 | 提交后没有被引用的成果（事项已无有效租约，或 claim_gen 已变），在下一次巡检时作废，按作废成果的规则到期删除；待删除的文件只在事务里登记，由成果服务的 `DeletePendingFiles` 在登记它的事务提交成功后物理删除，计时器巡检与清除数据都在提交后调用它（AM-011、AM-013） | P09 |
| §6.5.4 items.artifact_path | 成果未挂接或文件缺失时返回 `NOT_FOUND` | P09 |
| §6.6 snapshot.meta 的客户端窗口 | store.Client 没有 updated_at；最近 50 条 rejected、expired 按 created_at、approved_at、last_seen_at、offline_since 和已解决审批提醒的时间中最新的一个排序 | P13 评审，AM-019 |
| §17.5 打开策略 | 静态 UTI 表按扩展名判断；带执行位的文件，以及脚本、SVG、HTML，一律只提供「在访达中显示」 | P09，AM-011 |
| §7.1 等待命令的时长 | `tasks wait`、`tasks next --wait` 的总时长在命令层计算；transport 在一次 Call 内部的发送前退避与重放共用该 Call 的截止时间（每次 Call 的超时为剩余时长加 10 秒） | P15，AM-014 |
| §6.5.5 debug.test_item | 手动记录来源按 owner 计算，命令行来源与飞书按 third_party 计算；来源不存在或已移除时返回 `NOT_FOUND` | P07 |
| §6.5.1 tasks.wait | 不带 task_id 时，指派给本智能体且 round>1 的事项 reason 为 `rework`，其余为 `claimable`；`timeout_s` 缺省为 `rpc.wait_max_seconds`，且不超过它 | P07 |
| §6.5.1 tasks.list | scope 缺省为 `claimable`；`mine` 按 seq 升序，`all` 按 seq 降序；最多 200 条 | P07 |
| §6.3 阻塞中的请求 | 阻塞中的 claim 或 wait，在调用方客户端被移除或拒绝后返回 `UNAUTHENTICATED` | P07 |
| §6.3 重新发放码 | 6 位码，CSPRNG 拒绝采样，只存哈希，10 分钟有效，只能用一次，新码作废旧码；同一个码错 5 次后作废，计数只在内存，服务重启后清零 | P12 |
| §9.6 相似名 | 转小写、只保留字母和数字后相等，或编辑距离 ≤1（较短一方 ≥3 字符）、≤2（较短一方 ≥8 字符）；与已批准和 pending 的客户端都比较 | P12 |
| §6.3 注册字段 | client_version 规范化后截断到 64 个码点；letter 缺省取 display_name 的首字符（字母转大写）；display_name 缺省等于 name | P12 |
| §6.3 注册限流 | 同时 pending 满 10 个返回 `RATE_LIMITED`，retry_after_ms 为最早一条 pending 到期的剩余时间，至少 1 秒 | P12 |
| §6.3 无效的重新发放码 | 按其余分支处理；名字仍被占用时返回 `CLIENT_NAME_TAKEN`，带 details.reason=reissue_code_invalid | P12 |
| §6.3 注册前清理 | Register 新建之前，先把超过 TTL 的 pending 改为 expired | P12 |
| §6.5.4 clients.remove | 也可用于 rejected、expired 的记录，移除后名字可重新注册；记录已是 removed 时返回 `INVALID_STATE` | P12 |
| §6.3 clients.wait_approval | timeout_s 允许为 0，表示立即返回当前状态 | P12 |
| §12.3、§12.4 汇总覆盖的意图 | 被汇总覆盖的意图记为 pushed，PushedAt 等于汇总的创建时刻；ack 汇总时一并确认；汇总未送达或超时时，被覆盖的意图重新判断 | P11 |
| §12.3 关闭摘要 | 关闭摘要后，仍被合并的验收意图立即作为一条摘要投递 | P11 |
| §12.3 摘要补做 | 持久化的下次摘要时间晚于“下一期之后的一期”时按补做处理（重新计算，不投递） | P11 |
| §6.5.4 notify.ack | 一次最多 1000 个编号，每个 1–64 字节；未知或重复的编号忽略；held 状态的意图不能被 ack | P11 |
| §12 意图编号 | `ntf_` 加 ULID | P11 |
| §12.3、§12.4 汇总内容 | 免打扰汇总、离开期间汇总只涉及 1 件事项时带 item_id；正文最多列 3 个标题，用「、」分隔，超出加「等」 | P11 |
| §12.4 推送队列 | OnCommit 只入队，队列最多 1024 批，溢出丢最旧的一批（那些意图保持 pending）；推送成功但标记 pushed 的写事务失败时，下次 App 连上会再投一次 | P11 |
| §18.3 已提交待验收 | `awaiting_review` 的事项仍有 holder（I-2），对它 claim 返回 `TASK_ALREADY_CLAIMED`；`done` 才返回 `TASK_NOT_CLAIMABLE` | P07 |
| §9.6 命令行来源移除确认 | 复用「只移除这条接入记录，不影响任何任务。」；命令行来源的事项处理由已有来源规则负责 | P19，AM-033 |
| §11.9 即将支持的微信 | 描述为「把聊天和群里的消息转成事项」，入口禁用 | P19，AM-033 |

## 3. 真机联调记录

（第 5 波填写。）

## 4. 残余风险

见 SPEC §17.1：v1 不防恶意的同用户本机代码。

- AM-009：两个不同数据目录的实例配置了同一个显式 socket 路径时，后启动的实例先拨号确认旧 socket 无人监听，再删除并绑定。在拨号失败和删除之间，若另一个实例恰好绑定成功，它的 socket 可能被删掉。这需要两个实例几乎同时启动，而且配置本身就不正确，所以 v1 不处理。
- AM-019：rpc 的订阅 hub 按 Core 全局登记，core 没有注销 CommitListener 的接口。生产进程只创建一个 Core，所以没有影响；测试里反复创建 Core 只占内存。
- AM-029：飞书历史接口不能单独列出从未观测过、且本次历史结果也未携带根消息的话题回复。P16 只补齐已观测话题及本次返回根消息所带话题；这类更早话题不保证补齐，真机联调时记录实际表现。
- AM-030：配对码的时间窗使用飞书消息 create_time 与本机时间比较。本机时钟与飞书时间偏差超过 10 分钟时，刚生成的码可能被拒绝；不会误绑，但会影响配对，留待真机联调观察。
