import AppKit
import Foundation
import LoopbackClient

/// Calls the popover makes into the shell and the system (AM-023). Production values come from
/// `AppEnvironment`; tests record them.
struct PopoverHooks {
    var closePopover: @MainActor () -> Void = {}
    var openSettings: @MainActor (SettingsSection, String?) -> Void = { _, _ in }
    var copyText: @MainActor (String) -> Void = { _ in }
    var openURL: @MainActor (URL) -> Void = { _ in }
    var isPinned: @MainActor () -> Bool = { false }
    var setPinned: @MainActor (Bool) -> Void = { _ in }
}

/// §11.6 one archive row.
struct ArchiveRow: Equatable, Identifiable {
    let id: ItemID
    let title: String
    let meta: String
    /// The item has at least one submission: the row offers 「打开成果」 besides 「重新打开」.
    let hasResult: Bool

    static func make(_ item: ItemView, now: Date, calendar: Calendar = .current) -> ArchiveRow {
        let when = (item.closedAt?.date).map { PopoverText.dayAndClock($0, now: now, calendar: calendar) } ?? ""
        let meta: String
        if item.closeReason == .dismissed {
            meta = "不需要处理 · \(when)"
        } else if let executor = item.executor?.displayName {
            meta = "\(executor) · 完成于 \(when)"
        } else {
            meta = "完成于 \(when)"
        }
        return ArchiveRow(id: item.id, title: PopoverText.shortTitle(item.title), meta: meta,
                          hasResult: PopoverDetailBuilder.hasResult(item))
    }
}

/// §11.6 paging state of `items.archive` (50 per page, `(closed_at desc, seq desc)`).
struct ArchiveState: Equatable {
    var items: [ItemView] = []
    var next: ArchiveCursor?
    var loading = false
    var loaded = false
    var errorMessage: String?
    var reachedEnd = false
    static let pageSize = 50
}

/// The popover's controller: derives every view model from `LoopbackModel` and turns user actions
/// into §6.5.4 commands. SwiftUI views only read it and call its methods (SPEC §11.2–§11.8).
@MainActor
@Observable
final class PopoverController {
    let model: LoopbackModel
    let toasts: PopoverToastCenter

    var nav = PopoverNavigation()
    var archiveSelection: ItemID?
    /// §11.2: 「稍后处理」 fold state, kept in App-local preferences.
    var laterCollapsed: Bool {
        didSet { prefs.set(laterCollapsed, forKey: PopoverPreferenceKey.laterCollapsed) }
    }
    /// AM-041: research candidate group fold state, App-local, default collapsed.
    var researchCandidatesCollapsed: Bool {
        didSet { prefs.set(researchCandidatesCollapsed, forKey: PopoverPreferenceKey.researchCandidatesCollapsed) }
    }
    /// §11.3: expanded in-progress rows.
    var expanded: Set<ItemID> = []
    /// §11.3: rows fading out before `items.accept`.
    private(set) var leaving: Set<ItemID> = []
    /// Items with a command in flight; their buttons are disabled.
    private(set) var busy: Set<ItemID> = []
    /// Refreshed at least every 60 s for relative times (§11.3).
    private(set) var now: Date
    /// `items.get` results (timeline included), refreshed when the item changes (§11.4).
    private(set) var fetchedDetails: [ItemID: ItemView] = [:]
    @ObservationIgnored private var archiveGeneration = 0
    private(set) var archive = ArchiveState()
    /// The view applies this focus request and clears it (§11.5, §11.7).
    var focusRequest: PopoverFocus?

    // Sheet drafts (§11.5).
    private var sheetVersion: Int?
    var draftText = "" { didSet { if draftText != oldValue { draftError = nil } } }
    private(set) var draftError: String?
    var quickRecordTarget: QuickRecordTarget.Kind = .mySelf
    private(set) var replyStatus: ReplySourceStatus = .editing
    private(set) var sheetBusy = false
    // AM-041 research launch sheet state.
    private(set) var researchLaunchCandidate: ResearchCandidateDetail?
    private(set) var researchLaunchVersion: Int?
    private(set) var researchLaunchError: String?
    var researchQuestion = ""
    var researchDecision = ""
    var researchAgentID: String?
    var researchExternalSources = true
    private(set) var researchLaunchBusy = false
    private(set) var researchLaunchLoading = false
    private(set) var researchLaunchUnknown = false
    private(set) var researchLaunchExistingItemID: ItemID?
    private var researchLaunchParams: ResearchLaunchParams?
    private var researchCandidateSeenVersions: [String: Int] = [:]
    private var researchCandidateForcedUpdates: Set<String> = []
    /// 「以后不再询问」 checkbox of the resume dialog (§8.3).
    var resumeSkipConfirm = false
    /// 「成果预览」: the selected file and where each file is (§11.5, §17.5).
    private(set) var selectedArtifactID: String?
    /// AM-041: selected submission round in the preview; nil means the latest round.
    private(set) var selectedSubmissionRound: Int?
    private(set) var artifactAccess: [String: ArtifactAccess] = [:]

    @ObservationIgnored let runner: PopoverCommandRunner
    @ObservationIgnored private let prefs: any PopoverPreferenceStore
    @ObservationIgnored private let resumeSystem: any ResumeSystem
    @ObservationIgnored private let artifactSystem: any ArtifactSystem
    @ObservationIgnored var hooks: PopoverHooks
    @ObservationIgnored var focusedControl: String?
    @ObservationIgnored private let clock: @MainActor () -> Date
    @ObservationIgnored let calendar: Calendar
    /// §11.3: 260 ms fade before 「完成」 runs; zero in tests.
    @ObservationIgnored var rowFadeDuration: Duration = .milliseconds(260)

    init(model: LoopbackModel,
         toasts: PopoverToastCenter = PopoverToastCenter(),
         runner: PopoverCommandRunner,
         prefs: any PopoverPreferenceStore,
         resumeSystem: any ResumeSystem,
         artifactSystem: any ArtifactSystem,
         hooks: PopoverHooks = PopoverHooks(),
         clock: @escaping @MainActor () -> Date = { Date() },
         calendar: Calendar = .current) {
        self.model = model
        self.toasts = toasts
        self.runner = runner
        self.prefs = prefs
        self.resumeSystem = resumeSystem
        self.artifactSystem = artifactSystem
        self.hooks = hooks
        self.clock = clock
        self.calendar = calendar
        self.now = clock()
        self.laterCollapsed = prefs.bool(forKey: PopoverPreferenceKey.laterCollapsed) ?? true
        self.researchCandidatesCollapsed = prefs.bool(forKey: PopoverPreferenceKey.researchCandidatesCollapsed) ?? true
    }

    // MARK: - Derived view models

    var context: PopoverContext {
        PopoverContext(now: now, calendar: calendar, clients: model.snapshot.clients, routes: model.routes,
                       isStale: model.isStale)
    }

    var isStale: Bool { model.isStale }
    /// §11.2 toolbar subtitle.
    var subtitle: String { model.subtitle }
    var isPinned: Bool { hooks.isPinned() }

    var sections: [PopoverSection] {
        PopoverListBuilder.sections(need: model.need, pending: model.pending, running: model.running,
                                    later: model.later, context: context, laterCollapsed: laterCollapsed,
                                    researchCandidates: model.researchEnabled ? model.researchCandidates : [],
                                    researchCollapsed: researchCandidatesCollapsed,
                                    researchTotalCount: model.researchTotalCount,
                                    researchTruncated: model.researchTruncated,
                                    researchCandidateHasUpdate: researchCandidateHasUpdate)
    }

    var researchLaunchHasUpdate: Bool {
        guard let candidate = researchLaunchCandidate, let version = researchLaunchVersion else { return false }
        return (model.researchCandidates.first { $0.id == candidate.id }?.version ?? version) > version
    }

    var researchLaunchOverLimit: Bool { (researchLaunchCandidate?.sourcesOmitted ?? 0) > 0 }

    var researchLaunchAgentChoices: [ClientView] { context.approvedAgents }

    func researchCandidatesDidChange() {
        let ids = Set(model.researchCandidates.map(\.id))
        researchCandidateSeenVersions = researchCandidateSeenVersions.filter { ids.contains($0.key) }
        for candidate in model.researchCandidates where researchCandidateSeenVersions[candidate.id] == nil {
            researchCandidateSeenVersions[candidate.id] = candidate.version
        }
        researchCandidateForcedUpdates = researchCandidateForcedUpdates.filter { id in
            model.researchCandidates.contains { $0.id == id }
        }
    }

    func researchCandidateHasUpdate(_ candidate: ResearchCandidateSummary) -> Bool {
        researchCandidateForcedUpdates.contains(candidate.id)
            || candidate.version > (researchCandidateSeenVersions[candidate.id] ?? candidate.version)
    }

    private func markResearchCandidateSeen(_ id: String, version: Int) {
        researchCandidateSeenVersions[id] = max(researchCandidateSeenVersions[id] ?? 0, version)
        researchCandidateForcedUpdates.remove(id)
    }

    func openResearchAgentSettings() { hooks.openSettings(.agents, nil) }

    func noteFocus(_ key: PopoverFocus?) {
        if case .control(let value) = key { focusedControl = value } else { focusedControl = nil }
        if case .row(let id) = key { nav.selection = id }
        if case .archiveRow(let id) = key { archiveSelection = id }
    }

    /// §5.3：研究候选的头部、卡片与两个按钮进入上下键序列；其他分组保持原有行为。
    var listFocusSequence: [PopoverFocus] {
        var sequence: [PopoverFocus] = []
        for section in sections {
            if section.kind == .research { sequence.append(.control("section.research")) }
            for row in section.visibleRows {
                sequence.append(.row(row.id))
                if section.kind == .research {
                    sequence.append(contentsOf: row.quickActions.map { .control("qa.\(row.id).\($0.label)") })
                }
            }
        }
        return sequence
    }

    private func moveListFocus(by delta: Int) -> Bool {
        let sequence = listFocusSequence
        let current: PopoverFocus? = focusedControl.map(PopoverFocus.control) ?? nav.selection.map(PopoverFocus.row)
        if let current, let index = sequence.firstIndex(of: current) {
            let next = min(max(index + delta, 0), sequence.count - 1)
            focusRequest = sequence[next]
            if case .row(let id) = sequence[next] { nav.selection = id }
            return true
        }
        nav.moveSelection(by: delta, in: visibleRowIDs)
        focusRequest = nav.selection.map(PopoverFocus.row)
        return nav.selection != nil
    }

    func openResearchExistingItem() {
        guard let id = researchLaunchExistingItemID else { return }
        dismissSheet()
        openDetail(id)
    }

    var recommendedResearchAgentID: String? {
        context.approvedAgents.sorted {
            let leftOnline = $0.online == true, rightOnline = $1.online == true
            if leftOnline != rightOnline { return leftOnline }
            if $0.heldCount != $1.heldCount { return $0.heldCount < $1.heldCount }
            return $0.displayName.localizedCaseInsensitiveCompare($1.displayName) == .orderedAscending
        }.first?.id
    }

    /// Rows reachable with ↑ / ↓, in display order (§11.7).
    var visibleRowIDs: [ItemID] { sections.flatMap { $0.visibleRows.map(\.id) } }

    func item(_ id: ItemID) -> ItemView? { model.item(id: id) }

    /// The freshest ItemView the popover holds for `id`: the read model, a loaded `items.archive` page
    /// (§11.6; older closed items are not in the snapshot) or the last `items.get`. Opening a result
    /// never depends on which group the item is in.
    func knownItem(_ id: ItemID) -> ItemView? {
        [item(id), archive.items.first { $0.id == id }, fetchedDetails[id]]
            .compactMap { $0 }
            .max { lhs, rhs in
                lhs.version != rhs.version ? lhs.version < rhs.version : lhs.progressRev < rhs.progressRev
            }
    }

    func detail(_ id: ItemID) -> PopoverDetail? {
        knownItem(id).map { PopoverDetailBuilder.detail($0, context: context) }
    }

    /// §11.4 「时间线」 (only `items.get` carries it).
    func timeline(_ id: ItemID) -> [TimelineEvent] { fetchedDetails[id]?.timeline ?? [] }

    var archiveRows: [ArchiveRow] { archive.items.map { ArchiveRow.make($0, now: now, calendar: calendar) } }

    var snoozeChoices: [SnoozeChoice] { SnoozeChoice.choices(now: now, calendar: calendar) }

    var quickRecordTargets: [QuickRecordTarget] { QuickRecordTarget.options(approvedAgents: context.approvedAgents) }

    func assignChoices(_ id: ItemID) -> [AssignChoice] {
        item(id).map { AssignChoice.choices(for: $0, context: context) } ?? []
    }

    func isBusy(_ id: ItemID) -> Bool { busy.contains(id) }
    func isLeaving(_ id: ItemID) -> Bool { leaving.contains(id) }

    func tick() { now = clock() }

    // MARK: - Toolbar and navigation (§11.2, §11.7)

    func togglePin() {
        let pinned = !hooks.isPinned()
        hooks.setPinned(pinned)
        toasts.show(pinned ? "已固定，点击外部不会收起" : "已取消固定")
    }

    func openSettings() { focusRequest = .settings; hooks.openSettings(.connectors, nil) }

    func openQuickRecord() {
        guard !isStale else { return }
        resetDraft()
        quickRecordTarget = .mySelf
        nav.present(.quickRecord, returnFocus: .quickRecord)
    }

    func openDetail(_ id: ItemID, fromArchive: Bool = false) {
        if fromArchive { archiveSelection = id }
        nav.openDetail(id, fromArchive: fromArchive)
        focusRequest = .back
        Task { await refreshDetail(id) }
    }

    func openArchive() {
        archiveSelection = nil
        nav.openArchive()
        focusRequest = .back
        Task { await loadArchive(reset: true) }
    }

    /// 「‹ 回环」 of the detail and archive pages: back to the list, or to the archive the detail came from.
    func back() {
        focusRequest = nav.back()
    }

    /// 「打开成果」 straight from an archive row (§11.6): the 「成果预览」 sheet over the archive.
    /// Read-only; the item stays closed and no agent is involved.
    func openArchiveArtifacts(_ id: ItemID) {
        guard !isStale, let item = knownItem(id), PopoverDetailBuilder.hasResult(item) else { return }
        archiveSelection = id
        presentSheet(.artifacts(id), from: .archiveRow(id))
        if let first = PopoverDetailBuilder.preferredArtifact(item) { selectArtifact(first) }
    }

    func toggleLater() { laterCollapsed.toggle() }

    func toggleResearchCandidates() { researchCandidatesCollapsed.toggle() }

    func openResearchLaunch(_ candidateID: String, version: Int? = nil, from focus: PopoverFocus? = nil) {
        guard !isStale, model.researchEnabled else { return }
        markResearchCandidateSeen(candidateID, version: version ?? model.researchCandidates.first { $0.id == candidateID }?.version ?? 0)
        presentSheet(.researchLaunch(candidateID), from: focus ?? .control("qa.\(candidateID).发起研究"))
        Task { await loadResearchLaunch(candidateID) }
    }

    private func loadResearchLaunch(_ candidateID: String) async {
        researchLaunchLoading = true
        let result = await send(.researchList, ResearchListParams(candidateID: candidateID),
                               as: ResearchListResult.self, item: nil, quiet: true)
        researchLaunchLoading = false
        switch result {
        case .success(let list):
            guard let detail = list.candidate else { researchLaunchError = "候选详情不可用"; return }
            researchLaunchCandidate = detail
            researchLaunchVersion = detail.version
            markResearchCandidateSeen(detail.id, version: detail.version)
            researchAgentID = recommendedResearchAgentID
            researchLaunchError = nil
        case .failure(let error):
            researchLaunchError = PopoverErrorText.text(for: error)
        }
    }

    func refreshResearchLaunch() async {
        guard let candidate = researchLaunchCandidate else { return }
        let question = researchQuestion, decision = researchDecision
        let agent = researchAgentID, external = researchExternalSources
        await loadResearchLaunch(candidate.id)
        researchQuestion = question
        researchDecision = decision
        researchAgentID = agent ?? recommendedResearchAgentID
        researchExternalSources = external
        researchLaunchError = "候选刚刚有了新变化，请查看更新后再次确认"
    }

    func submitResearchLaunch() async {
        guard !isStale, !researchLaunchBusy, !researchLaunchLoading, let detail = researchLaunchCandidate else { return }
        let question = researchQuestion.trimmingCharacters(in: .whitespacesAndNewlines)
        let decision = researchDecision.trimmingCharacters(in: .whitespacesAndNewlines)
        if question.isEmpty { researchLaunchError = "请写清要做的判断"; return }
        if decision.isEmpty { researchLaunchError = "请写明要做的决策，验收时用它对照"; return }
        if question.count > 120 || decision.count > 80 { researchLaunchError = "问题或决策过长"; return }
        guard let agentID = researchAgentID, researchLaunchAgentChoices.contains(where: { $0.id == agentID }) else {
            researchLaunchError = "这个智能体尚未接入，请换一个"
            return
        }
        let acknowledge = detail.sourcesOmitted > 0
        let params: ResearchLaunchParams
        if researchLaunchUnknown, let previous = researchLaunchParams {
            params = previous
        } else {
            params = ResearchLaunchParams(requestID: runner.newRequestID(), candidateID: detail.id,
                                          expectedVersion: researchLaunchVersion ?? detail.version,
                                          question: question, decision: decision,
                                          assignTo: AssignTo(kind: .agent, clientID: agentID),
                                          skill: researchSkillDeepMemo, externalSources: researchExternalSources,
                                          acknowledgeSourceLimit: acknowledge ? true : nil)
            researchLaunchParams = params
        }
        researchLaunchBusy = true
        let result = await send(.researchLaunch, params, as: ResearchLaunchResult.self, item: nil, quiet: true)
        researchLaunchBusy = false
        switch result {
        case .success:
            researchLaunchUnknown = false
            dismissSheet()
            let name = model.snapshot.clients[agentID]?.displayName ?? "智能体"
            toasts.show("已交给 \(name)，完成后会请你验收")
        case .failure(let error):
            if PopoverCommandRunner.outcomeUnknown(error) {
                researchLaunchUnknown = true
                researchLaunchError = "发送结果未知，请用同一请求重试"
                return
            }
            switch PopoverErrorText.code(error) {
            case .versionConflict:
                await refreshResearchLaunch()
            case .notEligible:
                researchLaunchError = "这个智能体尚未接入，请换一个"
            case .invalidState:
                researchLaunchExistingItemID = PopoverErrorText.protocolError(error)?.details?["item_id"]?.stringValue
                researchLaunchError = "这个候选已经处理过了"
            case .notFound:
                researchLaunchError = "这个候选已经不存在了"
            case .methodNotFound:
                researchLaunchError = "当前服务不支持研究功能"
            default:
                researchLaunchError = PopoverErrorText.text(for: error)
            }
        }
    }

    func ignoreCandidate(_ candidateID: String, version: Int) async {
        guard !isStale, model.researchEnabled else { return }
        markResearchCandidateSeen(candidateID, version: version)
        let params = ResearchIgnoreParams(requestID: runner.newRequestID(), candidateID: candidateID, expectedVersion: version)
        switch await send(.researchIgnore, params, as: MutationResult.self, item: nil, quiet: true) {
        case .success:
            toasts.show("已忽略该候选组，不会创建任务")
        case .failure(let error):
            switch PopoverErrorText.code(error) {
            case .versionConflict:
                researchCandidateForcedUpdates.insert(candidateID)
                toasts.show("候选刚刚有了新变化，请确认后再忽略")
            case .invalidState: toasts.show("这个候选已经处理过了")
            case .notFound: toasts.show("这个候选已经不存在了")
            case .methodNotFound: toasts.show("当前服务不支持研究功能")
            default: toasts.show(PopoverErrorText.text(for: error))
            }
        }
    }

    func toggleExpanded(_ id: ItemID) {
        if expanded.contains(id) { expanded.remove(id) } else { expanded.insert(id) }
    }

    /// Row click: open the detail page; in-progress rows expand instead (§11.3).
    func activateRow(_ id: ItemID) {
        nav.selection = id
        if id.hasPrefix("rc_") {
            openResearchLaunch(id)
        } else if model.item(id: id)?.state == .inProgress {
            toggleExpanded(id)
        } else {
            openDetail(id)
        }
    }

    enum Key { case up, down, enter, escape }

    /// §11.7 keyboard handling. Returns whether the key was consumed.
    @discardableResult
    func handleKey(_ key: Key) -> Bool {
        switch key {
        case .escape:
            if sheetBusy || replyStatus == .sending { return true }
            let previous = nav.confirm
            switch nav.escape(pinned: hooks.isPinned()) {
            case .closedConfirm:
                restoreConfirmFocus(previous)
                return true
            case .closedSheet(let focus), .popped(let focus):
                focusRequest = focus
                return true
            case .closePopover:
                hooks.closePopover()
                return true
            case .ignored:
                return true
            }
        case .up, .down:
            guard !isStale, nav.sheet == nil, nav.confirm == nil else { return false }
            if nav.screen == .archive {
                archiveSelection = PopoverNavigation.nextSelection(archiveSelection, by: key == .up ? -1 : 1,
                                                                  in: archive.items.map(\.id))
                focusRequest = archiveSelection.map(PopoverFocus.archiveRow)
                return archiveSelection != nil
            }
            guard nav.screen == .list else { return false }
            return moveListFocus(by: key == .up ? -1 : 1)
        case .enter:
            guard !isStale, nav.sheet == nil, nav.confirm == nil else { return false }
            if focusedControl == "section.research" {
                toggleResearchCandidates()
                return true
            }
            if nav.screen == .archive {
                // Enter on an archive row opens its detail page, like a list row (§11.7).
                guard let id = archiveSelection ?? archive.items.first?.id else { return false }
                openDetail(id, fromArchive: true)
                return true
            }
            guard nav.screen == .list, let id = nav.selection, visibleRowIDs.contains(id) else { return false }
            activateRow(id)
            return true
        }
    }

    func dismissSheet() {
        guard !sheetBusy, replyStatus != .sending else { return }
        focusRequest = nav.dismissSheet()
    }
    func dismissConfirm() {
        let previous = nav.confirm
        nav.dismissConfirm()
        restoreConfirmFocus(previous)
    }

    private func restoreConfirmFocus(_ previous: PopoverConfirm?) {
        switch previous {
        case .resume:
            focusRequest = nav.sheet == nil ? .detail(.resume) : .control("artifacts.resume")
        case .answer, .reply: focusRequest = .control(replyStatus == .unknown ? "reply.resend" : "sheet.submit")
        case .approveClient: focusRequest = .detail(.approveClient)
        case .rejectClient: focusRequest = .detail(.rejectClient)
        case nil: break
        }
    }

    // MARK: - Row quick actions (§11.3)

    func perform(_ action: PopoverRow.QuickAction, on id: ItemID, reduceMotion: Bool = false) {
        guard !isStale else { return }
        nav.selection = id
        let from = PopoverFocus.control("qa.\(id).\(action.label)")
        switch action {
        case .launchResearch: openResearchLaunch(id, from: from)
        case .ignore:
            if let version = model.researchCandidates.first(where: { $0.id == id })?.version {
                Task { await ignoreCandidate(id, version: version) }
            }
        case .complete: Task { await accept(id, fadeOut: !reduceMotion) }
        case .snooze: presentSheet(.snooze(id), from: from)
        case .answer: presentSheet(.answer(id), from: from)
        case .handle: openDetail(id)
        case .assign: presentSheet(.assign(id), from: from)
        case .wake: Task { await wake(id) }
        }
    }

    // MARK: - Detail actions (§11.4)

    func perform(_ action: DetailAction, on id: ItemID) {
        guard !isStale, let item = knownItem(id) else { return }
        let from = PopoverFocus.detail(action)
        switch action {
        case .copyClaimCommand:
            hooks.copyText("loopbackctl tasks claim \(id)")
            toasts.show("已复制领取命令")
        case .dismiss: Task { await dismiss(id) }
        case .takeOver: Task { await takeOver(id) }
        case .assign: presentSheet(.assign(id), from: from)
        case .resume: startResume(id)
        case .release: Task { await release(id) }
        case .replySource: presentSheet(.replySource(id), from: from)
        case .snooze: presentSheet(.snooze(id), from: from)
        case .answer: presentSheet(.answer(id), from: from)
        case .openArtifacts:
            // Read-only: presents the latest submission's files. No state change, no agent woken.
            presentSheet(.artifacts(id), from: from)
            if let first = PopoverDetailBuilder.preferredArtifact(item) { selectArtifact(first) }
        case .reject: presentSheet(.reject(id), from: from)
        case .accept: Task { await accept(id, fadeOut: false) }
        case .wake: Task { await wake(id) }
        case .goToConnectors, .reauthorize: hooks.openSettings(.connectors, item.origin.sourceID)
        case .approveClient: nav.present(.approveClient(id))
        case .rejectClient: nav.present(.rejectClient(id))
        }
    }

    private func presentSheet(_ sheet: PopoverSheet, from focus: PopoverFocus) {
        resetDraft()
        switch sheet {
        case .answer(let id), .reject(let id), .assign(let id), .snooze(let id), .artifacts(let id):
            sheetVersion = knownItem(id)?.version
        default: sheetVersion = nil
        }
        nav.present(sheet, returnFocus: focus)
    }

    private func resetDraft() {
        sheetVersion = nil
        draftText = ""
        draftError = nil
        replyStatus = .editing
        sheetBusy = false
        researchLaunchCandidate = nil
        researchLaunchVersion = nil
        researchLaunchError = nil
        researchQuestion = ""
        researchDecision = ""
        researchAgentID = nil
        researchExternalSources = true
        researchLaunchBusy = false
        researchLaunchLoading = false
        researchLaunchUnknown = false
        researchLaunchExistingItemID = nil
        researchLaunchParams = nil
        selectedArtifactID = nil
        selectedSubmissionRound = nil
        artifactAccess.removeAll()
    }

    // MARK: - Commands (§6.5.4, §5.6 request_id, expected_version)

    /// Sends one command; reports failures as a toast unless `quiet`.
    private func send<P: Codable & Sendable & Equatable, R: Codable & Sendable & Equatable>(
        _ method: MethodName, _ params: P, as resultType: R.Type, item id: ItemID?, quiet: Bool = false
    ) async -> Result<R, any Error> {
        if let id, !busy.insert(id).inserted { return .failure(CancellationError()) }
        defer { if let id { busy.remove(id) } }
        do {
            return .success(try await runner.run(method, params: params, as: R.self))
        } catch {
            if !quiet { toasts.show(PopoverErrorText.text(for: error)) }
            return .failure(error)
        }
    }

    /// An undoable item action: shows the §11.8 toast with 「撤销」 on success.
    @discardableResult
    private func undoable<P: Codable & Sendable & Equatable>(
        _ method: MethodName, _ params: P, item id: ItemID, toast: String
    ) async -> Bool {
        guard case .success(let result) = await send(method, params, as: UndoResult.self, item: id) else { return false }
        toasts.show(toast, action: .undo(token: result.undoToken))
        return true
    }

    private func actionParams(_ item: ItemView) -> ItemActionParams {
        ItemActionParams(requestID: runner.newRequestID(), itemID: item.id, expectedVersion: item.version)
    }

    private func leaveDetail(_ id: ItemID) {
        if nav.screen == .detail(id), nav.sheet == nil, nav.confirm == nil { focusRequest = nav.back() }
    }

    /// T15 「标记完成」; from a row the row first fades out for 260 ms (§11.3).
    func accept(_ id: ItemID, fadeOut: Bool) async {
        guard !isStale, let item = item(id), !leaving.contains(id), !busy.contains(id) else { return }
        guard item.state == .awaitingReview || item.state == .todo else { return }
        let reviewing = nav.sheet == .artifacts(id)
        let params = ItemActionParams(requestID: runner.newRequestID(), itemID: id,
                                      expectedVersion: reviewing ? sheetVersion ?? item.version : item.version)
        if fadeOut {
            leaving.insert(id)
            if rowFadeDuration > .zero { try? await Task.sleep(for: rowFadeDuration) }
        }
        defer { leaving.remove(id) }
        guard !isStale, !Task.isCancelled else { return }
        if reviewing { dismissSheet() }
        let ok = await undoable(.itemsAccept, params, item: id, toast: "已闭环：\(PopoverText.shortTitle(item.title))")
        if ok { leaveDetail(id) }
    }

    /// T17 「稍后」; the 「稍后处理」 group opens afterwards (§11.2).
    func snooze(_ id: ItemID, choice: SnoozeChoice) async {
        guard !isStale, let item = item(id) else { return }
        guard !busy.contains(id) else { return }
        let params = ItemsSnoozeParams(requestID: runner.newRequestID(), itemID: id, option: choice.option,
                                       expectedVersion: nav.sheet == .snooze(id) ? sheetVersion ?? item.version : item.version)
        focusRequest = nav.dismissSheet()
        if await undoable(.itemsSnooze, params, item: id, toast: "已搁置 · \(choice.label)") {
            laterCollapsed = false
            leaveDetail(id)
        }
    }

    /// T18 / T19 「现在处理」.
    func wake(_ id: ItemID) async {
        guard !isStale, let item = item(id) else { return }
        if await undoable(.itemsWake, actionParams(item), item: id, toast: "已移回「需要你」") { leaveDetail(id) }
    }

    /// T14 「释放回待领取」.
    func release(_ id: ItemID) async {
        guard !isStale, let item = item(id) else { return }
        await undoable(.itemsRelease, actionParams(item), item: id, toast: "已释放回「待领取」")
    }

    /// T24 「不需要处理」.
    func dismiss(_ id: ItemID) async {
        guard !isStale, let item = item(id) else { return }
        if await undoable(.itemsDismiss, actionParams(item), item: id, toast: "已标记为不需要处理") { leaveDetail(id) }
    }

    /// T5 「我自己处理」.
    func takeOver(_ id: ItemID) async {
        guard !isStale, let item = item(id) else { return }
        focusRequest = nav.dismissSheet() ?? focusRequest
        await undoable(.itemsTakeOver, actionParams(item), item: id, toast: "已移到「需要你」，由你自己处理")
    }

    /// T4 「指派给…」; `clientID == nil` cancels the assignment.
    func assign(_ id: ItemID, to clientID: String?) async {
        guard !isStale, let item = item(id) else { return }
        let params = ItemsAssignParams(requestID: runner.newRequestID(), itemID: id, clientID: clientID,
                                       expectedVersion: nav.sheet == .assign(id) ? sheetVersion ?? item.version : item.version)
        focusRequest = nav.dismissSheet() ?? focusRequest
        let name = clientID.flatMap { model.snapshot.clients[$0]?.displayName } ?? clientID ?? ""
        await undoable(.itemsAssign, params, item: id,
                       toast: clientID == nil ? "已取消指派" : "已指派给 \(name)，等它来领取")
    }

    func requestSend(_ id: ItemID) {
        guard !isStale, !sheetBusy, replyStatus != .sending, let item = item(id) else { return }
        let form: SheetValidation.Form
        let confirmation: PopoverConfirm
        switch nav.sheet {
        case .answer(id):
            form = .answer(agent: (item.holder ?? item.executor)?.displayName ?? "智能体")
            confirmation = .answer(id)
        case .replySource(id):
            form = .replySource
            confirmation = .reply(id)
        default: return
        }
        if let error = SheetValidation.error(draftText, form: form) { draftError = error; return }
        nav.present(confirmation)
    }

    func confirmSend() async {
        switch nav.confirm {
        case .answer(let id):
            nav.dismissConfirm()
            await submitAnswer(id)
        case .reply(let id):
            nav.dismissConfirm()
            await sendReply(id)
        default: return
        }
    }

    /// T11 「发送给 X」 (not undoable).
    private func submitAnswer(_ id: ItemID) async {
        guard !isStale, let item = item(id), !sheetBusy else { return }
        let agent = (item.holder ?? item.executor)?.displayName ?? "智能体"
        if let error = SheetValidation.error(draftText, form: .answer(agent: agent)) { draftError = error; return }
        let params = ItemsAnswerParams(requestID: runner.newRequestID(), itemID: id, text: draftText,
                                       expectedVersion: nav.sheet == .answer(id) ? sheetVersion ?? item.version : item.version)
        sheetBusy = true
        let result = await send(.itemsAnswer, params, as: MutationResult.self, item: id)
        sheetBusy = false
        if case .success = result { dismissSheet() }
    }

    /// T16 「发回给 X」.
    func submitReject(_ id: ItemID, reasons: [String] = []) async {
        guard !isStale, let item = item(id), !sheetBusy else { return }
        let agent = item.executor?.displayName ?? "智能体"
        if item.research != nil && reasons.isEmpty {
            draftError = "请至少选择一个打回原因"
            return
        }
        let feedback = reasons.isEmpty ? draftText : "原因：\(reasons.joined(separator: "、"))\n批注：\(draftText)"
        if let error = SheetValidation.error(feedback, form: .reject(agent: agent)) { draftError = error; return }
        let params = ItemsRejectParams(requestID: runner.newRequestID(), itemID: id, feedback: feedback,
                                       expectedVersion: nav.sheet == .reject(id) ? sheetVersion ?? item.version : item.version)
        sheetBusy = true
        let ok = await undoable(.itemsReject, params, item: id, toast: "已打回给 \(agent)，它下次来领时会先处理")
        sheetBusy = false
        if ok { dismissSheet() }
    }

    /// §9.2 「记录」 (T2, T3, T3b).
    func submitQuickRecord() async {
        guard !isStale, !sheetBusy else { return }
        if let error = SheetValidation.error(draftText, form: .quickRecord) { draftError = error; return }
        guard let target = quickRecordTargets.first(where: { $0.kind == quickRecordTarget }) else {
            quickRecordTarget = .mySelf
            draftError = "请选择交给谁"
            return
        }
        let title = draftText.trimmingCharacters(in: .whitespacesAndNewlines)
        let params = ItemsCreateParams(requestID: runner.newRequestID(), title: title, assignTo: target.assignTo)
        sheetBusy = true
        let result = await send(.itemsCreate, params, as: ItemsCreateResult.self, item: nil)
        sheetBusy = false
        guard case .success = result else { return }
        dismissSheet()
        toasts.show(target.successToast)
    }

    /// §9.7 Each confirmed reply or resend has its own request_id.
    private func sendReply(_ id: ItemID) async {
        guard !isStale, item(id) != nil, replyStatus != .sending else { return }
        if let error = SheetValidation.error(draftText, form: .replySource) { draftError = error; return }
        let params = ItemsReplySourceParams(requestID: runner.newRequestID(), itemID: id, text: draftText)
        replyStatus = .sending
        let result = await send(.itemsReplySource, params, as: ItemsReplySourceResult.self, item: id, quiet: true)
        switch result {
        case .success:
            replyStatus = .editing
            dismissSheet()
            toasts.show("已回复到飞书")
        case .failure(let error):
            if PopoverCommandRunner.outcomeUnknown(error) {
                replyStatus = .unknown
                return
            }
            switch PopoverErrorText.code(error) {
            case .sendOutcomeUnknown: replyStatus = .unknown
            case .sourceUnavailable: replyStatus = .unavailable
            case .sendFailed:
                replyStatus = .failed("发送失败：\(PopoverErrorText.protocolError(error)?.message ?? "")")
            default: replyStatus = .failed(PopoverErrorText.text(for: error))
            }
        }
    }

    /// §9.7 「在飞书中查看」.
    func openOriginal(_ id: ItemID) {
        guard let item = item(id), let url = PopoverText.originURL(item.origin) else { return }
        hooks.openURL(url)
    }

    /// §9.6 「同意」 / 「拒绝」 after the confirmation dialog (not undoable).
    func confirmClientDecision() async {
        guard !isStale else { return }
        let id: ItemID, approve: Bool
        switch nav.confirm {
        case .approveClient(let item): (id, approve) = (item, true)
        case .rejectClient(let item): (id, approve) = (item, false)
        default: return
        }
        nav.dismissConfirm()
        guard let alert = item(id)?.alert else { return }
        let params = ClientIDParams(requestID: runner.newRequestID(), clientID: alert.subjectID)
        if case .success = await send(approve ? .clientsApprove : .clientsReject, params, as: MutationResult.self, item: id) {
            leaveDetail(id)
        }
    }

    /// §11.8 「撤销」.
    func undo(_ token: String) async {
        guard !isStale else { return }
        toasts.dismiss()
        let params = ItemsUndoParams(requestID: runner.newRequestID(), undoToken: token)
        _ = await send(.itemsUndo, params, as: MutationResult.self, item: nil)
    }

    /// §11.8 「查看」.
    func view(_ id: ItemID) {
        toasts.dismiss()
        openDetail(id)
    }

    // MARK: - 「回到 X」 (§8.3)

    func startResume(_ id: ItemID) {
        guard let item = item(id), let resume = item.resume else { return }
        let agent = (item.holder ?? item.executor)?.displayName ?? "会话"
        switch ResumeCommandBuilder.build(resume, directoryExists: resumeSystem.directoryExists) {
        case .failure:
            toasts.show("无法回到 \(agent)：会话信息无效或目录不存在")
        case .success(let command):
            if prefs.bool(forKey: PopoverPreferenceKey.skipResumeConfirm(command.template)) == true {
                execute(command)
            } else {
                resumeSkipConfirm = false
                nav.present(.resume(id, command))
            }
        }
    }

    /// The dialog's 「打开」; 「以后不再询问」 is remembered per template.
    func confirmResume() {
        guard case .resume(_, let command) = nav.confirm else { return }
        if resumeSkipConfirm { prefs.set(true, forKey: PopoverPreferenceKey.skipResumeConfirm(command.template)) }
        nav.dismissConfirm()
        execute(command)
    }

    private func execute(_ command: ResumeCommand) {
        switch command.action {
        case .openURL(let url):
            resumeSystem.open(url)
        case .terminal(let script):
            do {
                let file = try resumeSystem.writeCommandFile(script)
                resumeSystem.scheduleRemoval(file, after: 60)
                try resumeSystem.openInTerminal(file)
            } catch {
                toasts.show("无法打开「终端」")
                return
            }
        }
        hooks.closePopover()
    }

    // MARK: - Artifacts (§11.5 「成果预览」, §17.5)

    /// Asks `items.artifact_path` for every present file of the latest submission so the sheet can
    /// offer exactly what is really openable; nothing is opened by this.
    func resolveArtifacts(of submission: Submission?) async {
        for meta in submission?.artifacts ?? [] where !meta.missing {
            if Task.isCancelled { break }
            await resolveArtifact(meta)
        }
    }

    func selectArtifact(_ meta: ArtifactMeta) {
        selectedArtifactID = meta.id
        guard !meta.missing else { return }
        Task { await resolveArtifact(meta) }
    }

    func selectSubmissionRound(_ round: Int) {
        selectedSubmissionRound = round
        selectedArtifactID = nil
        artifactAccess.removeAll()
    }

    /// AM-041: save a copy without changing the item, its version, or its timeline.
    func saveCopy(of meta: ArtifactMeta) {
        guard let source = artifactURL(meta) else {
            toasts.show("无法保存副本：成果文件不可用")
            return
        }
        do {
            if try artifactSystem.copyArtifact(source, defaultName: meta.name) != nil {
                toasts.show("已保存副本，验收状态不变")
            }
        } catch {
            toasts.show("无法保存副本：\(error.localizedDescription)")
        }
    }

    /// AM-041: export frozen Folo sources and parsed citations without changing the item.
    func exportCitations(itemID: ItemID, submission: Submission?) {
        guard let item = knownItem(itemID), let brief = item.research else { return }
        let round = submission?.round ?? item.round
        var citationsData: Data?
        if let citationsFile = submission?.artifacts.first(where: { $0.name == "citations.json" && !$0.missing }) {
            guard let url = artifactURL(citationsFile) else {
                toasts.show("引用清单文件无法解析，未导出")
                return
            }
            do { citationsData = try artifactSystem.readCitations(at: url) } catch {
                toasts.show("引用清单文件无法解析，未导出")
                return
            }
        }
        do {
            let output = try ResearchCitationsExport.make(itemID: itemID, brief: brief, round: round,
                                                           citationsData: citationsData, exportedAt: Time(Date()))
            if try artifactSystem.writeCitationsExport(output.data, defaultName: output.defaultName) != nil,
               !output.citationsPresent {
                toasts.show("这一轮成果没有引用清单文件，只导出了 Folo 收藏来源")
            }
        } catch is ResearchCitationsExport.Failure {
            toasts.show("引用清单文件无法解析，未导出")
        } catch {
            toasts.show("无法导出引用：\(error.localizedDescription)")
        }
    }

    /// One `items.artifact_path` call per file per sheet presentation. A missing or unreadable file is
    /// recorded as `.unavailable` with the reason, so the row says so instead of offering dead buttons.
    func resolveArtifact(_ meta: ArtifactMeta) async {
        guard !meta.missing, artifactAccess[meta.id] == nil else { return }
        artifactAccess[meta.id] = .resolving
        let params = ItemsArtifactPathParams(artifactID: meta.id)
        let result = await send(.itemsArtifactPath, params, as: ItemsArtifactPathResult.self, item: nil, quiet: true)
        if Task.isCancelled {
            // The sheet went away mid-request; the next presentation starts from scratch.
            artifactAccess[meta.id] = nil
            return
        }
        switch result {
        case .success(let answer):
            guard answer.path.hasPrefix("/") else {
                artifactAccess[meta.id] = .unavailable(PopoverErrorText.artifactUnreadable)
                return
            }
            let url = URL(fileURLWithPath: answer.path)
            artifactAccess[meta.id] = artifactSystem.isReadable(url)
                ? .ready(url: url, openPolicy: answer.openPolicy)
                : .unavailable(PopoverErrorText.artifactUnreadable)
        case .failure(let error):
            artifactAccess[meta.id] = .unavailable(PopoverErrorText.artifactUnavailable(error))
        }
    }

    /// What 「成果预览」 offers for one file: nothing until its path resolved; then §17.5 — `preview`
    /// files get Quick Look and the default app, `reveal_only` (service policy, local extension check,
    /// exec bit on disk) only 「在访达中显示」. Missing files: nothing (§11.4 「成果文件缺失」).
    func artifactActions(_ meta: ArtifactMeta) -> [ArtifactAction] {
        guard case .ready(let url, let policy)? = artifactAccess[meta.id] else { return [] }
        if artifactSystem.requiresReveal(url) { return [.revealInFinder] }
        return ArtifactPolicy.actions(for: meta, resolved: policy)
    }

#if DEBUG
    /// W4 UI harness only: inject already-resolved paths without an RPC round trip.
    func seedArtifactAccessForHarness(_ access: [String: ArtifactAccess]) {
        artifactAccess = access
    }
#endif

    /// The local file for an artifact, once `items.artifact_path` answered and the file is readable.
    func artifactURL(_ meta: ArtifactMeta) -> URL? {
        guard case .ready(let url, _)? = artifactAccess[meta.id] else { return nil }
        return url
    }

    func perform(_ action: ArtifactAction, on meta: ArtifactMeta) {
        guard artifactActions(meta).contains(action), let url = artifactURL(meta) else { return }
        switch action {
        case .quickLook: selectedArtifactID = meta.id
        case .openWithDefaultApp: artifactSystem.openWithDefaultApp(url)
        case .revealInFinder: artifactSystem.revealInFinder(url)
        }
    }

    // MARK: - Detail and archive loading

    /// `items.get` for the timeline (§11.4).
    func refreshDetail(_ id: ItemID) async {
        let params = ItemsGetParams(itemID: id)
        if case .success(let result) = await send(.itemsGet, params, as: ItemsGetResult.self, item: nil, quiet: true) {
            if result.item.version >= (fetchedDetails[id]?.version ?? 0) { fetchedDetails[id] = result.item }
        }
    }

    /// `items.archive` paging (§11.6).
    func loadArchive(reset: Bool) async {
        guard !isStale else { return }
        if reset { archiveGeneration += 1; archive = ArchiveState() }
        let generation = archiveGeneration
        guard !archive.loading, !archive.reachedEnd else { return }
        archive.errorMessage = nil
        archive.loading = true
        let params = ItemsArchiveParams(before: reset ? nil : archive.next, limit: ArchiveState.pageSize)
        let result = await send(.itemsArchive, params, as: ItemsArchiveResult.self, item: nil, quiet: true)
        guard generation == archiveGeneration else { return }
        archive.loading = false
        let page: ItemsArchiveResult
        switch result {
        case .failure(let error): archive.errorMessage = PopoverErrorText.text(for: error); return
        case .success(let value): page = value
        }
        let known = Set(archive.items.map(\.id))
        archive.items += page.items.filter { !known.contains($0.id) }
        archive.next = page.next
        archive.reachedEnd = page.next == nil
        archive.loaded = true
    }

    /// T20 「重新打开」 from the archive.
    func reopen(_ id: ItemID) async {
        guard !isStale, let item = archive.items.first(where: { $0.id == id }) ?? self.item(id) else { return }
        if case .success = await send(.itemsReopen, actionParams(item), as: MutationResult.self, item: id) {
            archive.items.removeAll { $0.id == id }
        }
    }

    // MARK: - Model changes

    /// Called when the read model's items change: drops state of vanished items and raises the
    /// event toasts with 「查看」 (§11.8).
    func itemsChanged(from old: [ItemID: ItemView], to new: [ItemID: ItemView]) {
        if case .detail(let id) = nav.screen {
            if let current = new[id], let previous = old[id],
               current.version != previous.version || current.progressRev != previous.progressRev {
                Task { await refreshDetail(id) }
            }
        }
        fetchedDetails = fetchedDetails.filter { id, _ in new[id] != nil || archive.items.contains { $0.id == id } }
        expanded = expanded.filter { new[$0]?.state == .inProgress }
        guard !model.isStale else { return }
        for (id, item) in new.sorted(by: { $0.key < $1.key }) {
            guard let previous = old[id] else {
                if item.state == .pending, item.origin.sourceType != .manual {
                    toasts.show("新消息已进入「待领取」", action: .view(id))
                }
                continue
            }
            guard previous.state != item.state else { continue }
            let agent = (item.holder ?? item.executor)?.displayName ?? "智能体"
            if item.state == .awaitingReview, [.inProgress, .waitingInput].contains(previous.state) {
                toasts.show("\(agent) 已提交成果，等待你验收", action: .view(id))
            } else if item.state == .waitingInput, previous.state == .inProgress {
                toasts.show("\(agent) 需要你补充信息", action: .view(id))
            }
        }
    }
}

extension PopoverController {
    /// Production wiring from the shell's environment (AM-023).
    convenience init(env: AppEnvironment) {
        self.init(
            model: env.model,
            toasts: env.toasts,
            runner: PopoverCommandRunner(sender: LiveCommandSender(client: env.client)),
            prefs: UserDefaultsPreferenceStore(),
            resumeSystem: LiveResumeSystem(),
            artifactSystem: LiveArtifactSystem(),
            hooks: PopoverHooks(
                closePopover: { [weak env] in env?.closePopover() },
                openSettings: { [weak env] section, sourceID in env?.openSettings(section, sourceID) },
                copyText: { text in
                    NSPasteboard.general.clearContents()
                    NSPasteboard.general.setString(text, forType: .string)
                },
                openURL: { url in NSWorkspace.shared.open(url) },
                isPinned: { [weak env] in env?.isPopoverPinned ?? false },
                setPinned: { [weak env] pinned in env?.isPopoverPinned = pinned }
            )
        )
        env.toastAction = { [weak self, weak env] action in
            guard let self else { return }
            switch action {
            case .none:
                break
            case .undo(let token):
                await self.undo(token)
            case .view(let id):
                env?.closeSettings()
                self.view(id)
            }
        }
        // AM-034：外壳的 Esc 监听经此交给 handleKey(.escape)，由导航状态决定逐层返回还是收起。
        env.popoverEscape = { [weak self] in self?.handleKey(.escape) ?? false }
    }
}
