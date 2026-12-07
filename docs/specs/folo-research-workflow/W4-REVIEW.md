# W4 真机验收记录（AM-041〔暂名〕）

日期：2026-12-07。W4 使用隔离 App、隔离 loopbackd、独立数据目录/socket/token/config 和合成 Folo 数据；未替换或重启现用安装，未读取真实 Loopback DB。真实 Folo 只做官方 CLI 只读拉取，且只记录计数与布尔，未留存任何收藏内容。

## 1. 结论

- **真实 Quick Look：PASS（隔离实例）**。生产 App 在隔离库上打开成果预览并显示合成 Markdown 正文，不是占位图或“文件不可用”状态。证据：`w4-evidence/quicklook.png`。
- **隔离升级/回滚：PASS**。`TestAM041W4RollbackRestoresV3` 验证 v3→v4 备份、旧二进制拒绝 v4、恢复 v3 后研究表和 `research_json` 消失而迁移前事项与活动记录保留。证据：`w4-evidence/rollback.log`。
- **完整 e2e：PASS**。`go test -race ./e2e -count=1` 通过；迁移 v3/v4 与回滚测试通过。
- **保存副本/导出引用：PASS（用户人工验收）**。用户在隔离生产 App 的「成果预览」里点击「保存副本」与「导出引用」，在系统「存储」面板确认写出两份文件；事后按精确文件名核对：副本 0600、与隔离成果逐字节一致；导出 JSON 0600、`loopback-citations-export` v1、citations 与来源均与隔离数据一致；`task_001` 仍 `awaiting_review`、version 3、时间线 3 条不变。用户保存的文件保留，未列出或读取其他文稿。证据：`w4-evidence/save-panel.json`、`save-panel-verification.txt`。
- **真实 Folo：PASS（只读拉取与最小候选链路）**。官方 CLI 初次只读请求成功（只记录条数与字段名）；MBP 干净工作区在 `b9ea52e` 复跑 `TestAM041RealFoloReadOnly` PASS（3.55s，`live_favorites=1`，`nextCursor_present=true`，`hasNext=true`）；本机隔离实例真实收藏→候选链路 PASS（`favorites=1, candidates=1, new=1, cursor=true, source=ok`，3.12s）。此前本机因 `api.folo.is` TLS 间歇重置失败的事实保留在 `real-adapter-readonly.log`。限流/恢复、上游更新/删除语义仍未验证。证据：`w4-evidence/folo-readonly.json`、`folo-chain.json`。
- **客户端保留名：PASS**。`folo` 已加入保留名，agent/source 注册均返回 `BAD_REQUEST(field=name)`，由 `TestAM041FoloReservedClientName` 与既有表驱动回归覆盖。
- **真实适配器：PASS（live）**。已实现仅调用官方 CLI 的 `Real` 适配器，默认关闭，显式 `LOOPBACK_FOLO_REAL=1` 才启用；合成 schema、分页、错误脱敏与配置预检单测通过。MBP 只读 live 测试与本机隔离候选链路均 PASS；此前本机 TLS 间歇失败记录保留。

## 2. 隔离环境

- App：`scripts/build-app.sh --no-install` 产物复制到 `<W4_TMP>/LoopbackW4.app`，没有安装到 `~/Applications`。
- 数据：`<W4_TMP>/data`，独立 `loopback.db`、`ui.token`、`loopbackd.sock`、`config/`、`logs/`。候选、收藏、研究事项、成果、时间线均为合成数据。
- 服务：隔离 `loopbackd` 进程，未使用 LaunchAgent；现用 App 与 daemon 未停止、未替换、未重启。
- 临时启动钩子只用于打开隔离 Popover，已从源码移除，不进入提交。隔离 App/daemon 在验收结束后已停止。

## 3. RA/RI 逐项状态

| 项目 | 状态 | 证据与限制 |
|---|---|---|
| RA-1 研究候选 | PASS（合同口径） | 同步、去重、忽略、抑制、计数与无自动建任务由 Go 集成测试和完整 e2e 覆盖；隔离 Popover 截图 `popover-list.png` 显示研究事项与候选组。真实 Folo 收藏→候选链路已在隔离实例验证（1 条收藏→1 条 new 候选，游标持久化） |
| RA-2 发起研究 | PASS（合同口径） | 发起参数、版本冲突、超限确认、幂等与只建一件由 Go/Swift 测试覆盖；执行配置与 Sheet 截图在 W2 证据中。真实 Agent 领取输出未执行 |
| RA-3 研究执行 | PARTIAL | 研究块、计划/进度/提问/提交、旧 CLI 过滤和租约边界由测试覆盖；未用真实 Agent 跑完整研究一轮 |
| RA-4 备忘录验收 | PASS | **Quick Look PASS**：`quicklook.png` 显示真实正文。来源区、未验证项、轮次切换、旧轮只读、结构化打回、损坏引用不写文件由测试覆盖；**保存副本/导出引用 PASS**：用户在隔离 App 人工完成两次存储面板确认，文件权限/内容/结构与事项状态核对通过（`save-panel.json`） |
| RA-5 验收记录 | PARTIAL | 时间线、两轮提交、轮次只读、导出结构与清除/重同步合同测试通过；真实清除后重同步和真实导出文件未执行 |
| RA-6 无自动建任务 | PASS（合同口径） | 同步/重启期间无新事项由集成测试覆盖；真实服务连续运行未执行 |
| RA-7 隐私扫描 | PASS（合同口径） | 日志、活动记录、导出与保留期/清除断言由 Go 测试覆盖；真实日志全文扫描未执行 |
| RA-8a 旧 App + 新服务 | PASS（合同口径） | 按连接过滤、旧 App 无研究数据与无重连风暴由 Go 测试覆盖；真实旧 App 构建未运行 |
| RA-8b 新 App + 旧服务 | PASS（合同口径） | `METHOD_NOT_FOUND` 时隐藏入口由客户端测试覆盖；真实旧 daemon 未运行 |
| RA-8c 订阅未声明能力 | PASS（合同口径） | 按连接过滤、无跨连接记忆由 Go 测试覆盖 |
| RA-8d 旧 CLI 恢复边界 | PASS（合同口径） | 旧 CLI `NOT_FOUND`、用户释放后新 CLI 可领取由 Go 测试覆盖；真实双 CLI 会话未执行 |
| RA-9 普通事项回归 | PASS（隔离 e2e） | 完整 e2e 包含普通事项、打回、验收、重启和恢复路径；未重跑真实 Cindy 会话 |
| RA-10 导出版本 | PASS（合同口径） | App 接受 v2/v3，旧 App 读 v3 明确失败；真实升级导出未执行 |
| RI-R1 真实 Folo 连接器 | PASS（只读） | 官方 CLI 初次 `whoami`、`collection list`、游标翻页与 `entry get` 成功；MBP `TestAM041RealFoloReadOnly` PASS（3.55s，1 条，游标与下一页存在）；限流/错误恢复未验证 |
| RI-R2 真实收藏候选 | PASS（最小链路） | 隔离实例 `TestAM041RealFoloCandidateChain` PASS：1 条收藏→1 条 new 候选，`source=ok`，游标持久化；多收藏聚合与上游更新/删除语义未验证 |
| RI-R3 真实研究一轮 | NOT_RUN | 需要真实收藏与用户在场，未执行 |

## 4. Folo CLI 只读验证

官方 Skill：`https://github.com/RSSNext/Folo/apps/cli/skill.md`，执行方式为 `npx --yes folocli@latest …`。本机只检查 `~/.folo/config.json` 存在且权限为 0600，没有读取其内容，也没有执行登录、收藏、标记已读或其他写操作。

初次只读验证成功：

- `whoami --format json`：`ok: true`，只记录 `data_present: true`，未输出用户资料。
- `collection list --limit 1 --format json --verbose`：HTTP 200，返回 16 个条目、1 个收藏夹、10 个订阅，`hasNext=true` 且存在 `nextCursor`。
- 使用返回游标再次调用 `collection list --limit 1 --cursor <cursor>`：HTTP 200，返回 1 个条目，仍有下一页游标。
- `entry get <entryId> --format json`：HTTP 200，字段包含 `id/title/url/author/publishedAt/insertedAt/content/description/guid/feedId/media/categories/attachments/extra/language/summary/authorAvatar/authorUrl`。只记录字段名和类型，不记录内容。

已实现 `server/internal/sources/folo/real.go`：只调用官方 CLI 的 `collection list`，使用 CLI 自己的登录配置；不直接调用未核实端点，不读取正文，不把 token 传给子进程或写入日志。`Start` 只检查 `npx` 存在且可执行、配置文件存在且为 0600，默认不访问网络；`LOOPBACK_FOLO_REAL=1` 显式启用真实适配器。安装版 App 还需在 LaunchAgent 环境中设置 `LOOPBACK_FOLO_NPX=/absolute/path/to/npx`，该变量与 `LOOPBACK_FOLO_REAL` 已加入 `AppShell` 的环境白名单，默认仍不启用真实账号访问。可用 `launchctl setenv LOOPBACK_FOLO_REAL 1` 与 `launchctl setenv LOOPBACK_FOLO_NPX /absolute/path/to/npx` 后重新打开 App，或在 plist 的 `EnvironmentVariables` 中登记；本记录只说明配置方法，未执行这些操作。单元测试覆盖官方 schema、游标、`UNAUTHORIZED`、`NETWORK_ERROR`、`TIMEOUT_ERROR`、`UNKNOWN_ERROR`、HTTP 429/5xx、无效 JSON、配置缺失、空映射拒绝和 token 过滤，全部通过。

随后适配器 live 端到端测试 `TestAM041RealFoloReadOnly` 返回 `folo cli: temporary failure`；独立 TLS 探测再次出现 `SSL_ERROR_SYSCALL`，说明网络间歇性恢复后又不稳定。这次失败保留为 **FAILED（temporary network）** 的历史记录，不改写。

后续复跑结果：

- MBP 在 `b9ea52e` 干净工作区运行 `LOOPBACK_FOLO_REAL_READONLY=1 go test ./internal/sources/folo -run '^TestAM041RealFoloReadOnly$' -count=1 -v` **PASS**（3.55s，`live_favorites=1`，`nextCursor_present=true`，`hasNext=true`），由伙伴会话报告。
- 本机隔离实例运行 `LOOPBACK_FOLO_REAL_CHAIN=1 go test ./e2e -run '^TestAM041RealFoloCandidateChain$' -count=1 -v` **PASS**（3.12s）：官方 CLI 只读一页一条 → `Real` → 研究同步 → 以 UI 身份经 RPC 读取 `status.sources`（`src_folo=ok`）与 `research.list.total_count=1`；守护进程停止后经 store 只读核对 new 候选=1、`folo.sync.cursor` 已持久化。更早一次直读隔离 DB 的运行（3.07s，未提交该读法）核对了 `folo_favorites=1`、`research_candidates=1`。守护进程的数据/socket/config/诊断目录全部隔离，真实 HOME 只供官方 CLI 读取自己的登录配置；测试只输出计数与布尔，隔离目录运行后删除。证据 `w4-evidence/folo-chain.json`、`folo-chain.log`。

**最小下一步**：在稳定网络中运行 `LOOPBACK_FOLO_REAL_READONLY=1 go test ./internal/sources/folo -run TestAM041RealFoloReadOnly -count=1 -v`，或先执行 `npx --yes folocli@latest collection list --limit 1 --format json` 确认 HTTP 200。若返回 `UNAUTHORIZED` 才需要重新登录。

## 5. 保存面板人工验收（已完成）

早期自动化只做到系统“存储”面板出现：宿主拒绝前台 HID 激活，后台输入也被拒绝，未写出文件。W4 收尾时由用户亲自在隔离实例完成：

- 入口：隔离 App Popover → 「W4 合成研究：恢复策略」 → 「打开成果」 → 「成果预览」 → 选中 `memo.md` → 「保存副本」；再「导出引用」。两次都在系统「存储」面板确认。
- 用户把文件存到了 `~/Documents`（而不是预备的隔离输出目录）。事后只按精确默认文件名核对两份文件，不列目录、不读其他文稿：
  - `memo.md`：0600，115 B，SHA-256 `dc40dfd9…c8de`，与隔离成果 `art_w4_memo-memo.md` 逐字节一致；`copyItem` 保留来源 mtime，写入时间以 inode ctime（本轮 11:15:11）为证。xattr 继承来源（`com.apple.lastuseddate#PS`）；合成来源本身没有 `com.apple.quarantine`，因此没有 quarantine 可保留。
  - `回环-引用-task_001-r1.json`：0600，900 B，写于本轮 11:15:20；`format=loopback-citations-export`、`version=1`、`item_id=task_001`、`round=1`、`citations_file_present=true`；`citations` 与隔离 `citations.json` 相等，`sources` 与研究简报一致。
- 事项：`task_001` 仍 `awaiting_review`，version 3，时间线 3 条，`updated_at` 不变（`save-panel-verification.txt`）。
- 侧记：保存前用户还在隔离实例点了一次候选的「发起研究」，生成 seq=2「不知道」（pending）。这是合成数据，与本次核对无关，已随隔离实例清理。
- 隔离 App/daemon 已停止，`/tmp` 下隔离数据、输出目录与截图已删除；用户保存的两份文件保留。

## 6. 检查结果

- `go test -race ./e2e -count=1`：通过，日志 `w4-evidence/e2e.log`。
- `go test ./internal/store -run 'TestAM041MigrationV4Shell|TestI1_MigrationV3OrphanedAt|TestAM041W4RollbackRestoresV3'`：通过，日志 `w4-evidence/migration.log`、`rollback.log`。
- `go test ./internal/sources/folo ./cmd/loopbackd -run 'TestReal|TestExecCLIRunner|TestWithoutFoloToken|TestFoloRealEnabled|TestFoloNpxPathFrom'`：通过，日志 `w4-evidence/real-adapter-tests.log`。
- `LOOPBACK_FOLO_REAL_READONLY=1 go test ./internal/sources/folo -run TestAM041RealFoloReadOnly`：本机早期返回 `temporary failure`，日志 `w4-evidence/real-adapter-readonly.log`（FAILED/temporary network 历史记录）；MBP 在 `b9ea52e` 复跑 PASS（3.55s），结果记录在 `folo-readonly.json` 的 `mbpLiveTest`。
- `LOOPBACK_FOLO_REAL_CHAIN=1 go test ./e2e -run '^TestAM041RealFoloCandidateChain$'`：PASS，日志 `w4-evidence/folo-chain.log`，证据 `folo-chain.json`；默认 `go test` 跳过。
- `swift test`：209 项通过，含 `AccessibilityAuditTests` 与 W4 harness 默认无环境时的快速返回；日志 `w4-evidence/swift-test.log`。
- `scripts/check.sh`：全部通过，日志 `w4-evidence/check.log`。
- `scripts/build-app.sh --no-install`：通过，日志 `w4-evidence/build.log`。
- 隔离 App 的路径、bundle id、socket、成果路径与 Quick Look 结果见 `w4-evidence/isolated-app.json`；脱敏后的合成种子脚本见 `w4-evidence/seed-research.py.txt`，替换 `<W4_TMP>` 后可复算。
- 证据目录中的绝对路径在提交前脱敏为 `<WORKSPACE>`/`<HOME>`/`<W4_TMP>`；截图仅含合成数据。
- `~/.folo/config.json` 只核对了存在与权限，未打开内容、未拷入仓库，也不在证据目录中。

## 7. 未完成项

- 真实 Folo 限流/错误恢复、多收藏聚合、上游更新/删除语义：NOT_RUN。只读拉取（MBP PASS）与最小收藏→候选链路（隔离实例 PASS）已完成；真实内容未留存。
- 系统保存面板的确认与真实文件写出：已由用户在隔离 App 完成，核对通过（§5）。
- RA/RI 中标注 PARTIAL 的项目：真实 Agent 一轮、真实清除/重同步、真实旧 App/CLI、真实设备人工验收。
- 遗留 L-2～L-5 并发故障注入：NOT_RUN，独立后续任务。
