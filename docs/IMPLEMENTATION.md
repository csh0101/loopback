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
| 钥匙串：`security login-keychain -d user`（loopbackd 用它定位登录钥匙串） | 退出码 1、无输出；`-d common/dynamic/system` 同样失败。`security login-keychain`（不带参数）和 `security default-keychain -d user` 正常返回 `login.keychain-db` | P21 真机发现（2026-12-02，探针没覆盖这条命令）：loopbackd 因此一直走 0600 文件退路，见 §3.5 的 D-P21-1 |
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
| §11.4、§11.5、§11.6 「打开成果」的入口 | 事项只要有 Submission（纯文字也算，§4.1.4），详情页行内操作第一项就是「打开成果」，不分状态（待领取 / 返工、进行中、等待输入、等待验收、已搁置、已闭环）；面板显示 ItemView 带的最新一轮（最近 3 轮、新的在前），返工中注明「第 N 轮提交的成果，第 M 轮尚未提交」，不翻更早的历史。归档行点击进入详情（「‹」与 Esc 回到归档那一行），有提交的行另有「打开成果」直接开面板。打开只读：不发任何变更方法、不重开事项。每个文件先问 `items.artifact_path`，按钮按真实结果给：`preview` 给 Quick Look 与默认应用，`reveal_only` / 脚本 / HTML / 磁盘上带执行位只给「在访达中显示」；`NOT_FOUND` 把服务端原话（「成果文件缺失」）写在文件行，本机读不到写「无法读取成果文件：文件缺失或没有访问权限」，都没有按钮 | 用户需求 2026-12-02（Agent 恢复时带的文件要能打开） |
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
| §9.4.1 定位登录钥匙串 | 依次执行 `security login-keychain -d user`、`security login-keychain`（无参数）、`security default-keychain -d user`，取第一条成功且为单个合法绝对路径、不含控制字符的输出；三条共用一次 15 秒预算，全部失败才走文件退路。argv 仍不含秘密 | P21 真机 D-P21-1，AM-037 |
| §11.9 飞书卡片「所属企业」 | `GET /open-apis/tenant/v2/tenant/query` 的 `tenant.name` 写进 `SourceView.config.tenant_name`，需要 `tenant:tenant:readonly`；读不到时保留旧名，`tenant_name_status` 记 `permission_missing`（99991672 / 403）或 `unavailable`，来源状态不变、不产生提醒；首次变为缺权限记一条活动记录『飞书企业名称未显示：应用缺少「获取企业基本信息」权限，或新增权限的版本尚未发布（tenant:tenant:readonly）』；换 App ID 时清掉企业名 | P21 真机 D-P21-2，AM-037 |
| §9.4.3 历史接口被拒的判定 | 230002（机器人不在群内）、230073（话题对操作者不可见）、231203（群类型不支持）与 230027（官方描述 Lack of necessary permissions「无权进行本次操作」，HTTP 400；真机实测为应用没有「获取群组中所有消息」权限）按「该群历史暂时不可读」处理：记 gap 与活动记录「飞书有群聊历史暂时无法读取」，水位不动，连接继续进入 ok；鉴权类错误码（10003、10014、99991661 等）与 HTTP 401、限流（99991400 / HTTP 429）、参数错误（230001）、未启用机器人（230006）、网络与无效响应仍按补齐失败处理（`TestAM038ChatDeniedClassification` 表驱动固定这条边界） | P21 真机 D-P21-3，AM-038 |
| §9.4.2、§9.4.4 发送者名 | 发送者名经 `GET /open-apis/contact/v3/users/{open_id}` 读取；应用没有 contact 权限时回退为 open_id（配对后 `owner_label`、事项的 `sender_label` 与私聊的 `channel_label` 都会是 open_id）。绑定成功不私聊回复，「已绑定」只进活动记录与卡片 | P21 真机观察，见 §3.8 |
| §11.9 设置窗口输入框的 ⌘ 快捷键 | 主菜单 = 应用菜单（只有标题 `CFBundleName`，子菜单为空；不加「退出」，USAGE §4.3）+「编辑」：撤销 ⌘Z / 重做 ⇧⌘Z ‖ 剪切 ⌘X / 拷贝 ⌘C / 粘贴 ⌘V / 全选 ⌘A，`target` 留 nil 走响应链，`autoenablesItems` 保持默认。Secret 框聚焦时 ⌘C/⌘X 由 `NSSecureTextView` 自己的校验禁用，不加任何额外判断 | P21 真机观察，见 §3.9，`8ae4e5d` |
| AM-041 候选聚合 | 相似度阈值 0.5；标题 NFKC+小写，拉丁/数字段与 CJK 二元组的 Jaccard；候选视图最多 200 组摘要，存储不设上限 | §4.7、裁决 12 |
| AM-041 单组详情 | 单组来源上限取 `research.max_sources_per_task`（默认 20），不分页；详情只投影最早 `max` 条，其余计入 `sources_omitted` | FR-OBS-11、FR-INIT-09 |
| AM-041 静态配置 | `folo.sync_interval_seconds=900`（60–86400）、`folo.request_timeout_seconds=15`（5–120）、`folo.sync_page_size=100`（1–500）、`folo.max_sync_pages=10`（1–100）、`research.max_sources_per_task=20`（1–200）；越界进入降级并在 status 报告键名 | §9.3 表 9-1、FR-CFG-05 |
| AM-041 测试地址 | `LOOPBACK_FOLO_BASE_URL` 仅在同时设置 `LOOPBACK_DIAG_DIR` 时生效；当前只接合成 mock，真实端点与凭据仍 OPEN | FR-CFG-07 |
| AM-041 活动记录 | 每次同步运行合并一条「Folo 收藏已进入研究候选：N 条」；另只有「已忽略一组研究候选」「task_NNN 已创建（Folo 研究）」 | §10.2、裁决 11 |
| AM-041 分类汇总 | 普通/研究意图指向同一合格连接时合并为一条并标 research，数量与标题只计入声明连接；研究部分没有合格连接时留待下次，不混入旧 App 普通汇总 | §8.5、AM-041.2 |
| AM-041 副本与导出 | 保存副本与导出引用 JSON 均为 0600，副本保留 quarantine；导出格式 `loopback-citations-export` v1，默认文件名「回环-引用-task_NNN-rN.json」。没有 `citations.json` 时只导出 Folo 来源并明示；存在但解析失败时不写文件 | FR-MEMO-06/07、FR-SEC-15 |
| AM-041 导出 v3 | v3 含 `research_candidates`；App 校验接受 v2/v3。旧 App 读 v3 明确失败，不静默省略研究数据 | FR-ERR-07、裁决 8 |
| AM-041 凭据边界 | 合同拟定为钥匙串服务名 `dev.loopback.folo`，失败时退到 `<data_dir>/secrets/folo.json`（目录 0700、文件 0600）；W0–W2 未实现真实凭据入口，设置卡片明确显示不可用 | FR-CFG-08、OP-01 |
| AM-041 来源删除与保留名 | `sources.remove` 对 `src_folo` 已返回 `BAD_REQUEST`（field=source_id），去掉凭据只回到 unconfigured。客户端保留名已加入 `folo`，agent/source 两种注册均返回 `BAD_REQUEST`（field=name）；`TestAM041FoloReservedClientName` 与既有保留名表驱动回归通过 | §4.7、§8.4；CR-F-3 |
| AM-041 候选版本提示 | 候选版本基线只存 App 会话内存；首见不误标，版本变大显示「有更新」，打开 Sheet 或点击后清除，已消失候选的基线随之清理 | §5.3 |
| AM-041 结构化打回 | 研究事项必须选至少一个原因；反馈第一行为「原因：A、B」，随后「批注：…」；缺原因不发送，缺批注沿用现有校验 | §7.6、FR-ERR-04 |

## 3. 真机联调记录

### 3.1 RI-1 / RI-2：App、后台服务与系统通知（2026-12-01）

环境：Mac mini（Apple Silicon），macOS 27.0.1；第一轮构建自 `dc840ee`，第二轮（AM-034 回归与通知验证）构建自 `1ba1897`（CFBundleVersion 192），第三轮（AM-035 最终回归）构建自 `b899e50`（CFBundleVersion 200），第四轮（AM-036 重开回归）构建自 `87c21a4`（CFBundleVersion 203）；App 0.1.0。
日志：安装 `/tmp/loopback-RI-install.log`、`/tmp/loopback-RI-install-AM034.log`、`/tmp/loopback-RI-install-AM035.log`、`/tmp/loopback-RI-install-AM036.log`；界面与服务状态的 AX 树转储 `/tmp/loopback-ri/*.txt`，汇总 `/tmp/loopback-RI-evidence.log`；通知投递时的 `log stream` `/tmp/loopback-ri/notif-logstream.txt`。

安装与进程（§3.6）：

| 项 | 结果 | 证据 |
|---|---|---|
| `scripts/install-dev.sh` | 通过 | 构建、ad-hoc 签名、安装到 `~/Applications`、`lsregister -f`、停旧服务、启动 App，exit 0 |
| App 首次启动自行安装 | 通过 | `<data_dir>/bin/loopbackd`、`loopbackctl`（0700 目录），`~/Library/LaunchAgents/dev.loopback.loopbackd.plist` 内容与 §3.6 逐项一致，`bootstrap` 后 `state = running`；`~/.local/bin/loopbackctl` 符号链接指向 `<data_dir>/bin/loopbackctl`；`ui.token` 0600 |
| `SMAppService.mainApp.register()` | 通过 | 首次启动无报错，App 本地标记 `mainAppLoginItemRegistered = 1`；登录项列表未直接读取 |
| `loopbackctl status` | 通过 | `回环服务运行中 mode=normal version=0.1.0`；`--json` 的 `healthy=true`、`degraded_reason=null` |

RI-1（App 与通知）：

| 项 | 结果 | 证据 |
|---|---|---|
| 菜单栏图标（§11.1） | 通过 | AX 树 `AXExtrasMenuBar → AXMenuExtra`，标签随状态变化：「回环，没有需要你处理的事项」→「回环，1 件事项需要你处理」（宽度 36 → 50，出现数字）→ 连不上服务时「回环，本地任务服务未运行」且数字隐藏 |
| Popover 打开 / 收起（§11.2） | 通过 | 点击图标开关；窗口 398×450，内容区 372×424；点击外部收起；「固定窗口」后点击外部和 Esc 都不收起，按钮变为「取消固定」；折叠状态重启后保留（`loopback.popover.laterCollapsed`） |
| Popover 内容（§11.2、§11.3） | 通过 | 标题「回环」；副标题「全部已闭环」→「1 件待处理」；三按钮「固定窗口」「快速记录」「设置」；「需要你 0」空态勾选 +「没有需要你处理的事项」；「待领取」空时隐藏；「进行中 0」+「没有正在执行的任务」；「稍后处理 0」默认折叠，展开后「没有被搁置的事项」；底栏「已闭环事项」。行高 60pt，meta「待处理 · 手动记录 · 刚刚」，相对时间每分钟刷新；行获得焦点后出现「完成」「稍后」快捷操作 |
| 详情页（§11.4） | 通过 | 「‹ 回环」「事项详情」、状态行「待处理」、来源「手动记录」、执行者「我自己 · 待处理」、时间线、底栏「稍后」「标记完成」 |
| 已闭环事项（§11.6） | 通过 | Push 进入，标题「已闭环事项」，「还没有已闭环事项」 |
| 快速记录（§9.2、§11.5） | 通过 | 面板：「事项」输入框（占位「例如：整理 Q4 路演素材」）、「交给谁」我自己 / 待领取、「取消」「记录」。空标题提交显示「请写下这件事是什么，再记录。」；填入「RI-1 真机联调测试事项（无敏感信息）」后记录成功：「需要你 1」出现该行，提示条「已记录到「需要你」」，图标数字变为 1 |
| 设置窗口（§11.9） | 通过 | 760×520，标题等于当前分区；五个分区齐全。连接器：「已连接 0 个」、分类按钮、「可添加 1」飞书「连接」、「即将支持 5」项均禁用。智能体接入：事件路由、「本地任务服务」接受新任务「运行中」+ 开关、「接入 Skill」「回环任务」「复制 Skill」+ `~/.local/bin/loopbackctl` + 信任边界说明。生成规则：§9.5.1 开关，最后一项固定开启禁用。数据与隐私：「本地保存消息摘要」、「内容保留时长」30 天、「导出…」「清除…」。打开设置时收起 Popover；关闭后重新打开 Popover，焦点回到「设置」按钮 |
| Esc 逐层返回（§11.7、§11.5） | **通过**（AM-035 / AM-036 后） | 未固定时详情 / 已闭环 / 快速记录面板每按一次 Esc 只退一层且 Popover 不关，根列表才收起；固定时根列表不收；App 不在前台、按 pid 投递同样正确；切到其他 App 未固定收起、固定不收；Esc 收起后关闭动画期间点图标能重开（AM-036，见下） |
| 系统通知显示（§12.1） | 通过 | 第一轮时系统授权为 **denied**（App「通知」页显示「系统通知已关闭」+「打开系统设置」，系统设置 › 通知 列表显示「回环、关闭」；起因是 App 启动约 40 秒后显示器休眠、授权框无人回应，与 RI-0 记录一致），「打开系统设置」按钮已验证能打开通知面板。用户在系统设置打开「允许通知」后重装复测：`loopbackctl register --agent ri1-notify-test` 触发 `CLIENT_APPROVAL`，服务端 `notify_intents` 在 0.7 秒内 pending → pushed → **acked**（§12.4）；`log stream` 显示 App 把请求交给 usernoted 并被接受（`hasError: 0`，`NotificationRequest: Completed`）；通知中心 AX 树列出「ri1-notify-test 请求接入回环 / ri1-notify-test 请求接入」及到达时间，列表同时出现「请求接入」的系统提醒事项，图标计数随之变为 4。点击通知后 App 被激活（`applicationDidBecomeActive`）并打开该提醒事项的详情页（§12.1）。三条测试通知均在通知中心显示；横幅被系统按「当镜像或共享屏幕时：关闭通知」静默（usernoted `resolutionReason: display shared`，本机当时有远程桌面会话），属于系统策略而非 App 问题，横幅样式留待不共享屏幕时观察。测试后在设置「待批准」拒绝三个测试客户端（提示「已拒绝 … 接入」），服务端状态 `rejected`，三条提醒事项自动 `resolved`（D-27），图标回到 1；测试产生的 `~/.config/loopback/` 凭据目录已删除 |

缺陷 **D-RI1-1：Esc 不逐层返回，直接收起整个 Popover。**（第一轮发现，AM-034 修复后真机回归见下）

- 复现：打开 Popover → 进入「事项详情」或「已闭环事项」，或打开「快速记录」面板 → 按 Esc → 整个 Popover 收起；重新打开后仍停在原来的页面 / 面板。
- 预期（§11.7、§11.5）：面板 → 详情或归档（焦点回到原来那一行）→ 收起 Popover；Esc 应先关面板、Popover 留着。
- 原因：`app/Sources/LoopbackApp/Shell/ShellPopoverController.swift` 的 `show()` 用 `NSEvent.addLocalMonitorForEvents(matching: .keyDown)` 监听 keyCode 53，对发往 Popover 窗口的 Esc 一律 `close()` 并 `return nil`；`PopoverRootView` 上的 `.onExitCommand { controller.handleKey(.escape) }`（`nav.escape`，分层逻辑）收不到事件。
- 最小修复建议：监视器只在导航位于根（没有面板、没有 push 页面）时收起并吞掉事件，其余情况 `return event` 交给 `.onExitCommand`；或者去掉监视器，由 `handleKey(.escape)` 统一处理（需确认没有焦点元素时 `onExitCommand` 是否触发，这可能是当初加监视器的原因）。

AM-034 真机回归（`1ba1897`，外壳监视器改为调用 `popoverEscape()` = `handleKey(.escape)`）。Esc 用两种方式投递：按 pid 投递 `CGEventPostToPid`，以及把回环置前后以 HID 级别发送（Popover 窗口为 focused window），两者结果一致：

| 层 / 状态 | 结果 | 证据 |
|---|---|---|
| 「固定窗口」开启：详情 → Esc | 通过 | 退回列表，焦点回到原来那一行，Popover 保持打开 |
| 「固定窗口」开启：根列表 → Esc | 通过 | 不收起（§11.2） |
| 「固定窗口」开启：「快速记录」面板 → Esc | 通过 | 面板关闭，焦点回到「快速记录」，Popover 保持打开 |
| 取消固定后根列表 → Esc | 通过 | 收起 |
| **未固定**：详情 / 已闭环 / 「快速记录」面板 → Esc | **失败** | 导航确实退了一层（重新打开后停在列表、焦点在原来那一行；面板已关闭），但 Popover 随即收起，没有留在退回后的那一层 |
| 「回到 X」确认框 → Esc | 未做 | 需要 RI-3 / RI-4 的进行中事项才能打开确认框 |
| 无焦点元素时 | 未能构造 | SwiftUI 始终保有焦点元素（点击空白处也不清除）；App 在后台、Popover 不是前台 key 窗口时按 pid 投递 Esc 同样能退层，说明不依赖 SwiftUI 焦点 |
| 按住 Esc（keyDown + 8 个 autorepeat） | 无越层 | 固定时从详情 / 面板只退一层；未固定时与单次结果相同（退一层后收起） |

剩余问题的特征：结果只取决于是否固定，而 `closePopover()` 只在根列表的 `nav.escape(pinned:)` 分支调用，等价于同一次 Esc 让 `handleKey(.escape)` 执行了两次（第二次已在根列表；固定时第二次被忽略，所以不收起）。两次的来源从外部无法区分：可能是监视器吞掉事件后 SwiftUI `.onExitCommand` 仍收到，也可能是监视器的 `event.window === hosting.view.window` 守卫不成立、事件落到响应链后由 SwiftUI 和 transient Popover 各处理一次。建议修复方在 `handleKeyDown` 与 `handleKey(.escape)` 加日志确认每次按键的调用次数，并保证同一次 Esc 只走一条路径。

AM-035 最终真机回归（`b899e50`：`NSPopover.behavior` 固定为 `.applicationDefined`，Popover 内容不再挂 `onExitCommand`，Esc 只经外壳监听调用 `popoverEscape()`；外部点击与 App 失活由外壳自己收起；关闭动画期间重开用 `reopenRequested` 保护监听）。Esc 投递方式：回环在前台、Popover 为 focused window 时的 HID 级 `press_key`，以及 App 不在前台时按 pid 投递 `CGEventPostToPid`；两种方式结果一致。

| 项 | 结果 | 证据 |
|---|---|---|
| 未固定：详情 → Esc | 通过 | 退回列表，焦点回到原来那一行，Popover 保持打开（HID 与 pid 均复现） |
| 未固定：已闭环 → Esc | 通过 | 退回列表，Popover 保持打开 |
| 未固定：「快速记录」面板 → Esc | 通过 | 面板关闭，焦点回到「快速记录」，Popover 保持打开 |
| 根列表 → Esc（未固定） | 通过 | 收起 |
| 根列表 → Esc（固定） | 通过 | 不收起；取消固定后再按 Esc 收起 |
| 固定：详情 → Esc | 通过 | 退回列表，Popover 保持打开 |
| 「回到 X」确认框 → Esc | 未做（已在 3.2 补做并通过） | 需要 RI-3 / RI-4 的进行中事项才能打开确认框 |
| 无焦点元素 | 未能构造 | SwiftUI 始终保有焦点元素；但 App 不在前台（系统设置为前台）、Popover 非前台 key 窗口时按 pid 投递 Esc 仍正确退层（详情 / 已闭环 / 面板各一次），处理不依赖 SwiftUI 焦点 |
| Esc 收起后迅速再点图标重开，监听仍在 | **失败（AM-035；AM-036 已修复，见下）** | Esc 后 Popover 约 130 ms 从 AX 树消失；之后在约 176 / 274 / 376 / 473 ms 点图标都**没有重开**（Popover 保持关闭），约 576 ms 起才重开。原因是 `toggle(from:)` 用 `popover.isShown` 判断，关闭动画期间它仍为 true，于是走了再次 `close()` 的分支；`show()` 里的 `reopenRequested` 只对直接调用 `show()` 的路径生效。重开成功（≥ 0.5 秒）后监听完好：详情 → Esc 退回列表不关 |
| 打开动画未结束就按 Esc 收起，再打开不残留 | 通过 | 打开后 50 ms 内按 Esc 能收起；等待后重开只有 1 个 Popover 窗口，停在列表，Esc 退层正常 |
| 切到其他 App（激活系统设置 / Cmd+Tab） | 通过 | 未固定：Popover 收起；固定：保持打开，Cmd+Tab 来回也不收 |
| 按住 Esc（keyDown + 8 个 autorepeat，80 ms） | 记录 | 固定时从详情 / 面板只退一层；未固定时 HID 投递从详情起退到列表后收起（重复的 Esc 相当于多次按键），pid 投递从详情起只退到列表、从面板起只关面板。没有出现面板直接收到关闭这种跨层情况 |

附注的最小修复建议：`toggle(from:)` 在 `isClosing` 为 true 时应走 `show(from:)`（它会把 `reopenRequested` 置为 true，由 `popoverDidClose` 重开），即 `if popover.isShown && !isClosing { close() } else { show(from: anchor) }`。

AM-036 真机回归（`87c21a4`，`toggle` 改为 `popover.isShown && !isClosing` 才收起，否则 `show`）。方法同上：回环在前台、HID 级 Esc 收起，随后按既定延迟点菜单栏图标（AXPress，与真实点击走同一个 `toggle` 动作），只点一次：

| Esc 后点图标的时刻 | 结果 |
|---|---|
| ~199 / 200 / 301 / 403 / 494 ms（目标 176–473 ms） | 全部重开：单次点击，Popover 在关闭动画结束后（约 610–635 ms）由排队的 show 回来 |
| ~603 ms（对照） | 重开（~716 ms） |

重开后的检查：详情 → Esc 退回列表不关；「快速记录」面板 → Esc 关面板不关；始终只有 1 个 Popover 窗口；正常打开时点图标仍收起，关闭 1.5 秒后点图标正常重开。此前「0.5 秒内点击丢失」的附注至此关闭。

测试手段的一个现象（不是 App 缺陷结论）：用 AX 按压打开「快速记录」面板后，面板尚未收到过任何真实按键时，第一次 HID 级 Esc（以及 HID 空格按下已聚焦的按钮）经常不生效（8 次等待 0.5–2.0 秒的试验都未关），按 pid 投递的 Esc 则 3/3 稳定关闭；先经过一次真实按键（Tab）后 HID Esc 正常。同一环境里 HID 鼠标点击被 EnConvo 浮层拦截，无法用真实鼠标点击复核用户路径，所以这里只记录现象，不计入通过或失败。

环境说明：本轮前半段 HID 级按键与点击正常；后半段屏幕顶部出现了 EnConvo「灵动岛」的 794×828 浮层窗口（layer 27，覆盖菜单栏该段）和 Cindy 的全屏覆盖窗口（layer 1001），HID 级点击与按键被拦截，剩余项目改用按 pid 投递完成。cua-driver 的 `bring_to_front({pid})` 在没有普通窗口时会被拒绝（`window_target_not_found`），要让回环置前可先打开设置窗口再 `bring_to_front` 到它、然后关闭设置窗口（Popover 按 §11.9 重开并 makeKey）。

RI-2（后台服务与登录项）：

| 项 | 结果 | 证据 |
|---|---|---|
| 退出 App 后 `loopbackctl status` 正常 | 通过 | App 没有「退出」菜单，Cmd+Q 无响应（观察，SPEC 未定义）；`kill -TERM` 退出 App 后 loopbackd 的 pid 不变，status 正常；`launch_app` 重新启动后 3 秒内图标恢复并连上服务 |
| `kill -9 loopbackd` 后被拉起 | 通过 | 20:28:28 杀掉 pid 68346，0.52 秒后 launchd 拉起 pid 72577，`launchctl print` 的 `runs = 2`，status 正常；`loopbackd.stderr.log` 为空 |
| 登录项禁用检测（§3.6、AM-001） | 通过 | `launchctl disable` + `bootout`：`launchctl print-disabled` 出现 `"dev.loopback.loopbackd" => disabled`，`bootstrap` 返回 `5: Input/output error`，`loopbackctl status` 报 `CLI_UNAVAILABLE`。开着 Popover 时 1 秒内出现横幅「回环后台服务被系统设置禁用了」+ 警告图标 + 按钮「打开登录项设置」；列表保留最后快照并整体置灰（行、「稍后处理」、「快速记录」都禁用，「固定窗口」「设置」仍可用）；图标变为警告态并隐藏数字 |
| 禁用后不反复重试（§3.6） | 通过 | `launchctl enable` + `bootstrap` 恢复服务后，横幅继续停留 6 秒以上（观察窗口），App 没有自行重连 |
| 解除禁用后的恢复 | 通过 | 收起再点开图标（触发 `applicationDidBecomeActive` 和点击回调里的 `refreshDisabledStatus()`），1.5 秒内标签恢复「回环，1 件事项需要你处理」，横幅消失，列表恢复可操作 |
| 「打开登录项设置」按钮 | 未点 | 会打开系统设置的登录项面板，留给用户触发 |
| 重新登录后自动启动 | **未做** | 任务不允许注销或重启整台 Mac |

工具与方法说明：

- Popover 是挂在菜单栏图标下的 `NSPopover`，在 AX 树里位于 `AXExtrasMenuBar → AXMenuExtra → AXPopover`，不在 `AXWindows` 下；cua-driver 0.61.2 的窗口路径解析不到它（`ax_window_unresolved`），也截不了图。本次对 Popover 的读取和操作改用 Accessibility API（AX 树遍历、`AXPress`、按 pid 投递键盘事件），菜单栏图标用桌面坐标点击，设置窗口用 cua-driver 的 `element_token`。用户未做 CuaDriver 的一次性截屏同意，所以没有截图证据，全部以 AX 树和系统数据库为准。
- SwiftUI `TextField` 不响应 `AXSetValue`（AX 值写入成功但模型不变，提交触发空标题校验）；按 pid 投递键盘事件可以正常输入。
- 菜单栏图标是开关：已打开时再按一次会收起。
- `~/.local/bin/cua-driver-start` 在本机不存在；按技能文档用 `open -n -g -a CuaDriver.app --args serve` 后台拉起 daemon。
- 系统通知权限被拒绝后的恢复步骤（给用户）：系统设置 › 通知 › 回环 › 打开「允许通知」；App 在下次被激活时重新读取权限（§12.1）。设置窗口的授权状态只在视图首次出现时读取，判断当前状态要以新启动的 App 为准。
- 通知中心里的通知是 `AXNotificationCenterBanner` 组（挂在「通知中心」进程的 `Notification Center` 窗口下），用 Accessibility API 按 id 做 `AXPress` 可以点击；经 cua-driver 的 `element_token` 点击时，App 被激活后驱动的焦点恢复会让 transient Popover 随 App 失活而收起，这是驱动的回焦行为，不是 App 缺陷。
- 这台 Mac 在联调时有远程桌面会话，usernoted 按「当镜像或共享屏幕时：关闭通知」把横幅静默（`resolutionReason: display shared`），但通知照常进入通知中心并被 App ack。要观察横幅样式，需在不共享屏幕时重做。
- `bring_to_front` 会把回环留在前台，不会自动恢复之前的应用。

### 3.2 RI-3 / RI-6：Cindy 按 Skill 完整走一轮，交付型任务自登记（2026-12-02）

环境：同一台 Mac，构建 `87c21a4`（CFBundleVersion 203，未重装）；日志 `/tmp/loopback-RI3.log`、`/tmp/loopback-RI6.log`（含 CLI 原始输出；租约值只留在 /tmp）。执行者是 Cindy 里的 Pi Worker，先实际执行 `loopbackctl skill print` 读完 Skill，再按它操作；用户侧由 Accessibility API 操作 App 充当。

接入：`loopbackctl skill print` 输出 205 行 Skill；`register --agent cindy --wait 300` 进入 pending，在设置「智能体接入 › 待批准」点「同意」（提示「已同意 cindy 接入」，路由图出现 cindy），命令以 0 退出、凭据自动保存。「快速记录」的「交给谁」在批准智能体后变为 我自己 / cindy / 待领取 三项。

RI-3：

| 步骤 | 结果 | 证据 |
|---|---|---|
| 快速记录创建交给 Cindy 的事项；`tasks next --wait` 领取 | 通过 | 先启动 `tasks next --wait 300 --resume-template cindy --session-id <会话ID>` 阻塞等待，再用快速记录选「待领取」创建「RI-3 Cindy 完整流程测试（无敏感信息）」；阻塞的 next 立即领到：`TASK=task_006`、`CURSOR=52`、`LEASE=…`、`state=in_progress round=1`；App「进行中 1」 |
| `tasks get` / `plan` / `progress` | 通过 | get 返回 origin=manual、held_by_me=true；plan 3 步；`progress --step 0` |
| `tasks ask` + 后台 `tasks wait --after`，App 回答「继续」 | 通过 | ask 后 `state=waiting_input`、`CURSOR=55`；App 详情显示「等待输入 · cindy」，「继续回答」面板（「cindy 在问：…」、快捷填充「继续」「停止」、「取消」「发送给 cindy」）；点「发送给 cindy」先弹「发送给 cindy？」确认框，再「发送」；后台 wait 返回 `reason=answered`、`answer: 继续`、`CURSOR=56`，状态回到 in_progress |
| 写成果文档并 `tasks submit --artifact`；App 详情与预览 | 通过 | 提交后 `state=awaiting_review`、`CURSOR=62`；详情显示「等待验收 · cindy」、成果说明、文件「RI-3-成果.md 489 B」、时间线；「打开成果」打开「成果预览」面板：说明、文件、「用默认应用打开」、内嵌预览区（AX 暴露出渲染后的 Markdown 文本，开头「# RI-3 成果文档（第一轮）」）、「回到 cindy 修改」「关闭」「标记完成」 |
| UI 打回，智能体收到 rejected 后重新领取并返工 | 通过 | 「打回修改」面板填「RI-3 返工意见：请在文档中补充「验证步骤」一节…」直接发回（无确认框）；后台 wait 返回 `reason=rejected`、`state=pending round=2`、`held_by_me=false`，带 `rework_feedback` 与 `previous_submission round=1`（含文件 489 bytes）；App 显示「等待外部智能体领取」「等待 cindy 返工（第 2 轮），也可以改派给其他智能体」；`tasks next --wait 60` 重新领到 `round=2`、新租约、`CURSOR=64`，`tasks get` 能读到返工意见和上一轮提交；补充文档后重新 plan / progress / submit，`CURSOR=71`；详情显示「轮次 第 2 轮」、时间线「cindy 领取返工（第 2 轮）」 |
| UI 验收 | 通过 | 「标记完成」直接执行；wait 返回 `reason=accepted`、`state=done round=2`；`tasks get` 为 done，`tasks list --scope mine` 为空；「需要你」回到 1；已闭环列表显示「RI-3 Cindy 完整流程测试（无敏感信息）」「cindy · 完成于 今天 00:06」。验收只经 UI，智能体没有任何闭环命令 |
| 「回到 Cindy」与确认框层 Esc | 通过（在 RI-6 的进行中事项上测） | 进行中事项详情有「回到 cindy」按钮；点击弹出确认框：链接 `cindy://session/<会话ID>`、复选框「以后不再询问」、「取消」「打开」。Esc 只关确认框，详情保留，焦点回到「回到 cindy」。会话 ID 用的是本 Worker 的 Cindy 会话 ID，真实可得。另外「发送给 cindy？」确认框上 Esc 也只关确认框，「继续回答」面板与已输入文字保留 |

RI-6：

| 项 | 结果 | 证据 |
|---|---|---|
| 布置交付型任务并 `tasks track` 自登记 | 通过 | `tasks track --title "写一份 RI-6 文档（自登记测试，无敏感信息）" --summary … --resume-template cindy --session-id …` 输出 `TASK=task_007`、`LEASE=…`、`state=in_progress round=1`，`untrusted_fields=title,summary`；App「进行中」出现该行（默认收起），图标计数不含进行中 |
| 出现在进行中并提交 | 通过 | 展开行显示进度条、步骤清单「写文档」「提交」、进度文字「正在写 RI-6 文档」，meta「cindy · 写文档 · 刚刚更新」；plan / progress 后 `tasks submit --artifact RI-6-文档.md` → `awaiting_review`、`CURSOR=81`；行 meta「等待验收 · cindy · cindy 自登记 · 刚刚」，文件 1002 B；UI「标记完成」→ wait `reason=accepted`、`state=done` |
| 纯问答不登记 | 通过 | 在回环之外记录一次纯问答，不调用 track；`tasks list --scope mine` 仍只有 task_007 |

未做：RI-3 的 Claude Code 轮次（RI-4，见下，本机无 CLI）；「回到 Cindy」的「打开」按钮未点（会拉起另一个 Cindy 会话，不属于本轮）；沙箱放行（本 Worker 不在沙箱里，由 RI-5 覆盖）。

方法说明：本轮 Popover 内的操作全部用 Accessibility API（`AXPress`、按 pid 投递键盘事件）完成，设置窗口的「同意」用 cua-driver `element_token`；`tasks next` / `tasks wait` 的阻塞语义靠后台进程 + 轮询输出核对。AX 打开面板 / 确认框后的第一次 HID 级 Esc 仍会出现「不生效」的现象（3.1 已记录），Esc 的核对按 pid 投递为准。

### 3.3 RI-4（Claude Code）：阻塞，未做（2026-12-02）

preflight（`/tmp/loopback-RI4-sandbox-preflight.log`）：本机没有 Claude Code CLI。`command -v claude` 不在 PATH，`claude --version` / `--help` 都是 command not found；`~/.local/bin`、Homebrew、npm 全局包、原生安装器目录、`/Applications/Claude*.app` 都不存在，home 深度 5 内没有名为 `claude` 的可执行文件或符号链接，也没有运行中的进程；Orca 和 Cindy 只带集成 JS，不内嵌 CLI。`~/.claude/` 里有近期会话状态，说明此前用过某种运行时，但当前找不到二进制；未读取 `~/.claude.json` 或任何凭据，未尝试下载或换账号。因此流程、沙箱、「回到 claude-code」都未验证；回环侧没有 `claude-code` 注册记录。是否安装由用户另行选择。

### 3.4 RI-5（Codex）：默认沙箱放行、完整流程与「回到 codex」（2026-12-02）

preflight（`/tmp/loopback-RI5-preflight.log`）：`codex` 在 `/opt/homebrew/bin/codex`，`codex-cli 0.163.0`，`codex login status` 为已登录（ChatGPT）。`codex exec` 实际支持的参数：`-s/--sandbox read-only|workspace-write|danger-full-access`、`-c/--config key=value`、`--add-dir`、`-C/--cd`、`--skip-git-repo-check`、`--json`、`-o/--output-last-message`、`--strict-config`。`codex doctor`：文件系统与网络都是 restricted，approval OnRequest；`~/.codex/config.toml` 没有设置 sandbox / approval 键。`codex exec resume` 没有 `-s` / `-C`，沙箱只能用 `-c sandbox_mode="workspace-write"` 指定，工作目录沿用会话原来的目录。

沙箱（日志 `/tmp/loopback-RI5-cli.log`）：

| 步骤 | 结果 |
|---|---|
| 默认 `-s workspace-write` 下让模型执行 `~/.local/bin/loopbackctl status` | 失败，正如 SPEC 所述：退出码 2，`error: CLI_SOCKET_DENIED`「无法连接回环服务：当前环境禁止访问本地 socket（可能处于沙箱中）」 |
| 加 `-c sandbox_workspace_write.network_access=true -c sandbox_workspace_write.writable_roots=["~/.config/loopback","/tmp/loopback-ri"]`，并带 `--strict-config` | 通过：两个键被这个版本识别（没有未知字段报错），同一命令返回「回环服务运行中 mode=normal version=0.1.0」 |

实际配置只记录键与路径：`sandbox_mode="workspace-write"`、`sandbox_workspace_write.network_access=true`（代价是外网一起放开，SPEC §8.5 已说明）、`sandbox_workspace_write.writable_roots=["<home>/.config/loopback","/tmp/loopback-ri"]`；没有用 `--add-dir`、`danger-full-access` 或任何 bypass 参数，approval 策略未改。凭据目录 `~/.config/loopback/` 由 register 在沙箱内成功创建并写入。

流程（真实 `codex exec`，提示中嵌入 `loopbackctl skill print` 原文，明确禁止 `items.accept`；UI 日志 `/tmp/loopback-RI5-ui.log`）：

| 步骤 | 结果 | 证据 |
|---|---|---|
| 取真实会话 ID | 通过 | 先用一次最小 `codex exec --json` 得到 `thread.started.thread_id`，之后用 `codex exec resume <thread_id>` 在同一会话里执行任务 |
| 注册 `codex` 并在 UI 同意 | 通过 | `register --agent codex --wait 300` 进入 pending，设置「待批准」点「同意」（提示「已同意 codex 接入」），命令以 0 退出 |
| UI 创建明确指派给 codex 的事项 | 通过 | 快速记录的「交给谁」现在是 我自己 / cindy / codex / 待领取；选 codex 创建「RI-5 Codex 完整流程（无敏感信息）」，行显示「等待 codex 领取 · 手动记录」 |
| 领取 / get / plan / progress / ask | 通过 | `tasks next --wait 300 --resume-template codex --session-id <thread_id> --cwd /tmp/loopback-ri` 领到 `TASK=task_009`、`CURSOR=88`、round=1；plan 3 步；`progress --step 0`；ask 后 `waiting_input`、`CURSOR=91` |
| UI 回答「继续」 | 通过 | 详情「继续回答」面板输入「继续」→「发送给 codex？」确认框 →「发送」；codex 的 wait 返回 `reason=answered`、`answer: 继续`、`CURSOR=92` |
| 提交成果 | 通过 | codex 在沙箱内写出 `/tmp/loopback-ri/RI-5-成果.md`（记录了它实际生效的配置键和路径），`submit --artifact` → `awaiting_review`、`CURSOR=99` |
| UI 第一轮打回，codex 返工 | 通过 | 「打回修改」填「RI-5 返工意见：请在成果文档末尾补充「验证步骤」一节…」；codex 的 wait 返回 `reason=rejected`、`state=pending round=2`，它读到 `rework_feedback`，用 `tasks next --wait 60` 重新领到 round=2、新租约，补充「验证步骤」后重新提交（`CURSOR=101`） |
| UI 第二轮验收 | 通过 | 「标记完成」→ codex 的 wait 返回 `reason=accepted`、`state=done round=2`，最终回复「RI-5 完成」并退出；`tasks list --scope mine`（codex）为空；已闭环列表「codex · 完成于 今天 00:26」 |
| 「回到 codex」 | 通过 | 详情有「回到 codex」按钮；确认框显示目录 `/tmp/loopback-ri`、命令 `cd -- '/tmp/loopback-ri' && exec codex resume '<thread_id>'`、「以后不再询问」、「取消」「打开」。点「打开」后 Terminal 新开窗口运行 `loopback-resume-<UUID>.command`，进程参数为 `codex resume <thread_id>`，窗口标题含该命令；只核对了进程与标题，未读取会话内容。Popover 随 App 失活自动收起 |

未做：RI-4（见 3.3）。

### 3.5 P21 飞书阶段：真实凭据接入、测试连接与权限核对（2026-12-02）

环境：同一台 Mac，macOS 27.0.1；App 仍是 `87c21a4` 构建（CFBundleVersion 203，12-01 23:54 安装，未重装），loopbackd 0.1.0 自 12-01 23:54 运行。证据：`<data_dir>/loopback.db` 的 `sources`、`event_log` 表（只读查询）、`<data_dir>/logs/loopbackd.log`、设置窗口的 AX 树转储 `/tmp/loopback-p21/settings-after-save-ax.txt`。本轮没有截图：cua-driver 0.61.2 的直接截屏还没做一次性同意（`px_capture_unavailable`），全部以 AX 树和数据库为准。

| 项 | 结果 | 证据 |
|---|---|---|
| 填入 App Secret 并「保存凭据」 | 通过 | 掩码框通过 0600 临时文件 + System Events `keystroke` 输入（方法见下），点「保存凭据」后 `event_log` 记「飞书密钥已保存到受限的本机文件」（03:27:28.793Z）；`sources.src_feishu` 的 config 变为 `app_id=cli_aa7bfef86bbb9bfe`、`secret_set=true`、`bot_name=陈适的Workbuddy专用`；掩码框清空，占位文字变为「已保存，留空表示不修改」，说明文字变为「Secret 只由回环服务读取，这里从不显示。」；结果文字「凭据已保存，正在连接飞书」 |
| 来源状态 | 通过 | 保存后 0.7 秒内 `status=ok`、`status_message=飞书连接器已恢复，已补齐 0 条消息`（03:27:29.476Z），卡片徽标「已连接」；到 11:33 记录时没有再变。已知群为 0，补齐 0 条符合 §9.4.3 |
| 机器人能力 | 通过 | 状态 ok 的前提是取到 tenant token 并读到机器人信息（`feishuBot`），卡片显示「机器人名 陈适的Workbuddy专用」。应用未开机器人能力时这里会显示「应用未启用机器人能力」，没有出现 |
| 长连接 | 通过 | `ok` 只在长连接 `onReady` 之后写入；同一秒 `loopbackd.log` 多出一条 `{"msg":"SDK 日志","sdk":"feishu"}`。§15 的脱敏适配器只保留子系统名，从日志看不出连接细节 |
| 「测试连接」 | 通过 | 结果「连接正常 · 延迟 265 ms」，点击后 0.3 秒内出现并保持 |
| `im.message.receive_v1` 订阅 | 间接确认 | larkbridge 用 `lark-cli event consume im.message.receive_v1 --as bot` 消费同一个 App，`lark-cli event status` 显示它的事件总线（pid 3408，运行 93 小时）有 1 个活跃消费者。订阅配置在开放平台控制台，CLI 读不到 |
| `im.message.reaction.created_v1` 订阅 | **未验证** | `lark-cli event schema` 列出它需要 `im:message:readonly`、`im:message.reactions:read` 两个权限和控制台事件；控制台配置 CLI 读不到，本轮也没做表情回应测试 |
| 回环与 larkbridge 并存接收 | **未做** | 原因见下面「并存接收」 |

并存接收（未做，需要用户决定）：

- 本机的 larkbridge（LaunchAgent `com.chenshi.feishu-forward`，pid 2067）通过 `lark-cli event consume im.message.receive_v1 --as bot` 与同一个 App `cli_aa7bfef86bbb9bfe` 建立长连接，回环自己再建一条。按飞书长连接模式的文档，同一 App 的多条连接之间按事件负载均衡，每条事件只推给其中一条，这样两边都只能收到一部分事件。这是否真的发生，本轮没有验证。
- 验证需要一条发到机器人的消息，但现有条件下发不出去。larkbridge 的规则对私聊不要求 @（`larkbridge/consumer.py` 的 `matches`：`chat_type != "group"` 时忽略 `require_mention`），而且 `allow_all_senders=true`、目标「工作整理」已启用，所以用用户身份私聊机器人一条测试消息会触发它的 Pi 分流和下游 webhook；工作群按任务要求不能发；专用测试群不存在。因此本轮没有发送任何消息，回环的 `last_event_at` 仍为空，`items` 里没有飞书事项。
- larkbridge 自己的状态：`/api/state` 显示 `consumer_running=true`、`connection_state=starting`、`last_received_at=null`，`lark-cli event status` 的 RECEIVED 为 0。它从 11-28 13:50 启动以来没有收到过实时事件（数据库 17,697 条消息全部来自定时同步，最新一条 11-26）；定时同步正常（11:29 同步 4 个群，没有新消息）。所以「larkbridge 收不到」在回环接入之前就无从证实，不是回环造成的。
- 要继续，需要用户做其中一项：建一个只含机器人和自己的测试群（群里不带 @ 的消息不会触发 larkbridge 的规则，适合验证两边各收到什么）；或者明确同意用私聊发一条测试消息并接受 larkbridge 会分流它；或者由用户自己私聊机器人。表情回应事件要在群里给某条消息加收藏表情（默认 🔥）才能验证。

缺陷与观察：

- **D-P21-1：loopbackd 在 macOS 27.0.1 上写不进登录钥匙串，一直走 0600 文件退路。** `platform/secrets.go` 用 `security login-keychain -d user` 取登录钥匙串路径，本机这条命令对 `-d user|common|dynamic|system` 一律退出码 1 且无输出（`security login-keychain` 不带参数、`security default-keychain -d user` 都正常返回 `login.keychain-db`）。结果每次保存都记「飞书密钥已保存到受限的本机文件」，密钥实际在 `<data_dir>/secrets/feishu.json`（0600，目录 0700，键 `app_secret`）。退路本身符合 §9.4.1，但 §3.6 和 AM-001 说的「存进登录钥匙串」没有发生。RI-0 的探针没有覆盖这条命令。建议 `p16LoginKeychain` 失败时改用 `security login-keychain`（无参数）或 `security default-keychain -d user`。**AM-037 已修，见 3.6。**
- **D-P21-2：卡片「所属企业」一直显示「—」。** 界面读 `source.config["tenant_name"]`，服务端没有任何地方写这个键；§11.9 要求卡片显示所属企业。**AM-037 已修，见 3.6；用户确认机器人已开通权限，但当前线上版本的生效 scope 集合仍不包含该项，存在平台状态矛盾，不再要求用户重复开通。**
- 观察：旧 P21 Worker 用 AX 值写入填的 App ID 只改了文本框的显示，SwiftUI 的 `feishuAppIDDraft` 仍为空，第一次点「保存凭据」报「请填写 App ID」。重新聚焦该框（System Events 写 `AXFocused`）后用真实按键 ⌘A 再键入 App ID 才生效。这和 3.1 记录的「SwiftUI `TextField` 不响应 `AXSetValue`」是同一件事。
- 观察：cua-driver 对 SwiftUI `TextField` 的 `click` 返回 -25206，不能用它聚焦文本框；它的 `query` 也不匹配静态文本（例如「请填写 App ID」这类错误文字），读卡片文字要用 System Events 遍历 `entire contents`。
- 观察：System Events 对菜单栏附属 App 的 `frontmost` 恒为 false（它一直报前台是 ego lite），`lsappinfo front` 和 `NSWorkspace.frontmostApplication` 才正确指出回环在前台。
- 观察：文本框获得焦点时，macOS 会在旁边弹出显示键盘布局（ABC）和 Caps Lock 状态的小窗（约 84×77，layer 3），不影响输入。

方法说明（秘密的处理）：密钥先由 `install -m 600 /dev/null` 建立 0600 文件再写入（写入后复核仍是 0600、32 字节、纯字母数字）；临时 AppleScript 本身不含秘密，只用 `tr` 从文件读值，核对 `lsappinfo front` 是回环、聚焦元素是 `AXSecureTextField` 后才 `keystroke`，返回值只有字符数；输入完成立即删除文件和脚本。保存成功前后都没有读取掩码框明文：保存前只用 `query` 读「保存凭据」按钮那一行，保存后掩码框已清空才读整棵树。Caps Lock 和输入法在输入前查过：`CGEventSourceFlagsState` 没有 alphaShift，输入源是 ABC。

### 3.6 AM-037：D-P21-1 与 D-P21-2 的修复（2026-12-02）

改动（冻结接口与协议不变，只改实现和 `SourceView.config` 的键）：

- D-P21-1：`platform/secrets.go` 的 `p16LoginKeychain` 改为依次尝试 `security login-keychain -d user`、`security login-keychain`、`security default-keychain -d user`，取第一条成功且为单个合法绝对路径、不含控制字符的输出；三条共用一次 15 秒预算。密钥仍以 `-X` 十六进制经 `security -i` 的标准输入传入，argv 不含秘密。新增 `platform/secrets_test.go`（假 runner）：首选失败后第二条成功（macOS 27 的真实行为）、只有第三条成功、三类非法输出（相对路径、多行、控制字符、乱码）全部拒绝、第一条非法第二条合法、密钥只出现在 `-i` 标准输入、钥匙串可用时不写文件退路、定位全部失败时写 0700/0600 文件退路且之后钥匙串恢复时删掉文件里的值。
- 真实只读实测（`LOOPBACK_SECURITY_REAL=1 go test -count=1 -v -run TestP16LoginKeychainRealReadOnly ./internal/platform`，默认跳过；只执行三条定位命令，不写钥匙串）：`login-keychain -d user` → `platform: secret unavailable`；`login-keychain` → `"/Users/d-robotics/Library/Keychains/login.keychain-db"`；`default-keychain -d user` → 同一路径；`p16LoginKeychain` 取到该路径。
- D-P21-2：`sources/feishu/http.go` 新增 `feishuTenant`（`GET /open-apis/tenant/v2/tenant/query` → `tenant.name`）；`lifecycle.go` 在拨长连接前查询企业名，并在连接就绪（`onReady`）后把名称写进 `src_feishu` 的 `config.tenant_name`，读不到时保留旧名并把 `tenant_name_status` 记为 `permission_missing`（飞书 99991672 或 HTTP 403）或 `unavailable`，来源状态和提醒不受影响；首次变为缺权限时记一条活动记录『飞书企业名称未显示：应用缺少「获取企业基本信息」权限，或新增权限的版本尚未发布（tenant:tenant:readonly）』，之后不重复；换 App ID 时清掉企业名。「测试连接」不变。新增 `TestAM037TenantName`（假 HTTP）：缺权限 → ok、无提醒、记一次；重连不重复；其他失败只记状态；成功写名并清状态；再次缺权限保留旧名并再记一次；换 App ID 清掉名称与状态。`e2e/i2_feishu_fake_test.go` 的假飞书补上这个接口，否则 `TestE2E09Plaintext` 会把新请求记为不合规。
- 真实接口只读探测：用户确认机器人已开通该权限，但 `lark-cli api GET /open-apis/tenant/v2/tenant/query --as bot` 仍返回 99991672、`missing_scopes: ["tenant:tenant:readonly"]`。独立评审进一步核对：当前线上版本为 1.0.0，没有在审版本，线上版本与 scope 列表里均未出现 `tenant:`。接口、身份、BaseURL 与 scope 名都正确；最可能是新增权限尚未随版本发布生效，但无法从本机进一步区分。卡片暂保持「—」，不再要求用户重复开通，也不影响核心收发。

验证（2026-12-02，worktree `amazing-jang`）：`LOOPBACK_CHECK_LOG=/tmp/loopback-check-AM037.log scripts/check.sh` 通过（gofmt、vet、`go test -race ./...` 含 e2e、layering、swift build、swift test 107 个测试，末行 `check: all passed`）；`cd server && go test -race -count=3 ./internal/platform ./internal/sources/feishu` 通过（`/tmp/loopback-AM037-race.log`）。

注意：以上是源码层面的修复。本机实际升级与随之发现的新缺陷见 3.7。

### 3.7 AM-037 升级与 D-P21-3（2026-12-02）

升级（worktree `amazing-jang`，HEAD `814aeaa`）：`scripts/install-dev.sh` 通过（日志 `/tmp/loopback-RI-feishu-AM037-install.log`）：Go 二进制与 Swift release 构建、ad-hoc 签名、安装到 `~/Applications`（CFBundleVersion 203 → 215）、`lsregister`、bootout 旧服务、启动 App；App 重新安装了 `<data_dir>/bin` 的 loopbackd/loopbackctl（12:13），bootstrap 后新 loopbackd 运行，`loopbackctl status` 正常。文件退路里的密钥仍可用（`Get` 先读文件），所以凭据没有丢；钥匙串条目要等在设置里重新保存一次才会写入，这一步因为屏幕锁定还没有做（见下）。

升级后来源回不到 ok（**D-P21-3**）：loopbackd 04:13:33Z 起每次拨号都是「SDK connected → 0.27 秒后 disconnected」，状态 `disconnected` 按 1/2/4/8 秒退避，两分钟后变为「飞书连接已断开超过 2 分钟，正在重连」；`loopbackd.log` 只有 info 级 SDK 日志，没有 warn/error，也没有 `auth_failed`。排查：

- 用同版本 SDK（oapi-sdk-go v3.14.0）、同一密钥（从退路文件读、不打印）写了一个临时探针（不入库），长连接一秒内就绪并保持了 25 秒。凭据、网络、飞书侧都正常，lark-cli 总线也在线。
- 根因：12:00 那条用户消息让 `feishu_chats` 有了第一个已知群（oc_b554…，水位 12:00:31.056），此后每次连接就绪的补齐都要调历史接口 `GET /open-apis/im/v1/messages?container_id_type=chat&container_id=…`。应用身份实测（`lark-cli api GET ... --as bot`）返回 `code=230027`「access denied for this bot operation」：应用没有「获取群组中所有消息」权限。`feishuChatDenied` 只认 230002/230073/231203，230027 被当成普通错误，`feishuBackfill` 返回 err，`onReady` 调 `cancel()` 取消连接，于是永远到不了 ok。03:27 能 ok 是因为那时已知群为 0、补齐不发请求；旧构建只要重连一次也会同样卡死，所以不是 AM-037 引入的。
- 修复（AM-038，只改 `sources/feishu/backfill.go`）：`feishuChatDenied` 纳入 230027，走现有的「该群历史暂时不可读」路径：记 gap（等于当前水位）与活动记录「飞书有群聊历史暂时无法读取」，水位不动、不算已完整补齐，连接继续进入 ok。其他错误码仍按补齐失败处理。不需要新权限，不改协议。
- 回归：`TestAM038HistoryDeniedKeepsConnection`（230027 → ok、只补齐一次、gap 在水位处、活动记录一条；未知码 500000 → 仍取消连接、退避重连、不会 ok）；e2e `TestE2E10FeishuHistoryDeniedKeepsConnection`（真实 loopbackd 对本地假飞书：已知群 + 230027 → 重新配置触发重连后回到 ok，3 秒内不再新建连接、不再补齐，活动记录恰好一条；假飞书新增 `denyHistory` 开关）。变异验证：去掉 230027 后两组测试都复现真机现象（单元：want ok, got disconnected；e2e：等待「历史被拒后重新进入 ok」超时）。
- 验证（2026-12-02）：`LOOPBACK_CHECK_LOG=/tmp/loopback-check-AM038.log scripts/check.sh` 通过（含 `go test -race ./...` 与 swift test，末行 `check: all passed`）；`cd server && go test -race -count=3 ./internal/sources/feishu > /tmp/loopback-AM038-race.log` 通过；`cd server && go test -race -count=3 ./e2e/ > /tmp/loopback-AM038-e2e.log` 通过。

现场状态（记录时）：本机运行的是含 AM-037、不含 AM-038 的构建 215，loopbackd pid 73948，来源仍 `disconnected`；重新保存凭据（钥匙串迁移）与「测试连接」要等屏幕解锁后在设置里操作。larkbridge 未动，没有发送任何消息。

**AM-038 独立对抗式评审（2026-12-02，worktree `amazing-jang`）**：对照 SPEC §9.4.3、§16 F10/F11、X-01/X-02 逐项核对，修复本身成立，补了三类缺口：

- 错误码边界。查飞书官方「获取会话历史消息」文档的错误码表：230027 = Lack of necessary permissions「无权进行本次操作」（HTTP 400），只表示这次操作缺权限；230001 是参数错误、230006 未启用机器人、99991400 限流、10003/10014/9999166x 是 token 类。`feishuChatDenied` 只多认 230027，`feishuTokenDenied` 仍把 token 类错误码与 HTTP 401 排除在外，网络错误与无效响应不是 `feishuAPIError`，都进不了「暂时不可读」分支。新增 `TestAM038ChatDeniedClassification` 把这条边界表驱动固定下来（含 HTTP 400/200/401 三种承载方式与包装错误）。
- 恢复后仍能补。原回归只验证「被拒 → ok」和「未知码 → 仍失败」，没有验证 gap 在权限恢复后真的被补上。新增 `TestAM038DeniedThenGrantedBackfillsFromGap`：被拒记 gap → 期间来一条实时消息把水位推前 → 权限恢复并重连 → 从 gap 拉到漏掉的两条并建事项，水位处的消息再次出现时靠 ref_key 去重（不重复建事项、不重复计数、水位不倒退），gap 清掉，活动记录仍只有被拒那一条，提示不再是「已补齐 0 条」。
- e2e 逼真度与水位断言。假飞书的 230027 改为按官方文档回 HTTP 400；`TestE2E10FeishuHistoryDeniedKeepsConnection` 新增用 sqlite 核对 `feishu.history_gap.<chat>` 等于 `feishu_chats.watermark_time`、水位消息仍是那条实时消息。整条用例经真实 loopbackd（`LOOPBACK_FEISHU_BASE_URL` 指向假飞书）与一次由 `feishu.configure` 触发的真实重连，`denyHistory` 是 `atomic.Bool`，`-race -count=3` 无告警。评审复现了变异验证：去掉 230027 后单元测试报 `want ok, got disconnected`，e2e 等待「历史被拒后重新进入 ok」超时。

评审看到但没有改的两点（属既有行为，记为后续候选，不在 AM-038 范围）：一是从 gap 起补齐时，提示里的「已补齐 N 条」是这次交给规则引擎的历史条数，水位处的消息和断线期间已由实时通道处理过的消息也会再次取回并计入，所以 N 会偏大（去重和计数本身是对的，只有提示数字偏大；要精确需要让 `feishuInbound` 回报「这条是不是新的」）；二是每次重连补齐被拒都会再记一条同名活动记录，条数随真实重连次数增长（长连接不再被取消，所以不会刷屏；活动记录文案也不带群名，多个群被拒时分辨不出是哪个群）。另外被拒时状态文案是「飞书连接器已恢复，已补齐 0 条消息」，没有提到有群历史暂时读不到，用户要看活动记录才知道；SPEC 写的是「只记 gap 和一条活动记录」，若要改文案需要走变更。

### 3.8 飞书完整真机 RI（2026-12-02，AM-038 构建之后）

环境：构建 219（HEAD `cb46b62`），App pid 95947，loopbackd pid 95960（12:56:54 启动）；测试群「君兑隅」（只有用户本人和机器人「陈适的Workbuddy专用」）；按用户授权从 12:58 起暂停 larkbridge（`launchctl bootout gui/501/com.chenshi.feishu-forward` 12:58:10，`lark-cli event stop` 12:58:22，总线 pid 3408 已停，没有改 plist/配置/数据库；暂停前基线：serve pid 2067、消费者 pid 3367/3368、messages 17704、realtime 0），所以本段测试期间只有回环一条飞书长连接。本机 `caffeinate -dims` 由本任务持有。正文、配对码、Secret 均不入库；本节只记消息 ID、时间和状态。

| 项 | 结果 | 证据 |
|---|---|---|
| 安装 AM-038 后来源回 ok | 通过 | 12:56:55 ok，启动后只有一条 SDK 日志（单次连接）；活动记录恰好一条「飞书有群聊历史暂时无法读取」(12:56:55)，另一条「飞书企业名称未显示…」（AM-037 的预期记录）；gap 等于水位；测试连接 12:57:42 → 连接正常 · 延迟 371 ms |
| 配对（RI-7） | 通过 | 第一个码 12:58:37 生成、13:08:37 过期未用（期间没有私聊到达）；码显示期间界面不提供「重新显示」，只能等过期后再生成。第二个码 13:09:41 生成（有效到 13:19:41），用户 13:15 私聊机器人发出，13:15:53 绑定：`owner_open_id`=用户本人，`pairing_active=false`，`pairing_event_ids` 记下那条私聊，活动记录「已绑定飞书账号：…」，卡片「绑定账号」行显示、配对码行消失。观察：`owner_label` 是 open_id（contact 接口无权限时的回退，见 §2）；实现不发「已绑定」私聊回复 |
| 普通群消息 index-only | 通过 | 12:00:31 与 13:18:51 两条无关键词消息：只推进水位与计数（msg_count=2），不建事项 |
| @机器人 ≠ @我 | 符合规格 | 13:18:51 那条 @ 的是机器人，按 §9.5「@我」指被 @ 的是 owner（D-37），不触发，走 index-only。是我给用户的动作写错了，不是回环问题 |
| 🔥 收藏建事项 | 通过 | 13:24:51 用户给自己 13:20:54 的消息加 🔥：`im.message.reaction.created_v1` 已订阅并送达，原消息读取成功，建 task_010（pending，trust=owner，content_trust=third_party，channel「飞书 · 君兑隅」，ref=原消息），时间线 item.created/item.queued；反应不推进水位 |
| 私聊转发 | 通过 | 13:42:18 用户私聊机器人一条带 RI 的消息：建 task_011（pending，trust=owner，channel「飞书 · ou_…」即发送者 open_id） |
| 关键词建事项 | **未通过（事件丢失）** | 13:20:54 与 13:44:00 两条含「紧急」的群消息在群里可见，回环都没收到（last_event_at 与水位不变）。规则本身由单元与 e2e 覆盖 |
| @我（@自己） | **未验证（事件丢失）** | 13:20:38、13:51:34，以及等待 30 分钟后的最后一次重试 14:42:53（@本人 + 紧急 + RI），三条 @用户本人的消息都没到达回环。按约定不再重发 |
| 回复来源 | 通过 | 「回复来源」只在 todo/waiting_input/awaiting_review 提供（§11.4），pending 事项先点「我自己处理」（task_010 → todo，时间线「你决定自己处理」）。13:38:34 发送：Outbound `app-be6e99c7…` state=sent，provider `om_x100b7fcea37ef0a8cfe6973183eb055`，时间线 item.reply_sent，提示「已回复到飞书」；飞书侧 post 落在原话题里（thread `omt_186a227f450f5bb0`，root/parent=原消息，符合 §9.7「群消息在原话题里回复」），mentions=0，没有触发 @所有人；正文含字面 `<at user_id=…all…>`，只产生一条消息 |
| RI-12 无路由不领取 | **未完成** | 需要一个 third_party 事项，而关键词与 @我 的消息（共 5 条）全部丢失。规则本身由单元与 e2e 覆盖（core/eligibility「等待你指派」、tasks.wait 无路由不领取） |
| RI-9 错误 Secret → 异常 → 恢复 | 通过 | 13:54:36 保存无效测试值：来源 2 秒内 auth_failed「App ID 或 App Secret 不正确」，徽标「需重新授权」，出现「重新授权」按钮，提醒事项 seq 12 alert_open（SOURCE_AUTH，alert.raised），测试连接 → 「App ID 或 App Secret 不正确」，钥匙串条目被覆盖。13:56:00 用正确 Secret 重新保存（0600 临时文件 + 不含秘密的 AppleScript，用后即删）：来源 ok「飞书连接器已恢复，已补齐 0 条消息」(13:56:02)，seq 12 自动 resolved（alert.resolved），钥匙串更新、退路目录仍为空，测试连接 → 连接正常 · 延迟 317 ms，徽标「已连接」 |
| 断网 5 分钟、休眠 30 分钟、机器人消息与另一 Claude 会话并发 | **未做** | 按 Lead 安排另行调度 |

事件丢失（本段最重要的发现）：larkbridge 与 lark-cli 总线 12:58 停掉、回环 13:22:50 重连之后，群消息 `im.message.receive_v1` 共 6 条，只有 12:00:31（停之前）和 13:18:51 送达，13:20:38、13:20:54、13:44:00、13:51:34 四条在群里可见却没到回环；同期 p2p 2/2、表情回应 1/1 送达。回环来源全程 ok、`loopbackd.log` 无断线行、本机没有任何 lark-cli/larkbridge 进程，所以不是规则过滤（过滤发生在收到之后，会写 last_event_at），事件在飞书→回环之间丢了。从本机无法区分「飞书仍把部分事件路由到已停连接的残留会话」与「回环这条 WS 在 Clash 代理后偶发半开」；前者更可能（表情回应与私聊能送达，不像整条失效）。处理：按用户选择保持 larkbridge 暂停并等待 30 分钟（期间配合了 RI-4，见下），14:42:53 让用户再发一次 @本人 + 紧急 + RI 的消息，仍没到达（等到 14:45）。最终群消息事件 7 条丢 5 条，RI-12 记为未完成；这个问题要在飞书侧弄清同一 App 多条长连接的分发与残留会话的清理，或改用单一连接/专用测试 App 后再补测。

UI 操作上的事实（供下次参考）：Popover 用 AXPress 打开后不是 key 窗口，要经「打开设置窗口 → bring_to_front → 关闭设置」重开后文本框才能获得焦点（同 3.1）；App 当时没有主菜单，Cmd+A/Cmd+V 不起作用（`8ae4e5d` 已修复：装上标准「编辑」菜单，真机 A/B 验证 ⌘V/⌘A/⌘C/⌘X 对 App ID 与 App Secret 输入框生效，见 3.9）；Popover 按钮没有 AX 标签，只能按位置识别；System Events 对回环的 `frontmost` 不可靠，用 `lsappinfo front`；回复面板的 TextEditor 开着智能引号，直引号会被换成弯引号（**D-P21-4**，建议 App 关闭该替换；本轮只记录）。本轮有一次失误：13:33 左右把一个字符「R」键入到了当时前台的 Cindy 窗口，没有发出。

RI-4（Claude Code，地瓜自定义 Key 的另一 Worker 执行，本 Worker 只做 UI 配合；日志 `/tmp/loopback-RI4-ui-custom-key.log`）：14:13:43 在设置「智能体接入 › 待批准」对 claude-code 点「同意」；原计划新建一个 RI-4 事项，快速记录的「交给谁」按钮没有 AX 标签，按位置选成了 codex（task_014），随后在详情「指派给…」改为 claude-code；按 Lead 指示该事项保持 pending，claude-code 实际领到的是 task_011（私聊转发那条），后续都在它上面做：14:25:09「继续回答」面板快捷填充「继续」→「发送给 claude-code」→确认「发送」；14:26:23 第一轮提交 → 14:27:13「打回修改」填无敏感意见直接发回；14:28:31 第二轮提交 → 14:30:17「标记完成」（done，round 2）。「回到 claude-code」确认框显示目录 `/tmp/loopback-ri`、命令 `cd -- '/tmp/loopback-ri' && exec claude --resume '<会话ID>'`，点「打开」后 Terminal 新窗口运行 `claude --resume`（打开 Terminal 会让 App 失活、Popover 收起，重开后回到同一详情）。task_014 最终在 UI 点「不需要处理」（dismissed）。UI 观察：快速记录与「指派给…」的选项按钮都没有 AX 标签（accessibilityLabel 没有进 AX 树），只能按 sortedClients 顺序与位置判断。

收尾（14:45–14:49）：`launchctl bootstrap gui/501 ~/Library/LaunchAgents/com.chenshi.feishu-forward.plist` 恢复 larkbridge（exit 0，serve pid 50037）。前 4 次拉起消费者都在 2 秒内以退出码 2 结束（larkbridge 把消费者 stderr 丢掉了，看不到原因；当时没有事件总线），交互式跑一次 `lark-cli event consume im.message.receive_v1 --as bot` 把总线拉起来（pid 50529）后，larkbridge 的消费者在 14:45:59 附着成功；期间我误用 `pkill` 杀掉过一次健康的消费者（last_consumer_exit=-15），10 秒后它自动重连。最终核对：`launchctl print` state=running；进程 serve 50037、消费者 51053/51056、总线 50529；`/api/state` consumer_running=true、connection_state=starting（与暂停前 94 小时的状态一致，它只在收到第一条事件时才变 online）；`lark-cli event status` Bus running、Active consumers 1。没有改 plist/配置/数据库。caffeinate 已停止。测试事项全部经 UI 闭环：task_010「标记完成」（14:48:27）、task_011「标记完成」（14:30:17）、task_014「不需要处理」（14:49:19）；RI-9 的提醒事项 seq 12 已随恢复自动 resolved。

### 3.9 设置窗口剪切板快捷键修复与独立评审（2026-12-02）

现象：设置「连接 › 飞书 › 凭据」的 App ID / App Secret 输入框 ⌘V、⌘A 无效；右键「粘贴」可用；「复制 Skill」正常（用户说的「复制不上去」是粘贴那一步）。基线 `36aa0d8`，即 §3.8 那轮的构建。

根因：App 是 `LSUIElement` 菜单栏应用，没有 nib，也没有任何地方设置 `NSApp.mainMenu`（Accessibility 读 `AXMenuBar` 返回 -25212，生产实例 PID 95947 同样如此）。AppKit 里 ⌘Z/⌘X/⌘C/⌘V/⌘A 不是输入框自己处理的：`NSApplication.sendEvent` 先把带 ⌘ 的按键交给主菜单做键等价匹配，命中的菜单项再把 `undo:`/`cut:`/`copy:`/`paste:`/`selectAll:` 沿响应链发给 key 窗口的 first responder（输入框的 field editor）。没有主菜单就没有任何东西认领这些键。右键菜单由控件自己提供、不经主菜单，所以能用。SecureField 不是原因：`NSSecureTextField` 的 field editor 是 `NSSecureTextView`，与 `NSTextView` 一样响应 `paste:`，差别只在掩码显示。

修复（`8ae4e5d`，worktree `steady-euclid`；只改 App 外壳，不改协议、飞书逻辑、Info.plist、SecureField、视觉）：

- 新增 `Shell/AppMainMenu.swift`：`standard()` 返回应用菜单（只有标题 = `CFBundleName`「回环」，子菜单为空；不加「退出」，USAGE §4.3 写明 App 没有单独的退出菜单）+「编辑」：撤销 ⌘Z / 重做 ⇧⌘Z ‖ 剪切 ⌘X / 拷贝 ⌘C / 粘贴 ⌘V / 全选 ⌘A。菜单项 `target` 留 nil（动作沿响应链发给当前 first responder），`autoenablesItems` 保持默认 true（没有能接收命令的 first responder 时自动灰掉）。第一项必须是应用菜单，否则「编辑」会被 AppKit 当成应用菜单渲染成粗体。
- `LoopbackShellApplication.swift`：`applicationDidFinishLaunching` 在单实例检查之后、创建外壳之前设置 `NSApp.mainMenu = AppMainMenu.standard()`。
- 回归测试 `AppMainMenuTests.swift`（4 个）：菜单结构；键等价匹配；两种输入框的响应链都响应六个动作；Secret 框聚焦时「拷贝」「剪切」被禁用（独立评审补的，见下）。

真机 A/B（实现者 worker 执行，日志 `/tmp/loopback-clipboard-evidence.log`；全部用伪造值 `cli_fake_appid_*` / `fake_secret_*`，未点「保存凭据」，未读真实配置，未发消息；基线包与修复包都由 `scripts/build-app.sh --no-install` 的产物改 bundle id 后 ad-hoc 重签，独立数据目录与独立 loopbackd，未触碰正在运行的实例；cua-driver 热键发真实 ⌘ 键，读回用 AX 值 + `pbpaste`，不是测函数调用）：

| 项 | 基线包 | 修复包 |
|---|---|---|
| AXMenuBar | -25212（无主菜单） | Apple / 回环 / 编辑 |
| App ID ⌘V | 空操作（普通字符键入正常，排除按键没送到 App） | 粘贴 24 字符 |
| App ID ⌘A | 空操作（`ab` ⌘A delete 只删末位） | 全选后键入 `zz` 替换全部 |
| App ID ⌘C / ⌘X | — | `pbpaste` 读回 `zz`；⌘X 后字段清空且 `pbpaste` 为 `zz` |
| App Secret ⌘V | 空操作 | valueLen 24；⌘A ⌘V 替换为 29 |
| 右键「粘贴」 | 可用 | 仍可用（未被破坏） |
| 菜单栏 编辑›粘贴 | `menu_path_unavailable` | 追加粘贴 |
| 「复制 Skill」 | `pbpaste` 13610 字节 SKILL.md | 同样 13610 字节 |

独立评审（本节，worktree `steady-euclid`，对照 `8ae4e5d` + 合并主线后的 `fba3b2b`）逐项核对：

- 响应链与自动启用：`target == nil` 的菜单项经 `NSApp.sendAction(_:to:nil,from:)` 从 key 窗口的 first responder 开始找响应者；自动启用对每项调用链上第一个响应该动作的对象的 `validateMenuItem(_:)`。独立探针（不入库）确认 `NSTextView`/`NSSecureTextView` 都响应 `cut:/copy:/paste:/selectAll:`；`undo:/redo:` 不是 `NSTextView` 的方法，链上到 `NSWindow` 才响应（`NSWindow.undoManager` 非空），所以六个项在有输入框聚焦时都可用。
- SecureField 安全性（§11.9「只写不读」）：`NSSecureTextView.validateMenuItem` 对 `copy:`/`cut:` 返回 false（普通 `NSTextView` 为 true），所以 Secret 框聚焦时「拷贝 ⌘C」「剪切 ⌘X」自动灰掉，与右键菜单一致。即使绕过校验直接调 `copy:`/`cut:`，`NSSecureTextView` 也不往剪贴板写任何内容（`cut:` 只删除）。修复没有触碰这一层，新增 `secureFieldDisablesCopyAndCut` 把它固定下来（直接拿真实菜单项问 field editor；测试进程里菜单的自动启用找不到 key 窗口，不能从菜单层测）。
- 影响面：App 里没有其他 `keyboardShortcut` 占用 ⌘Z/X/C/V/A（只有面板的 ⌘↩），外壳的本地事件监听只处理 Esc，其余 ⌘ 键原样放行。可见变化只有：App 处于前台（设置窗口或 Popover 有焦点）时菜单栏多了「回环」（点开为空）与「编辑」两项；`.accessory` 策略下不在前台时不显示。
- 测试的实际含义：测试进程拿不到 key 窗口，`NSMenu.performKeyEquivalent(with:)` 对匹配到的键等价返回 true，即使该项因找不到 target 被自动禁用（探针实测：六项先后被禁用后，⌘C/⇧⌘Z 仍返回 true）。所以「键等价」测试只证明菜单认领了这些键，动作是否真的到达输入框由上面的真机 A/B 证明。安装那一行（`NSApp.mainMenu = …`）本身没有单元测试覆盖，只有真机 AXMenuBar 证据。
- 未真机验证：⌘Z / ⇧⌘Z 的实际撤销效果；Secret 框上 ⌘C/⌘X 的真机表现（只有探针与测试进程证据）。

验证（评审 worker，2026-12-02 21:30–21:35，显示器唤醒 `caffeinate -u -i -t 1500`，HEAD `fba3b2b` 加本节的测试与文档改动）：`LOOPBACK_CHECK_LOG=/tmp/loopback-check-clipboard-r.log scripts/check.sh` 通过（gofmt、vet、`go test -race ./...` 16 个包、layering、swift build、swift test 112 个测试/11 套件 + 53 个/6 套件，末行 `check: all passed`）；`scripts/build-app.sh --no-install > /tmp/loopback-build-clipboard-r.log 2>&1` 通过（exit 0，`dist/Loopback.app` CFBundleVersion 237，`codesign --verify --deep --strict` 通过，二进制含 `AppMainMenu` 元数据 2 处）。未安装 App，未触碰运行中的实例。

## 4. 残余风险

见 SPEC §17.1：v1 不防恶意的同用户本机代码。

- AM-009：两个不同数据目录的实例配置了同一个显式 socket 路径时，后启动的实例先拨号确认旧 socket 无人监听，再删除并绑定。在拨号失败和删除之间，若另一个实例恰好绑定成功，它的 socket 可能被删掉。这需要两个实例几乎同时启动，而且配置本身就不正确，所以 v1 不处理。
- AM-019：rpc 的订阅 hub 按 Core 全局登记，core 没有注销 CommitListener 的接口。生产进程只创建一个 Core，所以没有影响；测试里反复创建 Core 只占内存。
- AM-029：飞书历史接口不能单独列出从未观测过、且本次历史结果也未携带根消息的话题回复。P16 只补齐已观测话题及本次返回根消息所带话题；这类更早话题不保证补齐，真机联调时记录实际表现。
- AM-030：配对码的时间窗使用飞书消息 create_time 与本机时间比较。本机时钟与飞书时间偏差超过 10 分钟时，刚生成的码可能被拒绝；不会误绑，但会影响配对，留待真机联调观察。
- AM-037 评审：`default-keychain -d user` 将来可能与登录钥匙串不是同一文件；如果定位结果变化，需要重新保存凭据。本机三条定位命令当前指向同一 `login.keychain-db`。

## 5. AM-041 Folo 研究流程：升级、回滚与评审记录（W3，2026-12-06）

### 5.1 已同步的实现范围

W0 冻结协议与接口，W1 完成存储、候选域、mock 适配器与按连接过滤，W2 完成 Popover、客户端与设置接线。W3 只同步设计变更包、两份 Skill、根 SPEC §8.2/CR-2 与本文，不新增功能，也不改变冻结的 `docs/specs/folo-research-workflow/SPEC.md`。

- 设计：`design/current/changes/AM-041.md` 四节；token 值无变化，仅刷新 3 个因 W2 行号移动而失效的源码行号引用，12 个基线场景与 HTML 不重建。
- Agent 合同：两份 Skill 新增 §5.2「研究任务」，根 SPEC §8.2 增加第 10 项，CR-2 改为十项。
- 能力边界：收藏只变候选；只有 `research.launch` 创建任务，`research.ignore` 不建任务。W3 结束时 Quick Look、保存面板、真实 Folo、RA/RI 与并发注入仍为 NOT_RUN；W4 已在隔离实例完成 Quick Look 与回滚，见 §6，其余项仍按实际状态保留。

### 5.2 升级、回滚与数据影响（CR-F-8）

SchemaVersion 已为 4。迁移只加表、列、索引与 Meta 键，不改旧行；迁移前仍生成 v3 一致备份，旧二进制遇 v4 拒绝写入。回滚是**回到迁移时点**，不是只撤销研究功能：

1. 先用当前新 App 执行一次 `data.export`，保存 v3 文件作留档；旧 App 不能导入它。
2. 停服务：`launchctl bootout gui/<uid>/dev.loopback.loopbackd`。
3. 把当前 `loopback.db`、`loopback.db-wal`、`loopback.db-shm` 移到隔离目录，不直接删除。
4. 把迁移前备份 `<data_dir>/backups/loopback-v3-<时间戳>.db` 复制为 `<data_dir>/loopback.db`，确认目录里没有残留的 `-wal`、`-shm`。
5. 安装旧 App（内含旧 loopbackd）并启动；需要时用第 1 步的导出文件人工比对。

恢复 v3 备份会丢失**迁移之后的全部写入**：不仅是候选与研究事项，普通事项、问答、提交、验收记录都一样。`data.clear` 会删除全部备份、WAL 与日志，清除后不能保证回到 v3。只认版本 2 的旧 App 读取 v3 导出会明确失败；服务端不得为迁就旧 App 静默省略研究数据。

### 5.3 CR-F-1 至 CR-F-8 核对记录

| 评审项 | 实际落点与证据 | 结论 |
|---|---|---|
| CR-F-1 日志不含研究正文 | `core/research*.go`、`artifacts/research_validator.go`、`rpc/handlers_research.go` 只记方法、候选/事项编号、计数与状态；活动记录固定三种文案。CLI 研究块只输出简报与来源，不输出凭据；服务没有抓取网页正文的代码 | 通过代码与合同测试核对；真实日志留 W4 抽查 |
| CR-F-2 无自动建任务/研究设置 | `SettingsFoloCardView.swift` 只有状态、同步、暂停与不可用的凭据/测试入口；没有 `research.*`/`folo.*` 设置键，没有自动建任务开关、指标或遥测。创建任务只经 `research.launch` | 通过；设置与 CLI 合同测试覆盖 |
| CR-F-3 权限与按连接过滤 | `rpc/dispatch.go` 将新方法登记为 UI；`subscribe.go`、`handlers_items.go`、`handlers_notify.go`、`notify/policy.go`、`core/visibility.go` 过滤快照、事件、归档、计数、items.get/UI 动作、notify/ack 与三类汇总；Agent 全部读写路径按声明过滤；保留名已加入 `folo` | 通过；`research_connection_test.go`、`policy_test.go`、`handlers_items_test.go`、`TestAM041FoloReservedClientName` 与分层检查覆盖 |
| CR-F-4 Skill 与副本 | 两份 Skill 新增 §5.2，含 §8.3 八条、必交备忘录与 `citations.json`、未验证项行、hello 声明与 `ARTIFACT_INVALID` 恢复；文件内 §7 退出码表保留 AM-040 保守恢复规则；根 SPEC §8.2/CR-2 已同步 | 通过；C-07 两个测试逐字节一致 |
| CR-F-5 VoiceOver | `AccessibilityLabelCatalog.swift` 新增候选、发起、忽略、研究问题/决策、打回原因与轮次标签；新增控件沿用 `PopoverControl` 的焦点环与按钮特征 | 通过；`AccessibilityAuditTests` 无差异 |
| CR-F-6 分层 | `CandidateSource`/`RawFavorite`/`FetchResult` 位于 `protocol`，`sources` 仅保留别名；mock 只解码和映射，规范化/去重/聚合在 core；`core` 不依赖 `sources` | 通过；`scripts/layering.sh` 与 `contract_test.go`、`mock_test.go` 覆盖 |
| CR-F-7 夹具与证据 | 所有候选、收藏、事项、成果与截图均为合成数据；新增金样例双端同步；测试名不把 mock 写成真机；Quick Look、保存面板、RA/RI、并发注入明确 NOT_RUN | 通过；真实数据验收留 W4 |
| CR-F-8 升级与回滚 | §5.2 写明全数据影响、隔离 db/wal/shm、恢复 v3 备份、`data.clear` 删除备份与 v3 旧 App 限制 | 通过文档核对；真实回滚不执行 |

### 5.4 验证记录

- `python3 scripts/validate-design-current.py`：AM-041 四节、AM 引用、token/场景/离线资源与格式自测通过，64 项通过、0 失败；`--bundle` 69 项通过、0 失败。GUI 与完整 Swift 构建按脚本设计保留 NOT_RUN，另由下列检查覆盖。
- C-07：`go test ./internal/skilltext -run 'TestC07|TestMarkdown'` 与 `go test ./internal/cli/commands -run TestC07_SkillPrintMatchesSource` 通过；两份 Skill 与 `skill print` 输出逐字节一致。日志 `/tmp/loopback-w3-skilltext.log`、`/tmp/loopback-w3-skillprint.log`。
- W3 独立执行的完整 `swift test`：208 项通过，含 `AccessibilityAuditTests`；计数以 `/tmp/loopback-w3-swift-test.log` 为准。
- `scripts/check.sh`：gofmt、go vet、全量 Go `-race`、分层、图标、Swift 构建与测试全部通过，日志 `/tmp/loopback-w3-check.log`；该日志为摘要，测试计数引用上一条完整日志。
- 既有 A-01 增量测试在 W2 与 W3 各出现过一次偶发时序失败（`model.routes` 清空断言），单测重跑 3/3 通过，随后完整测试与 `check.sh` 均通过；未修改该测试，后续单独观察。
- 独立反方评审：已有 Orca Worker「独立反方评审」（`pi / deepseek-flash`，只读）。W3 首轮指出保留名 `folo` 尚未实现却被写成完成；修订后仅按事实记为未完成，未改代码。最终复核确认 5 条文档建议全部落实、无新的阻断或过度声称，结论为可交付。该 Worker 实际重跑了两份 Skill 的 `cmp`、C-07 两组 Go 测试、设计静态校验与 `git diff --check`；bundle、`check.sh` 与完整 Swift 计数只做日志核对。

### 5.5 明确未完成项

- Quick Look 实际渲染：W2/W3 时受测试进程提前退出限制，未证明正文；W4 已在隔离生产 App 上渲染合成 Markdown 正文并通过，见 §6 与 `docs/specs/folo-research-workflow/w4-evidence/quicklook.png`。RI-R3 仍为 NOT_RUN；RI-R1（只读拉取）与 RI-R2（最小收藏→候选链路）已 PASS。
- 真实保存面板的保存副本/导出引用点击：文件权限、quarantine、JSON 结构和解析失败不写文件已有单元测试；面板交互由用户在隔离 App 人工完成，事后核对通过（`w4-evidence/save-panel.json`）。
- 真实 Folo：只读拉取与最小候选链路 PASS。官方 CLI 初次只读请求成功；MBP `TestAM041RealFoloReadOnly` PASS（3.55s，1 条，游标与下一页存在）；本机隔离实例 `TestAM041RealFoloCandidateChain` PASS（1 条收藏→1 条 new 候选，source=ok，游标持久化）。`Real` 适配器默认关闭、`LOOPBACK_FOLO_REAL=1` 显式启用；限流/错误恢复、多收藏聚合、上游更新/删除语义仍未验证。设置卡片不提供可用凭据或测试连接。
- RI-R3 真实研究一轮、真机验收、遗留 L-2～L-5 并发故障注入：NOT_RUN；真实成果预览（Quick Look）、保存副本/导出引用面板、RI-R1/R2 已 PASS。
- 后续已补齐：客户端保留名 `folo` 与两种注册类型的回归测试；见 `TestAM041FoloReservedClientName`。

## 6. AM-041 W4 隔离验收（2026-12-07）

完整记录在 `docs/specs/folo-research-workflow/W4-REVIEW.md`，证据在 `docs/specs/folo-research-workflow/w4-evidence/`。本轮使用隔离 App、隔离 daemon 和合成 Folo 数据完成 Quick Look 与回滚，未替换或重启现用安装，未读取真实 Loopback DB。真实 Folo 只做官方 CLI 只读拉取且只记录计数，未留存收藏内容。

- **真实 Quick Look：PASS（隔离实例）**。生产 App 在隔离库上打开成果预览并显示合成 Markdown 正文，见 `w4-evidence/quicklook.png`。
- **升级/回滚：PASS**。`TestAM041W4RollbackRestoresV3` 验证 v3→v4 备份、旧二进制拒绝 v4、恢复 v3 后研究表与 `research_json` 消失而迁移前事项保留。
- **完整 e2e：PASS**。`go test -race ./e2e -count=1` 通过；Swift 209 项与 `scripts/check.sh` 全部通过。
- **客户端保留名：PASS**。`folo` 已加入保留名，agent/source 注册均返回 `BAD_REQUEST(field=name)`，由 `TestAM041FoloReservedClientName` 与既有保留名表驱动回归覆盖。
- **保存副本/导出引用：PASS（用户人工验收）**。用户在隔离生产 App 的「成果预览」完成两次系统「存储」面板确认；按精确文件名核对：副本 0600 且与隔离成果逐字节一致，导出 JSON 0600、`loopback-citations-export` v1、citations/来源与隔离数据一致，`task_001` 状态/version/时间线不变。见 `w4-evidence/save-panel.json`、`save-panel-verification.txt`。
- **真实 Folo：PASS（只读拉取与最小候选链路）**。本机官方 CLI 登录配置存在且为 0600；初次 `whoami`、`collection list`、游标翻页与 `entry get` 成功。已实现只调用官方 CLI 的 `Real` 适配器，默认关闭，显式 `LOOPBACK_FOLO_REAL=1` 才启用；安装版 App 需同时设置 `LOOPBACK_FOLO_NPX` 为 npx 绝对路径，两个变量已加入环境白名单。schema、分页、错误脱敏、空映射保护与配置预检单测通过。本机早期 live 测试因 `api.folo.is` TLS 间歇重置失败（记录保留）；MBP 在 `b9ea52e` 复跑只读测试 PASS（3.55s），本机隔离实例真实收藏→候选链路 PASS（`favorites=1, candidates=1, new=1, cursor=true, source=ok`，3.12s）。未留存任何收藏内容，未改变账号状态。见 `w4-evidence/folo-readonly.json`、`folo-schema.json`、`folo-chain.json`。
- 安装版 App 的真实适配器配置方法：`launchctl setenv LOOPBACK_FOLO_REAL 1` 与 `launchctl setenv LOOPBACK_FOLO_NPX /absolute/path/to/npx` 后重新打开 App，或在 plist 的 `EnvironmentVariables` 中登记。这里只记录方法，未执行，也不改变默认关闭行为。
- RA-1/2/6/7/8a/8b/8c/8d/9/10 的合同口径已由 Go/Swift 测试或隔离 e2e 覆盖；RA-3/4/5 中真实 Agent、真实清除/重同步和真实导出仍为 PARTIAL。RI-R1（只读拉取）与 RI-R2（最小收藏→候选链路）PASS；RI-R3 未执行。
