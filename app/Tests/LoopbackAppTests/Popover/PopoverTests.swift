import Foundation

import LoopbackClient
import Testing
@testable import LoopbackApp

/// Minimal valid protocol values for the client tests (SPEC §6.4). Every optional field that the
/// protocol requires to be present is present; nullable fields stay `null`.
private enum Fixture {
    static func time(_ seconds: Int) -> Time {
        let date = Date(timeIntervalSince1970: 1_766_000_000 + Double(seconds))
        return Time(date)
    }

    static let now = time(0)

    static func origin(sourceType: SourceType = .manual) -> Origin {
        Origin(
            sourceID: nil,
            sourceType: sourceType,
            channelLabel: "手动",
            senderLabel: nil,
            url: nil,
            ref: nil,
            trust: .owner,
            contentTrust: .owner,
            receivedAt: now
        )
    }

    static func item(
        id: ItemID,
        state: ItemState = .todo,
        group: ItemGroup = .need,
        title: String = "事项",
        enteredAt seconds: Int = 0,
        version: Int = 1
    ) -> ItemView {
        ItemView(
            id: id,
            kind: .task,
            state: state,
            group: group,
            title: title,
            summary: "",
            origin: origin(),
            assignee: nil,
            holder: nil,
            executor: nil,
            round: 1,
            plan: [],
            progressText: "",
            progressAt: nil,
            progressRev: 0,
            question: nil,
            reworkFeedback: nil,
            submissions: [],
            resume: nil,
            snooze: nil,
            waitOnLabel: nil,
            alert: nil,
            tracked: false,
            eligibilityLabel: nil,
            closeReason: nil,
            createdAt: now,
            updatedAt: now,
            stateEnteredAt: now,
            groupEnteredAt: time(seconds),
            closedAt: nil,
            version: version
        )
    }

    static func client(id: String = "cli_1", name: String = "cindy", state: ClientViewState = .approved) -> ClientView {
        ClientView(
            id: id,
            kind: .agent,
            name: name,
            displayName: name,
            letter: "C",
            state: state,
            online: true,
            lastSeenAt: now,
            heldCount: 0,
            trackedOpenCount: 0,
            createdAt: now,
            approvedAt: now
        )
    }

    static var researchCandidate: ResearchCandidateDetail {
        ResearchCandidateDetail(
            id: "rc_1", title: "端侧模型研究", version: 3, favoriteCount: 2, duplicateCount: 0,
            firstSeenAt: now, lastAddedAt: now,
            favorites: [ResearchSourceView(key: "s1", title: "合成来源", favoritedAt: now)], sourcesOmitted: 0)
    }

    static var researchBrief: ResearchBriefView {
        ResearchBriefView(
            schemaVersion: researchSchemaVersion, question: "哪条路线合适？", decision: "决定是否加入持久记忆",
            skill: researchSkillDeepMemo, externalSources: false, candidateID: "rc_1",
            sources: researchCandidate.favorites, sourcesOmitted: 0)
    }

}

private actor RecordingSender: PopoverCommandSending {
    struct Call: Sendable {
        let method: MethodName
        let data: Data
    }
    private(set) var calls: [Call] = []
    private var researchIgnoreError: ErrorCode?
    private var researchLaunchError: ErrorCode?
    private var researchLaunchErrorItemID: String?
    private var researchListCount = 0
    func setResearchIgnoreError(_ error: ErrorCode?) { researchIgnoreError = error }
    func setResearchLaunchError(_ error: ErrorCode?, itemID: String? = nil) {
        researchLaunchError = error
        researchLaunchErrorItemID = itemID
    }
    func send<P: Codable & Sendable & Equatable, R: Codable & Sendable & Equatable>(
        _ method: MethodName, params: P, as resultType: R.Type
    ) async throws -> R {
        calls.append(Call(method: method, data: try JSONEncoder().encode(params)))
        let result: any Encodable
        switch method {
        case .itemsAccept where calls.count == 1: throw RPCChannelError.timedOut
        case .itemsAccept, .itemsSnooze, .itemsReject, .itemsAssign: result = UndoResult(undoToken: "from-service", cursor: 10)
        case .itemsUndo, .itemsAnswer: result = MutationResult(cursor: 11)
        case .itemsCreate: result = ItemsCreateResult(itemID: "created", cursor: 11)
        case .researchList:
            researchListCount += 1
            let base = Fixture.researchCandidate
            if researchListCount == 1 {
                result = ResearchListResult(candidate: base, totalCount: 1, truncated: false)
            } else {
                let overLimit = ResearchCandidateDetail(summary: base.summary, favorites: base.favorites, sourcesOmitted: 2)
                result = ResearchListResult(candidate: overLimit, totalCount: 1, truncated: false)
            }
        case .researchLaunch:
            if let researchLaunchError {
                let details = researchLaunchErrorItemID.map { JSONObject(dictionaryLiteral: ("item_id", .string($0))) }
                throw ProtocolError(code: researchLaunchError, message: "", details: details)
            }
            result = ResearchLaunchResult(itemID: "created", cursor: 12)
        case .researchIgnore:
            if let researchIgnoreError { throw ProtocolError(code: researchIgnoreError, message: "") }
            result = MutationResult(cursor: 13)
        case .itemsReplySource:
            if calls.filter({ $0.method == method }).count == 1 {
                throw RPCChannelError.timedOut
            }
            result = ItemsReplySourceResult(outboundID: "sent", state: "sent", cursor: 11)
        case .itemsArchive:
            let next = calls.filter { $0.method == .itemsArchive }.count == 1
                ? ArchiveCursor(closedAt: Fixture.now, seq: 50) : nil
            let ids = next == nil ? [50, 51] : Array(1...50)
            let items = ids.map { Fixture.item(id: "arch-\($0)", state: .done) }
            result = ItemsArchiveResult(items: items, next: next)
        default: throw RPCChannelError.cancelled
        }
        return try JSONDecoder().decode(R.self, from: JSONEncoder().encode(result))
    }
}

@MainActor
private final class FakeSystem: PopoverPreferenceStore, ResumeSystem, ArtifactSystem {
    var preferences: [String: Bool] = [:]
    var scripts: [String] = []
    var removal: TimeInterval?
    var launches = 0
    func bool(forKey key: String) -> Bool? { preferences[key] }
    func set(_ value: Bool, forKey key: String) { preferences[key] = value }
    func directoryExists(_ path: String) -> Bool { path == "/Users/O'Brien" }
    func writeCommandFile(_ contents: String) throws -> URL {
        scripts.append(contents)
        return URL(fileURLWithPath: "/mock/resume.command")
    }
    func openInTerminal(_ file: URL) throws { launches += 1 }
    func scheduleRemoval(_ file: URL, after seconds: TimeInterval) { removal = seconds }
    func open(_ url: URL) { Issue.record("unexpected URL") }
    func isReadable(_ file: URL) -> Bool { false }
    func requiresReveal(_ file: URL) -> Bool { false }
    func openWithDefaultApp(_ file: URL) { Issue.record("unexpected open") }
    func revealInFinder(_ file: URL) { Issue.record("unexpected reveal") }
}

@Suite("Popover")
@MainActor
struct PopoverTests {
    private let system = FakeSystem()
    private let sender = RecordingSender()
    private func controller(_ items: [ItemView] = [], counts: Counts = .init(need: 0, pending: 0, running: 0, later: 0)) -> PopoverController {
        let model = LoopbackModel()
        model.replace(with: LoopbackSnapshot(rev: 1, counts: counts, items: Dictionary(uniqueKeysWithValues: items.map { ($0.id, $0) }),
                                             clients: [:], sources: [:], routes: [], settings: [:], service: nil, log: []))
        let c = PopoverController(model: model, runner: .init(sender: sender, retryDelays: [.zero]),
                                  prefs: system, resumeSystem: system, artifactSystem: system)
        c.rowFadeDuration = .zero
        c.toasts.autoDismiss = false
        return c
    }

    @Test("A-02 分组、排序、计数、空状态与副标题优先级")
    func groups() {
        let c = controller([Fixture.item(id: "lb-1"), Fixture.item(id: "lb-2", enteredAt: 60)],
                           counts: .init(need: 2, pending: 1, running: 1, later: 1))
        #expect(c.sections.map(\.kind) == [.need, .running, .later])
        #expect(c.visibleRowIDs == ["lb-2", "lb-1"])
        #expect(c.sections[0].count == c.model.counts.need)
        #expect(c.subtitle == "2 件待处理")
        #expect(c.sections[1].emptyText == "没有正在执行的任务")
        #expect(c.sections[2].collapsed)
        c.toggleLater()
        #expect(c.sections[2].emptyText == "没有被搁置的事项")
        let empty = controller()
        #expect(!empty.laterCollapsed)
        #expect(empty.sections[0].emptyText == "没有需要你处理的事项")
        #expect(empty.subtitle == "全部已闭环")
        #expect(controller(counts: .init(need: 0, pending: 1, running: 1, later: 1)).subtitle == "1 个执行中")
        #expect(controller(counts: .init(need: 0, pending: 1, running: 0, later: 1)).subtitle == "1 件待领取")
        #expect(controller(counts: .init(need: 0, pending: 0, running: 0, later: 1)).subtitle == "1 件稍后处理")
    }

    @Test("AM-041 研究候选分组折叠、截断与服务能力门禁")
    func researchCandidates() {
        let c = controller()
        c.model.noteServerFeatures([featureResearch])
        var snapshot = c.model.snapshot
        snapshot = LoopbackSnapshot(rev: snapshot.rev, counts: snapshot.counts, items: snapshot.items, clients: snapshot.clients,
                                    sources: snapshot.sources, routes: snapshot.routes, settings: snapshot.settings, service: snapshot.service,
                                    log: snapshot.log, researchCandidates: [Fixture.researchCandidate.summary], researchTotalCount: 4, researchTruncated: true)
        c.model.replace(with: snapshot)
        c.researchCandidatesDidChange()
        #expect(c.model.researchEnabled)
        #expect(c.sections.map(\.kind) == [.need, .running, .research, .later])
        let research = c.sections.first { $0.kind == .research }!
        #expect(research.collapsed)
        #expect(research.totalCount == 4 && research.truncated)
        #expect(!c.visibleRowIDs.contains("rc_1"))
        c.toggleResearchCandidates()
        #expect(c.visibleRowIDs.contains("rc_1"))
        #expect(c.sections.first { $0.kind == .research }?.displayCount == 4)
        c.model.noteServerFeatures([])
        #expect(!c.sections.contains { $0.kind == .research })
        c.model.noteServerFeatures([featureResearch])
        let updated = ResearchCandidateSummary(id: "rc_1", title: "端侧模型研究", version: 4, favoriteCount: 3, duplicateCount: 0,
                                               firstSeenAt: Fixture.now, lastAddedAt: Fixture.now)
        var updatedSnapshot = c.model.snapshot
        updatedSnapshot = LoopbackSnapshot(rev: updatedSnapshot.rev, counts: updatedSnapshot.counts, items: updatedSnapshot.items,
                                           clients: updatedSnapshot.clients, sources: updatedSnapshot.sources, routes: updatedSnapshot.routes,
                                           settings: updatedSnapshot.settings, service: updatedSnapshot.service, log: updatedSnapshot.log,
                                           researchCandidates: [updated], researchTotalCount: 4, researchTruncated: true)
        c.model.replace(with: updatedSnapshot)
        c.researchCandidatesDidChange()
        #expect(c.researchCandidateHasUpdate(updated))
        if c.researchCandidatesCollapsed { c.toggleResearchCandidates() }
        #expect(c.sections.first { $0.kind == .research }?.visibleRows.first?.status == "有更新")
        c.openResearchLaunch("rc_1", version: 4)
        #expect(!c.researchCandidateHasUpdate(updated))
    }

    @Test("AM-041 发起研究携带版本、决策、智能体与 Skill；忽略不建任务")
    func researchLaunch() async throws {
        let c = controller()
        c.model.noteServerFeatures([featureResearch])
        var snapshot = c.model.snapshot
        snapshot = LoopbackSnapshot(rev: snapshot.rev, counts: snapshot.counts, items: snapshot.items,
                                    clients: ["cli_1": Fixture.client()], sources: snapshot.sources, routes: snapshot.routes,
                                    settings: snapshot.settings, service: snapshot.service, log: snapshot.log,
                                    researchCandidates: [Fixture.researchCandidate.summary], researchTotalCount: 1, researchTruncated: false)
        c.model.replace(with: snapshot)
        c.openResearchLaunch("rc_1")
        for _ in 0..<50 where c.researchLaunchVersion == nil { await Task.yield() }
        #expect(c.researchLaunchVersion == 3)
        #expect(c.recommendedResearchAgentID == "cli_1")
        c.researchQuestion = "  哪条记忆路线合适？  "
        c.researchDecision = "决定是否加入持久记忆"
        c.researchAgentID = "cli_1"
        await c.submitResearchLaunch()
        let call = try #require(await sender.calls.last { $0.method == .researchLaunch })
        let params = try JSONDecoder().decode(ResearchLaunchParams.self, from: call.data)
        #expect(params.candidateID == "rc_1")
        #expect(params.expectedVersion == 3)
        #expect(params.question == "哪条记忆路线合适？")
        #expect(params.decision == "决定是否加入持久记忆")
        #expect(params.assignTo.clientID == "cli_1")
        #expect(params.skill == researchSkillDeepMemo)
        #expect(params.externalSources == true)
        #expect(params.acknowledgeSourceLimit == nil)
        // 第二次详情带 sources_omitted：主按钮语义改为确认超限，请求必须显式带 true。
        c.openResearchLaunch("rc_1")
        for _ in 0..<50 where c.researchLaunchCandidate?.sourcesOmitted != 2 { await Task.yield() }
        #expect(c.researchLaunchOverLimit)
        c.researchQuestion = "哪条路线合适？"
        c.researchDecision = "决定方向"
        c.researchAgentID = "cli_1"
        await c.submitResearchLaunch()
        let overLimitCall = try #require(await sender.calls.last { $0.method == .researchLaunch })
        #expect(try JSONDecoder().decode(ResearchLaunchParams.self, from: overLimitCall.data).acknowledgeSourceLimit == true)
        await c.ignoreCandidate("rc_1", version: 3)
        let ignored = try #require(await sender.calls.last { $0.method == .researchIgnore })
        let ignore = try JSONDecoder().decode(ResearchIgnoreParams.self, from: ignored.data)
        #expect(ignore.candidateID == "rc_1" && ignore.expectedVersion == 3)
        #expect(await sender.calls.filter { $0.method == .itemsCreate }.isEmpty)
    }

    @Test("AM-041 无已批准 Agent 时禁止提交；INVALID_STATE 可打开已有任务")
    func researchLaunchRecovery() async {
        let c = controller()
        c.model.noteServerFeatures([featureResearch])
        var snapshot = c.model.snapshot
        snapshot = LoopbackSnapshot(rev: snapshot.rev, counts: snapshot.counts, items: snapshot.items, clients: [:],
                                    sources: snapshot.sources, routes: snapshot.routes, settings: snapshot.settings,
                                    service: snapshot.service, log: snapshot.log,
                                    researchCandidates: [Fixture.researchCandidate.summary], researchTotalCount: 1, researchTruncated: false)
        c.model.replace(with: snapshot)
        c.openResearchLaunch("rc_1")
        for _ in 0..<50 where c.researchLaunchVersion == nil { await Task.yield() }
        #expect(c.researchLaunchAgentChoices.isEmpty && c.recommendedResearchAgentID == nil)
        c.researchQuestion = "哪条路线合适？"
        c.researchDecision = "决定方向"
        await c.submitResearchLaunch()
        #expect(c.researchLaunchError == "这个智能体尚未接入，请换一个")
        #expect(await sender.calls.filter { $0.method == .researchLaunch }.isEmpty)

        await sender.setResearchLaunchError(.invalidState, itemID: "task_existing")
        snapshot = LoopbackSnapshot(rev: snapshot.rev, counts: snapshot.counts, items: ["task_existing": Fixture.item(id: "task_existing")],
                                    clients: ["cli_1": Fixture.client()], sources: snapshot.sources, routes: snapshot.routes,
                                    settings: snapshot.settings, service: snapshot.service, log: snapshot.log,
                                    researchCandidates: [Fixture.researchCandidate.summary], researchTotalCount: 1, researchTruncated: false)
        c.model.replace(with: snapshot)
        c.openResearchLaunch("rc_1")
        for _ in 0..<50 where c.researchLaunchVersion == nil { await Task.yield() }
        c.researchQuestion = "哪条路线合适？"
        c.researchDecision = "决定方向"
        c.researchAgentID = "cli_1"
        await c.submitResearchLaunch()
        #expect(c.researchLaunchError == "这个候选已经处理过了")
        #expect(c.researchLaunchExistingItemID == "task_existing")
        c.openResearchExistingItem()
        #expect(c.nav.screen == .detail("task_existing"))
    }

    @Test("AM-041 忽略冲突提示并保留卡片更新标记")
    func researchIgnoreConflict() async {
        let c = controller()
        c.model.noteServerFeatures([featureResearch])
        var snapshot = c.model.snapshot
        snapshot = LoopbackSnapshot(rev: snapshot.rev, counts: snapshot.counts, items: snapshot.items, clients: snapshot.clients,
                                    sources: snapshot.sources, routes: snapshot.routes, settings: snapshot.settings, service: snapshot.service,
                                    log: snapshot.log, researchCandidates: [Fixture.researchCandidate.summary], researchTotalCount: 1, researchTruncated: false)
        c.model.replace(with: snapshot)
        c.researchCandidatesDidChange()
        await sender.setResearchIgnoreError(.versionConflict)
        await c.ignoreCandidate("rc_1", version: 3)
        #expect(c.toasts.current?.text == "候选刚刚有了新变化，请确认后再忽略")
        #expect(c.researchCandidateHasUpdate(Fixture.researchCandidate.summary))
        #expect(await sender.calls.filter { $0.method == .researchIgnore }.count == 1)
    }

    @Test("AM-041 研究时间线经 JSON 往返保留，最新提交在前")
    func researchTimelineRoundTrip() throws {
        var item = Fixture.item(id: "task_research_timeline", state: .done)
        item.round = 2
        item.research = Fixture.researchBrief
        let now = Fixture.now
        let first = Submission(round: 1, summary: "第一轮", artifacts: [], submittedAt: now,
                               by: ClientRef(id: "cli_1", name: "cindy", displayName: "cindy", letter: "C", removed: false))
        let second = Submission(round: 2, summary: "第二轮", artifacts: [], submittedAt: now, by: first.by)
        item.submissions = [second, first]
        item.timeline = [
            TimelineEvent(seq: 1, at: now, actor: "user", type: .itemRejected, text: "打回修改：证据不足",
                          data: ["round": .integer(1), "reason": .string("证据不足")]),
            TimelineEvent(seq: 2, at: now, actor: "user", type: .itemAccepted, text: "验收通过",
                          data: ["round": .integer(2), "artifacts": .array([
                              .object(["id": .string("art_research_memo"), "sha256": .string("")]),
                          ])]),
        ]
        let decoded = try JSONDecoder().decode(ItemView.self, from: JSONEncoder().encode(item))
        #expect(decoded.timeline?.count == 2)
        #expect(decoded.timeline?.last?.type == .itemAccepted)
        #expect(decoded.timeline?.last?.data["round"]?.intValue == 2)
        #expect(PopoverDetailBuilder.latestSubmission(decoded)?.round == 2)
    }

    @Test("AM-041 研究候选头部与两个按钮进入上下键序列，Sheet 返回实际按钮焦点")
    func researchKeyboardSequence() {
        let c = controller([Fixture.item(id: "task_1")])
        c.model.noteServerFeatures([featureResearch])
        var snapshot = c.model.snapshot
        snapshot = LoopbackSnapshot(rev: snapshot.rev, counts: snapshot.counts, items: snapshot.items, clients: ["cli_1": Fixture.client()],
                                    sources: snapshot.sources, routes: snapshot.routes, settings: snapshot.settings, service: snapshot.service,
                                    log: snapshot.log, researchCandidates: [Fixture.researchCandidate.summary], researchTotalCount: 1, researchTruncated: false)
        c.model.replace(with: snapshot)
        c.researchCandidatesDidChange()
        if c.researchCandidatesCollapsed { c.toggleResearchCandidates() }
        c.noteFocus(.control("section.research"))
        #expect(c.handleKey(.down))
        #expect(c.focusRequest == .row("rc_1"))
        c.noteFocus(c.focusRequest)
        #expect(c.handleKey(.down))
        #expect(c.focusRequest == .control("qa.rc_1.发起研究"))
        c.noteFocus(c.focusRequest)
        #expect(c.handleKey(.down))
        #expect(c.focusRequest == .control("qa.rc_1.忽略"))
        c.noteFocus(c.focusRequest)
        #expect(c.handleKey(.up))
        #expect(c.focusRequest == .control("qa.rc_1.发起研究"))
        c.noteFocus(.control("section.research"))
        #expect(c.handleKey(.enter))
        #expect(c.researchCandidatesCollapsed)
        c.perform(.launchResearch, on: "rc_1")
        c.dismissSheet()
        #expect(c.focusRequest == .control("qa.rc_1.发起研究"))
    }

    @Test("AM-041 研究打回必须选结构化原因，并保留在反馈开头")
    func researchRejectReasons() async throws {
        var item = Fixture.item(id: "task_research", state: .awaitingReview)
        item.research = Fixture.researchBrief
        let c = controller([item])
        c.perform(.reject, on: item.id)
        c.draftText = "补充对照实验"
        await c.submitReject(item.id)
        #expect(c.draftError == "请至少选择一个打回原因")
        #expect(await sender.calls.filter { $0.method == .itemsReject }.isEmpty)
        await c.submitReject(item.id, reasons: ["证据不足"])
        let call = try #require(await sender.calls.first { $0.method == .itemsReject })
        let params = try JSONDecoder().decode(ItemsRejectParams.self, from: call.data)
        #expect(params.feedback.hasPrefix("原因：证据不足\n批注：补充对照实验"))
        let detail = PopoverDetailBuilder.detail(item, context: c.context)
        #expect(detail.fields.contains(.researchQuestion("哪条路线合适？")))
        #expect(detail.fields.contains(.researchDecision("决定是否加入持久记忆")))
    }

    @Test("A-03 每个状态的快捷动作和详情按钮")
    func actions() {
        typealias Case = (ItemState, Bool, [PopoverRow.QuickAction], [DetailAction], DetailAction?, DetailAction?)
        // 第二项：事项有没有提交。T12 提交必然带一条 Submission，所以等待验收总有「打开成果」；
        // 其余状态按有没有提交决定（ArtifactAccessTests 覆盖有提交的情形）。
        let cases: [Case] = [
            (.todo, false, [.complete,.snooze], [], .snooze,.accept),
            (.awaitingReview, true, [.complete,.snooze],[.openArtifacts,.snooze],.reject,.accept),
            (.awaitingReview, false, [.complete,.snooze],[.snooze],.reject,.accept),
            (.waitingInput, false, [.answer,.snooze],[.release,.dismiss],.snooze,.answer),
            (.pending, false, [.assign],[.copyClaimCommand,.dismiss],.takeOver,.assign),
            (.inProgress, false, [],[.dismiss],.release,nil),
            (.alertOpen, false, [.handle,.snooze],[.goToConnectors],.snooze,.reauthorize),
            (.waitingOn, false, [.wake],[],nil,.wake), (.snoozed, false, [.wake],[],nil,.wake),
            (.done, false, [],[],nil,nil), (.resolved, false, [],[],nil,nil)
        ]
        let ctx = PopoverContext(now: Date(), isStale: true)
        for (state, hasResult, quick, inline, secondary, primary) in cases {
            var item = Fixture.item(id: "x", state: state)
            if hasResult {
                let file = ArtifactMeta(id: "a", round: 1, name: "结果.md", size: 12, sha256: "", uti: "net.daringfireball.markdown", openPolicy: .preview, missing: false)
                item.submissions = [.init(round: 1, summary: "已完成", artifacts: [file], submittedAt: Fixture.now, by: .init(id: "cli_1", name: "cindy", displayName: "cindy", letter: "C", removed: false))]
            }
            let row = PopoverListBuilder.row(item, context: ctx)
            let detail = PopoverDetailBuilder.detail(item, context: ctx)
            #expect(row.quickActions == quick)
            #expect(detail.inlineActions == inline, "\(state)")
            #expect(detail.primary == primary)
            #expect(detail.secondary == secondary)
            #expect(!detail.actionsEnabled)
        }
    }

    @Test("A-04 相对时间临界值")
    func relativeTime() {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(secondsFromGMT: 0)!
        let now = Date(timeIntervalSince1970: 259200)
        for (seconds, expected) in [(59,"刚刚"), (60,"1 分钟前"), (3599,"59 分钟前"), (3600,"1 小时前"),
                                    (86399,"23 小时前"), (86400,"昨天 00:00"), (172800,"1月2日")] {
            #expect(PopoverText.relative(now.addingTimeInterval(-Double(seconds)), now: now, calendar: calendar) == expected)
        }
    }

    @Test("A-05 面板空值提示")
    func validation() {
        let forms: [(SheetValidation.Form,String)] = [
            (.answer(agent: "X"),"请先写一句回复，X 才能继续执行。"),(.reject(agent: "X"),"请写一句要改什么，X 才知道怎么改。"),
            (.quickRecord,"请写下这件事是什么，再记录。"),(.replySource,"请先写回复内容。")]
        for (form, expected) in forms {
            #expect(SheetValidation.error("  ", form: form) == expected)
            #expect(SheetValidation.error("内容", form: form) == nil)
        }
    }

    @Test("A-06 键盘导航与弹层返回焦点")
    func navigation() {
        var nav = PopoverNavigation()
        nav.moveSelection(by: 1, in: ["a","b"])
        nav.moveSelection(by: 1, in: ["a","b"])
        #expect(nav.selection == "b")
        nav.openDetail("b")
        nav.present(.artifacts("b"), returnFocus: .detail(.openArtifacts))
        nav.present(.approveClient("b"))
        #expect(nav.escape(pinned: true) == .closedConfirm)
        #expect(nav.escape(pinned: true) == .closedSheet(returnFocus: .detail(.openArtifacts)))
        #expect(nav.escape(pinned: true) == .popped(returnFocus: .row("b")))
        #expect(nav.escape(pinned: true) == .ignored)
        #expect(nav.escape(pinned: false) == .closePopover)
    }

    @Test("A-06 Esc 经控制器逐层返回：确认框 → 面板 → 详情或归档 → 收起；固定时根列表不收起（AM-034）")
    func escapeSequence() {
        var item = Fixture.item(id: "x")
        item.resume = Resume(template: .cindy, sessionID: "abc123", cwd: "/Users/O'Brien")
        let c = controller([item])
        var closed = 0
        c.hooks.closePopover = { closed += 1 }

        // 根列表、未固定：收起。
        #expect(c.handleKey(.escape))
        #expect(closed == 1)
        // 详情 → 回到列表，焦点回到原来那一行。
        c.openDetail("x")
        c.focusRequest = nil
        #expect(c.handleKey(.escape))
        #expect(c.nav.screen == .list && c.focusRequest == .row("x") && closed == 1)
        // 归档 → 回到列表。
        c.openArchive()
        c.focusRequest = nil
        #expect(c.handleKey(.escape))
        #expect(c.nav.screen == .list && c.focusRequest == .row("x") && closed == 1)
        // 详情 → 面板 → 确认框：每按一次只退一层。
        c.openDetail("x")
        c.focusRequest = nil
        c.perform(DetailAction.answer, on: "x")
        c.draftText = "好的"
        c.requestSend("x")
        #expect(c.nav.confirm == .answer("x"))
        #expect(c.handleKey(.escape))
        #expect(c.nav.confirm == nil && c.nav.sheet == .answer("x") && c.nav.screen == .detail("x"))
        #expect(c.focusRequest == .control("sheet.submit") && closed == 1)
        #expect(c.handleKey(.escape))
        #expect(c.nav.sheet == nil && c.nav.screen == .detail("x"))
        #expect(c.focusRequest == .detail(.answer) && closed == 1)
        #expect(c.handleKey(.escape))
        #expect(c.nav.screen == .list && c.focusRequest == .row("x") && closed == 1)
        #expect(c.handleKey(.escape))
        #expect(closed == 2)
        // 详情页上的「回到 X」确认框：Esc 只关确认框，焦点回到「回到 X」。
        c.openDetail("x")
        c.focusRequest = nil
        c.startResume("x")
        guard case .resume = c.nav.confirm else { Issue.record("缺少确认框"); return }
        #expect(c.handleKey(.escape))
        #expect(c.nav.confirm == nil && c.nav.sheet == nil && c.nav.screen == .detail("x"))
        #expect(c.focusRequest == .detail(.resume) && closed == 2)
        // 固定：详情、面板照常返回，根列表 Esc 不收起，但事件仍被消费。
        c.hooks.isPinned = { true }
        #expect(c.handleKey(.escape))
        #expect(c.nav.screen == .list && c.focusRequest == .row("x") && closed == 2)
        c.openQuickRecord()
        c.focusRequest = nil
        #expect(c.nav.sheet == .quickRecord)
        #expect(c.handleKey(.escape))
        #expect(c.nav.sheet == nil && c.nav.screen == .list && c.focusRequest == .quickRecord && closed == 2)
        #expect(c.handleKey(.escape))
        #expect(closed == 2)
    }

    @Test("A-07 确认、模板隔离、引号转义与清理")
    func resume() {
        var x = Fixture.item(id: "x"), y = Fixture.item(id: "y")
        x.resume = Resume(template: .codex, sessionID: "123", cwd: "/Users/O'Brien")
        y.resume = Resume(template: .claudeCode, sessionID: "123", cwd: "/Users/O'Brien")
        let c = controller([x,y])
        c.startResume("x")
        guard case .resume(_, let command) = c.nav.confirm else { Issue.record("missing confirmation"); return }
        #expect(command.commandLine == #"cd -- '/Users/O'\''Brien' && exec codex resume '123'"#)
        #expect(system.scripts.isEmpty)
        c.resumeSkipConfirm = true
        c.confirmResume()
        c.startResume("x")
        #expect(system.scripts == Array(repeating: "#!/bin/sh\n" + command.commandLine + "\n", count: 2))
        #expect(system.removal == 60)
        c.startResume("y")
        #expect(c.nav.confirm != nil)
        #expect(system.launches == 2)
        for bad in ["", "a\nb", "a\n", "a;", "x y", String(repeating: "x", count: 129)] {
            #expect(!ResumeCommandBuilder.isValidSessionID(bad))
        }
    }

    @Test("A-07 「回到 X」拒绝前导短横线的 session_id（AM-025）")
    func resumeLeadingDash() {
        // codex 与 claude-code 各拒绝一次：不弹确认框、不生成或打开 .command。
        for template: ResumeTemplate in [.codex, .claudeCode] {
            let item: ItemView = {
                var item = Fixture.item(id: template.rawValue)
                item.resume = Resume(template: template, sessionID: "-abc123", cwd: "/Users/O'Brien")
                return item
            }()
            let c = controller([item])
            let launches = system.launches, scriptCount = system.scripts.count
            guard let resume = item.resume else { Issue.record("item 缺少 resume"); continue }
            #expect(ResumeCommandBuilder.build(resume, directoryExists: { _ in true }) == .failure(.invalidSessionID))
            c.startResume(item.id)
            #expect(c.nav.confirm == nil)
            #expect(c.toasts.current?.text == "无法回到 会话：会话信息无效或目录不存在")
            #expect(system.launches == launches)
            #expect(system.scripts.count == scriptCount)
        }
        // cindy 链接不受 shell 选项限制，前导短横线仍按模板生成。
        var cindy = Fixture.item(id: "c")
        cindy.resume = Resume(template: .cindy, sessionID: "-abc123")
        guard let cindyResume = cindy.resume else { Issue.record("item 缺少 resume"); return }
        if case .failure = ResumeCommandBuilder.build(cindyResume, directoryExists: { _ in true }) {
            Issue.record("cindy 链接不应受前导短横线限制")
        }
        // 对照：合法 ID 仍按原模板工作。
        for template: ResumeTemplate in [.codex, .claudeCode] {
            let resume = Resume(template: template, sessionID: "abc123", cwd: "/Users/O'Brien")
            guard case .success(let command) = ResumeCommandBuilder.build(resume, directoryExists: { _ in true }) else {
                Issue.record("合法 ID 应正常生成命令")
                continue
            }
            let tool = template == .codex ? "codex resume 'abc123'" : "claude --resume 'abc123'"
            #expect(command.commandLine == #"cd -- '/Users/O'\''Brien' && exec "# + tool)
        }
    }

    @Test("A-08 成果从严采用打开策略")
    func artifacts() {
        var file = ArtifactMeta(id: "a", round: 1, name: "notes.txt", size: 10, sha256: "", uti: "public.plain-text", openPolicy: .preview, missing: false)
        #expect(ArtifactPolicy.actions(for: file) == [.quickLook,.openWithDefaultApp])
        #expect(ArtifactPolicy.actions(for: file, resolved: .revealOnly) == [.revealInFinder])
        for name in ["a.HTML", "a.SVG", "a.command", "a.py"] {
            file.name = name
            #expect(ArtifactPolicy.actions(for: file) == [.revealInFinder])
        }
        file.missing = true
        #expect(ArtifactPolicy.actions(for: file).isEmpty)
    }

    @Test("A-09 快速记录交给谁与字符上限")
    func quickRecord() {
        #expect(QuickRecordTarget.layout(for: 4) == .segmented)
        #expect(QuickRecordTarget.layout(for: 5) == .chips)
        let targets = QuickRecordTarget.options(approvedAgents: [Fixture.client()])
        #expect(targets.map(\.label) == ["我自己","cindy","待领取"])
        let limit = String(repeating: "界", count: 120)
        #expect(SheetValidation.error(limit, form: .quickRecord) == nil)
        #expect(SheetValidation.error(limit + "a", form: .quickRecord) != nil)
        #expect(PopoverText.clamp(limit + "a", to: 120) == limit)
    }

    @Test("A-03 验收请求重试、版本、撤销令牌、搁置自动展开与归档翻页")
    func commands() async throws {
        let item = Fixture.item(id: "x", version: 7)
        let c = controller([item])
        await c.accept("x", fadeOut: true)
        #expect(c.toasts.current?.action == .undo(token: "from-service"))
        #expect(c.toasts.current?.duration == 5)
        await c.undo("from-service")
        await c.snooze("x", choice: c.snoozeChoices[0])
        #expect(!c.laterCollapsed)
        await c.loadArchive(reset: true)
        await c.loadArchive(reset: false)
        await c.loadArchive(reset: false)
        let calls = await sender.calls
        #expect(calls.map(\.method) == [.itemsAccept,.itemsAccept,.itemsUndo,.itemsSnooze,.itemsArchive,.itemsArchive])
        let decoder = JSONDecoder()
        let params = try decoder.decode(ItemActionParams.self, from: calls[0].data)
        #expect(params.expectedVersion == 7)
        #expect(params.requestID?.isEmpty == false)
        #expect(try decoder.decode(ItemActionParams.self, from: calls[1].data) == params)
        #expect(try decoder.decode(ItemsUndoParams.self, from: calls[2].data).undoToken == "from-service")
        let page = try decoder.decode(ItemsArchiveParams.self, from: calls[5].data)
        #expect(page.limit == 50 && page.before?.seq == 50)
        #expect(c.archiveRows.map(\.id) == (1...51).map { "arch-\($0)" })
        c.nav.openArchive()
        #expect(c.handleKey(.up))
        #expect(c.focusRequest == .archiveRow("arch-51"))
        #expect(c.handleKey(.up))
        #expect(c.focusRequest == .archiveRow("arch-50"))
    }
}

extension PopoverTests {
    @Test("A-03 离线执行者、返工、第三方路由、系统提醒和提交记录")
    func variants() {
        var client = Fixture.client()
        client.online = false
        let holder = ClientRef(id: client.id, name: client.name, displayName: client.displayName, letter: "C", removed: false)
        let context = PopoverContext(now: Fixture.now.date!, clients: [client.id: client])
        var item = Fixture.item(id: "x", state: .inProgress, group: .running)
        item.holder = holder
        item.plan = [.init(index: 0, title: "第一步", status: .done), .init(index: 1, title: "第二步", status: .doing)]
        let row = PopoverListBuilder.row(item, context: context)
        #expect(row.detail == "执行者离线 · 任务已保留")
        #expect(row.leading == .ring(done: 1, total: 2))
        #expect(PopoverListBuilder.stepMarkers(item, offline: true) == [.done,.currentIdle])
        #expect(PopoverDetailBuilder.detail(item, context: context).fields.contains(.result(summary: nil, files: [], placeholder: "生成中，完成后出现在这里")))
        item.holder = nil
        item.state = .pending
        item.origin.trust = .thirdParty
        #expect(PopoverDetailBuilder.claimRule(item, context: context).contains("需要你指派"))
        item.assignee = holder
        item.round = 2
        item.reworkFeedback = "补齐摘要"
        #expect(PopoverDetailBuilder.claimRule(item, context: context).contains("返工（第 2 轮）"))
        #expect(PopoverDetailBuilder.detail(item, context: context).fields.contains(.rework("补齐摘要")))
        item.state = .alertOpen
        item.alert = .init(code: .clientApproval, subjectID: client.id, message: "接入", affected: ["X"])
        #expect(PopoverListBuilder.row(item, context: context).meta == "请求接入 · 接入")
        #expect(PopoverDetailBuilder.detail(item, context: context).primary == .approveClient)
        item.state = .awaitingReview
        item.submissions = [.init(round: 2, summary: "只有说明", artifacts: [], submittedAt: Fixture.now, by: holder)]
        #expect(PopoverDetailBuilder.detail(item, context: context).fields.contains(.result(summary: "只有说明", files: [], placeholder: nil)))
        let missing = ArtifactMeta(id: "a", round: 2, name: "结果.txt", size: 12, sha256: "", uti: "public.plain-text", openPolicy: .preview, missing: true)
        item.submissions[0].artifacts = [missing]
        #expect(PopoverDetailBuilder.detail(item, context: context).fields.contains(.result(summary: "只有说明", files: [missing], placeholder: nil)))
    }

    @Test("A-05 面板保留打开时的版本、断线禁用与冲突文案")
    func optimisticVersion() async throws {
        var item = Fixture.item(id: "x", version: 5)
        let c = controller([item])
        c.perform(PopoverRow.QuickAction.snooze, on: item.id)
        item.version = 6
        c.model.apply(event: .itemUpserted(.init(item: item)), seq: 2)
        await c.snooze(item.id, choice: c.snoozeChoices[0])
        c.model.markDisconnected()
        await c.accept(item.id, fadeOut: false)
        let calls = await sender.calls
        #expect(calls.count == 1)
        #expect(try JSONDecoder().decode(ItemsSnoozeParams.self, from: calls[0].data).expectedVersion == 5)
        for (code, message): (ErrorCode, String) in [
            (.versionConflict, "操作未完成：事项刚刚有了新变化"), (.invalidState, "操作未完成：事项的状态已经变了"),
            (.undoConflict, "无法撤销：事项刚刚有了新变化"), (.undoExpired, "已超过撤销时间")
        ] {
            #expect(PopoverErrorText.text(for: ProtocolError(code: code, message: "")) == message)
        }
    }
}

extension PopoverTests {
    @Test("A-05 回答、打回和回复来源的请求与面板状态")
    func sendForms() async throws {
        let c = controller([Fixture.item(id: "x", version: 8)])
        c.perform(DetailAction.answer, on: "x")
        c.requestSend("x")
        #expect(c.draftError != nil)
        c.draftText = "保留原文"
        c.requestSend("x")
        #expect(c.nav.confirm == .answer("x"))
        c.dismissConfirm()
        #expect(await sender.calls.isEmpty)
        c.requestSend("x")
        await c.confirmSend()
        #expect(c.nav.sheet == nil)
        c.perform(DetailAction.reject, on: "x")
        c.draftText = "请增加来源"
        await c.submitReject("x")
        c.perform(DetailAction.replySource, on: "x")
        c.draftText = "<at user_id=\"all\">"
        c.requestSend("x")
        #expect(c.nav.confirm == .reply("x"))
        await c.confirmSend()
        #expect(c.replyStatus == .unknown)
        #expect(c.nav.sheet == .replySource("x"))
        let draft = c.draftText
        c.requestSend("x")
        #expect(c.nav.confirm == .reply("x"))
        await c.confirmSend()
        #expect(c.nav.sheet == nil)
        let calls = await sender.calls
        try #require(calls.count == 4)
        let decoder = JSONDecoder()
        let answer = try decoder.decode(ItemsAnswerParams.self, from: calls[0].data)
        #expect(answer.expectedVersion == 8 && answer.text == "保留原文")
        #expect(try decoder.decode(ItemsRejectParams.self, from: calls[1].data).feedback == "请增加来源")
        let initial = try decoder.decode(ItemsReplySourceParams.self, from: calls[2].data)
        let retry = try decoder.decode(ItemsReplySourceParams.self, from: calls[3].data)
        #expect(initial.text == draft && retry.text == draft)
        #expect(initial.requestID != retry.requestID)
    }

    @Test("A-09 快速记录向服务发送目标并显示提示")
    func create() async throws {
        let c = controller()
        c.openQuickRecord()
        c.quickRecordTarget = .pool
        c.draftText = "整理会议纪要"
        await c.submitQuickRecord()
        #expect(c.toasts.current?.text == "已进入「待领取」，等待智能体领取")
        #expect(c.nav.sheet == nil)
        let calls = await sender.calls
        let call = try #require(calls.first)
        let params = try JSONDecoder().decode(ItemsCreateParams.self, from: call.data)
        #expect(call.method == .itemsCreate)
        #expect(params.title == "整理会议纪要")
        #expect(params.assignTo.kind == .pool)
    }
}

extension PopoverTests {
    @Test("验收仅适用于待处理和等待验收，预览保留打开时的版本")
    func acceptFromPreview() async throws {
        var item = Fixture.item(id: "preview", state: .inProgress)
        let c = controller([item])
        await c.accept(item.id, fadeOut: false)
        #expect(await sender.calls.isEmpty)
        item.state = .awaitingReview
        item.version = 2
        c.model.apply(event: .itemUpserted(.init(item: item)), seq: 2)
        c.perform(DetailAction.openArtifacts, on: item.id)
        item.version = 3
        c.model.apply(event: .itemUpserted(.init(item: item)), seq: 3)
        await c.accept(item.id, fadeOut: false)
        let call = try #require(await sender.calls.first)
        #expect(try JSONDecoder().decode(ItemActionParams.self, from: call.data).expectedVersion == 2)
    }

    @Test("行淡出期间新打开的面板保留草稿")
    func acceptWhileOpeningSheet() async throws {
        let c = controller([Fixture.item(id: "x")])
        c.rowFadeDuration = .milliseconds(30)
        let request = Task { await c.accept("x", fadeOut: true) }
        while !c.isLeaving("x") {
            await Task.yield()
            if !(await sender.calls).isEmpty { break }
        }
        c.openQuickRecord()
        c.draftText = "新草稿"
        await request.value
        #expect(c.nav.sheet == .quickRecord)
        #expect(c.draftText == "新草稿")
    }

    @Test("真实临时命令文件权限与定时清理")
    func commandFileLifecycle() async throws {
        let system = LiveResumeSystem()
        let file = try system.writeCommandFile("#!/bin/sh\n")
        defer { try? FileManager.default.removeItem(at: file) }
        #expect(file.pathExtension == "command")
        let regular = file.deletingPathExtension().appendingPathExtension("webloc")
        try Data().write(to: regular)
        defer { try? FileManager.default.removeItem(at: regular) }
        #expect(LiveArtifactSystem().requiresReveal(regular))
        let attributes = try FileManager.default.attributesOfItem(atPath: file.path)
        #expect((attributes[.posixPermissions] as? NSNumber)?.intValue == 0o700)
        system.scheduleRemoval(file, after: 0)
        for _ in 0..<100 where FileManager.default.fileExists(atPath: file.path) {
            try await Task.sleep(for: .milliseconds(10))
        }
        #expect(!FileManager.default.fileExists(atPath: file.path))
    }
}
