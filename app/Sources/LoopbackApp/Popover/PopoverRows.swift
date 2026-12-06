import Foundation
import LoopbackClient

/// What the list and detail builders need besides the item itself (SPEC §11.3, §11.4).
struct PopoverContext {
    var now: Date
    var calendar: Calendar = .current
    var clients: [String: ClientView] = [:]
    var routes: [Route] = []
    /// §11.2: disconnected — everything is grayed out and every action disabled.
    var isStale: Bool = false

    /// F1 / I-4: the executor is offline (`online == false`); unknown counts as online.
    func isOffline(_ ref: ClientRef?) -> Bool {
        guard let ref else { return false }
        return clients[ref.id]?.online == false
    }

    /// §10 routes of the item's source.
    func routedAgents(of origin: Origin) -> [String] {
        guard let source = origin.sourceID else { return [] }
        return routes.filter { $0.sourceID == source }.map(\.clientID)
    }

    /// §9.2 / §11.5: approved agents sorted by display name.
    var approvedAgents: [ClientView] {
        clients.values
            .filter { $0.kind == .agent && $0.state == .approved }
            .sorted {
                let order = $0.displayName.localizedStandardCompare($1.displayName)
                return order == .orderedSame ? $0.id < $1.id : order == .orderedAscending
            }
    }
}

/// One list row (SPEC §11.3 table). Pure data; the view only renders it.
struct PopoverRow: Equatable, Identifiable {
    enum Leading: Equatable {
        case dot
        case warnDot
        case hollow
        /// Progress ring: completed steps of the plan.
        case ring(done: Int, total: Int)
        /// In progress without a plan.
        case spinner
    }

    enum QuickAction: Equatable {
        case complete, snooze, answer, handle, assign, wake, launchResearch, ignore

        var label: String {
            switch self {
            case .complete: "完成"
            case .snooze: "稍后"
            case .answer: "回答"
            case .handle: "处理"
            case .assign: "指派"
            case .wake: "现在处理"
            case .launchResearch: "发起研究"
            case .ignore: "忽略"
            }
        }
    }

    let id: ItemID
    let title: String
    let leading: Leading
    /// Bold state word at the start of the meta line (「等待验收」…); nil for other groups.
    let status: String?
    let statusIsWarning: Bool
    /// The rest of the meta line, already joined with 「 · 」.
    let detail: String
    let quickActions: [QuickAction]
    /// §11.3: clicking an in-progress row expands it instead of opening the detail page.
    let clickExpands: Bool
    /// F1: the executor of an in-progress row is offline (ring and steps go gray).
    var offline = false

    /// The single-line meta as displayed.
    var meta: String { [status, detail.isEmpty ? nil : detail].compactMap { $0 }.joined(separator: " · ") }

    /// §11.11 / 附录 D: VoiceOver label of a quick action, e.g. 「完成：<标题>」.
    func accessibilityLabel(_ action: QuickAction) -> String { "\(action.label)：\(title)" }
}

/// A group header plus its rows (SPEC §5.2, §11.2).
struct PopoverSection: Equatable, Identifiable {
    enum Kind: String, Equatable { case need, pending, running, later, research }

    let kind: Kind
    let rows: [PopoverRow]
    let collapsed: Bool
    var totalCount: Int?
    var truncated = false

    init(kind: Kind, rows: [PopoverRow], collapsed: Bool, totalCount: Int? = nil, truncated: Bool = false) {
        self.kind = kind
        self.rows = rows
        self.collapsed = collapsed
        self.totalCount = totalCount
        self.truncated = truncated
    }

    var id: Kind { kind }
    var count: Int { rows.count }
    var displayCount: Int { totalCount ?? rows.count }
    var collapsible: Bool { kind == .later || kind == .research }
    var visibleRows: [PopoverRow] { collapsed ? [] : rows }

    var title: String {
        switch kind {
        case .need: "需要你"
        case .pending: "待领取"
        case .running: "进行中"
        case .later: "稍后处理"
        case .research: "研究候选"
        }
    }

    /// §11.2 empty-state text, shown when the (expanded) group has no rows.
    var emptyText: String? {
        guard rows.isEmpty, !collapsed else { return nil }
        switch kind {
        case .need: return "没有需要你处理的事项"
        case .pending: return nil
        case .running: return "没有正在执行的任务"
        case .later: return "没有被搁置的事项"
        case .research: return nil
        }
    }
}

enum PopoverListBuilder {
    /// §11.2 content order; 「待领取」 is hidden when empty; 「稍后处理」 may be collapsed.
    static func sections(need: [ItemView], pending: [ItemView], running: [ItemView], later: [ItemView],
                         context: PopoverContext, laterCollapsed: Bool,
                         researchCandidates: [ResearchCandidateSummary] = [], researchCollapsed: Bool = true,
                         researchTotalCount: Int = 0, researchTruncated: Bool = false,
                         researchCandidateHasUpdate: (ResearchCandidateSummary) -> Bool = { _ in false }) -> [PopoverSection] {
        var result = [PopoverSection(kind: .need, rows: need.map { row($0, context: context) }, collapsed: false)]
        if !pending.isEmpty {
            result.append(PopoverSection(kind: .pending, rows: pending.map { row($0, context: context) }, collapsed: false))
        }
        result.append(PopoverSection(kind: .running, rows: running.map { row($0, context: context) }, collapsed: false))
        if !researchCandidates.isEmpty {
            result.append(PopoverSection(kind: .research, rows: researchCandidates.map { researchRow($0, context: context, hasUpdate: researchCandidateHasUpdate($0)) },
                                         collapsed: researchCollapsed, totalCount: researchTotalCount, truncated: researchTruncated))
        }
        result.append(PopoverSection(kind: .later, rows: later.map { row($0, context: context) }, collapsed: laterCollapsed))
        return result
    }

    /// AM-041: one research candidate card. Candidates are not items; only the two buttons create actions.
    static func researchRow(_ candidate: ResearchCandidateSummary, context: PopoverContext, hasUpdate: Bool = false) -> PopoverRow {
        let when = PopoverText.relative(candidate.lastAddedAt, now: context.now, calendar: context.calendar)
        var parts = ["\(candidate.favoriteCount) 条 Folo 收藏"]
        if candidate.duplicateCount > 0 { parts.append("已合并 \(candidate.duplicateCount) 个重复链接") }
        if let when { parts.append("最近收藏 \(when)") }
        return PopoverRow(id: candidate.id, title: candidate.title, leading: .hollow, status: hasUpdate ? "有更新" : nil, statusIsWarning: hasUpdate,
                          detail: parts.joined(separator: " · "), quickActions: [.launchResearch, .ignore], clickExpands: false)
    }

    /// §11.3 row view model for one item.
    static func row(_ item: ItemView, context: PopoverContext) -> PopoverRow {
        let channel = PopoverText.channel(item.origin)
        let when = PopoverText.relative(item.groupEnteredAt, now: context.now, calendar: context.calendar)
        let executor = (item.holder ?? item.executor)?.displayName
        func join(_ parts: [String?]) -> String {
            parts.compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " · ")
        }

        switch item.state {
        case .awaitingReview, .todo:
            return PopoverRow(id: item.id, title: item.title, leading: .dot,
                              status: item.state == .awaitingReview ? "等待验收" : "待处理", statusIsWarning: false,
                              detail: join([executor, channel, when]), quickActions: [.complete, .snooze], clickExpands: false)
        case .waitingInput:
            return PopoverRow(id: item.id, title: item.title, leading: .dot, status: "等待输入", statusIsWarning: false,
                              detail: join([executor, channel, when]), quickActions: [.answer, .snooze], clickExpands: false)
        case .alertOpen:
            return PopoverRow(id: item.id, title: item.title, leading: .warnDot,
                              status: alertStatus(item.alert?.code), statusIsWarning: true,
                              detail: item.alert?.message ?? "", quickActions: [.handle, .snooze], clickExpands: false)
        case .pending:
            return PopoverRow(id: item.id, title: item.title, leading: .hollow, status: nil, statusIsWarning: false,
                              detail: join([item.eligibilityLabel, channel, when]), quickActions: [.assign], clickExpands: false)
        case .inProgress:
            let leading: PopoverRow.Leading = item.plan.isEmpty
                ? .spinner
                : .ring(done: item.plan.filter { $0.status == .done }.count, total: item.plan.count)
            return PopoverRow(id: item.id, title: item.title, leading: leading, status: nil, statusIsWarning: false,
                              detail: runningMeta(item, context: context), quickActions: [], clickExpands: true,
                              offline: context.isOffline(item.holder))
        case .snoozed, .waitingOn:
            let label = item.state == .waitingOn ? "等待对方回复" : (item.snooze?.label ?? "已搁置")
            return PopoverRow(id: item.id, title: item.title, leading: .hollow, status: nil, statusIsWarning: false,
                              detail: label, quickActions: [.wake], clickExpands: false)
        case .done, .resolved:
            return PopoverRow(id: item.id, title: item.title, leading: .hollow, status: nil, statusIsWarning: false,
                              detail: when ?? "", quickActions: [], clickExpands: false)
        }
    }

    /// §5.1 alert status words.
    static func alertStatus(_ code: AlertCode?) -> String {
        code == .clientApproval ? "请求接入" : "连接异常"
    }

    /// §11.3 「X · <当前步骤或 progress_text> · N 分钟前更新」, or the offline wording (F1).
    static func runningMeta(_ item: ItemView, context: PopoverContext) -> String {
        if context.isOffline(item.holder) { return "执行者离线 · 任务已保留" }
        let current = item.plan.first { $0.status == .doing }?.title
            ?? (item.progressText.isEmpty ? nil : item.progressText)
        let updated = PopoverText.relative(item.progressAt ?? item.stateEnteredAt, now: context.now, calendar: context.calendar)
            .map { $0 + "更新" }
        return [item.holder?.displayName, current, updated].compactMap { $0 }.joined(separator: " · ")
    }

    /// §11.3 expanded running row: steps with done / current / not-started markers.
    enum StepMarker: Equatable { case done, current, currentIdle, todo }

    static func stepMarkers(_ item: ItemView, offline: Bool) -> [StepMarker] {
        item.plan.map { step in
            switch step.status {
            case .done: .done
            case .doing: offline ? .currentIdle : .current
            case .todo: .todo
            }
        }
    }

    /// §11.11 progress percentage (done steps over all steps).
    static func progressPercent(_ item: ItemView) -> Int {
        guard !item.plan.isEmpty else { return 0 }
        let done = item.plan.filter { $0.status == .done }.count
        return Int((Double(done) / Double(item.plan.count) * 100).rounded())
    }
}
