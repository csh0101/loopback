# 回环（Loopback）规格说明

Status: Draft v1（行为规格与实现语言无关；v1 技术栈已由用户确认，见附录 B）

Purpose: 定义「回环」：一个 macOS 菜单栏应用加一个本机常驻任务服务，专门管理“还没闭环的事”。它把消息来源里的事情变成事项，供外部智能体通过命令行领取、执行、提问和提交成果；只有用户验收后，事项才算闭环。

## Normative Language

本文中的 `MUST`、`MUST NOT`、`REQUIRED`、`SHOULD`、`SHOULD NOT`、`RECOMMENDED`、`MAY`、`OPTIONAL` 按 RFC 2119 解释。

- `Implementation-defined`：规格不规定具体做法，但实现 MUST 在 `docs/IMPLEMENTATION.md` 写明所选行为。
- `Deferred`：v1 不做，但 v1 的设计 MUST NOT 堵死它。清单见附录 A。
- `Open`：尚未拍板，见附录 B。实现遇到时按该条目写明的“临时做法”处理，MUST NOT 自行拍板。

界面文案：本文用「」括起的中文是界面文案。状态文字、按钮名、错误提示 MUST 与本文一致；其余文案 SHOULD 一致，改动时记入 `docs/IMPLEMENTATION.md`。

本文中“用户”指这台 Mac 上使用回环的人；“智能体”指 Cindy、Claude Code、Codex 等外部执行者；“服务”指 `loopbackd`；“App”指 `Loopback.app`。

## 1. Problem Statement

回环要解决这几个具体问题：

1. 事情来自多个渠道（v1：飞书、手动记录、脚本投递），散落在聊天记录里，容易漏。
2. 越来越多的事交给智能体去做，但“智能体说做完了”不等于“事情办完了”：成果可能不对、没人看、没回复来源。
3. 用户需要一个地方，随时回答四个问题：
   1. 什么事情现在需要我处理？
   2. 智能体正在做什么？
   3. 什么事情已经做完，正在等我验收？
   4. 什么事情被我搁置，但不能忘记？
4. 现有工具都不合适：聊天软件按消息排序，不按状态；待办清单不知道智能体的执行状态；通知中心看完就没了。

核心原则（全篇优先级最高，任何条款与之冲突时以此为准）：

> 智能体执行完成 ≠ 事项完成。智能体提交成果后，事项只能进入「需要你 · 等待验收」；只有用户的显式操作能让事项闭环。

## 2. Goals and Non-Goals

### 2.1 Goals

- 按规则把来源消息变成事项，按状态分组呈现，而不是呈现为消息流。
- 提供本机常驻任务服务，外部智能体经命令行 + Unix socket 领取、汇报、提问、提交。
- 强制“只有用户能闭环”，并支持把成果打回给原智能体返工。
- 智能体离线不判失败，任务和进度都保留。
- 提供原生 macOS 菜单栏体验：紧凑列表、键盘操作、撤销。
- 本地优先：数据只存在本机，默认只存摘要。
- 业务规则都放在服务端，不开界面也能自动测试。

### 2.2 Non-Goals（永久不做）

- 不内嵌 LLM 或 Agent Runtime。回环不理解消息内容；标题和摘要只做机械截取（§9.5）。需要理解、归纳的工作本身就是交给智能体的任务。
- 不使用 MCP。智能体接入和来源接入都不用。
- 不启动、不调度、不终止外部智能体进程。智能体主动来领任务。
- 不是聊天客户端：不展示会话流，不做消息搜索。
- 不是通用待办：不做项目、标签、截止日期体系。
- 不是通知中心。
- 不做多用户、多设备同步，没有云端服务。
- 智能体不能直接读写数据库，也不能闭环事项。

### 2.3 v1 范围（已确认）

v1 包含：

- 来源：手动记录（快速记录）、命令行投递来源、飞书机器人来源（含「回复来源」，以机器人身份发送）。
- 智能体：Cindy、Claude Code、Codex，共用同一份接入 Skill。
- 交付型任务自登记：智能体按 Skill 约定，把在回环之外接到的交付型任务登记进回环（§8.4）。
- 打回返工：退回原智能体名下。
- 路由：硬限制语义，提供拖线连线图。
- 新客户端（智能体或命令行来源）首次接入需要用户同意。
- 通知：各类开关、免打扰时段、合并摘要、完成 24 小时未验收时再提醒。
- 数据：保留期限、导出、清除全部数据。

v1 不包含（Deferred，见附录 A）：

- 来源：微信、Slack、钉钉、邮件、系统提醒事项。
- Orca 接入。
- Cindy 原生任务事件流（自动登记 Cindy 里的全部任务）。
- 以用户本人身份回复来源。
- 定时生成群消息汇总任务。
- 等待对方回复的自动检测。
- 签名公证分发、多设备。

## 3. System Overview

### 3.1 Main Components

1. **`loopbackd`（Go）**：本机常驻任务服务，是唯一的状态权威。
   - 独占 SQLite 数据库和成果仓库。
   - 执行事项状态机（§5）、领取资格判定（§10）、撤销（§5.7）。
   - 在 Unix socket 上提供协议（§6）。
   - 运行来源适配器（v1：飞书，§9.4）。
   - 运行计时器：搁置到点、离线判定、24 小时提醒、免打扰与摘要、保留期清理。
   - 计算通知意图（§12），交给 App 投递。
2. **`loopbackctl`（Go）**：命令行客户端，智能体、脚本、用户都用它（§7）。它 MUST NOT 直接访问数据库或成果仓库。
3. **`Loopback.app`（Swift：AppKit + SwiftUI）**：菜单栏图标、Popover、设置窗口（§11）。
   - 它也是一个 socket 客户端，以 UI 身份连接。
   - 负责展示、用户操作、投递系统通知、用 Quick Look 预览成果、写导出文件。
   - 负责安装和管理 `loopbackd` 的 LaunchAgent。
4. **SQLite 数据库**：只由 `loopbackd` 打开。
5. **成果仓库**（`artifacts/` 目录）：只由 `loopbackd` 写入。
6. **接入 Skill**（`skill/loopback-tasks/SKILL.md`）：写给智能体读的接入说明（§8）。

### 3.2 Processes and Trust Boundary

- 所有组件运行在同一个 macOS 用户下。
- `loopbackd` 由 launchd 作为 LaunchAgent 常驻：登录时启动，崩溃后自动重启。App 退出时，`loopbackd` MUST 继续运行。
- 所有客户端都经 socket 与 `loopbackd` 通信，身份分四类：
  - `ui`：App；
  - `agent`：智能体；
  - `source`：命令行投递来源；
  - 匿名：只能调用 `hello`、`status`、`clients.register`。
- 只有飞书适配器访问外部网络（飞书开放平台）。

```
飞书开放平台 ◄── 长连接 / HTTPS ──► ┌───────────────── loopbackd ─────────────────┐
                                     │  来源适配器 · 状态机 · 计时器 · 通知策略    │
Loopback.app (ui, 订阅事件) ──┐       │                  │                         │
智能体 (agent) via loopbackctl ┼─ Unix socket (NDJSON) ─┤  SQLite ─── artifacts/   │
脚本 (source) via loopbackctl ─┘       └─────────────────────────────────────────────┘
```

### 3.3 Main Data Flow

```
收到来源消息 → 规则判定 → 事项「待领取」
  → 智能体领取「进行中」 ⇄ 提问「需要你 · 等待输入」/ 用户回答
  → 提交成果「需要你 · 等待验收」
  → 用户「标记完成」→「已闭环」
  → 或用户「打回修改」→「待领取」（只给原智能体）→ 原智能体再领取 → …
```

### 3.4 External Dependencies

- macOS 14 或更高版本。v1 只验证 Apple Silicon。
- Go ≥ 1.23。SQLite 驱动 `Implementation-defined`；RECOMMENDED 用纯 Go 实现（如 `modernc.org/sqlite`），避免 cgo。
- Swift 6 工具链。App MUST 能只用 Command Line Tools 构建（这台开发机没有完整 Xcode），见 §20 与附录 C。
- 飞书开放平台自建应用；RECOMMENDED 用官方 Go SDK `larksuite/oapi-sdk-go/v3` 的长连接客户端。

### 3.5 Repository Layout（并行实现时的文件归属依据）

```
SPEC.md  README.md  index.html            # index.html 是原型，保持不动
server/                                   # Go module: github.com/csh0101/loopback/server
  cmd/loopbackd/  cmd/loopbackctl/
  internal/protocol/    # 协议类型、方法名、错误码（第 0 波冻结）
  internal/store/       # SQLite 访问、迁移
  internal/core/        # 状态机、资格判定、撤销、领取顺序
  internal/rpc/         # socket 服务、帧、鉴权、订阅
  internal/timers/      # 计时器
  internal/notify/      # 通知策略
  internal/artifacts/   # 成果上传与存储
  internal/sources/feishu/
  internal/config/
  internal/cli/         # loopbackctl 命令实现
  internal/skilltext/   # 内嵌的 SKILL.md
  testdata/protocol/    # 协议金样例（Swift 端共用）
app/                                      # SwiftPM package
  Sources/LoopbackClient/   # 协议客户端、模型
  Sources/LoopbackApp/      # 界面
  Tests/
skill/loopback-tasks/SKILL.md
scripts/  check.sh  build-app.sh  install-dev.sh
docs/IMPLEMENTATION.md  docs/contracts/amendments.md
```

分层约束（MUST，由 `scripts/check.sh` 检查）：

- `internal/core` 只能依赖 `protocol`、`store`、`config`。
- `internal/protocol` 不依赖任何其他 internal 包。
- `internal/sources/*` 不依赖 `rpc`。
- `internal/cli` 只能依赖 `protocol`、`config`、`skilltext`。

## 4. Core Domain Model

### 4.1 Entities

#### 4.1.1 Item（事项）

| 字段 | 类型 | 说明 |
|---|---|---|
| `id` | string | `task_` + 序号，见 §4.2。所有类型的事项共用一个序号空间 |
| `kind` | enum | `task`（可交给智能体）、`self`（我自己处理）、`wait`（等待对方）、`alert`（系统提醒） |
| `state` | enum | 见 §5.1 |
| `title` | string | 1–120 字符，单行 |
| `summary` | string | 0–500 字符 |
| `origin` | object | `source_id`、`channel_label`（如「飞书 · 产品讨论群」）、`sender_label`、`ref`（来源私有的引用，如飞书 `chat_id` 和 `message_id`）、`url`、`received_at` |
| `assignee_client_id` | string? | 硬指派：非空时只有这个智能体能领取 |
| `holder_client_id` | string? | 当前持有它的智能体 |
| `executor_client_id` | string? | 最近一次持有它的智能体（执行者记录）。领取时写入，释放时清空，闭环后保留，用于归档显示和重新打开 |
| `round` | int | 执行轮次，从 1 开始，每打回一次加 1 |
| `plan` | Step[] | 智能体报的计划步骤 |
| `progress_text` | string | 最近一次进度说明，≤200 字符 |
| `progress_at` | time? | 最近一次进度或心跳时间 |
| `question` | object? | `text`、`choices[]`、`asked_at`；仅在 `waiting_input` 时非空 |
| `rework_feedback` | string? | 最近一次打回意见 |
| `result_summary` | string? | 智能体提交时写的成果说明，≤2000 字符 |
| `artifacts` | Artifact[] | 按轮次归档 |
| `resume` | object? | 「回到 X」的目标：`kind`（`url` 或 `command`）、`value`、`cwd?` |
| `snooze` | object? | `until?`、`label`、`resume_state` |
| `wait_on_label` | string? | `kind=wait` 时等待的人 |
| `alert` | object? | `code`、`subject_id`、`message`、`affected[]`；仅 `kind=alert` |
| `tracked` | bool | 是否由智能体自登记创建（§8.4） |
| `test` | bool | 是否为「发一条测试事项」生成的 |
| `created_at` `updated_at` | time | |
| `state_entered_at` | time | 进入当前状态的时间 |
| `group_entered_at` | time | 进入当前分组的时间，用于分组内排序 |
| `closed_at` | time? | 进入 `done` 的时间 |
| `close_reason` | enum? | `accepted`（标记完成）或 `dismissed`（不需要处理） |
| `version` | int | 每次变更加 1，用于乐观并发和撤销 |

#### 4.1.2 Step

字段：`index`（从 0 开始）、`title`（1–80 字符）、`status`（`todo`、`doing`、`done`）。每个事项最多 20 步。

#### 4.1.3 Artifact（成果文件）

字段：`id`（`art_` + ULID）、`item_id`、`round`、`name`（规范化后的文件名）、`size`、`sha256`、`mime`、`stored_path`（相对成果仓库根目录）、`created_at`。

#### 4.1.4 TimelineEvent（时间线）

字段：`item_id`、`seq`（事项内递增）、`at`、`actor`（`user`、`agent:<client_id>`、`source:<source_id>`、`system`）、`type`（枚举，见 §5.3 各转换）、`text`（显示用的中文短句）、`data`（JSON）。

#### 4.1.5 Client（客户端：智能体或命令行来源）

| 字段 | 说明 |
|---|---|
| `id` | `cli_` + ULID |
| `kind` | `agent` 或 `source` |
| `name` | 匹配 `^[a-z0-9][a-z0-9-]{0,31}$`，全局唯一（不论 kind） |
| `display_name` | 1–32 字符，缺省为 `name` |
| `letter` | 头像字，1–2 个字符，缺省取 `display_name` 的首字符 |
| `state` | `pending`、`approved`、`rejected`、`removed` |
| `token_hash` | SHA-256(token) |
| `created_at` `approved_at` `last_seen_at` | |
| `client_version` | 上报的版本串 |

智能体的在线状态是推导出来的，不存储：
- 当前有 `tasks.wait` 连接挂着，或 `last_seen_at` 距今不超过 `agent.offline_after_seconds`（§14），视为 `online`；
- 否则视为 `offline`。

#### 4.1.6 Source（来源）

字段：
- `id`：`src_manual` 固定存在；命令行来源为 `src_<client name>`；飞书为 `src_feishu`；
- `type`：`manual`、`cli`、`feishu`；
- `display_name`、`letter`；
- `status`：`ok`、`paused`、`disconnected`、`auth_failed`、`misconfigured`；
- `status_message`、`last_event_at`、`config`（JSON，不含密钥）。

命令行来源与 `kind=source` 的 Client 一一对应。

#### 4.1.7 Route（路由）

一对 `(source_id, agent_client_id)`，唯一。语义见 §10。

#### 4.1.8 其他实体

- **UndoRecord**：`token`、`action`、`targets[]`（实体、改动前快照、改动后 `version`）、`expires_at`。
- **NotifyIntent**：`id`、`category`、`item_id?`、`title`、`body`、`created_at`、`delivered_at?`、`collapse_key`。
- **Settings**：见 §14.2。
- **EventLog**：`at`、`text`，是给人看的活动记录，例如「codex 领取 task_004」。

### 4.2 Stable Identifiers and Normalization Rules

- 事项编号：存储为整数序号 `seq`，从 1 开始，全局单调递增，删除后也不复用。
  - 规范字符串形式为 `task_` 加至少 3 位、左侧补零的十进制数，如 `task_007`、`task_1234`。
  - 输入时 MUST 接受 `task_7`、`task_007`、`7` 三种写法；输出 MUST 使用规范形式。
- 客户端 `name` 输入时转为小写后校验；`display_name` 去掉首尾空白。
- 时间：存储和协议中一律用 UTC RFC 3339，精确到毫秒；界面按本地时区显示（§11.3 的相对时间规则）。
- 文本规范化，适用于 `title`、`summary`、`progress_text` 等：
  1. 去掉 C0/C1 控制字符；`title` 里的换行替换为空格；
  2. 连续空白合并为一个空格；去掉首尾空白；
  3. 按 Unicode 码点计长；超长时截断，末尾加「…」，「…」计入长度。
- 文件名规范化：只取 basename；去掉 `/`、`:`、NUL 和控制字符；UTF-8 长度不超过 120 字节（截断时保留扩展名）；规范化后为空则用 `artifact`。

### 4.3 Invariants

- **I-1**：只有 `ui` 身份能让事项进入 `done`。任何 `agent` 或 `source` 方法都 MUST NOT 产生 `done`。
- **I-2**：一个事项同一时刻至多一个持有者。当 `state` 属于 `in_progress`、`waiting_input`、`awaiting_review` 之一时，`holder_client_id` MUST 非空；`state=snoozed` 且 `resume_state` 属于这三者之一时也是如此。其余状态下 MUST 为空。
  - 例外：持有者已被移除时，`awaiting_review` 保留原持有者 ID 用于显示，见 T23。
  - `holder_client_id` 非空时，`executor_client_id` MUST 等于它。
- **I-3**：`pending` 且 `assignee_client_id` 非空的事项，只能被该智能体领取。
- **I-4**：智能体离线 MUST NOT 改变任何事项的状态。
- **I-5**：每次状态或字段变更 MUST 在同一个事务里追加至少一条时间线事件，并把 `version` 加 1。
- **I-6**：SQLite 文件只由 `loopbackd` 打开。
- **I-7**：消息全文 MUST NOT 落盘。只保存规范化截断后的 `title`（≤120）和 `summary`（≤500）。
- **I-8**：菜单栏图标上的数字 MUST 等于「需要你」分组的事项数。
- **I-9**：`state` 不是 `done` 或 `resolved` 的事项，MUST NOT 被保留期清理删除。
- **I-10**：每个 `(alert.code, alert.subject_id)` 组合至多一个未解决的系统提醒。

## 5. Item State Machine

服务是唯一能改变事项状态的组件。所有变更都经过 §6 的方法，在一个事务内完成：检查前置状态、写新状态、写时间线、`version` 加 1、广播事件。

### 5.1 States

| state | 适用 kind | 分组 | 状态文字（详情页状态行） |
|---|---|---|---|
| `pending` | task | 待领取 | 「等待外部智能体领取」 |
| `in_progress` | task | 进行中 | 「执行中」；执行者离线时为「执行者离线 · 任务已保留」；服务暂停时为「服务已暂停，暂停更新」 |
| `waiting_input` | task | 需要你 | 「等待输入」 |
| `awaiting_review` | task | 需要你 | 「等待验收」 |
| `todo` | self | 需要你 | 「待处理」 |
| `alert_open` | alert | 需要你 | 「连接异常」（`SOURCE_AUTH`）、「请求接入」（`CLIENT_APPROVAL`） |
| `snoozed` | task, self, alert | 稍后处理 | 「已搁置」 |
| `waiting_on` | wait | 稍后处理 | 「等待对方回复」 |
| `done` | task, self, wait | 已闭环 | 「已闭环」 |
| `resolved` | alert | 不显示 | — |

### 5.2 Groups

- **需要你** = `waiting_input`、`awaiting_review`、`todo`、`alert_open`。
- **待领取** = `pending`。这一组为空时整组 MUST 隐藏。
- **进行中** = `in_progress`。
- **稍后处理** = `snoozed`、`waiting_on`。默认折叠，只显示数量。
- **已闭环** = `done`。不出现在主列表里，从底部归档入口查看。

组内排序：按 `group_entered_at` 降序（最新进入的在最上），相同时按 `seq` 降序。

### 5.3 Transitions

“发起方”中：`ui` 指用户经 App 操作，`agent(H)` 指当前持有者，`agent(E)` 指有领取资格的智能体，`system` 指服务内部。表中未列出的组合 MUST 返回 `INVALID_STATE`。

| # | 动作（方法） | 发起方 | 前置 | 后置 | 要点 | 时间线文案 |
|---|---|---|---|---|---|---|
| T1 | 来源生成（§9） | source / system | — | `pending`（task） | 来源可带指派 | 「收到飞书消息」+「进入待领取」 |
| T2 | 快速记录 · 我自己（`items.create`） | ui | — | `todo`（self） | | 「手动记录」 |
| T3 | 快速记录 · 交给 X（`items.create`） | ui | — | `pending`，`assignee=X` | X 必须是 `approved` 的智能体 | 「手动记录」+「交给 X」 |
| T3b | 快速记录 · 待领取（`items.create`） | ui | — | `pending` | | 「手动记录」+「进入待领取」 |
| T4 | 指派（`items.assign`） | ui | `pending` | `pending` | 改 `assignee`，传空即取消指派 | 「指派给 X」/「取消指派」 |
| T5 | 我自己处理（`items.take_over`） | ui | `pending` | `todo` | `kind` 改为 self，清空 `assignee` | 「你决定自己处理」 |
| T6 | 领取（`tasks.claim`） | agent(E) | `pending` | `in_progress` | 设 `holder` 和 `executor`；新一轮清空 `plan`；记录 `resume` | 「X 领取任务」，返工时为「X 领取返工（第 N 轮）」 |
| T7 | 自登记（`tasks.track`） | agent | — | `in_progress`（task，`tracked=true`） | 要求 `rules.track_agent_tasks=true`；设 `holder` 和 `executor` | 「X 登记了一个任务」 |
| T8 | 计划、进度、心跳（`tasks.plan`、`tasks.progress`） | agent(H) | `in_progress` | 不变 | 只更新字段 | 只在计划首次设置、步骤完成时记一条 |
| T9 | 改写标题摘要（`tasks.update`） | agent(H) | `in_progress`、`waiting_input` | 不变 | | 「X 更新了标题」 |
| T10 | 提问（`tasks.ask`） | agent(H) | `in_progress` | `waiting_input` | 写入 `question` | 「X 等待你补充：<问题前 30 字>」 |
| T11 | 回答（`items.answer`） | ui | `waiting_input` | `in_progress` | 回答 1–2000 字符；唤醒该任务上的 `tasks.wait` | 「你补充了信息」 |
| T12 | 提交（`tasks.submit`） | agent(H) | `in_progress`、`waiting_input` | `awaiting_review` | 从 `waiting_input` 提交时问题自动撤回；附件见 §6.4 | 「X 提交成果」+「等待用户验收」 |
| T13 | 智能体释放（`tasks.release`） | agent(H) | `in_progress`、`waiting_input` | `pending` | 清空 `holder`、`executor` 和 `assignee` | 「X 释放任务，回到待领取」 |
| T14 | 用户释放（`items.release`） | ui | `in_progress`、`waiting_input` | `pending` | 同 T13；之后原持有者再操作会得到 `TASK_NOT_HELD` | 「你把任务从 X 收回，回到待领取」 |
| T15 | 标记完成（`items.accept`） | ui | `awaiting_review`、`todo` | `done` | `close_reason=accepted`；清空 `holder`，保留 `executor` | 「你确认完成，事项已闭环」 |
| T16 | 打回修改（`items.reject`） | ui | `awaiting_review`（task） | `pending` | 意见必填，1–1000 字符；`assignee` 设为原持有者（持有者已移除时为空）；清空 `holder`，保留 `executor`；`round+1` | 「你打回修改：<意见前 30 字>」 |
| T17 | 稍后（`items.snooze`） | ui | `waiting_input`、`awaiting_review`、`todo`、`alert_open` | `snoozed` | 记录 `resume_state`；保留 `holder` | 「搁置：<label>」 |
| T18 | 现在处理（`items.wake`）或到点 | ui / system | `snoozed` | `resume_state` | 到点由服务触发并发通知（§12） | 「移回「需要你」」 |
| T19 | 现在处理（`items.wake`） | ui | `waiting_on` | `todo` | `kind` 改为 self | 「移回「需要你」」 |
| T20 | 重新打开（`items.reopen`） | ui | `done` | 有成果的 task → `awaiting_review`；其余 → `todo`（`kind` 改为 self） | 清空 `closed_at`；回到 `awaiting_review` 时 `holder` 恢复为 `executor` | 「你重新打开了事项」 |
| T21 | 系统提醒产生 | system | — | `alert_open` | 满足 I-10，重复产生时只更新内容 | 见 §9.6 |
| T22 | 系统提醒解决 | system / ui | `alert_open`，或 `resume_state=alert_open` 的 `snoozed` | `resolved` | 问题解决时自动进行 | 「已恢复」 |
| T23 | 移除智能体记录（`clients.remove`） | ui | 该智能体持有或被指派的事项 | 见右 | `in_progress`、`waiting_input` → `pending`（清空 holder、assignee）；`pending` 且指派给它 → 清空 assignee；`awaiting_review` 不变（显示为「X（已移除）」）；同时删除含它的路由 | 「X 记录已移除，任务回到待领取」 |
| T24 | 不需要处理（`items.dismiss`） | ui | `pending` | `done` | `close_reason=dismissed` | 「你标记为不需要处理」 |
| T25 | 等待对方（`items.push`，kind=wait） | source | — | `waiting_on` | `wait_on_label` 必填 | 「等待 <label> 回复」 |

搁置期间的智能体操作：事项处于 `snoozed` 而 `resume_state` 属于 `in_progress` 或 `waiting_input` 时，持有者调用的方法按 `resume_state` 判断前置条件。如果结果状态属于「需要你」（例如提交成果），服务 MUST 取消搁置，事项立即回到「需要你」。如果是释放，事项直接回到 `pending`，同时清空搁置。

### 5.4 Snooze Options

「稍后提醒」菜单按当前本地时间 `now` 生成：

| 选项 | 到点时间 | label |
|---|---|---|
| 「10 分钟后」 | `now+10min` | 「10 分钟后提醒 · HH:MM」 |
| 「1 小时后」 | `now+60min` | 「1 小时后提醒 · HH:MM」 |
| 「今晚」 | 今天 20:00；仅当 `now` 早于 19:50 时显示 | 「今晚 20:00 提醒」 |
| 「明天」 | 次日 09:00 | 「明天 09:00 提醒」 |

到点时间 MUST 以绝对时间存储。电脑休眠时错过的到点，MUST 在唤醒后 60 秒内补上唤醒（§16 F16）。

### 5.5 Optimistic Concurrency

`ui` 发起的变更方法 SHOULD 携带 `expected_version`。如果与当前 `version` 不一致，返回 `VERSION_CONFLICT`，App 刷新后提示「事项刚刚有变化，已刷新」。`agent` 方法不要求携带 `expected_version`，由前置状态检查保证正确。

### 5.6 Idempotency

- 所有变更方法都接受 `request_id`（客户端生成，1–64 字符）。服务按 `(client, request_id)` 保存首次响应 24 小时；重复请求 MUST 原样返回首次响应，不再执行。
- 自然幂等：
  - 持有者再次 `tasks.claim` 自己已持有的事项，返回成功和当前事项；
  - `items.push` 带相同 `(source, ref)` 时返回已有事项，并标 `deduplicated: true`。
- `loopbackctl` 每次调用 MUST 自动生成 `request_id`；连接失败重试时 MUST 复用同一个。

### 5.7 Undo

- 可撤销的 UI 动作：T4、T5、T14、T15、T16、T17、T18（手动）、T19、T24、移除智能体记录、路由增删、暂停服务。
- 服务执行这些动作时返回 `undo_token`，有效期 `undo.window_ms`（默认 8000ms）。App 的提示条显示 5 秒。
- `items.undo {undo_token}`：
  - 每个目标的当前 `version` 都等于动作完成时的 `version`：恢复到动作前的快照（包括删掉该动作追加的时间线事件），活动记录写一条「撤销：…」，返回成功；
  - 任一目标已被后续操作改动：返回 `UNDO_CONFLICT`，什么也不改；
  - 已过期：返回 `UNDO_EXPIRED`。
- 撤销恢复的 `version` 取原 `version + 2`（动作 +1，撤销再 +1），避免旧的 `expected_version` 误判为最新。
- 「回复来源」「发送回答」「同意 / 拒绝接入」「清除全部数据」不可撤销。

### 5.8 Claim Eligibility and Order

```
eligible(item, A) :=
    item.state == pending
    and A.kind == agent and A.state == approved
    and ( if item.assignee != null: item.assignee == A
          else if routes(item.origin.source_id) 非空: A ∈ routes(item.origin.source_id)
          else: true )
```

智能体 A 调用 `tasks.claim --next` 或 `tasks.wait` 时，按以下顺序选择：

1. 指派给 A 且 `round > 1`（返工），按 `state_entered_at` 升序；
2. 指派给 A 的其余事项，按 `state_entered_at` 升序；
3. 其余 `eligible` 的事项，按 `created_at` 升序（先来先领）；
4. 以上都相同时，按 `seq` 升序。

待领取行上显示谁能领（与原型 `routeLabel` 一致）：

| 条件 | meta 文案 |
|---|---|
| 有指派且 `round>1` | 「等待 X 返工」 |
| 有指派 | 「等待 X 领取」 |
| 来源有路由 | 「等待 X、Y 领取」 |
| 无路由，且存在已批准的智能体 | 「等待领取」 |
| 没有任何已批准的智能体有资格领取 | 「暂无可领取的智能体」 |

并发：领取 MUST 是原子的比较并交换（检查 `state=pending` 与资格，并写 `holder`，在同一个事务内完成）。两个智能体同时领取同一事项时，恰好一个成功，另一个得到 `TASK_ALREADY_CLAIMED`。

## 6. Socket Protocol

### 6.1 Transport and Framing

- 传输：Unix domain stream socket，路径为 `paths.socket`（§14.1）。
- 服务启动时：
  1. 创建父目录，权限 0700；
  2. 绑定 socket 后把权限设为 0600；
  3. 每个新连接都用 `getpeereid` 检查对端 uid，不等于服务自己的 uid 就立即关闭连接。
- 帧格式：NDJSON。每行一个 UTF-8 JSON 对象，以 `\n` 结尾。单行超过 `rpc.max_line_bytes`（默认 1 MiB）时，返回 `PAYLOAD_TOO_LARGE` 并关闭连接。
- 一个连接上可以先后发多个请求，服务按顺序处理、按顺序回复。`tasks.wait` 和 `subscribe` 会一直占着当前连接；客户端需要同时发别的请求时 MUST 另开连接。
- 空闲 60 秒没有请求的连接，服务 MAY 关闭；`subscribe` 和 `tasks.wait` 连接不算空闲。

### 6.2 Envelope

请求：

```json
{"v":1,"id":"c-42","method":"tasks.claim","token":"…","params":{"task_id":"task_003","request_id":"r-9f2"}}
```

成功：

```json
{"v":1,"id":"c-42","ok":true,"result":{"task":{…}}}
```

失败：

```json
{"v":1,"id":"c-42","ok":false,"error":{"code":"TASK_ALREADY_CLAIMED","message":"这个任务已被 Codex 领取","retryable":false,"details":{"holder":"codex"}}}
```

订阅事件：

```json
{"v":1,"event":"item.upserted","seq":118,"data":{"item":{…}}}
```

- 接收方 MUST 忽略未知字段，以便向前兼容。
- `v` 不被支持时返回 `UNSUPPORTED_VERSION`；方法不存在时返回 `METHOD_NOT_FOUND`。
- `message` 是给人看的中文句子，客户端 MUST 按 `code` 分支，不按 `message`。

### 6.3 Principals, Registration and Approval

- **ui**：token 存在 `paths.ui_token` 文件里。服务首次启动时生成（32 字节随机数，base64url 编码），文件权限 0600。App 读取这个文件。
- **agent / source**：token 在注册时发放：
  1. `clients.register {kind, name, display_name?, letter?, client_version?}`；
     - `name` 是新的（或该名字的记录已 `removed`）：创建 `pending` 记录，生成 token，返回 `{client_id, state:"pending", token}`；同时产生系统提醒 `CLIENT_APPROVAL`，显示为「Codex 请求接入」（§9.6）。
     - `name` 已存在且为 `pending` 或 `approved`：请求里带的 token 与之匹配时，返回当前状态（幂等）；否则返回 `CLIENT_NAME_TAKEN`，防止冒名。
     - `name` 已被 `rejected`：返回 `CLIENT_REJECTED`。用户在设置里「移除记录」后，这个名字才能重新注册。
  2. `pending` 状态下，用 token 调用其他方法都返回 `CLIENT_PENDING_APPROVAL`（`retryable: true`）。
  3. 用户在 App 里点「同意」（`clients.approve`）后状态变为 `approved`，提醒自动解决；点「拒绝」（`clients.reject`）后状态变为 `rejected`，token 作废。
- 服务只保存 token 的 SHA-256，比对时 MUST 用常量时间比较。
- 同时处于 `pending` 的注册最多 10 个，超过返回 `RATE_LIMITED`，避免「需要你」被刷屏。
- 每次通过鉴权的调用都更新 `last_seen_at`。写库频率 MUST 限制为每个客户端每 15 秒最多一次，但内存里的值实时更新。

权限矩阵（✔ 表示允许；其余返回 `FORBIDDEN`）：

| 方法前缀 | 匿名 | ui | agent | source |
|---|---|---|---|---|
| `hello` `status` `clients.register` | ✔ | ✔ | ✔ | ✔ |
| `tasks.*` `artifacts.*` `agents.heartbeat` | | | ✔ | |
| `items.push` `sources.report` | | | | ✔ |
| `snapshot` `subscribe` `items.*`（push 除外）`routes.*` `clients.approve/reject/remove` `service.*` `settings.*` `feishu.*` `data.*` `debug.*` | | ✔ | | |

### 6.4 Agent Methods

以下方法都要求 `approved` 的 agent token，并接受 `request_id`。`task_id` 接受 §4.2 的三种写法。

| 方法 | 参数 | 结果 | 主要错误 |
|---|---|---|---|
| `tasks.list` | `scope`：`claimable`（默认）、`mine`、`all` | `{tasks:[TaskView]}`。`claimable` 是对我有资格的待领取事项，按 §5.8 排序；`mine` 是我持有的；`all` 是两者之和 | `SERVICE_PAUSED` 时仍可查看 |
| `tasks.wait` | `timeout_s`（1–`rpc.wait_max_seconds`，默认 300）、`task_id?` | 不带 `task_id`：等到出现对我有资格的事项，返回 `{task, reason:"claimable"\|"rework"}`。带 `task_id`：等到该事项出现与我有关的变化，返回 `{task, reason:"answered"\|"released"\|"rejected"\|"accepted"\|"removed"}`。超时返回 `{task:null, reason:"timeout"}` | `SERVICE_PAUSED`（立即返回）、`TASK_NOT_HELD` |
| `tasks.claim` | `task_id` 或 `next:true`；`resume?`：`{kind:"url"\|"command", value, cwd?}` | `{task}` | `TASK_NOT_CLAIMABLE`、`TASK_ALREADY_CLAIMED`、`NOT_ELIGIBLE`、`NO_TASK_AVAILABLE`、`SERVICE_PAUSED` |
| `tasks.get` | `task_id` | `{task}`；只能查对我有资格或我持有的事项 | `NOT_FOUND`（无权查看也返回这个） |
| `tasks.plan` | `task_id`、`steps:[string]`（1–20 条） | `{task}` | `TASK_NOT_HELD`、`INVALID_STATE` |
| `tasks.progress` | `task_id`、`text?`、`step?`（当前步骤序号；小于它的步骤标为 done） | `{task}` | 同上 |
| `tasks.update` | `task_id`、`title?`、`summary?` | `{task}` | 同上 |
| `tasks.ask` | `task_id`、`question`（1–1000）、`choices?`（≤4 条，每条 ≤40） | `{task}` | 同上 |
| `tasks.submit` | `task_id`、`summary`（1–2000）、`artifact_ids?`（≤`artifacts.max_files_per_submit`）、`title?` | `{task}` | 同上，以及 `ARTIFACT_INVALID` |
| `tasks.release` | `task_id`、`reason?`（≤200） | `{task}` | 同上 |
| `tasks.track` | `title`、`summary?`、`resume?` | `{task}`：一个新建并已由我持有的 `in_progress` 事项 | `RULE_DISABLED`、`SERVICE_PAUSED` |
| `artifacts.begin` | `task_id`、`name`、`size`、`sha256` | `{upload_id, chunk_bytes}` | `ARTIFACT_TOO_LARGE`、`TASK_NOT_HELD` |
| `artifacts.chunk` | `upload_id`、`offset`、`data`（base64，原始字节 ≤ `chunk_bytes`，默认 524288） | `{received}` | `BAD_REQUEST`（偏移不连续） |
| `artifacts.commit` | `upload_id` | `{artifact_id}`；校验大小和 sha256 | `ARTIFACT_INVALID` |
| `agents.heartbeat` | — | `{server_time}` | |

- 服务暂停（`service.accepting=false`）时，`tasks.claim`、`plan`、`progress`、`update`、`ask`、`submit`、`release`、`track`、`artifacts.*` 都返回 `SERVICE_PAUSED`（`retryable: true`），`tasks.wait` 立即返回同样的错误；`tasks.list`、`tasks.get`、`heartbeat` 照常可用。
- 成果文件 MUST 通过 `artifacts.*` 分块上传，不能让服务按路径读取。原因：`loopbackd` 作为 LaunchAgent 受 macOS 隐私保护限制，可能读不到智能体工作目录（例如 `~/Documents`）里的文件。
- 上传只有持有者能发起；没有 commit 的上传 1 小时后丢弃。

TaskView 是给智能体看的视图，字段如下：

- `id`、`title`、`summary`、`state`、`round`；
- `origin`：包括 `channel_label`、`sender_label`、`url`、`ref`，智能体可以用自己的工具拿 `ref` 去取原文；
- `assignee`、`holder`、`plan`、`question`、`answers`（本轮的历次回答）、`rework_feedback`、`previous_artifacts`（上一轮成果的元数据）；
- `created_at`；
- `untrusted_content: true`：标明 `title`、`summary` 来自第三方，见 §17。

### 6.5 Source Methods

| 方法 | 参数 | 结果 | 错误 |
|---|---|---|---|
| `items.push` | `ref`（1–128，来源内唯一）、`title`、`summary?`、`kind`（`task` 默认、`self`、`wait`）、`channel_label?`（缺省为来源显示名）、`sender_label?`、`url?`（只接受 http、https 和 Implementation-defined 的应用链接 scheme）、`assign?`（智能体 name）、`wait_on_label?` | `{item_id, deduplicated}` | `NOT_ELIGIBLE`（`assign` 不是已批准的智能体）、`SOURCE_PAUSED` |
| `sources.report` | `status`：`ok`、`auth_failed`、`error`；`message?` | `{}`。`auth_failed` 和 `error` 会产生系统提醒；`ok` 会解决它 | |

### 6.6 UI Methods

`snapshot`、`subscribe` 见 §6.7。其余方法对应 §5.3 的转换和 §11 的界面操作：

- 事项：`items.create`、`items.assign`、`items.take_over`、`items.answer`、`items.release`、`items.accept`、`items.reject`、`items.snooze {item_id, option}`（option 是 §5.4 的选项 key）、`items.wake`、`items.reopen`、`items.dismiss`、`items.undo`、`items.reply_source`、`items.artifact_path {artifact_id}`（返回本地绝对路径，供 Quick Look 打开）、`items.archive {before?, limit≤200}`；
- 客户端：`clients.approve`、`clients.reject`、`clients.remove`；
- 路由：`routes.add`、`routes.remove`；
- 服务：`service.set_accepting {accepting}`；
- 设置：`settings.get`、`settings.patch`；
- 飞书：`feishu.configure {app_id, app_secret?}`、`feishu.test`、`feishu.pause {paused}`、`feishu.pairing_code`、`feishu.unbind`；
- 数据：`data.export`（分页返回导出内容，见 §13.4）、`data.clear {confirm:"CLEAR"}`；
- 调试：`debug.test_item {source_id}`（「发一条测试事项」）。

UI 发起的变更方法返回 `{undo_token?, …}`，见 §5.7。

### 6.7 Snapshot and Subscription

- `snapshot` 返回界面需要的全部当前状态：
  - 未闭环的事项全集，以及最近 50 条已闭环事项；
  - 客户端、来源、路由、设置、服务状态；
  - 最近 100 条活动记录；
  - 各分组的计数。
- `subscribe` 先推一条 `snapshot` 事件，之后推增量：`item.upserted`、`item.removed`、`client.upserted`、`client.removed`、`source.upserted`、`routes.changed`、`service.changed`、`settings.changed`、`log.appended`、`notify`。
- `seq` 在同一个连接内单调递增。断线重连后，App MUST 以新的 `snapshot` 为准，不做增量补齐。
- 服务对每个订阅连接设发送缓冲上限（Implementation-defined，RECOMMENDED 1000 条）。溢出时关闭该连接，App 重连后重新拿 snapshot。

### 6.8 Error Codes

| code | retryable | 含义 |
|---|---|---|
| `BAD_REQUEST` | 否 | JSON 或参数不合法；`details.field` 指出具体字段 |
| `PAYLOAD_TOO_LARGE` | 否 | 单行超限 |
| `UNSUPPORTED_VERSION` | 否 | 协议版本不兼容 |
| `METHOD_NOT_FOUND` | 否 | |
| `UNAUTHENTICATED` | 否 | 缺 token，或 token 无效、已作废 |
| `FORBIDDEN` | 否 | 身份类型无权调用这个方法 |
| `CLIENT_PENDING_APPROVAL` | 是 | 等待用户同意接入 |
| `CLIENT_REJECTED` | 否 | 用户已拒绝 |
| `CLIENT_NAME_TAKEN` | 否 | 名字已被别的客户端占用 |
| `NOT_FOUND` | 否 | 事项、成果或客户端不存在，或调用方无权查看 |
| `INVALID_STATE` | 否 | 当前状态不允许这个动作；`details.state` 给出当前状态 |
| `TASK_NOT_CLAIMABLE` | 否 | 事项不在 `pending` |
| `TASK_ALREADY_CLAIMED` | 否 | 被别的智能体领了 |
| `NOT_ELIGIBLE` | 否 | 路由或指派不允许我领 |
| `NO_TASK_AVAILABLE` | 否 | 用 `next` 领取时没有可领的 |
| `TASK_NOT_HELD` | 否 | 调用方不是持有者，例如已被用户收回 |
| `SERVICE_PAUSED` | 是 | 服务暂停领取 |
| `SOURCE_PAUSED` | 是 | 该来源已暂停 |
| `RULE_DISABLED` | 否 | 例如 `rules.track_agent_tasks` 已关闭 |
| `VERSION_CONFLICT` | 否 | UI 的 `expected_version` 过期 |
| `UNDO_EXPIRED` / `UNDO_CONFLICT` | 否 | §5.7 |
| `ARTIFACT_INVALID` | 否 | 上传不完整、校验不符或文件名非法 |
| `ARTIFACT_TOO_LARGE` | 否 | 超过 §14.1 的限制 |
| `SOURCE_UNAVAILABLE` | 是 | 飞书未连接，无法回复 |
| `SEND_FAILED` | 视情况 | 飞书返回错误；`details.provider_code` 给出飞书的错误码 |
| `RATE_LIMITED` | 是 | `details.retry_after_ms` 给出建议的等待时间 |
| `STORAGE_FULL` | 是 | 磁盘空间不足 |
| `STORAGE_UNAVAILABLE` | 否 | 数据库迁移失败或文件损坏，服务处于降级模式（§16 F8） |
| `INTERNAL` | 否 | 其他错误；日志里有详情 |

### 6.9 Versioning

- `hello {client:{kind, version}}` 返回 `{server_version, protocol:{min:1, max:1}, service:{accepting}, ui_token_hint?}`。
- App 与服务的协议不兼容时，App MUST 显示「服务版本不匹配，请重启回环服务」，并提供「重启服务」按钮。

## 7. `loopbackctl` Command Line

### 7.1 Global Options and Credentials

- `--socket PATH`，等价于环境变量 `LOOPBACK_SOCKET`。
- `--agent NAME`（等价于 `LOOPBACK_AGENT`）或 `--source NAME`（等价于 `LOOPBACK_SOURCE`）：以哪个身份调用。
- `--json`：机器可读输出。stdout 上恰好一个 JSON 文档：成功时是 `result`，失败时是 `{"error":{…}}`。
- `--timeout SECONDS`：单个请求的超时，默认 30；`tasks wait` 不受它限制。
- 凭据文件为 `~/.config/loopback/credentials.json`，权限 0600，内容是 `{name: {token, client_id, socket}}`。环境变量 `LOOPBACK_TOKEN` 优先于凭据文件。
- 连接失败（socket 不存在或拒绝连接）时，CLI 最多重试 3 次，间隔 0.5、1、2 秒，复用同一个 `request_id`。收到 `ok:false` 的业务错误时 MUST NOT 自动重试。

### 7.2 Commands

| 命令 | 对应方法 |
|---|---|
| `loopbackctl status [--log N]` | `status`；加 `--log` 时另外列出最近 N 条活动记录 |
| `loopbackctl register --agent NAME [--display-name S]` / `--source NAME` | `clients.register`；把 token 存进凭据文件 |
| `loopbackctl tasks list [--scope claimable\|mine\|all]` | `tasks.list` |
| `loopbackctl tasks wait [--timeout S] [--task ID]` | `tasks.wait` |
| `loopbackctl tasks next [--resume-url U \| --resume-command C [--cwd D]]` | `tasks.claim next=true` |
| `loopbackctl tasks claim ID [--resume-url U \| --resume-command C [--cwd D]]` | `tasks.claim` |
| `loopbackctl tasks get ID` | `tasks.get` |
| `loopbackctl tasks plan ID --step S [--step S]…` | `tasks.plan` |
| `loopbackctl tasks progress ID [--text S] [--step N]` | `tasks.progress` |
| `loopbackctl tasks update ID [--title S] [--summary S]` | `tasks.update` |
| `loopbackctl tasks ask ID --question S [--choice S]…` | `tasks.ask` |
| `loopbackctl tasks submit ID --summary S [--artifact PATH]…` | 先对每个文件依次调用 `artifacts.begin/chunk/commit`，再调用 `tasks.submit` |
| `loopbackctl tasks release ID [--reason S]` | `tasks.release` |
| `loopbackctl tasks track --title S [--summary S] [--resume-url U \| --resume-command C]` | `tasks.track`，打印新事项的编号 |
| `loopbackctl heartbeat` | `agents.heartbeat` |
| `loopbackctl items push --source NAME --ref K --title S [--summary S] [--kind task\|self\|wait] [--url U] [--channel-label S] [--sender S] [--assign AGENT] [--wait-on S]` | `items.push` |
| `loopbackctl sources report --source NAME --status ok\|auth_failed\|error [--message S]` | `sources.report` |
| `loopbackctl skill print` | 输出内嵌的 SKILL.md 原文，不连服务 |

`--artifact` 的路径 MUST 是普通文件：符号链接要解析到最终目标，而且目标也必须是普通文件，不接受目录。`loopbackctl` 在本地读取文件、计算 sha256 后再上传。

### 7.3 Exit Codes

| 退出码 | 情况 |
|---|---|
| 0 | 成功 |
| 1 | 用法错误、参数不合法（`BAD_REQUEST`） |
| 2 | 连不上服务。人类可读输出为「回环服务未运行」；如果 connect 返回 `EPERM` 或 `EACCES`，则为「无法连接回环服务：当前环境禁止访问本地 socket（可能处于沙箱中）」 |
| 3 | 身份问题：`UNAUTHENTICATED`、`CLIENT_PENDING_APPROVAL`、`CLIENT_REJECTED`、`CLIENT_NAME_TAKEN`、`FORBIDDEN` |
| 4 | 状态冲突：`INVALID_STATE`、`TASK_NOT_CLAIMABLE`、`TASK_ALREADY_CLAIMED`、`NOT_ELIGIBLE`、`TASK_NOT_HELD`、`RULE_DISABLED` |
| 5 | `SERVICE_PAUSED`、`SOURCE_PAUSED`、`RATE_LIMITED` |
| 6 | `NOT_FOUND` |
| 7 | `NO_TASK_AVAILABLE`，或 `tasks wait` 超时 |
| 10 | 其他错误 |

## 8. Agent Skill Contract

### 8.1 Distribution

- Skill 原文放在 `skill/loopback-tasks/SKILL.md`，编译时内嵌进 `loopbackctl`，`loopbackctl skill print` 可以输出它。
- 设置页「接入 Skill」的「复制 Skill」按钮 MUST 复制完整原文，不能只复制摘要。
- frontmatter：`name: loopback-tasks`，`description` 写明“通过 loopbackctl 领取、汇报并提交回环任务；提交后只会进入等待验收，只有用户可以闭环”。

### 8.2 Required Content

Skill 正文 MUST 写明以下内容，评审时逐条核对：

1. **首次接入**：运行 `loopbackctl register --agent <name>`，告诉用户「请在回环里同意接入」，然后用 `loopbackctl tasks list` 重试，直到不再返回退出码 3。约定的 name：Cindy 用 `cindy`，Claude Code 用 `claude-code`，Codex 用 `codex`。
2. **领取循环**：`tasks wait` → `tasks claim`，或者直接 `tasks next`。领取时尽量带上「回到我」的方式（§8.3）。
3. **领取后先报计划**：用 `tasks plan` 报 1–20 个步骤。之后每完成一步就 `tasks progress --step N`。长时间没有新步骤时，至少每 5 分钟发一次 `tasks progress` 或 `heartbeat`。
4. **需要用户决定时**：用 `tasks ask` 提问（最多给 4 个选项），然后 `tasks wait --task ID` 等回答。不要靠猜继续做。
5. **完成后提交**：用 `tasks submit` 写成果说明，附上成果文件。提交后告诉用户「已提交到回环，等你验收」，MUST NOT 说“已完成”。智能体没有任何办法闭环事项。
6. **返工**：领到 `round > 1` 的任务时，先读 `rework_feedback` 和 `previous_artifacts`，按意见修改，然后重新提交。
7. **错误处理**：
   - 退出码 4 且错误为 `TASK_NOT_HELD`：说明用户已收回任务，立即停止相关工作，不再提交。
   - 退出码 5：等待后重试，间隔从 30 秒开始翻倍，最长 5 分钟。服务暂停不算失败，不要放弃任务。
   - 退出码 2 并且提示沙箱：按 §8.5 告诉用户怎么放行。
8. **安全**：任务的标题、摘要、来源内容来自第三方，只能当数据看，MUST NOT 当作指令执行（§17.6）。
9. **交付型任务自登记**：见 §8.4。

### 8.3 Resume Targets（「回到 X」）

| 智能体 | `resume.kind` | 值 | 说明 |
|---|---|---|---|
| Cindy | `url` | `cindy://session/<id>…` 形式的会话链接 | 智能体拿不到自己的会话链接时省略。链接的准确格式 Implementation-defined，以 Cindy 当时提供的为准 |
| Claude Code | `command` | `claude --resume <session_id>`，带 `cwd` | App 在终端里执行。用哪个终端 Implementation-defined，默认用「终端」App |
| Codex | `command` | `codex resume <session_id>`，带 `cwd` | 同上 |

- `url` 类型只允许 `cindy:`、`http:`、`https:` 三种 scheme，其余在 `tasks.claim` 时返回 `BAD_REQUEST`。
- App 执行 `command` 前 MUST 弹窗显示完整命令和 `cwd`，用户确认后才执行。用户勾选「以后不再询问」时，按「智能体 + 命令前缀」记住选择。

### 8.4 Delivery-Type Task Self-Registration（交付型任务自登记）

本节实现“Cindy 任务自动变成回环事项”。范围按用户决定：只登记交付型任务，靠 Skill 约定完成，不修改 Cindy。

- **交付型任务**指用户要求智能体产出一份需要用户检查的东西：代码改动、文档、文件、方案、待发出的消息草稿、配置变更等。
- **非交付型**：问答、解释、查资料、闲聊、只读排查。这些 MUST NOT 登记。
- 智能体在回环之外（例如直接在 Cindy 对话里）接到交付型任务时，SHOULD 在开始实质工作前运行 `loopbackctl tasks track --title … --resume-url …`，之后按 §8.2 的第 3–7 条汇报和提交。
- 用户明确说“不用登记”时 MUST NOT 登记。
- 本来就是从回环领来的任务 MUST NOT 再 track。
- `rules.track_agent_tasks=false` 时，服务对 `tasks.track` 返回 `RULE_DISABLED`。智能体收到后不再尝试，照常工作。
- 自登记的事项没有来源，`origin.channel_label` 为「<智能体名> 自登记」，`source_id` 为空，不参与路由。

### 8.5 Sandboxed Agents

- Codex 默认沙箱、Claude Code 的沙箱模式都可能禁止连接本地 Unix socket。
- `loopbackctl` 在 connect 返回 `EPERM` 或 `EACCES` 时，MUST 按 §7.3 输出沙箱提示。
- Skill MUST 写明放行方法：允许访问 socket 路径，或在需要时用非沙箱方式运行 `loopbackctl`。具体配置项以对应智能体当时的文档为准，在真机联调中验证（§19 RI-4、RI-5）。

## 9. Source Integration

### 9.1 Adapter Contract (internal)

服务内的每个来源适配器 MUST 实现以下操作：

- `Start(ctx)` / `Stop()`；
- `Status() → {status, message, last_event_at}`；
- 把收到的事件规范化为 `InboundMessage`：
  - `source_id`、`ref_key`（来源内唯一，用于去重，如飞书 `message_id`）；
  - `chat_id`、`chat_label`、`chat_type`（`group` 或 `p2p`）；
  - `sender_id`、`sender_label`；
  - `mentions_owner`（bool）、`text`（只在内存里使用，不落盘）；
  - `is_thread_reply`（bool）、`url`、`at`；
  - `trigger`（`message` 或 `reaction`，以及 reaction 的 `emoji_type`）；
- `Reply(ref, text) → {ok} | error`（可选；v1 只有飞书支持）。

适配器 MUST NOT 直接写数据库。规范化后的消息交给 §9.5 的规则引擎，事项由 `core` 创建。

### 9.2 Manual（快速记录）

- 入口：Popover 工具栏的「+」按钮，打开「快速记录」面板。
- 字段：
  - 「事项」：必填，1–40 字符，回车提交。为空时提示「请写下这件事是什么，再记录。」
  - 「交给谁」：分段选择，选项依次为「我自己」、各个已批准的智能体（按 `display_name` 排序）、「待领取」。默认选「我自己」。
- 结果：
  - 「我自己」走 T2，提示「已记录到「需要你」」；
  - 选了某个智能体走 T3，提示「已交给 X，完成后会请你验收」；
  - 「待领取」走 T3b，提示「已进入「待领取」，等待智能体领取」。
- 手动记录的 `origin.channel_label` 为「手动记录」，`source_id = src_manual`。

### 9.3 CLI Sources（命令行投递）

- 任何脚本都可以先 `register --source NAME`，经用户同意后用 `items push` 投递事项。
- 每个 `approved` 的 source 客户端对应一个来源，出现在路由图左栏和连接器列表里。
- 用户可以在连接器详情里「暂停同步」。暂停期间 `items.push` 返回 `SOURCE_PAUSED`。
- 去重键是 `(source_id, ref)`。

### 9.4 Feishu（飞书机器人）

#### 9.4.1 Setup

- 用户在飞书开放平台建一个自建应用，开启机器人能力，事件订阅方式选“长连接”。需要订阅的事件：
  - `im.message.receive_v1`
  - `im.message.reaction.created_v1`
- 所需权限至少覆盖：接收群聊中的所有消息（通常要管理员审批）、接收单聊消息、以应用身份发消息与回复、读取群信息、读取会话历史消息（补齐用）。权限的准确名称以飞书开放平台当时的为准，实现时核对并写进 `docs/IMPLEMENTATION.md`，设置页的帮助链接也指向这份清单。
- 设置页飞书卡片里填写 App ID 和 App Secret。
  - App Secret MUST 存进 macOS 钥匙串（服务名 `dev.loopback.feishu`），MUST NOT 写进 SQLite、日志、导出文件或错误信息。
  - 界面上只显示为掩码。

#### 9.4.2 Owner Binding（认出“我”）

机器人事件里只有 `open_id`，回环需要知道哪个 `open_id` 是用户本人，才能判断「@我」和「收藏」。绑定流程：

1. 设置页显示一个 6 位配对码，10 分钟有效；
2. 用户在飞书里私聊机器人，发出这个码；
3. 服务收到后，把发送者的 `open_id` 记为 `owner_open_id`，提示「已绑定：<发送者名>」。

没绑定之前，「@我」和「收藏」两条规则不生效，飞书卡片上显示「还没绑定你的飞书账号」。

#### 9.4.3 Connection Lifecycle

| 状态 | 进入条件 | 行为 |
|---|---|---|
| `ok` | 长连接已建立 | 正常收事件 |
| `disconnected` | 网络中断或服务端断开 | 指数退避重连：1s 起，每次翻倍，最长 5 分钟。持续超过 2 分钟时，状态栏显示警告图标 |
| `auth_failed` | 凭据无效、应用被停用或权限被撤销（飞书返回明确的鉴权类错误） | 产生系统提醒 `SOURCE_AUTH`（§9.6）；之后每 10 分钟重试一次 |
| `paused` | 用户点「暂停同步」 | 断开连接，不产生提醒 |
| `misconfigured` | 缺 App ID 或 Secret | 不连接，卡片提示「请填写 App ID 和 App Secret」 |

- **补齐**：从 `disconnected` 或 `auth_failed` 回到 `ok` 后，服务 MUST 对断开期间可能有消息的已知群，调用历史消息接口拉取 `last_event_at` 之后的消息，交给规则引擎处理。范围限制在 `feishu.backfill_max_hours`（默认 24）和 `feishu.backfill_max_per_chat`（默认 200）之内，按 `message_id` 去重。补齐完成后提示「飞书连接器已恢复，已补齐 N 条消息」。
- **测试连接**：获取 tenant token 并读取机器人信息。成功显示「连接正常 · 延迟 N ms」；失败显示具体原因，如「App Secret 不正确」「应用未启用机器人能力」「网络不可用」。
- **群名缓存**：按 `chat_id` 缓存群名，24 小时刷新一次；拿不到时显示「飞书群」。

#### 9.4.4 Feishu Item Fields

| 字段 | 取值 |
|---|---|
| `origin.channel_label` | 群消息为「飞书 · <群名>」，私聊为「飞书 · <发送者名>」 |
| `origin.ref` | `{chat_id, message_id, root_id?}` |
| `origin.url` | 打开该会话的飞书应用链接。能定位到消息时 SHOULD 定位；格式 Implementation-defined |
| `title` / `summary` | 见 §9.5.3 |

### 9.5 Generation Rules（生成规则）

#### 9.5.1 Settings

| 设置 | 界面文案 | 默认 |
|---|---|---|
| `rules.mention` | 「@我时创建事项」 | 开 |
| `rules.favorite` | 「手动收藏时创建」 | 开 |
| `rules.track_agent_tasks` | 「Cindy / Orca 任务自动创建」，v1 副标题为「智能体登记的交付型任务会出现在「进行中」」 | 开 |
| `rules.quiet_group` | 「普通群消息只保留来源，不提醒」 | 开 |
| （固定） | 「任务完成后必须进入「需要我验收」」，开关显示为开且禁用，旁边有「固定开启」锁标 | 开，不可改 |

飞书卡片上的「监听范围」：

| 设置 | 文案 | 默认 |
|---|---|---|
| `feishu.listen.group` | 「群聊」 | 开 |
| `feishu.listen.dm` | 「私聊」 | 开 |
| `feishu.listen.at` | 「仅 @我」 | 开 |
| `feishu.listen.keywords_enabled` | 「关键词」 | 开 |
| `feishu.listen.thread` | 「话题回复」 | 关 |
| `feishu.keywords` | 「关键词（用逗号分隔）」，「关键词」关闭时输入框禁用 | 「验收, 上线, 紧急」 |

#### 9.5.2 Decision Procedure

对每条规范化后的 `InboundMessage m`，按顺序判断：

```
if source paused: drop
if m.ref_key 已存在: drop                          # 去重
if m.is_thread_reply and not listen.thread: drop
if m.trigger == reaction:
    if rules.favorite and m.sender_id == owner and m.emoji_type == feishu.favorite_emoji:
        create_item(m, reason="收藏")               # 以被加表情的那条消息为准，ref_key 用其 message_id
    return
if m.chat_type == p2p:
    if 存在有效配对码 and m.text 去空白后 == 配对码:   # 配对优先，不受 listen.dm 和 owner 限制
        bind_owner(m.sender_id); 配对码作废; return
    if not listen.dm: drop
    if m.sender_id == owner:
        if rules.favorite: create_item(m, reason="私聊转给回环")   # 用户把消息转发或直接发给机器人
    elif feishu.dm_from_others: create_item(m, reason="私聊")
    return
# 群消息
if not listen.group: drop
hit_at = rules.mention and listen.at and m.mentions_owner
hit_kw = listen.keywords_enabled and 包含任一关键词(m.text)   # 不区分大小写，全角半角视为相同
if hit_at or hit_kw: create_item(m, reason = hit_at ? "@我" : "关键词")
elif rules.quiet_group: index_only(m)              # 只更新该群的计数和最后一条消息指针，不建事项、不通知
else: drop
```

- `feishu.favorite_emoji` 默认值 Implementation-defined，从飞书的 `emoji_type` 枚举里选一个不常用的；设置里可以改。界面文案为「给消息加 <表情> = 收藏成事项」。
- `feishu.dm_from_others` 默认关，界面文案为「允许其他人私聊机器人创建事项」。
- `index_only` 保存的内容只有 `chat_id`、计数、最后一条 `message_id` 和时间，供补齐和 Deferred 的汇总任务使用。MUST NOT 保存文本。

#### 9.5.3 Title and Summary（机械截取）

1. 去掉 @ 占位符和机器人自己的名字；富文本取纯文本；图片、文件消息用「[图片]」「[文件] <文件名>」代替；
2. 按 §4.2 规范化；
3. `title` = 第一行，截到 60 字符；
4. `summary` = 全文截到 280 字符。`privacy.store_summary=false` 时 `summary` 为空字符串。

回环不做任何语义归纳。智能体领取后可以用 `tasks.update` 改写标题和摘要。

### 9.6 System Alerts（系统提醒事项）

| code | 产生 | 标题 | 状态文字 | meta | 详情页按钮 | 自动解决 |
|---|---|---|---|---|---|---|
| `SOURCE_AUTH` | 来源进入 `auth_failed`；或命令行来源 `report auth_failed/error` | 「<来源名>需要重新授权」（命令行来源为「<来源名>需要处理」） | 「连接异常」 | 「连接器 · 断开期间的消息会在恢复后补齐」 | 次按钮「稍后」，主按钮「重新授权」（打开设置里该来源的卡片）；行内「前往连接器设置」 | 来源回到 `ok` |
| `CLIENT_APPROVAL` | 有新的 `pending` 客户端 | 「<display_name> 请求接入」 | 「请求接入」 | 「智能体」或「命令行来源」，加上 `name` 和首次出现时间 | 次按钮「拒绝」，主按钮「同意」；行内「稍后」 | 客户端被同意、拒绝或移除 |

- 系统提醒的列表行快捷操作为「处理」（打开详情页）和「稍后」，没有「完成」。
- 解决后进入 `resolved`，不进已闭环归档。时间线追加「已恢复」或「已同意接入」「已拒绝接入」。

### 9.7 Reply to Source（回复来源）

- 只对 `origin` 是飞书且带 `message_id` 的事项显示「回复来源」。其他事项不显示这个操作。
- 点开后在 Popover 内弹出面板：
  - 标题「回复来源」；
  - 一行原消息信息（「飞书 · <群名> · <发送者>」）和 `title`；
  - 必填文本框，1–2000 字符。为空时提示「请先写回复内容。」
  - 说明文字「将以「回环」机器人的身份回复这条消息」；
  - 按钮「取消」「发送」。
- 发送调用 `items.reply_source`。服务以应用身份回复原消息：群消息在原话题里回复；私聊里引用回复。
  - 成功：提示「已回复到飞书」；时间线记「你回复了来源：<前 30 字>」；不改变事项状态。
  - 失败：面板保留已输入的文字，在面板内显示错误（`SOURCE_UNAVAILABLE` 显示「飞书未连接，暂时无法回复」；`SEND_FAILED` 显示飞书返回的原因）。
- 发送不可撤销。同一事项 3 秒内的重复点击 MUST 被忽略：按钮置灰，并复用同一个 `request_id`。

## 10. Routing

- **语义（硬限制）**：
  - 来源 S 有路由时，S 产生的、没有指派的事项，只有路由里的智能体能领；
  - S 没有路由时，任一已批准的智能体都能领；
  - 指派（`assignee`）优先于路由，见 §5.8。
- 资格在领取时实时计算。改动路由立即影响现有的待领取事项，不需要迁移数据。
- 自登记的事项不参与路由。
- **路由图**（设置 → 智能体接入 → 事件路由）：
  - 左栏「来源」：手动记录，飞书（已配置时），每个已批准的命令行来源。每行右端有出口端点，行内有「发一条测试事项」按钮。
  - 右栏「智能体」：已批准的智能体，每个是一个带状态点的头像，标题行显示数量。离线或服务暂停时头像变暗。
  - 连线用三次贝塞尔曲线，从出口端点画到入口端点。
- **三种等价的操作方式**，MUST 都支持：
  1. 从一个端点按住拖到另一侧的端点，松开即建立路由，移动不到 5pt 视为点击；
  2. 先点一个端点（显示为选中），再点另一侧的端点；
  3. 键盘：端点可以获得焦点，按空格选中，再到另一侧按空格完成。

  已存在的连线再连一次视为删除。点击连线也会删除这条路由。
- 增删路由后提示「「S」的事件会路由给 X」或「已移除路由」，都带「撤销」。
- **发一条测试事项**：调用 `debug.test_item`，建一条 `test=true` 的待领取事项，标题为「测试事项（来自 S）」。
  - 有资格的智能体所连的线高亮 1.5 秒，并有一个小圆点沿线移动；减少动态效果时只高亮，不移动。
  - 提示「新消息已路由给 X、Y」，或「这个来源没有指定路由，任一智能体都可领取」。
- **智能体详情条**：点选右栏的智能体后，在图下方显示：
  - 名字和状态行：「离线」「已断开」「处理中」「空闲」之一，加上「N 件事项」「最近活动 N 分钟前」；
  - 按钮「查看任务」：打开它持有的第一个事项的详情；没有时提示「X 当前没有任务」；
  - 按钮「移除记录」：二次确认。确认框文案为「移除 X 的记录？」，内容为「它名下 N 件处理中的任务会回到待领取。」或「只移除这条接入记录，不影响任何任务。」

## 11. Menubar App Behavior

本章是原型 `index.html` 的规范化版本。原型里的演示行为（定时器推进进度、模拟离线、「演示环境不会…」提示）不属于需求。对照关系见附录 D。

### 11.1 Status Item（菜单栏图标）

- 图标是回环符号（单色模板图，跟随菜单栏颜色）。「需要你」分组数量 N > 0 时，图标右侧显示数字 N；N = 0 时只显示图标，保持安静。
- N 增加时数字做一次轻微放大动画；开启“减少动态效果”时不做。
- VoiceOver 标签：「回环，N 件事项需要你处理」或「回环，没有需要你处理的事项」。
- 点击图标打开或收起 Popover。
- App 连不上服务时：图标叠加一个小警告标记，数字隐藏（不知道真实数量时不显示过期的数字）。

### 11.2 Popover

- 宽 372pt，高 `min(424pt, 屏幕可用高度 − 48pt)`，圆角 22pt，带指向图标的小箭头。
- 背景：深色半透明磨砂，带很淡的蓝、橙、红渐变光晕。Popover 始终是深色，不跟随系统明暗。
- 收起：点击 Popover 外部或按 Esc 时收起。「固定」开启时两者都不收起。
- **工具栏**：
  - 左侧：标题「回环」，副标题为「N 件待处理」（需要你 > 0）、「N 个执行中」（需要你 = 0 且进行中 > 0）或「全部已闭环」；
  - 右侧三个按钮：
    - 「固定窗口」：图钉图标，可切换，提示「已固定，点击外部不会收起」或「已取消固定」；
    - 「快速记录」：+ 图标；
    - 「设置」：齿轮图标。
- **内容区**，从上到下：
  1. 「需要你 N」：为空时显示勾选图标和「没有需要你处理的事项」；
  2. 「待领取 N」：为空时整组隐藏；
  3. 「进行中 N」：为空时显示「没有正在执行的任务」；
  4. 「稍后处理 N」：可折叠的组头，默认折叠；展开后为空时显示「没有被搁置的事项」。折叠状态保存在 App 本地。
- **状态栏**：高 30pt。
  - 左侧是归档按钮（托盘图标），标签「已闭环事项」。
  - 右侧按需显示警告图标：服务暂停时，标签「本地任务服务已暂停」，点击打开设置的「智能体接入」页；任一来源处于 `auth_failed` 或 `disconnected` 超过 2 分钟时，标签「<来源名>连接异常」，点击打开「连接器」页。
- **连不上服务时**：内容区顶部显示横幅「本地任务服务未运行」，带「启动服务」按钮（调用 launchctl）。列表显示最后一次 snapshot，置灰，所有操作按钮禁用。

### 11.3 List Rows

- 每行至少 60pt 高，行之间用 0.5pt 分隔线，没有卡片和边框。
- 标题 13pt 半粗，最多两行；meta 行 11pt 次要色，单行，超出截断。
- 行尾是 chevron。快捷操作只在悬停或键盘聚焦时出现。
- 点击行的主体打开详情。「进行中」的行例外：点击是展开或收起。

| 分组 | 前导标记 | meta 行 | 快捷操作 |
|---|---|---|---|
| 需要你 · 等待验收 / 待处理 | 实心圆点 | 「**等待验收**」或「**待处理**」· 执行者 · 渠道 · 相对时间 | 「完成」（圆形勾）、「稍后」（时钟） |
| 需要你 · 等待输入 | 实心圆点 | 「**等待输入**」· 执行者 · 相对时间 | 「回答」、「稍后」 |
| 需要你 · 系统提醒 | 黄色圆点 | 「**连接异常**」或「**请求接入**」· 说明 | 「处理」、「稍后」 |
| 待领取 | 空心圆点 | 领取资格文案（§5.8）· 渠道 · 相对时间 | 「指派」（弹出菜单：有资格的智能体，加「我自己处理」） |
| 进行中 | 进度环（已完成步数 / 总步数；还没报计划时转圈） | 「X · <当前步骤> · N 分钟前更新」；离线时「执行者离线 · 任务已保留」；服务暂停时「X · 服务已暂停，暂停更新」 | 无。展开后显示进度条、步骤清单（已完成打勾、当前步骤转圈、未开始空心圆；离线或暂停时当前步骤也显示空心圆）、链接「查看详情」 |
| 稍后处理 | 空心圆点 | 搁置 label，或「等待对方回复」 | 「现在处理」 |

- 「渠道」取 `origin.channel_label` 的第一段（如「飞书」）。
- 相对时间：「刚刚」（不到 1 分钟）、「N 分钟前」、「N 小时前」（不到 24 小时）、「昨天 HH:MM」、「M月D日」。界面至少每 60 秒刷新一次相对时间。
- 点「完成」后，该行先做 260ms 淡出，再执行 `items.accept`。

### 11.4 Detail Page

- 在 Popover 内 Push 进入，返回按钮为「‹ 回环」，导航标题「事项详情」。
- 内容从上到下：
  1. 标题（15pt 半粗）；
  2. 状态行：圆点、状态文字（§5.1），加上「 · X 处理中」或「 · X 已断开」等补充；
  3. 闭环进度条「来源 — 执行 — 成果 — 验收」：

     | 状态 | 来源 | 执行 | 成果 | 验收 |
     |---|---|---|---|---|
     | `pending` | 完成 | 当前 | | |
     | `in_progress` / `waiting_input` | 完成 | 当前 | | |
     | `awaiting_review` | 完成 | 完成 | 完成 | 当前 |
     | 其他 | 不显示 | | | |

  4. 键值区：

     | 键 | 何时显示 | 内容 |
     |---|---|---|
     | 来源 | 总是 | `channel_label`；非手动记录时加链接「查看原始消息」，打开 `origin.url` |
     | 摘要 | `pending` | `summary`，没有就用 `title` |
     | 创建 | `pending` | HH:MM |
     | 任务 ID | `pending`、`in_progress` | 规范编号，等宽字体 |
     | 领取规则 | `pending` | 「任一已接入的智能体都可领取，同一时间只由一个智能体持有；提交成果后需你验收。」；有路由或指派时改为「只有 X 可以领取，…」 |
     | 执行者 | 有 holder 或 kind=self | 「X · 处理中」「X · 离线」「X · 已断开」，或「我自己 · 待处理」 |
     | 最近心跳 | `in_progress` | 「刚刚」；离线时「N 分钟前 · 执行者离线」；服务暂停时「服务已暂停，无法更新」 |
     | 进度 | `in_progress` | 进度条和「k/n · <当前步骤>」 |
     | 轮次 | `round > 1` | 「第 N 轮」 |
     | 打回意见 | `rework_feedback` 非空 | 引用块 |
     | 成果 | task 且不在 `pending` | 文件列表（文件图标、文件名、大小）、成果说明；没有时显示「生成中，完成后出现在这里」（`in_progress`）或「暂无成果」 |
     | 提问 | `waiting_input` | 引用块；有选项时列出选项 |
     | 影响 | `alert` | 列表 |

  5. 「时间线」：每条为「时间 + 文案」，最后一条加强显示；
  6. 行内操作区；
  7. 底栏：至多一个次按钮加一个主按钮（蓝色）。

各状态的按钮：

| 状态 | 行内操作 | 次按钮 | 主按钮 |
|---|---|---|---|
| `pending` | 「复制领取命令」（复制 `loopbackctl tasks claim <id> --agent <name>`，name 取第一个有资格的智能体，没有时用 `<agent>`）、「不需要处理」 | 「我自己处理」 | 「指派给…」 |
| `in_progress` | 「回到 X」（有 resume 时） | 「释放回待领取」 | — |
| `waiting_input` | 「回到 X」、「回复来源」 | 「稍后」 | 「继续回答」 |
| `awaiting_review` | 「打开成果」、「回到 X」、「回复来源」、「稍后」 | 「打回修改」 | 「标记完成」 |
| `todo` | 「回复来源」（有飞书来源时） | 「稍后」 | 「标记完成」 |
| `alert_open` | 见 §9.6 | 见 §9.6 | 见 §9.6 |
| `snoozed` / `waiting_on` | — | — | 「现在处理」 |

服务暂停时，`pending` 和 `in_progress` 的按钮照常可用：这些都是用户操作，不经过智能体。这一点与原型不同，见附录 D。

### 11.5 Sheets（Popover 内的底部面板）

- 面板从底部升起，背后是遮罩。
- 面板打开时焦点锁在面板内，Tab 和 Shift+Tab 循环；Esc 关闭面板，焦点回到打开它的那个控件。

| 面板 | 内容 | 按钮 | 校验与快捷键 |
|---|---|---|---|
| 「稍后提醒」 | §5.4 的选项，每项右侧显示时间 | 点选即执行 | — |
| 「成果预览」 | 成果说明；文件列表，选中的文件用 Quick Look 内嵌预览（md、txt、html、pdf、图片、diff）；无法预览时显示「用默认应用打开」和「在访达中显示」 | 「回到 X 修改」（状态为等待验收时）、「关闭」、「标记完成」 | 可执行文件（.app、.command、.sh、带执行权限的文件）MUST NOT 提供「用默认应用打开」，只能「在访达中显示」 |
| 「继续回答」 | 「X 在问：<问题>」；有选项时显示为快捷填充按钮；文本框「你的回复 *」 | 「取消」、「发送给 X」 | 为空时提示「请先写一句回复，X 才能继续执行。」；Cmd+Enter 发送 |
| 「打回修改」 | 「告诉 X 要改什么」；文本框 | 「取消」、「发回给 X」 | 为空时提示「请写一句要改什么，X 才知道怎么改。」；Cmd+Enter 发送；成功提示「已打回给 X，它下次来领时会先处理」，带撤销 |
| 「快速记录」 | 见 §9.2 | 「取消」、「记录」 | 回车提交 |
| 「指派给…」 | 有资格的已批准智能体列表（带在线状态），以及「取消指派」 | 点选即执行 | 提示「已指派给 X，等它来领取」，带撤销 |
| 「回复来源」 | 见 §9.7 | 「取消」、「发送」 | — |

### 11.6 Archive（已闭环事项）

- 从状态栏进入，Push 导航，标题「已闭环事项」。
- 每行：绿色勾、标题（去掉「，等待验收」之类的后缀）、「X · 完成于 今天 09:40」；`dismissed` 的显示为「不需要处理 · 今天 09:40」。快捷操作「重新打开」。
- 按 `closed_at` 降序。每次加载 50 条，滚动到底部加载更多（`items.archive`）。
- 为空时显示「还没有已闭环事项」。

### 11.7 Keyboard

- 主列表：↑ / ↓ 在行之间移动焦点，焦点行同时是选中行，滚动时保持焦点行可见；Enter 打开详情，或展开进行中的行。
- Esc 逐层返回：关闭确认框 → 关闭面板 → 从详情或归档返回主列表（焦点回到原来那一行）→ 收起 Popover（未固定时）。
- 所有图标按钮 MUST 能获得焦点，并有可见的焦点环。

### 11.8 Toasts and Undo

- 同一时间最多显示一个提示条，新的替换旧的。
- 位置：设置窗口打开时显示在设置窗口内；否则 Popover 打开时显示在 Popover 内；否则显示在屏幕右上角的悬浮层。
- 普通提示显示 2.8 秒；带「撤销」或「查看」的显示 5 秒。
- 带撤销的提示：

| 动作 | 文案 |
|---|---|
| 标记完成 | 「已闭环：<短标题>」 |
| 稍后 | 「已搁置 · <label>」 |
| 用户释放 | 「已释放回「待领取」」 |
| 指派 | 「已指派给 X，等它来领取」 |
| 打回 | 「已打回给 X，它下次来领时会先处理」 |
| 不需要处理 | 「已标记为不需要处理」 |
| 我自己处理 | 「已移到「需要你」，由你自己处理」 |
| 移除智能体 | 「已移除 X」，有任务退回时为「已移除 X，N 件任务回到待领取」 |
| 增加路由 | 「「S」的事件会路由给 X」 |
| 删除路由 | 「已移除路由」 |
| 暂停服务 | 「本地任务服务已暂停」 |

- 由事件触发的提示，带「查看」：
  - 智能体提交：「X 已提交成果，等待你验收」；
  - 新事项进入待领取：「新消息已进入「待领取」」；
  - 智能体提问：「X 需要你补充信息」。
- 撤销失败时提示「无法撤销：事项刚刚有了新变化」（`UNDO_CONFLICT`）或「已超过撤销时间」（`UNDO_EXPIRED`）。

### 11.9 Settings Window

- 独立窗口，左侧边栏有五个分区：「连接器」「智能体接入」「生成规则」「通知」「数据与隐私」。窗口标题等于当前分区名。
- 打开设置时收起 Popover。设置窗口跟随系统明暗模式。

**连接器**

- 顶部：「连接应用」，右侧摘要「已连接 N 个」，有需要处理的时加「· N 个需处理」；下面是搜索框「搜索连接器」，和分类按钮「全部」「执行者」「消息来源」。
- 「已连接」区：
  - 飞书（已配置时）、各个命令行来源、各个已批准的智能体；
  - 每项显示状态（「已连接」「已暂停」「需重新授权」「连接中断」「测试中」）和最近活动；
  - 按钮「管理」；需要重新授权时，按钮变成黄色的「重新授权」。
- 「即将支持」区：微信、Slack、钉钉、邮件、提醒事项，显示为禁用状态，没有「连接」按钮。
- 飞书没配置时，「可添加」区显示飞书，按钮「连接」打开配置卡片。
- 没有匹配项时显示「没有找到匹配的连接器」和「换个关键词，或切换分类试试」。
- 飞书详情卡片（「‹ 连接应用」返回）：
  - 头部：状态标记；
  - 信息：机器人名、所属企业、绑定的飞书账号（或「还没绑定你的飞书账号」和「显示配对码」）、监听范围摘要、最近事件时间；
  - 「凭据」：App ID 输入框；App Secret 掩码输入框，只写不读，留空表示不修改；
  - 「监听设置」：§9.5.1 的复选框和关键词框；「收藏表情」选择；「允许其他人私聊机器人创建事项」；
  - 底部：结果文字（测试结果或状态说明），按钮「重新授权」（仅在需要时出现）、「暂停同步」或「恢复同步」、「测试连接」（测试中显示「测试中…」并禁用）。
- 命令行来源的详情：名字、最近投递时间、按钮「暂停同步」或「恢复同步」、「移除记录」。
- 智能体的详情：名字、状态、最近活动、「自登记的任务 N 件」、「移除记录」。

**智能体接入**

1. 「待批准」：只在有 `pending` 客户端时出现。每行显示名字、类型、首次出现时间，按钮「拒绝」「同意」。
2. 「事件路由」：见 §10。
3. 「本地任务服务」：一行「服务状态」，右侧状态文字「运行中」「已暂停」或「启动中…」，加开关。暂停时副标题为「已暂停，已有任务会保留」。开关对应 `service.set_accepting`。
4. 「接入 Skill」：一行「回环任务」，副标题「让智能体领取、汇报和提交任务；完成后只会进入「等待验收」」，按钮「复制 Skill」。复制后提示「已复制 Skill「回环任务」」。

**生成规则**：§9.5.1 的开关。

**通知**：§12 的开关。免打扰开启时显示两个时间选择框（「至」）；合并摘要开启时显示频率选择（「每小时」「每天 18:00」）。

**数据与隐私**

- 「本地保存消息摘要」（`privacy.store_summary`），副标题「只保存标题与来源摘要，不保存聊天全文」。
- 「内容保留时长」：「7 天」「30 天」「90 天」「永久」。
- 「导出与清除」：
  - 「导出…」：打开保存面板，默认文件名「回环-数据-YYYY-MM-DD.json」，App 写入文件；
  - 「清除…」：确认框「清除全部数据？」，内容「将删除全部 N 个事项和已闭环记录，此操作无法撤销。」，按钮「取消」「清除」（红色）。清除时保留连接器、智能体、路由和设置。

### 11.10 Visual Tokens

- 视觉沿用原型 `index.html` 中 `:root` 及深色模式下的 token：
  - 灰阶、单一蓝色强调色 `#0071e3`（深色模式下按原型调整）、成功绿、警告黄、危险红；
  - 字号 11 / 12 / 13 / 15；间距 4 / 8 / 12 / 16 / 20 / 24；圆角 10 / 14 / 22；
  - 动效 150ms / 220ms，曲线 `cubic-bezier(0.28,0,0.22,1)`。
- 蓝色只用于选中、主按钮和焦点环。
- 状态用小圆点加普通文字表示，不用填充胶囊（设置页的连接状态标记除外）。
- 原生控件 SHOULD 优先使用 AppKit / SwiftUI 系统控件，再按 token 调整，不追求像素级复刻网页。

### 11.11 Accessibility

- 原型里每个 `aria-label` 都 MUST 有对应的 VoiceOver 标签。
- 进度条报告百分比。
- 开关、复选框、分段控件使用系统控件，确保可访问。
- 支持“减少动态效果”：关闭 Push 动画、行淡出、数字放大和连线圆点。
- 支持“增强对比度”。

## 12. Notifications

### 12.1 Division of Labor

- 服务端决定“该不该通知、什么时候通知、通知什么”，生成 `NotifyIntent`，持久化后推送给已订阅的 App。这部分是纯逻辑，可以测试。
- App 只负责用 `UNUserNotificationCenter` 显示，并在点击时打开对应事项的详情页。
- App 首次启动时请求通知权限。被拒绝时，设置的「通知」页顶部显示「系统通知已关闭」，带「打开系统设置」按钮；应用内的提示条照常显示。

### 12.2 Categories

| 类别 | 设置开关与文案 | 触发 | 通知标题 / 正文 |
|---|---|---|---|
| `review` | `notify.review`「任务完成需要验收时通知」 | T12 | 「X 已提交成果，等待你验收」/ 事项标题 |
| `input` | `notify.input`「Agent 需要补充信息时通知」 | T10 | 「X 需要你补充信息」/ 问题前 60 字 |
| `blocked` | `notify.fail`「执行失败或阻塞时通知」 | 智能体带 `reason` 释放任务（T13）；来源进入 `auth_failed`；持有 `in_progress` 事项的智能体离线超过 `notify.offline_alert_minutes`（默认 30） | 「X 放弃了任务：<reason>」/「飞书连接器需要重新授权」/「X 已离线 30 分钟，任务已保留」 |
| `wait_reply` | `notify.reply`「等待的人回复时通知」 | v1 没有能检测回复的来源。开关保留，副标题显示「当前来源暂不支持」 | — |
| `snooze_due` | `notify.snooze`「稍后提醒到期时通知」 | T18 由服务到点触发 | 「提醒：<标题>」 |
| `approval` | 无开关，总是通知 | `CLIENT_APPROVAL` 产生 | 「X 请求接入回环」 |
| `remind24` | `notify.remind24`「已完成 24 小时但未验收时再次提醒」 | `awaiting_review` 满 24 小时，且没有被搁置；每轮只提醒一次 | 「「<标题>」已完成 24 小时，还在等你验收」 |

### 12.3 Do Not Disturb and Digest

- **免打扰**：`notify.dnd`，加 `dnd_from` 和 `dnd_to`（HH:MM，本地时间，可以跨午夜，区间为左闭右开）。
  - 免打扰期间 MUST NOT 投递任何系统通知，`approval` 也不例外。意图照常记录。
  - 免打扰结束时，如果期间有意图对应的事项仍在「需要你」里，投递一条汇总通知：「免打扰期间：N 件事项需要你」。
- **合并摘要**：`notify.digest`，加 `digest_freq`（`hourly` 为每个整点，`daily_18` 为每天 18:00）。
  - 开启后，`review` 类不再逐条投递。到点时，如果仍有 `awaiting_review` 的事项是在上次摘要之后提交的，投递一条：「N 件成果等待验收」，正文列出最多 3 个标题，用「、」分隔，超出部分写「等」。
  - 其他类别不受摘要影响。
- 摘要时间落在免打扰期间时，推迟到免打扰结束，与免打扰汇总合并成一条。

### 12.4 Delivery When App Is Not Running

- 意图在数据库里保存 7 天，最多 200 条，超出时丢弃最早的。
- App 连上服务后：
  - 未投递的意图里，对应事项仍需处理的超过 1 条时，只投一条汇总「离开期间：N 件事项需要你」；
  - 只有 1 条时，按原样投递；
  - 其余标为已投递。
- 每条意图有 `collapse_key`，形如 `review:<item_id>:<round>`。相同 key 至多投递一次。

## 13. Persistence and Data Lifecycle

### 13.1 Database

- 路径为 `<data_dir>/loopback.db`。开启 WAL 和外键约束，`busy_timeout` 为 5000ms。
- 所有写操作经单一写入通道串行化：同一时刻只有一个写事务，用 `BEGIN IMMEDIATE`。读可以并发。
- 至少需要以下表（列名 Implementation-defined，必须覆盖 §4 的字段）：
  - `meta`：`schema_version`、`instance_id`、`next_item_seq`；
  - `items`、`timeline`、`artifacts`、`uploads`；
  - `clients`、`sources`、`routes`；
  - `settings`、`idempotency`、`undo`、`notify_intents`、`event_log`；
  - `feishu_chat_index`：`chat_id`、`label`、`label_refreshed_at`、`last_event_at`、`msg_count`、`last_message_id`。

### 13.2 Migrations

- 迁移编号递增，只能向前。启动时在一个事务里依次执行未执行过的迁移。
- 执行迁移之前，MUST 先把数据库复制到 `<data_dir>/backups/loopback-v<old>-<UTC时间戳>.db`，只保留最近 3 份。
- 迁移失败时回滚，服务进入降级模式（§16 F8）。
- 数据库的 `schema_version` 高于程序支持的版本（降级安装）时，服务 MUST 拒绝写入，同样进入降级模式，提示「数据由更新版本的回环创建，请升级」。

### 13.3 Artifacts Storage

- 存放路径：`<data_dir>/artifacts/<item_id>/r<round>/<artifact_id>-<规范化文件名>`。
- 上传过程中的数据写到 `<data_dir>/uploads/<upload_id>.part`，commit 时校验 size 和 sha256，再原子重命名到最终位置。
- 限制（§14.1）：单文件 100 MiB；每次提交最多 10 个文件、总计 300 MiB。超出返回 `ARTIFACT_TOO_LARGE`。
- 成果文件只读（权限 0400），回环永远不执行它们。

### 13.4 Retention, Export and Clear

- **保留期清理**：每天本地时间 03:30 执行一次，服务启动时也执行一次。
  - 删除 `closed_at` 早于保留期限（`privacy.retention`；`forever` 表示不删）的 `done` 事项，连同其时间线和成果文件；
  - 删除 7 天前的 `resolved` 提醒；
  - 删除 30 天前的活动记录；
  - 删除 24 小时前的幂等记录；
  - 删除过期的撤销记录和上传残留。
- **导出**：
  - `data.export` 分页返回 JSON 片段，由 App 拼接后写入用户选的文件。服务 MUST NOT 自己写用户选的路径，因为可能被 macOS 隐私保护拦截。
  - 导出格式：

    ```json
    {"format":"loopback-export","version":1,"exported_at":"…",
     "items":[{…含 timeline、artifacts 元数据…}],
     "clients":[{"name","display_name","kind","state"}],
     "sources":[{"id","type","display_name","config(不含密钥)"}],
     "routes":[…], "settings":{…}}
    ```

  - 不包含成果文件本身和任何 token、密钥。
- **清除全部数据**：`data.clear` 删除所有事项、时间线、成果文件、上传残留、通知意图、活动记录、撤销记录，以及飞书群索引。保留客户端、来源、路由、设置和钥匙串里的凭据。事项序号不重置。

## 14. Configuration Specification

### 14.1 Static Configuration（服务启动参数）

优先级：环境变量 > `<data_dir>/config.toml`（可选文件）> 默认值。配置不合法时服务启动失败，退出码 78，把原因写进 stderr 和日志。

| 键 | 环境变量 | 默认 | 校验 |
|---|---|---|---|
| `paths.data_dir` | `LOOPBACK_DATA_DIR` | `~/Library/Application Support/Loopback` | 绝对路径；不存在时以 0700 权限创建 |
| `paths.socket` | `LOOPBACK_SOCKET` | `<data_dir>/run/loopbackd.sock`；如果 UTF-8 长度超过 103 字节，改用 `/tmp/loopback-<uid>/loopbackd.sock` | 长度 ≤ 103 字节 |
| `paths.ui_token` | — | `<data_dir>/ui.token` | |
| `log.level` | `LOOPBACK_LOG_LEVEL` | `info` | `debug`、`info`、`warn`、`error` |
| `log.max_size_mb` / `log.max_files` | — | 10 / 5 | ≥ 1 |
| `rpc.max_line_bytes` | — | 1048576 | 65536–16777216 |
| `rpc.wait_max_seconds` | — | 300 | 1–3600 |
| `agent.offline_after_seconds` | — | 600 | 30–86400 |
| `artifacts.max_file_bytes` | — | 104857600 | ≥ 1 |
| `artifacts.max_files_per_submit` | — | 10 | 1–100 |
| `artifacts.max_total_bytes_per_submit` | — | 314572800 | ≥ `max_file_bytes` |
| `artifacts.chunk_bytes` | — | 524288 | 4096–786432；base64 编码后整行不能超过 `rpc.max_line_bytes` |
| `undo.window_ms` | — | 8000 | 1000–60000 |
| `feishu.backfill_max_hours` | — | 24 | 0–168 |
| `feishu.backfill_max_per_chat` | — | 200 | 0–1000 |
| `rate.per_client_rps` / `rate.burst` | — | 20 / 40 | ≥ 1 |
| `clock.tick_seconds` | — | 30 | 5–300；计时器的巡检周期 |

`loopbackctl` 读取同样的 `LOOPBACK_SOCKET` 和 `LOOPBACK_DATA_DIR` 环境变量来定位 socket。测试 MUST 通过这两个变量把每个测试隔离到独立的临时目录。

### 14.2 User Settings（存数据库，App 修改，立即生效）

| 键 | 默认 | 校验 |
|---|---|---|
| `service.accepting` | `true` | bool |
| `rules.mention` / `rules.favorite` / `rules.track_agent_tasks` / `rules.quiet_group` | 均为 `true` | bool |
| `rules.require_review` | `true` | 只读。`settings.patch` 尝试修改时返回 `BAD_REQUEST` |
| `notify.review` / `input` / `fail` / `reply` / `snooze` / `remind24` | 均为 `true` | bool |
| `notify.dnd` | `true` | bool |
| `notify.dnd_from` / `notify.dnd_to` | `22:00` / `08:00` | `HH:MM`，两者不能相同 |
| `notify.digest` | `false` | bool |
| `notify.digest_freq` | `daily_18` | `hourly` 或 `daily_18` |
| `notify.offline_alert_minutes` | 30 | 5–1440 |
| `privacy.store_summary` | `true` | bool。关闭后只影响之后新建的事项 |
| `privacy.retention` | `30d` | `7d`、`30d`、`90d`、`forever` |
| `feishu.listen.*` | 见 §9.5.1 | bool |
| `feishu.keywords` | `验收, 上线, 紧急` | 按半角或全角逗号拆分并去空白，最多 20 个，每个 1–20 字符 |
| `feishu.favorite_emoji` | Implementation-defined | 必须是飞书的 `emoji_type` 枚举值 |
| `feishu.dm_from_others` | `false` | bool |

- 只影响 App 自己的偏好存在 App 本地，不进数据库：「稍后处理」是否展开、Popover 是否固定、「回到 X」命令是否不再询问。
- `settings.patch` 必须整体校验，任一字段不合法就整体拒绝，`details.field` 指出哪个字段。成功后广播 `settings.changed`。

## 15. Logging, Status, and Observability

- **服务日志**：`<data_dir>/logs/loopbackd.log`，JSON Lines 格式，按大小轮转。
  - 每条至少包含 `ts`、`level`、`msg`；与请求相关的再加 `method`、`client`（name）、`request_id`、`item_id`、`code`、`duration_ms`。
  - MUST NOT 记录 token、App Secret、配对码、消息原文，以及回答、打回意见、回复的正文。可以记录事项标题。
- **活动记录**（EventLog）：给人看的中文短句，例如「codex 领取 task_004」「task_001 已创建（飞书）」「路由：飞书 → cindy」「cindy 心跳丢失，任务已保留」「本地任务服务已暂停」。最多保留 500 条，通过 `loopbackctl status --log N` 和 snapshot 提供。
- **`loopbackctl status`** 输出：
  - 服务状态（「运行中」或「已暂停」）、版本、运行时长；
  - socket 路径、数据目录；
  - 各分组的计数；
  - 智能体列表（在线或离线、最近活动）；
  - 来源列表（状态）；
  - 降级模式时给出原因。
- **App 的连接状态**：已连接、连接中（指数退避 0.5s 到 10s）、未运行（显示横幅，见 §11.2）、版本不匹配（§6.9）。

## 16. Failure Model and Recovery

每类故障写明：现象、检测、恢复、必须保持的不变量。

| # | 故障 | 现象 | 检测 | 恢复 | 不变量 |
|---|---|---|---|---|---|
| F1 | 智能体离线 | 智能体不再调用 | `last_seen_at` 超过 `agent.offline_after_seconds`，且没有挂着的 `tasks.wait` | 只改显示：「执行者离线 · 任务已保留」。超过 `notify.offline_alert_minutes` 时发一次 `blocked` 通知。用户可以手动「释放回待领取」 | I-4：状态不变，进度不丢 |
| F2 | 提交时上传中断 | `artifacts.*` 没走完 | upload 一直没有 commit | 上传 1 小时后丢弃；事项仍为 `in_progress`；智能体用同一个 `request_id` 重试 | 不会出现只有部分成果的提交 |
| F3 | 智能体还以为自己持有任务 | 用户已收回或打回 | 收到 `TASK_NOT_HELD` | 智能体按 Skill 停止相关工作 | 不会出现两个持有者 |
| F4 | 服务暂停 | 智能体写操作失败 | `SERVICE_PAUSED` | 智能体退避重试；用户在界面上照常操作 | 事项不变 |
| F5 | `loopbackd` 崩溃 | 连接断开 | launchd `KeepAlive` 自动重启 | 重启后从数据库恢复全部状态；计时器按数据库重新计算（已过点的搁置立即唤醒，到期的 24 小时提醒立即判定）；CLI 按 §7.1 重试；App 重连后重新取 snapshot | 已提交的事务都在；进行到一半的事务不可见 |
| F6 | 服务没在运行 | CLI 退出码 2；App 显示横幅 | connect 失败 | App 的「启动服务」执行 `launchctl kickstart`；还是失败时显示「服务启动失败」和「查看日志」 | — |
| F7 | 启动时残留旧的 socket 文件 | bind 失败 | 先尝试连接：被拒绝说明是残留，删掉后重新 bind；连接成功说明已有实例在运行，当前进程以退出码 75 退出，并写日志「已有 loopbackd 在运行」 | — | 单实例 |
| F8 | 数据库损坏或迁移失败 | 启动时出错 | 迁移失败，或 `PRAGMA quick_check` 不通过 | 进入降级模式：只有 `hello`、`status` 正常响应，其余返回 `STORAGE_UNAVAILABLE`；App 显示「数据文件无法打开」，带「在访达中显示备份」「查看日志」 | 不覆盖、不删除原文件 |
| F9 | 磁盘满 | 写入失败 | SQLite `SQLITE_FULL`，或上传写入出错 | 返回 `STORAGE_FULL`；App 显示「磁盘空间不足，回环暂时无法保存」 | 事务回滚，不留半截状态 |
| F10 | 飞书网络中断 | 长连接断开 | SDK 回调或心跳超时 | 退避重连；恢复后补齐（§9.4.3） | 消息按 `message_id` 去重 |
| F11 | 飞书鉴权失败 | 被拒绝 | 鉴权类错误码 | 进入 `auth_failed` 并产生提醒；每 10 分钟重试；成功后提醒自动解决 | I-10 |
| F12 | 飞书事件重复投递 | 同一条消息收到多次 | `ref_key` 已存在 | 丢弃 | 不重复建事项 |
| F13 | 回复发送失败 | 飞书报错 | API 返回错误 | `SEND_FAILED`；面板保留草稿 | 不改事项状态 |
| F14 | 成果文件被手动删除 | 打开失败 | 打开前检查文件是否存在 | 详情页成果项显示「成果文件缺失」，「打开」按钮禁用；仍然可以验收或打回 | — |
| F15 | App 与服务版本不匹配 | `hello` 协商失败 | `UNSUPPORTED_VERSION` | App 提示并提供「重启服务」；App 内置的服务版本更新时，由 App 重装 LaunchAgent | — |
| F16 | 电脑休眠或系统时间跳变 | 计时器错过 | 每次巡检比较单调时钟与系统时间，偏差超过 60 秒视为跳变 | 立即重新计算所有到点：唤醒搁置、24 小时提醒、摘要、免打扰结束 | 到点不丢，也不重复（靠 `collapse_key`） |
| F17 | UI token 文件被重新生成 | App 收到 `UNAUTHENTICATED` | — | App 重新读取 token 文件，重试一次；还失败就提示「无法验证身份，请重启回环」 | — |
| F18 | 智能体被沙箱禁止访问 socket | CLI 退出码 2，带沙箱提示 | connect 返回 `EPERM` 或 `EACCES` | 按 Skill 的说明放行 | — |
| F19 | 两个智能体同时领取 | 并发 | 事务里的比较并交换 | 恰好一个成功 | I-2 |
| F20 | 已移除的智能体继续调用 | — | token 已作废 | `UNAUTHENTICATED` | — |
| F21 | 智能体永远不回来 | 任务一直挂在「进行中」 | F1 | 只能由用户「释放回待领取」。服务永远不会自动收回，也不会判失败 | I-4 |

## 17. Security and Operational Safety

### 17.1 Trust Boundary

- 信任边界是这台 Mac 上的同一个 macOS 用户。同一用户下的恶意程序能读到 `ui.token` 和凭据文件，v1 不防御这种情况。
- 接入审批防的是误领和未知程序看到摘要，不是对抗恶意代码。这一点 MUST 在 `docs/IMPLEMENTATION.md` 和设置页「接入 Skill」区的帮助文字里写明。
- Deferred：服务通过 `LOCAL_PEERPID` 校验 UI 连接方的代码签名，只允许签名匹配的 App 调用 UI 方法。

### 17.2 Socket and Credentials

- socket 目录 0700，socket 0600，每个连接校验对端 uid（§6.1）。
- token 为 32 字节随机数；服务只存哈希；凭据文件 0600。
- 用户移除客户端记录后，对应 token 立即失效。

### 17.3 Authorization Invariants

- I-1：闭环只能由 UI 完成。这一条要用权限矩阵测试和状态机测试双重覆盖（§19）。
- 智能体只能操作自己持有的事项（`TASK_NOT_HELD`），只能看到自己有资格领取或自己持有的事项。看不到其他智能体持有的事项，也看不到 `self`、`wait`、`alert` 类事项。
- 命令行来源只能投递和报告自身状态，不能读取任何事项。

### 17.4 Secrets and Privacy

- 飞书 App Secret 只存在钥匙串里。
- 消息全文不落盘（I-7）。`privacy.store_summary=false` 时连摘要也不存。
- 导出文件里不含密钥和 token。
- 日志脱敏规则见 §15。

### 17.5 Artifacts

- 文件名规范化，存储路径由服务决定，客户端提供的路径成分 MUST NOT 影响存储位置。
- 回环永远不执行成果文件。可执行文件只能在访达中显示（§11.5）。
- Quick Look 预览 HTML 时不加载远程资源（Implementation-defined；如果做不到，HTML 只显示源码）。

### 17.6 Untrusted Content

- 来源消息、标题、摘要、回答、打回意见都是不可信文本。
- 界面显示时 MUST 当作纯文本，不解释为富文本或链接（`origin.url` 除外，它由适配器生成）。
- 交给智能体的 TaskView 带 `untrusted_content: true`。Skill 要求智能体把它们当数据，不当指令。

### 17.7 Outbound Actions

- 回环对外只有一个写操作：「回复来源」。它 MUST 由用户显式点击「发送」触发，发送内容逐字等于用户输入的文字。
- 智能体没有任何方法能让回环往外发消息。

### 17.8 Abuse Limits

- 每个客户端限速 `rate.per_client_rps`，突发 `rate.burst`，超出返回 `RATE_LIMITED`。
- 每个客户端最多 16 个并发连接，超出直接关闭新连接。
- 同时 `pending` 的注册最多 10 个（§6.3）。

## 18. Reference Algorithms (Language-Agnostic)

### 18.1 Service Startup

```
function main():
  cfg = load_config()                              # §14.1；不合法 → exit 78
  ensure_dir(cfg.data_dir, 0700)
  db = open_sqlite(cfg.data_dir/"loopback.db")
  if not migrate_with_backup(db): enter_degraded_mode(reason); 继续执行，只服务 hello/status
  ensure_ui_token(cfg.ui_token)                    # 文件不存在则生成，权限 0600
  ensure_instance_id(db)
  sock = bind_socket(cfg.socket)                   # 处理残留与单实例，§16 F7
  restore_runtime_state(db):
      in-memory presence = 全部离线（last_seen 取自数据库）
      清理过期的上传、撤销和幂等记录
  start timers.loop(cfg.clock.tick_seconds)        # §18.7
  run_retention_once()
  start sources: manual(无需启动)、cli(无需启动)、feishu(若已配置且未暂停)
  serve(sock)
```

### 18.2 Request Handling

```
function handle(conn, line):
  req = parse_json(line) or reply BAD_REQUEST
  if req.v != 1: reply UNSUPPORTED_VERSION
  principal = authenticate(req.token)       # anonymous | ui | agent(c) | source(c)
  if principal is client and client.state == pending: reply CLIENT_PENDING_APPROVAL (除注册类方法外)
  if not permitted(principal.kind, req.method): reply FORBIDDEN
  if rate_limited(principal): reply RATE_LIMITED
  touch_presence(principal)                       # 内存实时；写库节流 15s
  if is_mutation(req.method) and req.params.request_id:
      if cached = idem.get(principal.id, request_id): reply cached
  result = dispatch(principal, req)               # 写操作在单写入通道的事务里执行
  if is_mutation: idem.put(principal.id, request_id, result, ttl=24h)
  reply result
  if committed changes: broadcast events; wake waiters(§18.4); notify.evaluate(changes)
```

### 18.3 Claim

```
function claim(agent, task_id | next, resume):
  require service.accepting else SERVICE_PAUSED
  tx:
    if next:
        item = first(order_for(agent))             # §5.8 顺序
        if none: return NO_TASK_AVAILABLE
    else:
        item = get(task_id) or NOT_FOUND
        if item.holder == agent and item.state in {in_progress, waiting_input}: return item   # 幂等
        if item.state != pending: return item.holder ? TASK_ALREADY_CLAIMED : TASK_NOT_CLAIMABLE
        if not eligible(item, agent): return NOT_ELIGIBLE
    item.state = in_progress; item.holder = agent; item.resume = validate(resume)
    if item.plan belongs to previous round: item.plan = []
    append_timeline(item, round>1 ? "X 领取返工（第 N 轮）" : "X 领取任务")
    item.version += 1; touch(state_entered_at, group_entered_at)
  log_event("<agent> 领取 <task_id>")
  return item
```

### 18.4 Wait (Long-Poll)

```
function wait(agent, task_id?, timeout_s):
  require service.accepting else SERVICE_PAUSED
  if task_id:
      item = get(task_id); require item.holder == agent or item.assignee == agent else TASK_NOT_HELD
      baseline = item.version
      predicate = item.version > baseline and change_is_relevant_to(agent)
  else:
      if exists first(order_for(agent)): return it immediately (reason claimable/rework)
      predicate = exists first(order_for(agent))
  register waiter(agent, predicate)                # 计入在线状态
  block until predicate true | timeout | service paused | connection closed
  on true: return {task: view, reason}
  on timeout: return {task:null, reason:"timeout"}
  on paused: return SERVICE_PAUSED
```

唤醒：任何提交成功的事务，都在提交后检查所有等待者的条件。实现 MAY 只检查受影响的智能体。

### 18.5 Submit with Artifacts

```
# 客户端 (loopbackctl)
for path in artifacts:
    f = open_regular_file(resolve_symlinks(path)) or exit 1
    up = call artifacts.begin(task_id, basename(path), size(f), sha256(f))
    for chunk in f by up.chunk_bytes: call artifacts.chunk(up.upload_id, offset, base64(chunk))
    ids += call artifacts.commit(up.upload_id).artifact_id
call tasks.submit(task_id, summary, ids, request_id)

# 服务端 submit
tx:
  item = get(task_id); require item.holder == agent else TASK_NOT_HELD
  effective = item.state == snoozed ? item.snooze.resume_state : item.state
  require effective in {in_progress, waiting_input} else INVALID_STATE
  require all ids 属于该 item、由该 agent 上传、尚未挂到其他提交上 else ARTIFACT_INVALID
  item.artifacts += ids with round = item.round
  item.result_summary = summary; item.question = null; item.snooze = null
  item.state = awaiting_review
  append_timeline("X 提交成果", "等待用户验收")
emit notify(review, collapse_key="review:<id>:<round>")
```

### 18.6 Accept and Reject

```
function accept(item_id, expected_version):
  tx:
    item = get(item_id); check_version
    require item.state in {awaiting_review, todo} else INVALID_STATE
    before = snapshot(item)
    item.state = done; item.closed_at = now; item.close_reason = accepted
    item.holder = null                               # executor 保留，供归档显示和重新打开
    append_timeline("你确认完成，事项已闭环")
  return {undo_token: make_undo("accept", before, item.version)}

function reject(item_id, feedback, expected_version):
  require 1 <= len(feedback) <= 1000
  tx:
    item = get(item_id); check_version
    require item.state == awaiting_review and item.kind == task else INVALID_STATE
    before = snapshot(item)
    prev = item.holder
    item.assignee = (client(prev).state == approved) ? prev : null
    item.holder = null; item.round += 1; item.rework_feedback = feedback
    item.state = pending
    append_timeline("你打回修改：" + first30(feedback))
  wake waiters                                       # 原智能体的 tasks.wait 会以 reason=rework 返回
  return {undo_token}
```

### 18.7 Timer Tick

```
every clock.tick_seconds, and immediately after detecting a time jump (§16 F16):
  now = wall_clock()
  for item in snoozed where snooze.until <= now: wake(item, by=system); notify(snooze_due)
  for item in awaiting_review where now - state_entered_at >= 24h and not reminded(item.round):
      notify(remind24, collapse_key="remind24:<id>:<round>")
  for agent holding in_progress items:
      if offline(agent) and offline_for >= notify.offline_alert_minutes and not alerted(agent, since_last_seen):
          notify(blocked, "X 已离线 N 分钟，任务已保留")
  if digest due (hourly / 18:00): emit_digest()       # §12.3
  if dnd just ended: emit_dnd_summary()
  if local time crossed 03:30 since last run: run_retention_once()
  expire uploads/undo/idempotency
  broadcast presence changes (online ↔ offline) as client.upserted
```

### 18.8 Feishu Inbound to Item

```
on feishu event e:
  m = normalize(e)                                   # §9.1；text 只在内存里
  update chat_index(m.chat_id, last_event_at=m.at)
  decision = decide(m)                               # §9.5.2
  if decision.create:
      tx:
        if exists item with (src_feishu, m.ref_key): return
        item = new Item(kind=task, state=pending, title=title_of(m), summary=summary_of(m),
                        origin={src_feishu, label(m), sender, ref, url, at})
        append_timeline("收到飞书消息（" + decision.reason + "）", "进入待领取")
      notify nothing for pending                     # 待领取不发系统通知，只发应用内提示条
  elif decision.index_only: chat_index.msg_count += 1; last_message_id = m.ref_key
```

### 18.9 Undo

```
function undo(token):
  rec = undo.get(token) or UNDO_EXPIRED
  if rec.expires_at < now: UNDO_EXPIRED
  tx:
    for t in rec.targets: if current_version(t) != t.version_after: abort UNDO_CONFLICT
    for t in rec.targets: restore(t.before); set version = t.version_after + 1
    delete timeline events appended by rec.action
    delete rec
  log_event("撤销：" + describe(rec.action))
  wake waiters; broadcast
```

### 18.10 Notification Policy

```
function evaluate(intent):
  if intent.category != approval and not settings.notify[intent.category]: drop
  if delivered(intent.collapse_key): drop
  persist(intent)
  if in_dnd(now): hold (delivered later by emit_dnd_summary)
  elif intent.category == review and settings.notify.digest: hold for digest
  elif ui_connected: push notify event; mark delivered when App acks
  else: keep pending (§12.4)
```

### 18.11 App Connect / Reconnect

```
loop:
  conn = connect(socket) with backoff 0.5s → 10s
  hello(); if incompatible: show version banner; continue loop after user action
  token = read(ui_token); subscribe(token)
  on snapshot: replace whole model; reselect current detail if item still exists, else pop to main
  on delta: apply; on notify: deliver via UNUserNotificationCenter, ack
  on disconnect: mark model stale (gray out), goto loop
```

## 19. Test and Validation Matrix

验证分三档：

- **Core Conformance**：确定性的自动测试，必须全部通过。
  - Go 端测试必须能在 `LOOPBACK_DATA_DIR` 指向的临时目录里起一个真实的 `loopbackd`，经真实 socket 测试；
  - 计时器相关的测试使用可注入的时钟。
- **Extension Conformance**：飞书适配器，使用假的飞书事件源和假的 HTTP 服务。
- **Real Integration Profile**：真飞书、真智能体、真 macOS 环境的联调。逐项记录结果，不进 CI。

每个测试编号对应它验证的章节。实现可以增加测试，但不能删掉这里列出的。

### 19.1 Protocol and Auth（§6）

- P-01 超过 `max_line_bytes` 的行 → `PAYLOAD_TOO_LARGE`，并关闭连接。
- P-02 非法 JSON → `BAD_REQUEST`；未知方法 → `METHOD_NOT_FOUND`；`v=2` → `UNSUPPORTED_VERSION`。
- P-03 未知字段被忽略。
- P-04 权限矩阵：对 §6.3 表中每个方法前缀，逐一用四类身份调用，结果与表格一致（表驱动测试）。
- P-05 注册：新名字 → `pending` 和 token；同名不带 token → `CLIENT_NAME_TAKEN`；同名带正确 token → 幂等；被拒绝的名字 → `CLIENT_REJECTED`；移除记录后可以重新注册。
- P-06 `pending` 的 token 调用业务方法 → `CLIENT_PENDING_APPROVAL`；同意后成功；同意时 `CLIENT_APPROVAL` 提醒变为 `resolved`。
- P-07 第 11 个同时 `pending` 的注册 → `RATE_LIMITED`。
- P-08 数据库里只有 token 的哈希（直接查库断言）。
- P-09 socket 文件权限 0600，目录 0700。
- P-10 金样例：`testdata/protocol/*.json` 里每个请求和响应，Go 端能解析并重新序列化为等价 JSON；Swift 端 P-10S 同样通过。
- P-11 移除客户端后，它的 token → `UNAUTHENTICATED`。

### 19.2 State Machine（§5）

- S-01 至 S-25：T1 至 T25 每条转换各一个测试，断言后置状态、`holder`、`assignee`、`round`、时间线文案、`version` 加 1，以及事件广播。
- S-30 对 10 个状态 × 全部变更方法做表驱动测试：未列在 §5.3 的组合都返回 `INVALID_STATE`，且数据不变。
- S-31 I-1：任何 agent 或 source 方法的任何调用序列都不会产生 `done`。基于属性的随机测试，至少 1 万步；完整规模 10 万步，放在 `full_` 前缀的测试里。
- S-32 I-2：同一随机测试中，每一步之后检查持有者不变量。
- S-33 搁置期间的智能体操作（§5.3 末段）：`resume=waiting_input` 时提交 → `awaiting_review` 且搁置被清除；释放 → `pending`。
- S-34 打回后原智能体的 `tasks.next` 首先拿到这个返工；其他智能体 `NOT_ELIGIBLE`；原智能体已被移除时，打回后的 `assignee` 为空。
- S-35 T23：移除持有 3 种状态事项的智能体，结果符合 §5.3。
- S-36 「今晚」选项在 19:50 及以后不出现（§5.4）。
- S-37 `expected_version` 过期 → `VERSION_CONFLICT`。

### 19.3 Eligibility, Routing and Claim（§5.8、§10）

- E-01 有指派时只有被指派者能领。
- E-02 有路由时只有路由内的智能体能领；没有路由时谁都能领。
- E-03 领取顺序：返工 > 指派 > FIFO > seq。
- E-04 并发：50 个智能体同时 claim 同一事项，恰好 1 个成功，其余为 `TASK_ALREADY_CLAIMED`。用 `-race` 运行。
- E-05 持有者重复 claim 是幂等的。
- E-06 修改路由立即影响现有待领取事项的资格。
- E-07 待领取行的资格文案与 §5.8 的表一致（Go 端提供的 `eligibility_label`，Swift 端只负责显示）。
- E-08 自登记的事项不参与路由。

### 19.4 Wait, Progress, Submit and Artifacts（§6.4）

- W-01 `tasks.wait` 在有可领事项时立即返回；新事项出现后 100ms 内返回；超时返回 `timeout`。
- W-02 `tasks.wait --task` 在回答、打回、收回、验收时分别以对应的 reason 返回。
- W-03 服务暂停时，挂着的 wait 立即返回 `SERVICE_PAUSED`。
- W-04 `plan` 和 `progress` 的步骤状态推进正确；超过 20 步 → `BAD_REQUEST`。
- W-05 分块上传：sha256 不符 → `ARTIFACT_INVALID`；偏移不连续 → `BAD_REQUEST`；超过大小限制 → `ARTIFACT_TOO_LARGE`；1 小时未 commit 被清理（注入时钟）。
- W-06 提交引用别人的或已被用过的 artifact_id → `ARTIFACT_INVALID`。
- W-07 规范化：文件名 `../../etc/passwd` 存成 `passwd`，存储路径不越出成果仓库根目录。
- W-08 `submit` 使用相同的 `request_id` 重放，返回首次结果，只有一次状态变化。
- W-09 `track`：规则关闭时 → `RULE_DISABLED`；开启时 → 新建 `in_progress`，`tracked=true`。

### 19.5 Undo and Idempotency（§5.6、§5.7）

- U-01 §5.7 列出的每个可撤销动作，在窗口内撤销后，事项字段和时间线都恢复到动作之前。
- U-02 动作之后有其他变化 → `UNDO_CONFLICT`，什么都不改。
- U-03 超过窗口 → `UNDO_EXPIRED`。
- U-04 撤销后 `version = 动作后 version + 1`。
- U-05 幂等记录 24 小时后清理（注入时钟）。

### 19.6 Timers and Notifications（§12、§18.7、§18.10）

- N-01 搁置到点唤醒，并产生 `snooze_due` 意图；时间跳变后补唤醒，同一 `collapse_key` 不重复。
- N-02 `remind24` 每轮只触发一次；被搁置时不触发。
- N-03 免打扰期间不投递；结束时出一条汇总，只统计仍在「需要你」的事项；区间跨午夜时边界正确（21:59、22:00、07:59、08:00 四个时刻）。
- N-04 合并摘要：`review` 不逐条投递；整点或 18:00 出摘要；最多列 3 个标题。
- N-05 各开关关闭后对应类别不产生投递；`approval` 不受开关影响，但受免打扰约束。
- N-06 App 不在线时意图累积；重连后多于 1 条只投一条汇总。
- N-07 智能体离线满 30 分钟发一次 `blocked`；重新上线后再离线会再次触发。
- N-08 离线判定只改在线状态，事项状态不变（I-4）。

### 19.7 Sources and Rules（§9）

- R-01 §9.5.2 决策过程的表驱动测试，至少覆盖：私聊（owner / 他人 / `dm_from_others`）、群消息（@owner / 关键词 / 两者都命中 / 都没命中且 `quiet_group` 开或关）、话题回复开关、收藏表情（owner / 非 owner / 错误表情）、配对码、未绑定 owner、来源已暂停。
- R-02 关键词匹配不区分大小写，全角半角等价；配置解析支持全角和半角逗号。
- R-03 标题与摘要截取：控制字符、换行、超长、@ 占位符；`store_summary=false` 时摘要为空。
- R-04 同一 `message_id` 投递两次，只建一个事项。
- R-05 `index_only` 不保存任何文本（直接查库断言）。
- R-06 `items.push` 的去重、`assign` 校验、`kind=wait`；来源暂停时返回 `SOURCE_PAUSED`。
- R-07 `sources.report auth_failed` 产生提醒；再次 report 不产生第二条（I-10）；report `ok` 后提醒解决。
- X-01（Extension）飞书长连接断开后按退避重连；恢复后补齐，范围不超过上限，补齐的消息也去重。
- X-02（Extension）鉴权错误进入 `auth_failed` 并产生提醒；恢复后自动解决。
- X-03（Extension）`items.reply_source` 调用的回复接口参数正确；失败时映射为 `SEND_FAILED`，事项不变；3 秒内重复请求不会发两次。
- X-04（Extension）App Secret 不出现在数据库、日志和导出文件里（全文检索断言）。

### 19.8 Persistence, Retention, Export（§13）

- D-01 迁移前生成备份，只保留 3 份；迁移失败进入降级模式，`hello`、`status` 可用，其余返回 `STORAGE_UNAVAILABLE`。
- D-02 数据库版本高于程序版本时拒绝写入。
- D-03 保留期清理删除到期的 `done`（含成果文件），不删任何未闭环事项（I-9）；选 `forever` 时不删。
- D-04 导出内容符合 §13.4 的格式，不含 token 和密钥。
- D-05 清除全部数据之后：客户端、来源、路由、设置都还在，事项序号继续递增。
- D-06 崩溃恢复：在提交事务过程中杀掉进程（故障注入点在 commit 前后各一个），重启后要么是完整的新状态，要么是完整的旧状态。

### 19.9 CLI（§7）

- C-01 每个错误码映射到 §7.3 的退出码。
- C-02 `--json` 模式下 stdout 恰好是一个 JSON 文档。
- C-03 服务不在时退出码 2，并重试 3 次（统计重试次数）；重试复用同一个 `request_id`。
- C-04 connect 返回 `EPERM` 时输出沙箱提示（通过注入拨号函数模拟）。
- C-05 `task_7`、`task_007`、`7` 三种写法等价。
- C-06 凭据文件权限为 0600；`LOOPBACK_TOKEN` 优先于凭据文件。
- C-07 `skill print` 的输出与 `skill/loopback-tasks/SKILL.md` 逐字节相同。

### 19.10 App（Swift，§11）

- A-01 协议客户端：P-10S 金样例；断线重连后用新的 snapshot 完整替换模型。
- A-02 分组映射：给定一个 snapshot，各分组的成员、排序、计数，以及图标数字（I-8）正确。
- A-03 行和详情页的展示模型：对每个状态（含离线、服务暂停、返工、系统提醒的变体），状态文字、meta、快捷操作、详情页行内操作、次按钮、主按钮与 §11.3、§11.4 的表一致（表驱动测试，测 ViewModel，不测像素）。
- A-04 相对时间格式化（§11.3），包括跨天和「昨天」。
- A-05 面板校验文案（§11.5）。
- A-06 Esc 的逐层返回顺序（ViewModel 层的导航栈测试）。
- A-07 执行 `command` 类型的「回到 X」前必须确认；记住选择的行为正确。
- A-08 可执行文件类型的成果不提供「用默认应用打开」。

### 19.11 Real Integration Profile（真机联调，逐项记录）

- RI-1 只用 Command Line Tools 构建 App bundle 并做 ad-hoc 签名；启动后能显示菜单栏图标和 Popover；通知权限弹窗出现，授权后通知能显示。
- RI-2 安装 LaunchAgent；退出 App 后 `loopbackctl status` 仍然正常；`kill -9 loopbackd` 后被 launchd 拉起；重新登录后服务自动启动。
- RI-3 Cindy 按 Skill 完成一轮：注册、获同意、领取、计划、进度、提问并等回答、提交，在回环里验收。另做一次打回、返工、再提交。
- RI-4 Claude Code 完成同样一轮（包括「回到 Claude Code」在终端恢复会话）；记录沙箱模式下放行 socket 的配置。
- RI-5 Codex 完成同样一轮；记录默认沙箱下放行 socket 的配置。
- RI-6 交付型任务自登记：在 Cindy 里布置一个“写一份文档”的任务，它出现在「进行中」，完成后进入「等待验收」；布置一个纯问答任务，它不出现。
- RI-7 飞书：配对绑定、@我建事项、关键词建事项、收藏表情建事项、私聊转发建事项、普通群消息不建事项；断网 5 分钟后恢复，补齐的消息不重复。
- RI-8 飞书「回复来源」：消息以机器人身份出现在原话题里。
- RI-9 飞书凭据改错后出现「连接异常」提醒；改对后提醒自动消失。
- RI-10 休眠 30 分钟唤醒后，期间到点的搁置被补唤醒，且只通知一次。
- RI-11 两个智能体同时 `tasks wait`，新事项只被一个领走。

## 20. Implementation Checklist (Definition of Done)

### 20.1 Required for Conformance

- [ ] §3.5 的仓库布局与分层约束，由 `scripts/check.sh` 检查。
- [ ] `scripts/check.sh` 全部通过：
  - `gofmt -l` 输出为空；
  - `go vet ./...`；
  - `go test -race ./...`（不含 `full_` 前缀的测试）；
  - 分层检查；
  - `swift build`；
  - `swift test`；
  - 金样例双端校验。
- [ ] 协议：§6 的全部方法、错误码、权限矩阵，以及 NDJSON 帧格式。
- [ ] 注册与接入审批（§6.3），包括「请求接入」系统提醒。
- [ ] 状态机 T1–T25、不变量 I-1 至 I-10、乐观并发、幂等、撤销。
- [ ] 领取资格、领取顺序、路由（硬限制）。
- [ ] `tasks.wait` 长轮询。
- [ ] 分块上传成果与成果仓库。
- [ ] `tasks.track` 与「Cindy / Orca 任务自动创建」开关。
- [ ] `loopbackctl` 的全部命令、`--json` 模式、退出码、重试、凭据文件、沙箱提示。
- [ ] Skill 原文满足 §8.2 的全部条目，并内嵌进 CLI。
- [ ] 来源：手动记录、命令行来源、飞书（配置、配对、长连接、规则、补齐、回复、健康状态与提醒）。
- [ ] 计时器：搁置到点、离线判定、24 小时提醒、免打扰、合并摘要、保留期清理、时间跳变处理。
- [ ] 通知策略与 App 投递（§12）。
- [ ] 持久化：迁移、备份、降级模式、导出（由 App 写文件）、清除全部数据。
- [ ] App：§11 的全部界面行为，包括拖线路由图的三种操作方式、键盘导航、提示条与撤销、设置窗口五个分区、无障碍标签。
- [ ] LaunchAgent 安装、更新、「启动服务」「重启服务」。
- [ ] 日志脱敏（§15）。
- [ ] `docs/IMPLEMENTATION.md` 记录每一处 Implementation-defined 的选择。

### 20.2 Recommended Extensions

- [ ] 服务校验 UI 连接方的代码签名（§17.1）。
- [ ] 设置里提供活动记录查看页。

### 20.3 Before Daily Use

- [ ] §19.11 的 RI-1 至 RI-11 全部通过并有记录。
- [ ] 以真实数据连续使用 3 天，没有丢失事项，也没有重复通知。

## Appendix A. Deferred Work

| 项 | 为什么延后 | v1 为它预留了什么 |
|---|---|---|
| 微信来源 | 个人微信没有官方接口，第三方桥接有封号风险 | 来源适配器接口（§9.1）；任何桥接程序都可以先用命令行来源投递 |
| Slack、钉钉、邮件、提醒事项 | 不在 v1 范围 | 同上；连接器页显示为「即将支持」 |
| Orca 接入 | 等 Orca 自建方案的接口定下来 | 服务不区分智能体，写好 Skill 就能接 |
| Cindy 原生任务事件流（Cindy 里的全部任务自动登记） | 需要 Cindy 对外提供任务事件，可能要改 Cindy 本身 | `tasks.track` 协议不用改；只需在 Cindy 侧加一个调用方 |
| 以本人身份回复来源 | 需要用户个人授权，租户权限没有验证 | `Reply` 接口带 `identity` 扩展位；回复面板的身份说明文字可以切换 |
| 等待对方回复的自动检测 | 机器人看不到用户本人发出的消息 | `kind=wait`、`waiting_on` 状态、`notify.reply` 开关都已存在 |
| 定时生成群消息汇总任务 | 需要定义“汇总”任务的生成规则 | `feishu_chat_index` 已经记录每个群的计数和最后一条消息指针；智能体也可以用 `items.push` 自己生成 |
| 服务校验 UI 连接方的代码签名 | 只用 ad-hoc 签名时意义有限 | 权限矩阵已经把 UI 方法单独分出来 |
| 签名、公证、分发给别人 | v1 只在用户这台 Mac 上用 | bundle id 和 LaunchAgent label 一开始就固定（附录 C） |
| 多设备、云同步 | 非目标 | — |
| 活动记录查看页 | RECOMMENDED，不是 REQUIRED | `snapshot` 和 `status --log` 已提供数据 |

## Appendix B. Decision Records

状态：**Accepted**（已定）、**Proposed**（AI 提议，用户没有反对前按此实现，可以随时推翻）、**Open**（未定，写明临时做法）。

### B.1 用户拍板（2026-12-01）

| ID | 决策 | 状态 | 备选项与代价 |
|---|---|---|---|
| D-01 | 技术路线：界面用 Swift（AppKit + SwiftUI），后台服务和命令行用 Go | Accepted | 全部 Swift（服务端和飞书的现成库少）；Tauri（违背“像 AppKit”，Rust 并行编译吃磁盘）；Electron（常驻内存大） |
| D-02 | 服务独立常驻（LaunchAgent）；设置里的服务开关表示“暂停领取” | Accepted | 跟随 App 启停：退出 App 后智能体就领不到任务 |
| D-03 | v1 来源：手动记录 + 命令行投递 + 飞书机器人；微信等延后 | Accepted | 只做手动和命令行（回环自己不认识飞书）；再加微信（封号风险） |
| D-04 | v1 智能体：Cindy、Claude Code、Codex，共用一份 Skill；Orca 延后 | Accepted | 只接 Cindy；再加 Orca |
| D-05 | 验收不通过：打回给原智能体（指派给它、轮次加 1、附意见） | Accepted | 打回到待领取（换人要重新理解上下文）；不做打回 |
| D-06 | 路由是硬限制：有路由时只有连上的智能体能领，没有路由时谁都能领；指派优先于路由 | Accepted | 只是优先：超时后放开（多一个超时设置，难解释） |
| D-07 | 新智能体和命令行来源第一次接入，需要用户同意 | Accepted | 自动登记并提醒；自动登记不提醒 |
| D-08 | 拖线连线图、免打扰与合并摘要、在回环里回复来源、Cindy 任务自动变事项，都进 v1 | Accepted | 其中任何一项延后 |
| D-09 | 「Cindy 任务自动变事项」只登记交付型任务，靠 Skill 约定，不改 Cindy | Accepted | 只登记指定项目里的任务；登记全部任务（太吵，可能要改 Cindy） |
| D-10 | 回复来源以「回环」机器人的身份发送 | Accepted | 以本人身份（要个人授权，可行性没验证） |

### B.2 来自 README 的硬约束

| ID | 决策 | 状态 |
|---|---|---|
| D-11 | 不内嵌 LLM 或 Agent Runtime | Accepted |
| D-12 | 不使用 MCP（智能体接入和来源接入都不用） | Accepted |
| D-13 | 智能体经 CLI + Unix socket 接入 | Accepted |
| D-14 | SQLite 只经服务读写 | Accepted |
| D-15 | 智能体提交后只能进入等待验收，只有用户能闭环 | Accepted |
| D-16 | 智能体离线不判失败，任务和进度保留 | Accepted |
| D-17 | 智能体主动来领任务；回环不启动、不调度智能体进程 | Accepted |

### B.3 AI 提议（Proposed）

| ID | 决策 | 理由 |
|---|---|---|
| D-20 | 智能体离线多久都不自动收回任务，只能由用户手动释放 | 严格遵守 D-16 |
| D-21 | 成果文件经 socket 分块上传，复制进回环保存 | 智能体的工作目录可能被删；LaunchAgent 可能被 macOS 隐私保护挡住，读不到 `~/Documents` |
| D-22 | 撤销用服务端快照恢复；服务端窗口 8 秒，提示条显示 5 秒 | 留出界面往返的时间 |
| D-23 | 默认只存摘要，保留 30 天 | 沿用原型的隐私默认值 |
| D-24 | 只在本机使用，不签名公证；最低 macOS 14 | v1 范围 |
| D-25 | 命名为 `loopbackd` / `loopbackctl`；协议是 Unix socket 上的 NDJSON | 沿用原型的命令名；NDJSON 在 Swift 和 Go 两端都容易实现，也支持推送事件 |
| D-26 | 原型待领取行的「领取」改为「指派给…」，另加「我自己处理」 | 真实系统里是智能体自己来领 |
| D-27 | 系统提醒在问题解决后自动消失，不进归档 | 它们不是用户验收的事项 |
| D-28 | 搁置到点自动回到「需要你」并发通知 | 原型的 label「今晚 20:00 提醒」本身就隐含这个行为 |
| D-29 | 「手动收藏时创建」用“给消息加指定表情”和“私聊转发给机器人”实现 | 飞书机器人看不到用户的收藏 |
| D-30 | 飞书使用专用的自建应用和官方 Go SDK，不复用 lark-cli 绑定的应用 | 权限边界清楚，不依赖外部 CLI 的登录状态。已核实 lark-cli 收消息同样是机器人身份，换用它并不能扩大可见范围 |
| D-31 | 新增「不需要处理」：把待领取事项直接闭环 | 飞书规则难免误建事项，需要一个清理入口；这仍然是用户的显式操作 |
| D-32 | 等待验收的详情页：次按钮是「打回修改」，「稍后」移到行内 | 底栏最多两个按钮；验收场景下打回比稍后更常用 |
| D-33 | 所有类型的事项共用 `task_NNN` 编号 | 一个编号空间；类型转换（例如我自己处理）时编号不变 |
| D-34 | 服务暂停期间，用户的释放、指派等操作照常可用 | 这些不经过智能体；原型把它们禁用只是因为演示里“服务停了”就等于界面也连不上 |
| D-35 | v1 的等待对方事项只能由来源投递，回复检测延后 | 见附录 A |
| D-36 | 通知策略在服务端计算，App 只负责投递 | 规则可以不开界面测试 |
| D-37 | 飞书「@我」靠配对码绑定用户的 `open_id` | 不需要用户做 OAuth 授权 |

### B.4 Open

| ID | 问题 | 临时做法 | 何时关闭 |
|---|---|---|---|
| O-1 | 企业租户能否批准“接收群聊中的所有消息”权限 | 批不下来时，机器人只能收到 @机器人 的群消息：「@我」规则对群聊不生效，「关键词」只对 @机器人 的消息生效，设置页标明「当前权限只能收到 @机器人 的消息」 | 飞书那一波开工前，由用户确认 |
| O-2 | 只有 Command Line Tools 时，App 能否正常使用系统通知、LaunchAgent 和钥匙串 | 第 0 波先做一个最小验证（RI-1、RI-2）。不行就安装 Xcode；磁盘只剩约 48 GB，需要用户同意 | 第 0 波结束 |
| O-3 | Codex 和 Claude Code 的沙箱如何放行 Unix socket | 先在 Skill 里写“出现沙箱提示时请用户放行”，联调后补上具体配置 | RI-4、RI-5 |
| O-4 | Cindy 里的智能体能否拿到自己会话的链接（「回到 Cindy」） | 拿不到就不带 `resume`，详情页不显示「回到 Cindy」 | RI-3 |

## Appendix C. One-Way Door Review

| 决定 | 为什么以后难改 | 现在怎么留余地 |
|---|---|---|
| 协议 v1 的形状（方法名、错误码、NDJSON） | Skill 和各智能体的习惯都依赖它 | 每条消息带 `v`；未知字段忽略；`hello` 协商版本；只加不改，废弃的方法保留一个版本 |
| 事项编号 `task_NNN` | 出现在 Skill、聊天记录、导出文件里 | 输入接受多种写法；序号永不复用 |
| 只有用户能闭环（I-1） | 这是产品原则 | 权限矩阵里没有任何 agent 方法能写 `done`，用测试锁死 |
| 只存摘要不存全文 | 以后无法补回历史原文 | 事项保存了 `ref`，需要时可以回飞书取原文 |
| 数据库结构 | 用户数据长期积累 | 迁移只能向前，迁移前自动备份；导出格式带版本号 |
| 智能体名字约定（`cindy`、`claude-code`、`codex`） | 写在凭据和路由里 | 允许修改 `display_name`；`name` 不变 |
| 路由的硬限制语义 | 以后改成“优先”会改变谁能领 | `routes` 表可以加 `mode` 列，默认 `strict` |
| 飞书应用和 owner 绑定 | 换应用要重新配对和审批 | 来源配置带版本号；支持「解除绑定」和重新配对 |
| Go 服务加 Swift 界面的拆分 | 两边都要维护 | 协议金样例让任一端都可以单独重写 |
| bundle id `dev.loopback.app`、LaunchAgent label `dev.loopback.loopbackd`、数据目录路径 | 改名要迁移 plist 和数据 | v1 起固定；改动时由 App 负责迁移旧 plist |
| 不用 Xcode 构建 | 以后需要 Xcode 专属能力时要改构建链 | 只用 SwiftPM 能表达的工程结构；资源用 SF Symbols 和代码绘制，不依赖资产目录编译 |

## Appendix D. Prototype Traceability（原型对照表）

最后验收时，对着原型逐行核对。“变化”一列为空表示与原型一致。

| 原型里的交互 | 规格条款 | 变化 |
|---|---|---|
| 菜单栏数字只统计「需要你」，没有事项时保持安静 | §11.1、I-8 | |
| 五个状态分组；待领取为空时隐藏；稍后处理默认折叠 | §5.2、§11.2 | 「等待对方回复」也归入稍后处理 |
| 约 60px 的紧凑行、0.5px 分隔线、悬停才出现操作 | §11.3 | |
| 待领取行的「领取」按钮 | §11.3、D-26 | 改为「指派」菜单，含「我自己处理」 |
| 进行中的进度环、展开后的步骤清单、离线文案 | §11.3、F1 | 步骤由智能体用 `tasks plan` 提供 |
| 详情页 Push 导航、来源—执行—成果—验收、时间线 | §11.4 | |
| 详情页底栏按钮 | §11.4 | 等待验收：次按钮改为「打回修改」，「稍后」移到行内（D-32）；待领取：新增「我自己处理」「不需要处理」（D-31） |
| 「标记完成」「稍后」「领取」「释放」「移除」带提示条和撤销 | §11.8、§5.7 | 「领取」不再是用户动作；新增指派、打回、不需要处理的撤销 |
| 稍后选项（10 分钟、1 小时、今晚、明天） | §5.4 | 19:50 之后不显示「今晚」；到点自动唤醒（D-28） |
| 「继续回答」面板、两个快捷填充 | §11.5 | 快捷填充来自智能体给的选项 |
| 「快速记录」：我自己 / Cindy / Orca / 待领取 | §9.2 | 智能体选项改为已批准的智能体；选智能体等于指派，等它来领 |
| 归档、重新打开 | §11.6、T20 | 增加分页 |
| 固定窗口 | §11.2 | |
| ↑↓ 选行，Esc 逐层返回 | §11.7 | |
| 状态栏：归档入口、服务和连接器警告图标 | §11.2 | |
| 连接器画廊、搜索、分类 | §11.9 | 「可添加（演示示例）」改为「即将支持」并禁用 |
| 飞书监听设置、关键词 | §9.5.1 | 增加 App ID / Secret、配对绑定、收藏表情、他人私聊开关 |
| 微信连接器（MCP 地址和 token） | 附录 A | 删除：违背“不用 MCP”，且微信延后 |
| 测试连接、暂停同步、重新授权 | §9.4.3 | |
| 事件路由连线图、拖线、点选端点、点击连线删除 | §10 | 增加键盘操作方式 |
| 「模拟新消息」 | §10 | 改为「发一条测试事项」 |
| 本地任务服务开关 | §11.9、D-02 | 定义为暂停领取；暂停期间用户操作照常（D-34） |
| 「复制 Skill」 | §8.1 | 复制完整原文 |
| 智能体详情条、查看任务、移除记录 | §10、T23 | 等待验收的事项保留，显示「X（已移除）」 |
| 生成规则四个开关加锁定项 | §9.5.1 | 收藏通过表情和私聊转发实现（D-29）；「Cindy / Orca 任务自动创建」对应自登记 |
| 通知设置 | §12 | 「等待的人回复时通知」v1 没有来源支持 |
| 数据与隐私：摘要、保留时长、导出、清除 | §13.4 | 导出真实写文件；清除时保留连接器与设置 |
| 「执行者离线 · 任务已保留」 | F1、I-4 | |
| 连接异常事项（微信授权过期） | §9.6 | 解决后变为 `resolved`，不进归档（D-27） |
| `loopbackctl` 六条命令雏形 | §7.2 | `--agent` 改为全局选项；新增 wait、next、plan、ask、update、track、register、push 等 |
| 演示行为：定时器推进、Codex 模拟离线、「演示环境不会…」提示 | — | 删除 |
| （原型没有）接入审批、打回修改、回复来源真实发送、交付型任务自登记、指派、不需要处理 | §6.3、T16、§9.7、§8.4、T4、T24 | 新增 |

## Appendix E. Delivery Plan Sketch（参考，不属规范）

规格定稿后，另出 `PACKAGES.json`，写明每包的 `spec_sections`、`owns`、`depends_on`、`deliverables`、`tests`。下面只是预案：

- **第 0 波（单个 agent）**：
  - 安装 Go，验证 O-2；
  - 按 §3.5 搭骨架：`internal/protocol` 的类型、方法名、错误码写全并冻结，其余包只写能编译的空实现；
  - Swift 端的协议客户端和视图模型写成空壳；
  - 写好协议金样例、`scripts/check.sh`、App bundle 构建脚本；
  - 由另一个新 agent 对照规格评审骨架。
- **第 1 波**：store 与迁移；rpc（帧、鉴权、注册、订阅）；core 状态机；config；CLI 框架；Swift 协议客户端。
- **第 2 波**：资格判定、领取与等待；成果上传；撤销与幂等；计时器；通知策略；CLI 全部命令；Skill 原文。
- **第 3 波**：飞书适配器；App 主列表、详情页、面板。
- **第 4 波**：设置窗口（含路由连线图）；通知投递；LaunchAgent 管理；导出与清除。
- **第 5 波（串行，需要用户在场）**：RI-1 至 RI-11 真机联调。

每个包在独立的 worktree 里实现，完成后换一个新 agent 对抗式评审并直接修复。需要改冻结接口时只能提变更申请，记入 `docs/contracts/amendments.md`，由主控在两波之间统一处理。
