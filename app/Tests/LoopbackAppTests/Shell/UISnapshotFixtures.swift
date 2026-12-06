import AppKit
import Foundation
import Testing
import LoopbackClient
@testable import LoopbackApp

/// 第一批 12 个场景的 ID（与 `IMPLEMENTATION_PLAN.md`、`design/current/scenes.json` 同名，不自行改名）。
enum UISnapshotScene: String, CaseIterable, Codable {
    case popoverList = "popover-list"
    case popoverDetailAwaitingReview = "popover-detail-awaiting-review"
    case popoverSheetSnooze = "popover-sheet-snooze"
    case settingsConnectors = "settings-connectors"
    case settingsAgents = "settings-agents"
    case settingsNotifications = "settings-notifications"
    case popoverListExecutorOffline = "popover-list-executor-offline"
    case popoverDetailRework = "popover-detail-rework"
    case popoverDetailThirdPartyUnassigned = "popover-detail-third-party-unassigned"
    case popoverDetailArtifactMissing = "popover-detail-artifact-missing"
    case popoverListConnectionNotRunning = "popover-list-connection-not-running"
    case settingsAgentsRouting = "settings-agents-routing"
    // AM-041 W2：研究候选、发起、详情、打回、成果验收、Folo 设置卡片。
    case popoverResearchList = "popover-research-list"
    case popoverResearchLaunch = "popover-research-launch"
    case popoverResearchLaunchConfig = "popover-research-launch-config"
    case popoverResearchDetail = "popover-research-detail"
    case popoverResearchReject = "popover-research-reject"
    case settingsFolo = "settings-folo"

    var specRef: String {
        switch self {
        case .popoverList: "SPEC §11.2–11.3"
        case .popoverDetailAwaitingReview: "SPEC §11.4 awaiting_review 行"
        case .popoverSheetSnooze: "SPEC §11.5「稍后提醒」、§5.5"
        case .settingsConnectors: "SPEC §11.9 连接器"
        case .settingsAgents: "SPEC §11.9 智能体接入、§6.3 待批准"
        case .settingsNotifications: "SPEC §11.9 通知、§12"
        case .popoverListExecutorOffline: "SPEC §11.3 进行中行、F1、I-4"
        case .popoverDetailRework: "SPEC §11.4 pending 行（round>1、打回意见）、T16"
        case .popoverDetailThirdPartyUnassigned: "SPEC §11.4 pending 行（领取规则）、I-11、D-38"
        case .popoverDetailArtifactMissing: "SPEC §11.4 成果、F14"
        case .popoverListConnectionNotRunning: "SPEC §11.2「连不上服务时」"
        case .settingsAgentsRouting: "SPEC §10 路由图、§11.9"
        case .popoverResearchList: "AM-041 §5.3 研究候选分组"
        case .popoverResearchLaunch: "AM-041 §5.5 发起研究"
        case .popoverResearchLaunchConfig: "AM-041 §5.5–5.6 执行配置折叠与高级选项"
        case .popoverResearchDetail: "AM-041 §4.6/§8.2 研究详情与验收时间线"
        case .popoverResearchReject: "AM-041 §7.6–7.7 结构化打回"
        case .settingsFolo: "AM-041 §9.4 Folo 设置卡片"
        }
    }

    /// 截图目标窗口。
    enum Target: String, Codable { case popover, settings }
    var target: Target {
        switch self {
        case .settingsConnectors, .settingsAgents, .settingsNotifications, .settingsAgentsRouting, .settingsFolo: .settings
        default: .popover
        }
    }

    /// 场景要用哪份合成模型。
    enum Fixture: String, Codable { case base, executorOffline, rework, thirdParty, artifactMissing, research }
    var fixture: Fixture {
        switch self {
        case .popoverListExecutorOffline: .executorOffline
        case .popoverDetailRework: .rework
        case .popoverDetailThirdPartyUnassigned: .thirdParty
        case .popoverDetailArtifactMissing: .artifactMissing
        case .popoverResearchList, .popoverResearchLaunch, .popoverResearchLaunchConfig, .popoverResearchDetail, .popoverResearchReject, .settingsFolo: .research
        default: .base
        }
    }

    /// 进入场景后在控制器上做的动作（在 harness 里执行，见 `UISnapshotHarness.step`）。
    var action: String {
        switch self {
        case .popoverList, .popoverListExecutorOffline, .popoverListConnectionNotRunning: "list"
        case .popoverDetailAwaitingReview: "detail task_010"
        case .popoverSheetSnooze: "detail task_010 + perform(.snooze)"
        case .popoverDetailRework: "detail task_013"
        case .popoverDetailThirdPartyUnassigned: "detail task_012"
        case .popoverDetailArtifactMissing: "detail task_017"
        case .settingsConnectors: "settings.select(.connectors)"
        case .settingsAgents: "settings.select(.agents)"
        case .settingsNotifications: "settings.select(.notifications)"
        case .settingsAgentsRouting: "settings.select(.agents) + selectAgent(cindy)"
        case .popoverResearchList: "list + expand research candidates"
        case .popoverResearchLaunch: "openResearchLaunch(rc_harness)"
        case .popoverResearchLaunchConfig: "openResearchLaunch(rc_harness) + scroll execution config"
        case .popoverResearchDetail: "detail task_031 (accepted, round 2)"
        case .popoverResearchReject: "detail task_030 + perform(.reject)"
        case .settingsFolo: "settings.select(.connectors) + open(.folo)"
        }
    }

    static func parse(_ list: String) -> [UISnapshotScene] {
        let ids = list.split(separator: ",").map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }
        guard !ids.isEmpty else { return allCases }
        var out: [UISnapshotScene] = []
        for id in ids {
            if let s = UISnapshotScene(rawValue: id) { out.append(s) }
            else if id == "popover-detail" { out.append(.popoverDetailAwaitingReview) } // 旧名兼容
        }
        return out
    }
}

/// 合成 fixture：全部由 `server/testdata/protocol` 金样例解码后改字段得到，不含任何真实用户数据。
/// 每个场景的模型是「基础列表」的一个变体；基础列表四个分组各有一到两件，覆盖 §11.3 的行种类。
enum UISnapshotFixtures {
    static let cindyID = "cli_01JDQ8Z6V7W3X4Y5Z6A7B8C9D0"
    static let codexID = "cli_01JDQ8Z6V7W3X4Y5Z6A7B8C9E1"
    static let ciBotID = "cli_01JDQ91BBBBBBBBBBBBBBBBBBB"

    struct Templates {
        var itemFull: ItemView
        var itemPending: ItemView
        var itemTracked: ItemView
        var itemTodo: ItemView
        var clientAgent: ClientView
        var clientPending: ClientView
        var submission: Submission
        var artifactPresent: ArtifactMeta
        var artifactMissing: ArtifactMeta
        var exchange: Exchange
        var meta: SnapshotMetaData
        var begin: SnapshotBeginData
        var end: SnapshotEndData
    }

    static func loadTemplates(root: URL) throws -> Templates {
        let types = root.appendingPathComponent("server/testdata/protocol/types")
        let events = root.appendingPathComponent("server/testdata/protocol/events")
        func dec<T: Decodable>(_ _type: T.Type, _ url: URL) throws -> T {
            try JSONDecoder().decode(T.self, from: Data(contentsOf: url))
        }
        func envelope(_ name: String) throws -> EventEnvelope {
            try dec(EventEnvelope.self, events.appendingPathComponent("\(name).json"))
        }
        var begin: SnapshotBeginData?, meta: SnapshotMetaData?, end: SnapshotEndData?
        for name in ["snapshot.begin", "snapshot.meta", "snapshot.end"] {
            switch try envelope(name).payload {
            case .snapshotBegin(let d): begin = d
            case .snapshotMeta(let d): meta = d
            case .snapshotEnd(let d): end = d
            default: break
            }
        }
        guard let begin, let meta, let end else { throw UISnapshotFixtureError.missingEnvelope }
        return Templates(
            itemFull: try dec(ItemView.self, types.appendingPathComponent("ItemView.full.json")),
            itemPending: try dec(ItemView.self, types.appendingPathComponent("ItemView.pending.json")),
            itemTracked: try dec(ItemView.self, types.appendingPathComponent("ItemView.tracked.json")),
            itemTodo: try dec(ItemView.self, types.appendingPathComponent("ItemView.minimal.json")),
            clientAgent: try dec(ClientView.self, types.appendingPathComponent("ClientView.full.json")),
            clientPending: try dec(ClientView.self, types.appendingPathComponent("ClientView.minimal.json")),
            submission: try dec(Submission.self, types.appendingPathComponent("Submission.full.json")),
            artifactPresent: try dec(ArtifactMeta.self, types.appendingPathComponent("ArtifactMeta.full.json")),
            artifactMissing: try dec(ArtifactMeta.self, types.appendingPathComponent("ArtifactMeta.missing.json")),
            exchange: try dec(Exchange.self, types.appendingPathComponent("Exchange.full.json")),
            meta: meta, begin: begin, end: end)
    }

    enum UISnapshotFixtureError: Error { case missingEnvelope, missingTemplate(String) }

    // MARK: - 构造单件事项

    private static func cindy(_ t: Templates) -> ClientRef {
        t.itemFull.holder ?? ClientRef(id: cindyID, name: "cindy", displayName: "Cindy", letter: "C", removed: false)
    }

    /// 等待验收（第 1 轮，有一份可预览成果）。
    static func awaitingReview(_ t: Templates, id: String = "task_010", missing: Bool = false) -> ItemView {
        var it = t.itemFull
        it.id = id
        it.kind = .task; it.state = .awaitingReview; it.group = .need
        it.holder = cindy(t); it.executor = cindy(t); it.assignee = nil
        it.round = 1; it.reworkFeedback = nil; it.snooze = nil; it.question = nil
        it.title = "入职指南已生成，等待你验收"
        it.summary = "按产品组需求整理的新员工入职指南，含第一周安排。"
        it.origin.channelLabel = "飞书 · 产品群"; it.origin.senderLabel = "王小明"
        it.plan = [Step(index: 0, title: "收集资料", status: .done), Step(index: 1, title: "撰写指南", status: .done),
                   Step(index: 2, title: "自检", status: .done)]
        it.progressText = "已完成"; it.progressRev = 3
        var sub = t.submission; sub.round = 1; sub.summary = "入职指南已完成，附 Markdown 文件。"; sub.by = cindy(t)
        if missing {
            sub.artifacts = [t.artifactPresent, t.artifactMissing]
        } else {
            sub.artifacts = [t.artifactPresent]
        }
        it.submissions = [sub]
        it.eligibilityLabel = nil; it.tracked = false; it.resume = nil
        return it
    }

    /// 等待输入。
    static func waitingInput(_ t: Templates, id: String = "task_011") -> ItemView {
        var it = awaitingReview(t, id: id)
        it.state = .waitingInput; it.title = "登录流程修复需要确认方案"
        var q = t.exchange; q.round = 1; q.seq = 1; q.answer = nil; q.answeredAt = nil; q.withdrawn = false
        q.question = "令牌刷新失败时，回到登录页还是静默重试？"
        q.choices = ["回到登录页", "静默重试一次"]
        it.question = q; it.submissions = []; it.plan = []
        it.plan = [Step(index: 0, title: "复现问题", status: .done), Step(index: 1, title: "定位刷新逻辑", status: .doing)]
        it.progressText = "等用户确认方案"
        return it
    }

    /// 进行中（3 步计划，当前第 2 步）。
    static func inProgress(_ t: Templates, id: String = "task_014") -> ItemView {
        var it = t.itemTracked
        it.id = id; it.holder = cindy(t); it.executor = cindy(t); it.assignee = nil
        it.state = .inProgress; it.group = .running; it.round = 1
        it.title = "汇总飞书产品群的新消息"
        it.origin.sourceID = "src_feishu"; it.origin.sourceType = .feishu; it.origin.trust = .thirdParty
        it.origin.channelLabel = "飞书 · 产品群"; it.origin.senderLabel = nil
        it.tracked = false
        return it
    }

    /// 待领取 · 第三方未指派（I-11：没有路由时谁都不能自动领）。
    static func thirdPartyUnassigned(_ t: Templates, id: String = "task_012") -> ItemView {
        var it = t.itemFull
        it.id = id; it.kind = .task; it.state = .pending; it.group = .pending
        it.holder = nil; it.executor = nil; it.assignee = nil
        it.round = 1; it.reworkFeedback = nil; it.snooze = nil; it.question = nil; it.resume = nil
        it.submissions = []; it.plan = []; it.progressText = ""; it.progressRev = 0
        it.title = "整理供应商报价确认"
        it.summary = "供应商发来 3 条报价调整，需要整理成确认清单。"
        it.origin.sourceID = "src_cli_\(ciBotID)"; it.origin.sourceType = .cli; it.origin.trust = .thirdParty
        it.origin.channelLabel = "CI 机器人"; it.origin.senderLabel = nil; it.origin.url = nil
        it.eligibilityLabel = "等待你指派"
        return it
    }

    /// 待领取 · 返工第 2 轮（指派给 cindy，带打回意见和上一轮提交）。
    static func rework(_ t: Templates, id: String = "task_013") -> ItemView {
        var it = t.itemPending
        it.id = id; it.holder = nil; it.executor = cindy(t); it.assignee = cindy(t)
        it.state = .pending; it.group = .pending; it.round = 2
        it.title = "上线检查清单需要补回滚步骤"
        it.reworkFeedback = "补上回滚步骤，并说明回滚到哪一级。"
        it.eligibilityLabel = "等待 Cindy 返工"
        it.snooze = nil; it.question = nil
        return it
    }

    /// 已搁置（resume_state = awaiting_review）。
    static func snoozed(_ t: Templates, id: String = "task_015") -> ItemView {
        var it = t.itemFull
        it.id = id; it.state = .snoozed; it.group = .later; it.round = 2
        it.title = "周报草稿"
        it.snooze?.resumeState = .awaitingReview
        it.eligibilityLabel = nil
        return it
    }

    /// 我自己处理。
    static func todo(_ t: Templates, id: String = "task_016") -> ItemView {
        var it = t.itemTodo
        it.id = id; it.title = "确认下周评审议程"
        return it
    }

    // MARK: - 组装模型

    private static func clients(_ t: Templates, cindyOnline: Bool, now: Date = Date()) -> [String: ClientView] {
        var cindy = t.clientAgent; cindy.online = cindyOnline; cindy.heldCount = 3
        cindy.lastSeenAt = cindyOnline ? Time(now) : Time(now.addingTimeInterval(-3600))
        cindy.createdAt = Time(now.addingTimeInterval(-86400 * 3)); cindy.approvedAt = Time(now.addingTimeInterval(-86400 * 3 + 300))
        var codex = t.clientAgent
        codex.id = codexID; codex.name = "codex"; codex.displayName = "Codex"; codex.letter = "Cx"
        codex.online = false; codex.heldCount = 0; codex.trackedOpenCount = 0; codex.lastSeenAt = Time(now.addingTimeInterval(-7200))
        codex.createdAt = Time(now.addingTimeInterval(-86400 * 2)); codex.approvedAt = Time(now.addingTimeInterval(-86400 * 2 + 600))
        var bot = t.clientPending; bot.id = ciBotID; bot.createdAt = Time(now.addingTimeInterval(-1800))
        return [cindyID: cindy, codexID: codex, ciBotID: bot]
    }

    static func baseItems(_ t: Templates) -> [ItemView] {
        [awaitingReview(t), waitingInput(t), thirdPartyUnassigned(t), rework(t), inProgress(t), snoozed(t), todo(t)]
    }

    /// 金样例的时间都是 2026-12-01；整体平移到 now，相对时间（刚刚 / N 分钟前）才是真的。
    static func shift(_ it: ItemView, to now: Date) -> ItemView {
        var it = it
        let base = Time(rawValue: "2026-12-01T09:12:00.000Z").date ?? now
        let delta = now.timeIntervalSince(base)
        func move(_ x: Time?) -> Time? { x.map { Time(($0.date ?? now).addingTimeInterval(delta)) } }
        it.createdAt = move(it.createdAt) ?? Time(now)
        it.updatedAt = move(it.updatedAt) ?? Time(now)
        it.stateEnteredAt = move(it.stateEnteredAt) ?? Time(now)
        it.groupEnteredAt = move(it.groupEnteredAt) ?? Time(now)
        it.progressAt = move(it.progressAt)
        it.origin.receivedAt = move(it.origin.receivedAt) ?? Time(now)
        it.submissions = it.submissions.map { s in var s = s; s.submittedAt = move(s.submittedAt) ?? Time(now); return s }
        if let q = it.question { var q = q; q.askedAt = move(q.askedAt) ?? Time(now); q.answeredAt = move(q.answeredAt); it.question = q }
        if let sn = it.snooze { var sn = sn; sn.until = move(sn.until); it.snooze = sn }
        if let tl = it.timeline { it.timeline = tl.map { var e = $0; e.at = move(e.at) ?? Time(now); return e } }
        return it
    }

    // MARK: - AM-041 W2 研究场景（全部合成）

    static let researchCandidateID = "rc_harness"

    static func researchCandidate(now: Date = Date()) -> ResearchCandidateSummary {
        ResearchCandidateSummary(
            id: researchCandidateID, title: "端侧模型迭代路线：记忆与工具调用", version: 3, favoriteCount: 3, duplicateCount: 1,
            firstSeenAt: Time(now.addingTimeInterval(-7200)), lastAddedAt: Time(now.addingTimeInterval(-900)))
    }

    static func researchCandidateDetail(now: Date = Date()) -> ResearchCandidateDetail {
        let summary = researchCandidate(now: now)
        return ResearchCandidateDetail(
            summary: summary,
            favorites: [
                ResearchSourceView(key: "s1", title: "Memory tool calling in small models", url: "https://example.invalid/memory",
                                   authorLabel: "Synthetic Lab", publishedAt: Time(now.addingTimeInterval(-86400)), favoritedAt: summary.lastAddedAt),
                ResearchSourceView(key: "s2", title: "端侧 Agent 的上下文压缩实验", url: "https://example.invalid/context",
                                   authorLabel: "合成作者", favoritedAt: Time(now.addingTimeInterval(-1800))),
                ResearchSourceView(key: "s3", title: "重复收藏的旧文", favoritedAt: Time(now.addingTimeInterval(-3600))),
            ], sourcesOmitted: 0)
    }

    static func researchBrief(now: Date = Date()) -> ResearchBriefView {
        let detail = researchCandidateDetail(now: now)
        return ResearchBriefView(
            schemaVersion: researchSchemaVersion, question: "哪些记忆与工具调用设计适合下一版端侧模型？",
            decision: "决定下一版是否加入持久记忆与并行工具调用", skill: researchSkillDeepMemo, externalSources: false,
            candidateID: researchCandidateID, sources: detail.favorites, sourcesOmitted: detail.sourcesOmitted)
    }

    static func researchAwaitingReview(_ t: Templates, now: Date = Date()) -> ItemView {
        var it = awaitingReview(t, id: "task_030")
        it.title = "端侧模型记忆与工具调用研究"
        it.summary = "基于 3 条 Folo 收藏合成的研究备忘录，等待验收。"
        it.round = 1
        it.research = researchBrief(now: now)
        it.origin.sourceID = sourceIDFolo; it.origin.sourceType = .folo; it.origin.channelLabel = "Folo · 3 条收藏"
        it.origin.senderLabel = nil
        it.submissions = [researchSubmission(t, round: 1, now: now)]
        it.timeline = [
            TimelineEvent(seq: 1, at: Time(now.addingTimeInterval(-1800)), actor: "user", type: .itemCreated,
                          text: "从研究候选发起任务", data: ["candidate_id": .string(researchCandidateID)]),
            TimelineEvent(seq: 2, at: Time(now.addingTimeInterval(-1500)), actor: "agent:\(cindyID)", type: .taskPlanSet,
                          text: "制定研究计划", data: [:]),
            TimelineEvent(seq: 3, at: Time(now.addingTimeInterval(-120)), actor: "agent:\(cindyID)", type: .taskSubmitted,
                          text: "提交第 1 轮研究备忘录", data: ["round": .integer(1), "artifacts": .array([
                              .object(["id": .string("art_research_memo"), "sha256": .string("")]),
                              .object(["id": .string("art_research_citations"), "sha256": .string("")]),
                          ])]),
        ]
        return it
    }

    static func researchAccepted(_ t: Templates, now: Date = Date()) -> ItemView {
        var it = researchAwaitingReview(t, now: now)
        it.id = "task_031"; it.state = .done; it.group = .done; it.round = 2
        it.title = "端侧模型研究（第 2 轮已验收）"; it.holder = nil; it.closeReason = .accepted
        it.closedAt = Time(now.addingTimeInterval(-300))
        it.reworkFeedback = nil
        it.submissions = [researchSubmission(t, round: 2, now: now.addingTimeInterval(-400)),
                          researchSubmission(t, round: 1, now: now.addingTimeInterval(-900))]
        it.timeline = (it.timeline ?? []).map { event in
            var updated = event
            if updated.seq == 3 { updated.at = Time(now.addingTimeInterval(-900)) }
            return updated
        } + [
            TimelineEvent(seq: 4, at: Time(now.addingTimeInterval(-500)), actor: "user", type: .itemRejected,
                          text: "打回修改：证据不足", data: ["round": .integer(1), "reason": .string("证据不足")]),
            TimelineEvent(seq: 5, at: Time(now.addingTimeInterval(-400)), actor: "agent:\(cindyID)", type: .taskSubmitted,
                          text: "提交第 2 轮研究备忘录", data: ["round": .integer(2)]),
            TimelineEvent(seq: 6, at: Time(now.addingTimeInterval(-300)), actor: "user", type: .itemAccepted,
                          text: "验收通过", data: ["round": .integer(2)]),
        ]
        return it
    }

    private static func researchSubmission(_ t: Templates, round: Int, now: Date) -> Submission {
        var sub = t.submission
        sub.round = round
        sub.summary = round == 1 ? "第 1 轮：完成初步证据整理。" : "第 2 轮：补充未验证项与来源对照。"
        sub.submittedAt = Time(now)
        sub.artifacts = [
            ArtifactMeta(id: "art_research_memo", round: round, name: "memo-r\(round).md", size: 2048, sha256: "",
                         uti: "net.daringfireball.markdown", openPolicy: .preview, missing: false),
            ArtifactMeta(id: "art_research_citations", round: round, name: "citations.json", size: 512, sha256: "",
                         uti: "public.json", openPolicy: .preview, missing: false),
        ]
        return sub
    }

    static func snapshot(_ t: Templates, fixture: UISnapshotScene.Fixture, now: Date = Date()) -> LoopbackSnapshot {
        var items = baseItems(t).map { shift($0, to: now) }
        var cindyOnline = true
        var researchCandidates: [ResearchCandidateSummary] = []
        switch fixture {
        case .base: break
        case .executorOffline:
            // 只留一件「需要你」和一件「进行中」，让进行中分组落在 372×424 的可见范围内；执行者离线。
            cindyOnline = false
            items = [awaitingReview(t), inProgress(t)].map { shift($0, to: now) }
        case .rework:
            items = [shift(rework(t), to: now)] + items.filter { $0.id != "task_013" }
        case .thirdParty:
            items = [shift(thirdPartyUnassigned(t), to: now)] + items.filter { $0.id != "task_012" }
        case .artifactMissing:
            items = [shift(awaitingReview(t, id: "task_017", missing: true), to: now)] + items
        case .research:
            items = [researchAwaitingReview(t, now: now), researchAccepted(t, now: now)]
            researchCandidates = [researchCandidate(now: now)]
        }
        let dict = Dictionary(uniqueKeysWithValues: items.map { ($0.id, $0) })
        let counts = Counts(need: items.filter { $0.group == .need }.count,
                            pending: items.filter { $0.group == .pending }.count,
                            running: items.filter { $0.group == .running }.count,
                            later: items.filter { $0.group == .later }.count)
        // 来源、路由、设置、服务状态来自金样例 meta（src_manual ok、src_feishu ok、src_cli_* paused；路由 manual→cindy、feishu→cindy）。
        let sources = Dictionary(uniqueKeysWithValues: t.meta.sources.map { s -> (String, SourceView) in
            var s = s
            if s.type == .cli { s.status = SourceStatus.ok.rawValue }
            return (s.id, s)
        })
        let routes = t.meta.routes + [Route(sourceID: "src_feishu", clientID: codexID)]
        var researchSources = sources
        if fixture == .research, var folo = t.meta.sources.first(where: { $0.id == "src_feishu" }) ?? t.meta.sources.first {
            folo.id = sourceIDFolo; folo.type = .folo; folo.displayName = "Folo"; folo.letter = "F"
            folo.status = SourceStatus.ok.rawValue; folo.lastEventAt = Time(now.addingTimeInterval(-600))
            researchSources[sourceIDFolo] = folo
        }
        return LoopbackSnapshot(rev: 40, counts: counts, items: dict, clients: clients(t, cindyOnline: cindyOnline, now: now),
                                sources: researchSources, routes: routes, settings: t.meta.settings, service: t.meta.service, log: [],
                                researchCandidates: researchCandidates, researchTotalCount: researchCandidates.count, researchTruncated: false)
    }

    @MainActor static func model(_ t: Templates, fixture: UISnapshotScene.Fixture) -> LoopbackModel {
        let m = LoopbackModel()
        m.replace(with: snapshot(t, fixture: fixture))
        m.noteServerFeatures(fixture == .research ? [featureResearch] : [])
        m.setConnectionState(.connected)
        return m
    }
}
