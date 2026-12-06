# W4 真机验收记录（AM-041〔暂名〕）

日期：2026-12-07。W4 使用隔离 App、隔离 loopbackd、独立数据目录/socket/token/config 和合成 Folo 数据；未替换或重启现用安装，未读取真实 Loopback DB，未访问真实 Folo 账号内容。

## 1. 结论

- **真实 Quick Look：PASS（隔离实例）**。生产 App 在隔离库上打开成果预览并显示合成 Markdown 正文，不是占位图或“文件不可用”状态。证据：`w4-evidence/quicklook.png`。
- **隔离升级/回滚：PASS**。`TestAM041W4RollbackRestoresV3` 验证 v3→v4 备份、旧二进制拒绝 v4、恢复 v3 后研究表和 `research_json` 消失而迁移前事项与活动记录保留。证据：`w4-evidence/rollback.log`。
- **完整 e2e：PASS**。`go test -race ./e2e -count=1` 通过；迁移 v3/v4 与回滚测试通过。
- **保存副本/导出引用：NOT_RUN（需用户在场）**。两个系统保存面板都已真实创建，但当前宿主拒绝前台 HID 激活，后台输入也被拒绝；没有写出任何副本或导出文件，不声称成功。证据：`w4-evidence/save-panel.json`。
- **真实 Folo：PARTIAL（live 适配器 FAILED/temporary network）**。官方 CLI 初次只读请求成功（只记录条数与字段名，未留存任何收藏内容）；随后 `Real` 适配器 live 端到端测试因 `api.folo.is` TLS 间歇重置返回 `temporary failure`，不写成全链路通过。证据：`w4-evidence/folo-readonly.json`。
- **客户端保留名：PASS**。`folo` 已加入保留名，agent/source 注册均返回 `BAD_REQUEST(field=name)`，由 `TestAM041FoloReservedClientName` 与既有表驱动回归覆盖。
- **真实适配器：PARTIAL**。已实现仅调用官方 CLI 的 `Real` 适配器，默认关闭，显式 `LOOPBACK_FOLO_REAL=1` 才启用；合成 schema、分页、错误脱敏与配置预检单测通过。官方 CLI 初次读取成功，但适配器 live 端到端测试因 `api.folo.is` TLS 间歇重置返回 `temporary failure`，不写成全链路通过。

## 2. 隔离环境

- App：`scripts/build-app.sh --no-install` 产物复制到 `<W4_TMP>/LoopbackW4.app`，没有安装到 `~/Applications`。
- 数据：`<W4_TMP>/data`，独立 `loopback.db`、`ui.token`、`loopbackd.sock`、`config/`、`logs/`。候选、收藏、研究事项、成果、时间线均为合成数据。
- 服务：隔离 `loopbackd` 进程，未使用 LaunchAgent；现用 App 与 daemon 未停止、未替换、未重启。
- 临时启动钩子只用于打开隔离 Popover，已从源码移除，不进入提交。隔离 App/daemon 在验收结束后已停止。

## 3. RA/RI 逐项状态

| 项目 | 状态 | 证据与限制 |
|---|---|---|
| RA-1 研究候选 | PASS（合同口径） | 同步、去重、忽略、抑制、计数与无自动建任务由 Go 集成测试和完整 e2e 覆盖；隔离 Popover 截图 `popover-list.png` 显示研究事项与候选组。真实 Folo 收藏未验证 |
| RA-2 发起研究 | PASS（合同口径） | 发起参数、版本冲突、超限确认、幂等与只建一件由 Go/Swift 测试覆盖；执行配置与 Sheet 截图在 W2 证据中。真实 Agent 领取输出未执行 |
| RA-3 研究执行 | PARTIAL | 研究块、计划/进度/提问/提交、旧 CLI 过滤和租约边界由测试覆盖；未用真实 Agent 跑完整研究一轮 |
| RA-4 备忘录验收 | PARTIAL | **Quick Look PASS**：`quicklook.png` 显示真实正文。来源区、未验证项、轮次切换、旧轮只读、结构化打回、损坏引用不写文件由测试覆盖；**保存副本/导出引用 NOT_RUN**：面板已创建但宿主拒绝确认，未写文件 |
| RA-5 验收记录 | PARTIAL | 时间线、两轮提交、轮次只读、导出结构与清除/重同步合同测试通过；真实清除后重同步和真实导出文件未执行 |
| RA-6 无自动建任务 | PASS（合同口径） | 同步/重启期间无新事项由集成测试覆盖；真实服务连续运行未执行 |
| RA-7 隐私扫描 | PASS（合同口径） | 日志、活动记录、导出与保留期/清除断言由 Go 测试覆盖；真实日志全文扫描未执行 |
| RA-8a 旧 App + 新服务 | PASS（合同口径） | 按连接过滤、旧 App 无研究数据与无重连风暴由 Go 测试覆盖；真实旧 App 构建未运行 |
| RA-8b 新 App + 旧服务 | PASS（合同口径） | `METHOD_NOT_FOUND` 时隐藏入口由客户端测试覆盖；真实旧 daemon 未运行 |
| RA-8c 订阅未声明能力 | PASS（合同口径） | 按连接过滤、无跨连接记忆由 Go 测试覆盖 |
| RA-8d 旧 CLI 恢复边界 | PASS（合同口径） | 旧 CLI `NOT_FOUND`、用户释放后新 CLI 可领取由 Go 测试覆盖；真实双 CLI 会话未执行 |
| RA-9 普通事项回归 | PASS（隔离 e2e） | 完整 e2e 包含普通事项、打回、验收、重启和恢复路径；未重跑真实 Cindy 会话 |
| RA-10 导出版本 | PASS（合同口径） | App 接受 v2/v3，旧 App 读 v3 明确失败；真实升级导出未执行 |
| RI-R1 真实 Folo 连接器 | PARTIAL | 官方 CLI 初次 `whoami`、`collection list`、游标翻页与 `entry get` 成功；真实适配器 live 端到端测试因 TLS 间歇重置失败，未验证限流与恢复 |
| RI-R2 真实收藏候选 | NOT_RUN | 未读取任何真实收藏，未验证聚合或上游更新/删除 |
| RI-R3 真实研究一轮 | NOT_RUN | 需要真实收藏与用户在场，未执行 |

## 4. Folo CLI 只读验证

官方 Skill：`https://github.com/RSSNext/Folo/apps/cli/skill.md`，执行方式为 `npx --yes folocli@latest …`。本机只检查 `~/.folo/config.json` 存在且权限为 0600，没有读取其内容，也没有执行登录、收藏、标记已读或其他写操作。

初次只读验证成功：

- `whoami --format json`：`ok: true`，只记录 `data_present: true`，未输出用户资料。
- `collection list --limit 1 --format json --verbose`：HTTP 200，返回 16 个条目、1 个收藏夹、10 个订阅，`hasNext=true` 且存在 `nextCursor`。
- 使用返回游标再次调用 `collection list --limit 1 --cursor <cursor>`：HTTP 200，返回 1 个条目，仍有下一页游标。
- `entry get <entryId> --format json`：HTTP 200，字段包含 `id/title/url/author/publishedAt/insertedAt/content/description/guid/feedId/media/categories/attachments/extra/language/summary/authorAvatar/authorUrl`。只记录字段名和类型，不记录内容。

已实现 `server/internal/sources/folo/real.go`：只调用官方 CLI 的 `collection list`，使用 CLI 自己的登录配置；不直接调用未核实端点，不读取正文，不把 token 传给子进程或写入日志。`Start` 只检查 `npx` 存在且可执行、配置文件存在且为 0600，默认不访问网络；`LOOPBACK_FOLO_REAL=1` 显式启用真实适配器。安装版 App 还需在 LaunchAgent 环境中设置 `LOOPBACK_FOLO_NPX=/absolute/path/to/npx`，该变量与 `LOOPBACK_FOLO_REAL` 已加入 `AppShell` 的环境白名单，默认仍不启用真实账号访问。可用 `launchctl setenv LOOPBACK_FOLO_REAL 1` 与 `launchctl setenv LOOPBACK_FOLO_NPX /absolute/path/to/npx` 后重新打开 App，或在 plist 的 `EnvironmentVariables` 中登记；本记录只说明配置方法，未执行这些操作。单元测试覆盖官方 schema、游标、`UNAUTHORIZED`、`NETWORK_ERROR`、`TIMEOUT_ERROR`、`UNKNOWN_ERROR`、HTTP 429/5xx、无效 JSON、配置缺失、空映射拒绝和 token 过滤，全部通过。

随后适配器 live 端到端测试 `TestAM041RealFoloReadOnly` 返回 `folo cli: temporary failure`；独立 TLS 探测再次出现 `SSL_ERROR_SYSCALL`，说明网络间歇性恢复后又不稳定。因此真实适配器 live 端到端状态为 **FAILED（temporary network）**，不是 NOT_RUN，也不写成成功。

**最小下一步**：在稳定网络中运行 `LOOPBACK_FOLO_REAL_READONLY=1 go test ./internal/sources/folo -run TestAM041RealFoloReadOnly -count=1 -v`，或先执行 `npx --yes folocli@latest collection list --limit 1 --format json` 确认 HTTP 200。若返回 `UNAUTHORIZED` 才需要重新登录。

## 5. 保存面板阻塞的最小下一步

在隔离实例中点击“保存副本”或“导出引用”后，系统“存储”面板已出现。需要用户亲自在该面板选择路径并点击“存储”，然后核对：

- 副本文件为 0600，保留 quarantine；
- 导出 JSON 为 0600，结构为 `loopback-citations-export` v1，默认文件名“回环-引用-task_001-r1.json”；
- 事项仍是 `awaiting_review`，`version` 与时间线不变。

当前没有写出文件，所以不把面板创建当作保存成功。

## 6. 检查结果

- `go test -race ./e2e -count=1`：通过，日志 `w4-evidence/e2e.log`。
- `go test ./internal/store -run 'TestAM041MigrationV4Shell|TestI1_MigrationV3OrphanedAt|TestAM041W4RollbackRestoresV3'`：通过，日志 `w4-evidence/migration.log`、`rollback.log`。
- `go test ./internal/sources/folo ./cmd/loopbackd -run 'TestReal|TestExecCLIRunner|TestWithoutFoloToken|TestFoloRealEnabled|TestFoloNpxPathFrom'`：通过，日志 `w4-evidence/real-adapter-tests.log`。
- `LOOPBACK_FOLO_REAL_READONLY=1 go test ./internal/sources/folo -run TestAM041RealFoloReadOnly`：返回 `temporary failure`，日志 `w4-evidence/real-adapter-readonly.log`；这是 live 端到端 NOT_RUN 的证据，不是通过。
- `swift test`：209 项通过，含 `AccessibilityAuditTests` 与 W4 harness 默认无环境时的快速返回；日志 `w4-evidence/swift-test.log`。
- `scripts/check.sh`：全部通过，日志 `w4-evidence/check.log`。
- `scripts/build-app.sh --no-install`：通过，日志 `w4-evidence/build.log`。
- 隔离 App 的路径、bundle id、socket、成果路径与 Quick Look 结果见 `w4-evidence/isolated-app.json`；脱敏后的合成种子脚本见 `w4-evidence/seed-research.py.txt`，替换 `<W4_TMP>` 后可复算。
- 证据目录中的绝对路径在提交前脱敏为 `<WORKSPACE>`/`<HOME>`/`<W4_TMP>`；截图仅含合成数据。
- `~/.folo/config.json` 只核对了存在与权限，未打开内容、未拷入仓库，也不在证据目录中。

## 7. 未完成项

- 真实 Folo API、鉴权、分页/限流、上游更新/删除语义与真实收藏内容：**PARTIAL/NOT_RUN**。官方 CLI 初次只读请求成功，适配器代码与单测就绪；live 端到端因 TLS 间歇重置未完成。
- 系统保存面板的确认与真实文件写出：NOT_RUN，需用户在场。
- RA/RI 中标注 PARTIAL 的项目：真实 Agent 一轮、真实清除/重同步、真实旧 App/CLI、真实设备人工验收。
- 遗留 L-2～L-5 并发故障注入：NOT_RUN，独立后续任务。
