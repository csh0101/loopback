import Foundation

import LoopbackClient
import Testing
@testable import LoopbackApp

/// 「打开成果」 everywhere a submission exists (pending / rework, in progress, waiting, review, done),
/// from the archive, and the §17.5 policy per file. User request 2026-12-02: files an agent hands in
/// must stay openable before and after review; opening them changes nothing about the item.
@Suite("成果入口：各状态、归档与 §17.5")
@MainActor
struct ArtifactAccessTests {
    private enum F {
        static let now = Time(Date(timeIntervalSince1970: 1_766_000_000))
        static let cindy = ClientRef(id: "cli_cindy", name: "cindy", displayName: "Cindy", letter: "C", removed: false)

        static func file(_ id: String, name: String, uti: String = "public.plain-text",
                         policy: OpenPolicy = .preview, missing: Bool = false, round: Int = 1) -> ArtifactMeta {
            ArtifactMeta(id: id, round: round, name: name, size: 2048, sha256: "", uti: uti, openPolicy: policy, missing: missing)
        }

        static func submission(_ round: Int = 1, summary: String = "已完成", files: [ArtifactMeta] = []) -> Submission {
            Submission(round: round, summary: summary, artifacts: files, submittedAt: now, by: cindy)
        }

        static func group(_ state: ItemState) -> ItemGroup {
            switch state {
            case .pending: .pending
            case .inProgress: .running
            case .waitingInput, .awaitingReview, .todo, .alertOpen: .need
            case .snoozed, .waitingOn: .later
            case .done: .done
            case .resolved: .hidden
            }
        }

        static func item(id: ItemID, state: ItemState, round: Int = 1, submissions: [Submission] = [],
                         closeReason: CloseReason? = nil, version: Int = 1, kind: ItemKind = .task,
                         timeline: [TimelineEvent]? = nil) -> ItemView {
            ItemView(
                id: id, kind: kind, state: state, group: group(state), title: "事项 \(id)",
                summary: "",
                origin: Origin(sourceType: .manual, channelLabel: "手动", trust: .owner, contentTrust: .owner, receivedAt: now),
                assignee: nil, holder: state == .inProgress || state == .waitingInput || state == .awaitingReview ? cindy : nil,
                executor: submissions.isEmpty ? nil : cindy,
                round: round, plan: [], progressText: "", progressRev: 0,
                question: nil, reworkFeedback: nil, submissions: submissions, resume: nil, snooze: nil,
                waitOnLabel: nil, alert: nil, tracked: false, eligibilityLabel: nil, closeReason: closeReason,
                createdAt: now, updatedAt: now, stateEnteredAt: now, groupEnteredAt: now,
                closedAt: state == .done ? now : nil, version: version, timeline: timeline
            )
        }
    }

    private let system = RecordingSystem()
    private let sender = PathSender()

    private func controller(_ items: [ItemView]) -> PopoverController {
        let model = LoopbackModel()
        model.replace(with: LoopbackSnapshot(rev: 1, counts: .init(need: 0, pending: 0, running: 0, later: 0),
                                             items: Dictionary(uniqueKeysWithValues: items.map { ($0.id, $0) }),
                                             clients: [:], sources: [:], routes: [], settings: [:], service: nil, log: []))
        let c = PopoverController(model: model, runner: .init(sender: sender, retryDelays: [.zero]),
                                  prefs: system, resumeSystem: system, artifactSystem: system)
        c.rowFadeDuration = .zero
        c.toasts.autoDismiss = false
        return c
    }

    private func methods() async -> [MethodName] { await sender.calls }

    /// The controller resolves paths in unstructured tasks; wait until `id` is neither pending nor resolving.
    private func settled(_ c: PopoverController, _ id: String) async -> ArtifactAccess? {
        for _ in 0..<200 {
            if let state = c.artifactAccess[id], state != .resolving { return state }
            try? await Task.sleep(for: .milliseconds(5))
        }
        return c.artifactAccess[id]
    }

    // MARK: - Every state

    @Test("有提交的每个状态详情都以「打开成果」开头；没有提交的状态不出现")
    func entryInEveryState() {
        let files = [F.file("art_a", name: "result.md", uti: "net.daringfireball.markdown")]
        let withResult: [(ItemState, Int)] = [
            (.pending, 1), (.pending, 2), (.inProgress, 1), (.inProgress, 2), (.waitingInput, 1), (.awaitingReview, 1),
            (.todo, 1), (.snoozed, 1), (.done, 1),
        ]
        for (state, round) in withResult {
            let item = F.item(id: "task_1", state: state, round: round, submissions: [F.submission(min(round, 1), files: files)],
                              closeReason: state == .done ? .accepted : nil)
            let detail = PopoverDetailBuilder.detail(item, context: PopoverContext(now: F.now.date!))
            #expect(detail.inlineActions.first == .openArtifacts, "\(state) 第 \(round) 轮")
            #expect(detail.fields.contains(.result(summary: "已完成", files: files, placeholder: nil)), "\(state)")
        }
        // 纯文字提交也算有成果（§4.1.4），面板只显示说明。
        let textOnly = F.item(id: "task_2", state: .inProgress, submissions: [F.submission(summary: "只有说明")])
        #expect(PopoverDetailBuilder.detail(textOnly, context: PopoverContext(now: F.now.date!)).inlineActions.first == .openArtifacts)
        #expect(PopoverDetailBuilder.preferredArtifact(textOnly) == nil)
        // 没有提交：入口不出现，其余按钮照 §11.4。
        for (state, inline) in [(ItemState.pending, [DetailAction.copyClaimCommand, .dismiss]), (.inProgress, [.dismiss]),
                                (.waitingInput, [.release, .dismiss]), (.todo, []), (.snoozed, []), (.waitingOn, []), (.done, [])] {
            let detail = PopoverDetailBuilder.detail(F.item(id: "task_3", state: state), context: PopoverContext(now: F.now.date!))
            #expect(!detail.inlineActions.contains(.openArtifacts), "\(state)")
            #expect(detail.inlineActions == inline, "\(state)")
        }
        // 系统提醒不会有提交；即使视图里带了，也不在提醒上放成果入口。
        var alert = F.item(id: "task_4", state: .alertOpen, submissions: [F.submission(files: files)])
        alert.alert = AlertView(code: .clientApproval, subjectID: "cli_new", message: "接入", affected: [])
        #expect(PopoverDetailBuilder.detail(alert, context: PopoverContext(now: F.now.date!)).inlineActions == [.snooze])
        // dismissed 的已闭环事项带着早先的提交时同样可开（文件仍在）。
        let dismissed = F.item(id: "task_5", state: .done, round: 2, submissions: [F.submission(1, files: files)], closeReason: .dismissed)
        #expect(PopoverDetailBuilder.detail(dismissed, context: PopoverContext(now: F.now.date!)).inlineActions == [.openArtifacts])
    }

    // MARK: - Opening is read-only

    @Test("进行中打开成果：只问路径，不改状态、不发任何变更方法")
    func openInProgressIsReadOnly() async {
        let files = [F.file("art_a", name: "draft.md", uti: "net.daringfireball.markdown")]
        let item = F.item(id: "task_7", state: .inProgress, round: 2, submissions: [F.submission(1, files: files)])
        let c = controller([item])
        await sender.set(paths: ["art_a": .init(path: "/lb/art_a.md", openPolicy: .preview)])
        system.readable = ["/lb/art_a.md"]

        c.perform(DetailAction.openArtifacts, on: "task_7")
        #expect(c.nav.sheet == .artifacts("task_7"))
        #expect(c.nav.screen == .list)
        #expect(c.selectedArtifactID == "art_a")
        #expect(await settled(c, "art_a") == .ready(url: URL(fileURLWithPath: "/lb/art_a.md"), openPolicy: .preview))
        // 面板出现后再问一遍也不会重复请求。
        await c.resolveArtifacts(of: PopoverDetailBuilder.latestSubmission(item))
        #expect(c.artifactActions(files[0]) == [.quickLook, .openWithDefaultApp])
        c.perform(ArtifactAction.openWithDefaultApp, on: files[0])
        #expect(system.opened.map(\.path) == ["/lb/art_a.md"])
        #expect(c.item("task_7") == item)
        #expect(c.toasts.current == nil)
        #expect(await methods() == [.itemsArtifactPath])
    }

    // MARK: - §17.5 per file

    @Test("§17.5：白名单预览与默认应用、reveal_only / 脚本 / HTML / 带执行位只显示访达、缺失与服务端无路径、本地不可读")
    func policyPerFile() async {
        let files = [
            F.file("art_a", name: "a.md", uti: "net.daringfireball.markdown"),
            F.file("art_b", name: "b.command"),                         // 扩展名在 reveal_only 清单
            F.file("art_c", name: "c.txt", policy: .revealOnly),         // 服务端策略
            F.file("art_d", name: "d.txt"),                              // 磁盘上带执行位
            F.file("art_e", name: "e.txt", missing: true),               // 服务端已标缺失
            F.file("art_f", name: "f.txt"),                              // items.artifact_path → NOT_FOUND
            F.file("art_g", name: "g.txt"),                              // 有路径但本机读不了
            F.file("art_h", name: "h.html"),                             // HTML 一律只显示源码
            F.file("art_i", name: "i.pdf", uti: "com.adobe.pdf"),        // 白名单其他类型
        ]
        let item = F.item(id: "task_8", state: .awaitingReview, submissions: [F.submission(files: files)])
        let c = controller([item])
        let base = "/Users/u/Library/Application Support/Loopback/artifacts/task_008/r1/"
        await sender.set(paths: [
            "art_a": .init(path: base + "art_a-a.md", openPolicy: .preview),
            "art_b": .init(path: base + "art_b-b.command", openPolicy: .preview),
            "art_c": .init(path: base + "art_c-c.txt", openPolicy: .revealOnly),
            "art_d": .init(path: base + "art_d-d.txt", openPolicy: .preview),
            "art_g": .init(path: base + "art_g-g.txt", openPolicy: .preview),
            "art_h": .init(path: base + "art_h-h.html", openPolicy: .preview),
            "art_i": .init(path: base + "art_i-i.pdf", openPolicy: .preview),
        ])
        system.readable = [base + "art_a-a.md", base + "art_b-b.command", base + "art_c-c.txt", base + "art_d-d.txt",
                           base + "art_h-h.html", base + "art_i-i.pdf"]
        system.revealRequired = [base + "art_d-d.txt"]

        await c.resolveArtifacts(of: PopoverDetailBuilder.latestSubmission(item))
        let access = c.artifactAccess
        #expect(access["art_a"] == .ready(url: URL(fileURLWithPath: base + "art_a-a.md"), openPolicy: .preview))
        #expect(c.artifactActions(files[0]) == [.quickLook, .openWithDefaultApp])
        #expect(c.artifactActions(files[1]) == [.revealInFinder])
        #expect(c.artifactActions(files[2]) == [.revealInFinder])
        #expect(c.artifactActions(files[3]) == [.revealInFinder])
        #expect(c.artifactActions(files[4]).isEmpty && access["art_e"] == nil)
        #expect(access["art_f"] == .unavailable("成果文件缺失") && c.artifactActions(files[5]).isEmpty)
        #expect(access["art_g"] == .unavailable(PopoverErrorText.artifactUnreadable) && c.artifactActions(files[6]).isEmpty)
        #expect(c.artifactActions(files[7]) == [.revealInFinder])
        #expect(c.artifactActions(files[8]) == [.quickLook, .openWithDefaultApp])
        #expect(await methods() == Array(repeating: .itemsArtifactPath, count: 8))

        // 只能执行允许的动作：reveal_only 的「用默认应用打开」与缺失文件的任何动作都是空操作。
        for (meta, action) in [(files[1], ArtifactAction.openWithDefaultApp), (files[2], .openWithDefaultApp),
                               (files[3], .quickLook), (files[5], .revealInFinder), (files[6], .openWithDefaultApp)] {
            c.perform(action, on: meta)
        }
        #expect(system.opened.isEmpty && system.revealed.isEmpty)
        c.perform(.revealInFinder, on: files[3])
        c.perform(.openWithDefaultApp, on: files[0])
        c.perform(.quickLook, on: files[8])
        #expect(system.revealed.map(\.path) == [base + "art_d-d.txt"])
        #expect(system.opened.map(\.path) == [base + "art_a-a.md"])
        #expect(c.selectedArtifactID == "art_i")
        #expect(c.toasts.current == nil, "解析失败写在文件行，不弹提示条")
    }

    @Test("NOT_FOUND 没有说明时用兜底文案；传输错误写成无法访问")
    func unavailableText() {
        #expect(PopoverErrorText.artifactUnavailable(ProtocolError(code: .notFound, message: "")) == "成果文件不可用")
        #expect(PopoverErrorText.artifactUnavailable(ProtocolError(code: .notFound, message: "成果文件缺失")) == "成果文件缺失")
        #expect(PopoverErrorText.artifactUnavailable(ProtocolError(code: .storageUnavailable, message: "")).hasPrefix("回环服务处于降级模式"))
        #expect(PopoverErrorText.artifactUnavailable(RPCChannelError.timedOut).hasPrefix("无法访问成果文件："))
        #expect(PopoverErrorText.artifactUnavailable(RPCChannelError.connectionClosed).hasPrefix("无法访问成果文件："))
    }

    // MARK: - Archive (§11.6)

    private func archivedItem(version: Int = 4) -> ItemView {
        let files = [F.file("art_z", name: "final.md", uti: "net.daringfireball.markdown")]
        let timeline = [
            TimelineEvent(seq: 1, at: F.now, actor: "source:src_feishu", type: .itemCreated, text: "收到飞书消息", data: [:]),
            TimelineEvent(seq: 2, at: F.now, actor: "user", type: .itemAccepted, text: "你确认完成，事项已闭环", data: [:]),
        ]
        return F.item(id: "task_900", state: .done, submissions: [F.submission(files: files)], closeReason: .accepted,
                      version: version, timeline: timeline)
    }

    @Test("归档行可进详情：详情有「打开成果」和时间线，返回与 Esc 回到归档行，不发任何变更方法")
    func archiveDetail() async throws {
        let done = archivedItem()
        let plain = F.item(id: "task_901", state: .done, closeReason: .dismissed)
        await sender.set(archiveItems: [done, plain], items: [done])
        await sender.set(paths: ["art_z": .init(path: "/lb/final.md", openPolicy: .preview)])
        system.readable = ["/lb/final.md"]
        let c = controller([])
        c.nav.openArchive()
        await c.loadArchive(reset: true)
        #expect(c.archiveRows.map(\.hasResult) == [true, false])
        #expect(c.item("task_900") == nil, "已闭环事项不在快照里")

        c.handleKey(.enter)
        #expect(c.nav.screen == .detail("task_900") && c.nav.backTarget == .archive)
        #expect(c.focusRequest == .back && c.archiveSelection == "task_900")
        #expect(c.detail("task_900")?.inlineActions == [.openArtifacts])
        #expect(c.detail("task_900")?.primary == nil && c.detail("task_900")?.secondary == nil)
        await c.refreshDetail("task_900")
        #expect(c.timeline("task_900").map(\.text) == ["收到飞书消息", "你确认完成，事项已闭环"])

        c.perform(DetailAction.openArtifacts, on: "task_900")
        #expect(c.nav.sheet == .artifacts("task_900") && c.nav.screen == .detail("task_900"))
        let final = try #require(PopoverDetailBuilder.latestSubmission(done)?.artifacts.first)
        #expect(await settled(c, "art_z") == .ready(url: URL(fileURLWithPath: "/lb/final.md"), openPolicy: .preview))
        #expect(c.artifactActions(final) == [.quickLook, .openWithDefaultApp])
        #expect(c.handleKey(.escape))
        #expect(c.nav.sheet == nil && c.focusRequest == .detail(.openArtifacts))
        #expect(c.handleKey(.escape))
        #expect(c.nav.screen == .archive && c.focusRequest == .archiveRow("task_900"))
        #expect(c.handleKey(.escape))
        #expect(c.nav.screen == .list && c.focusRequest == nil && c.archiveSelection == "task_900")
        // 列表 → 详情 → 返回仍是列表；归档来源标记不残留。
        let open = F.item(id: "task_910", state: .todo)
        c.model.apply(event: .itemUpserted(.init(item: open)), seq: 2)
        c.openDetail("task_910")
        #expect(c.nav.backTarget == .list)
        #expect(c.handleKey(.escape))
        #expect(c.nav.screen == .list && c.focusRequest == .row("task_910"))
        let calls = await methods()
        #expect(calls.allSatisfy { [.itemsArchive, .itemsGet, .itemsArtifactPath].contains($0) }, "\(calls)")
    }

    @Test("归档行上的「打开成果」直接开面板并回到那一行；没有成果的行不响应")
    func archiveRowOpensSheet() async {
        let done = archivedItem()
        let plain = F.item(id: "task_901", state: .done, closeReason: .dismissed)
        await sender.set(archiveItems: [done, plain])
        let c = controller([])
        c.nav.openArchive()
        await c.loadArchive(reset: true)
        c.openArchiveArtifacts("task_900")
        #expect(c.nav.sheet == .artifacts("task_900") && c.nav.screen == .archive && c.archiveSelection == "task_900")
        #expect(c.handleKey(.escape))
        #expect(c.nav.sheet == nil && c.focusRequest == .archiveRow("task_900") && c.nav.screen == .archive)
        c.openArchiveArtifacts("task_901")
        #expect(c.nav.sheet == nil)
        c.model.markDisconnected()
        c.openArchiveArtifacts("task_900")
        #expect(c.nav.sheet == nil, "断线时全部操作禁用")
    }

    @Test("knownItem 取版本最新的来源：快照、归档页或 items.get")
    func knownItemVersions() async {
        let c = controller([F.item(id: "task_900", state: .done, version: 3)])
        await sender.set(archiveItems: [archivedItem(version: 5)])
        c.nav.openArchive()
        await c.loadArchive(reset: true)
        #expect(c.knownItem("task_900")?.version == 5)
        await sender.set(items: [archivedItem(version: 6)])
        await c.refreshDetail("task_900")
        #expect(c.knownItem("task_900")?.version == 6)
        #expect(c.knownItem("task_901") == nil)
        // 已闭环事项留在归档里时，增量事件不会把它的 items.get 结果清掉。
        c.model.apply(event: .itemUpserted(.init(item: F.item(id: "task_910", state: .todo))), seq: 2)
        c.itemsChanged(from: [:], to: c.model.items)
        #expect(c.timeline("task_900").count == 2)
    }

    // MARK: - Rounds (最近 3 轮)

    @Test("多轮：面板显示最新一轮（新的在前）；返工中说明这是上一轮的成果；优先选中可预览的文件")
    func rounds() throws {
        let r3 = F.submission(3, summary: "第三轮", files: [F.file("art_3", name: "r3.md", uti: "net.daringfireball.markdown", round: 3)])
        let r2 = F.submission(2, summary: "第二轮", files: [F.file("art_2", name: "r2.sh", round: 2)])
        let r1 = F.submission(1, summary: "第一轮")
        var item = F.item(id: "task_920", state: .awaitingReview, round: 3, submissions: [r3, r2, r1])
        #expect(PopoverDetailBuilder.latestSubmission(item)?.round == 3)
        let reviewing = try #require(PopoverDetailBuilder.latestSubmission(item))
        #expect(ArtifactsSheet.roundNote(reviewing, item: item) == nil)
        #expect(PopoverDetailBuilder.preferredArtifact(item)?.id == "art_3")
        // 第 4 轮返工中：最新提交仍是第 3 轮。
        item.state = .inProgress
        item.group = .running
        item.holder = F.cindy
        item.round = 4
        let latest = try #require(PopoverDetailBuilder.latestSubmission(item))
        #expect(latest.round == 3)
        #expect(ArtifactsSheet.roundNote(latest, item: item) == "第 3 轮提交的成果，第 4 轮尚未提交")
        #expect(PopoverDetailBuilder.detail(item, context: PopoverContext(now: F.now.date!)).fields.contains(.round(4)))
        // 最新一轮只有脚本时，不会为了预览去选更早轮次的文件。
        var scriptOnly = F.item(id: "task_921", state: .inProgress, round: 2, submissions: [F.submission(1, files: [F.file("art_2", name: "r2.sh")])])
        scriptOnly.holder = F.cindy
        #expect(PopoverDetailBuilder.preferredArtifact(scriptOnly)?.id == "art_2")
        #expect(ArtifactPolicy.actions(for: scriptOnly.submissions[0].artifacts[0]) == [.revealInFinder])
    }
}

/// Answers `items.artifact_path`, `items.get` and `items.archive` from tables; everything else is an error,
/// so a test fails loudly if opening a result ever sends a mutation.
private actor PathSender: PopoverCommandSending {
    private(set) var calls: [MethodName] = []
    var paths: [String: ItemsArtifactPathResult] = [:]
    var archiveItems: [ItemView] = []
    var items: [ItemView] = []

    func set(paths: [String: ItemsArtifactPathResult]? = nil, archiveItems: [ItemView]? = nil, items: [ItemView]? = nil) {
        if let paths { self.paths = paths }
        if let archiveItems { self.archiveItems = archiveItems }
        if let items { self.items = items }
    }

    func send<P: Codable & Sendable & Equatable, R: Codable & Sendable & Equatable>(
        _ method: MethodName, params: P, as resultType: R.Type
    ) async throws -> R {
        calls.append(method)
        let data = try JSONEncoder().encode(params)
        let result: any Encodable
        switch method {
        case .itemsArtifactPath:
            let p = try JSONDecoder().decode(ItemsArtifactPathParams.self, from: data)
            guard let answer = paths[p.artifactID] else { throw ProtocolError(code: .notFound, message: "成果文件缺失") }
            result = answer
        case .itemsGet:
            let p = try JSONDecoder().decode(ItemsGetParams.self, from: data)
            guard let item = items.first(where: { $0.id == p.itemID }) else { throw ProtocolError(code: .notFound, message: "") }
            result = ItemsGetResult(item: item)
        case .itemsArchive:
            result = ItemsArchiveResult(items: archiveItems, next: nil)
        default:
            throw RPCChannelError.cancelled
        }
        return try JSONDecoder().decode(R.self, from: JSONEncoder().encode(result))
    }
}

/// Records every NSWorkspace call; nothing reaches the system.
@MainActor
private final class RecordingSystem: PopoverPreferenceStore, ResumeSystem, ArtifactSystem {
    var preferences: [String: Bool] = [:]
    var readable: Set<String> = []
    var revealRequired: Set<String> = []
    var opened: [URL] = []
    var revealed: [URL] = []

    func bool(forKey key: String) -> Bool? { preferences[key] }
    func set(_ value: Bool, forKey key: String) { preferences[key] = value }
    func directoryExists(_ path: String) -> Bool { false }
    func writeCommandFile(_ contents: String) throws -> URL { throw CocoaError(.fileWriteUnknown) }
    func openInTerminal(_ file: URL) throws {}
    func scheduleRemoval(_ file: URL, after seconds: TimeInterval) {}
    func open(_ url: URL) {}
    func isReadable(_ file: URL) -> Bool { readable.contains(file.path) }
    func requiresReveal(_ file: URL) -> Bool { revealRequired.contains(file.path) }
    func openWithDefaultApp(_ file: URL) { opened.append(file) }
    func revealInFinder(_ file: URL) { revealed.append(file) }
}
