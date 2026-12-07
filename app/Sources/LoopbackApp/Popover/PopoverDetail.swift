import Foundation
import LoopbackClient

/// Every button the detail page can show (SPEC §11.4 table, §9.6, §9.7).
enum DetailAction: Hashable {
    case copyClaimCommand, dismiss, takeOver, assign
    case resume, release, replySource, snooze, answer
    case openArtifacts, reject, accept, wake
    case goToConnectors, reauthorize, approveClient, rejectClient

    /// Button text. `agent` fills 「回到 X」.
    func label(agent: String?) -> String {
        switch self {
        case .copyClaimCommand: "复制领取命令"
        case .dismiss: "不需要处理"
        case .takeOver: "我自己处理"
        case .assign: "指派给…"
        case .resume: "回到 \(agent ?? "会话")"
        case .release: "释放回待领取"
        case .replySource: "回复来源"
        case .snooze: "稍后"
        case .answer: "继续回答"
        case .openArtifacts: "打开成果"
        case .reject: "打回修改"
        case .accept: "标记完成"
        case .wake: "现在处理"
        case .goToConnectors: "前往连接器设置"
        case .reauthorize: "重新授权"
        case .approveClient: "同意"
        case .rejectClient: "拒绝"
        }
    }
}

/// One entry of the §11.4 key–value area.
enum DetailField: Equatable {
    struct StepLine: Equatable {
        let title: String
        let marker: PopoverListBuilder.StepMarker
    }

    case source(label: String, url: URL?)
    case summary(String)
    case created(String)
    case taskID(String)
    case claimRule(String)
    case executor(String)
    case heartbeat(String)
    case progress(percent: Int, steps: [StepLine], text: String)
    case round(Int)
    case rework(String)
    case result(summary: String?, files: [ArtifactMeta], placeholder: String?)
    case question(String, choices: [String])
    case researchQuestion(String)
    case researchDecision(String)
    case affected([String])

    var key: String {
        switch self {
        case .source: "来源"
        case .summary: "摘要"
        case .created: "创建"
        case .taskID: "任务 ID"
        case .claimRule: "领取规则"
        case .executor: "执行者"
        case .heartbeat: "最近心跳"
        case .progress: "进度"
        case .round: "轮次"
        case .rework: "打回意见"
        case .result: "成果"
        case .question: "提问"
        case .researchQuestion: "研究问题"
        case .researchDecision: "要做的决策"
        case .affected: "影响"
        }
    }
}

/// The detail page view model (SPEC §11.4, A-03).
struct PopoverDetail: Equatable {
    enum FlowState: Equatable { case done, current, empty }
    enum Dot: Equatable { case solid, warn, hollow }

    let id: ItemID
    let title: String
    let statusText: String
    let dot: Dot
    /// 「来源 — 执行 — 成果 — 验收」, nil when the state does not show it.
    let flow: [FlowState]?
    let fields: [DetailField]
    let inlineActions: [DetailAction]
    let secondary: DetailAction?
    let primary: DetailAction?
    /// The agent named in 「回到 X」 and the answer / reject sheets.
    let agentName: String?
    /// §11.2: disconnected, every action disabled.
    let actionsEnabled: Bool

    static let flowNames = ["来源", "执行", "成果", "验收"]
}

enum PopoverDetailBuilder {
    static func detail(_ item: ItemView, context: PopoverContext) -> PopoverDetail {
        let agent = (item.holder ?? item.executor)?.displayName
        let (inline, secondary, primary) = buttons(item)
        return PopoverDetail(
            id: item.id, title: item.title,
            statusText: statusText(item, context: context), dot: dot(item),
            flow: flow(item.state), fields: fields(item, context: context),
            inlineActions: inline, secondary: secondary, primary: primary,
            agentName: agent, actionsEnabled: !context.isStale
        )
    }

    // MARK: - Status line (§5.1 plus the executor supplement)

    static func statusText(_ item: ItemView, context: PopoverContext) -> String {
        let agent = (item.holder ?? item.executor).map(displayName)
        switch item.state {
        case .pending: return "等待外部智能体领取"
        case .inProgress:
            if context.isOffline(item.holder) { return "执行者离线 · 任务已保留" }
            return agent.map { "执行中 · \($0) 处理中" } ?? "执行中"
        case .waitingInput: return agent.map { "等待输入 · \($0)" } ?? "等待输入"
        case .awaitingReview: return agent.map { "等待验收 · \($0)" } ?? "等待验收"
        case .todo: return "待处理"
        case .alertOpen: return PopoverListBuilder.alertStatus(item.alert?.code)
        case .snoozed: return "已搁置"
        case .waitingOn: return "等待对方回复"
        case .done, .resolved: return item.closeReason == .dismissed ? "不需要处理" : "已闭环"
        }
    }

    static func displayName(_ ref: ClientRef) -> String {
        ref.removed ? "\(ref.displayName)（已移除）" : ref.displayName
    }

    static func dot(_ item: ItemView) -> PopoverDetail.Dot {
        switch item.group {
        case .need: item.state == .alertOpen ? .warn : .solid
        default: .hollow
        }
    }

    static func flow(_ state: ItemState) -> [PopoverDetail.FlowState]? {
        switch state {
        case .pending, .inProgress, .waitingInput: [.done, .current, .empty, .empty]
        case .awaitingReview: [.done, .done, .done, .current]
        default: nil
        }
    }

    // MARK: - Key–value area (§11.4 table)

    static func fields(_ item: ItemView, context: PopoverContext) -> [DetailField] {
        var result: [DetailField] = [.source(label: item.research.map { "Folo · \($0.sources.count) 条收藏" } ?? item.origin.channelLabel,
                                          url: PopoverText.originURL(item.origin))]
        let state = item.state
        if state == .pending {
            result.append(.summary(item.summary.isEmpty ? item.title : item.summary))
            result.append(.created(PopoverText.clock(item.createdAt, calendar: context.calendar)))
        }
        if let brief = item.research {
            result.append(.researchQuestion(brief.question))
            result.append(.researchDecision(brief.decision))
        }
        if [.pending, .inProgress, .waitingInput].contains(state) { result.append(.taskID(item.id)) }
        if state == .pending { result.append(.claimRule(claimRule(item, context: context))) }
        if let executor = executorText(item, context: context) { result.append(.executor(executor)) }
        if state == .inProgress, let holder = item.holder {
            if context.isOffline(holder) {
                let seen = PopoverText.relative(context.clients[holder.id]?.lastSeenAt, now: context.now, calendar: context.calendar)
                result.append(.heartbeat("\(seen ?? "很久以前") · 执行者离线"))
            } else {
                result.append(.heartbeat("刚刚"))
            }
        }
        if [.inProgress, .waitingInput].contains(state), !item.plan.isEmpty || !item.progressText.isEmpty {
            let offline = context.isOffline(item.holder)
            let markers = PopoverListBuilder.stepMarkers(item, offline: offline)
            let steps = zip(item.plan, markers).map { DetailField.StepLine(title: $0.title, marker: $1) }
            result.append(.progress(percent: PopoverListBuilder.progressPercent(item), steps: steps, text: item.progressText))
        }
        if item.round > 1 { result.append(.round(item.round)) }
        if let feedback = item.reworkFeedback, !feedback.isEmpty { result.append(.rework(feedback)) }
        if let latest = latestSubmission(item) {
            result.append(.result(summary: latest.summary, files: latest.artifacts, placeholder: nil))
        } else if state == .inProgress {
            result.append(.result(summary: nil, files: [], placeholder: "生成中，完成后出现在这里"))
        }
        if state == .waitingInput || item.snooze?.resumeState == .waitingInput, let question = item.question {
            result.append(.question(question.question, choices: question.choices))
        }
        if let alert = item.alert, !alert.affected.isEmpty { result.append(.affected(alert.affected)) }
        return result
    }

    /// §11.4 「领取规则」 wording, chosen the same way as `eligibility_label` (§5.8).
    static func claimRule(_ item: ItemView, context: PopoverContext) -> String {
        if let assignee = item.assignee {
            return item.round > 1
                ? "等待 \(assignee.displayName) 返工（第 \(item.round) 轮），也可以改派给其他智能体。"
                : "只有 \(assignee.displayName) 可以领取。"
        }
        let routed = context.routedAgents(of: item.origin).map { context.clients[$0]?.displayName ?? $0 }
        if !routed.isEmpty { return "只有 \(routed.joined(separator: "、")) 可以领取。" }
        if item.origin.trust == .thirdParty { return "这条来自第三方，需要你指派后才会交给智能体。" }
        return "任一已接入的智能体都可领取，同一时间只由一个智能体持有；提交成果后需你验收。"
    }

    /// §11.4 「执行者」: shown when there is a holder, or for `kind=self`.
    static func executorText(_ item: ItemView, context: PopoverContext) -> String? {
        if let holder = item.holder {
            if holder.removed { return displayName(holder) }
            switch item.state {
            case .inProgress, .waitingInput:
                return context.isOffline(holder) ? "\(holder.displayName) · 离线" : "\(holder.displayName) · 处理中"
            default:
                return holder.displayName
            }
        }
        if item.kind == .`self` { return item.state == .todo ? "我自己 · 待处理" : "我自己" }
        return nil
    }

    // MARK: - Buttons (§11.4 table, §9.6, §9.7)

    /// §9.7: 「回复来源」 only for Feishu items that carry a `message_id`.
    static func canReplyToSource(_ item: ItemView) -> Bool {
        item.origin.sourceType == .feishu && !(item.origin.ref?.messageID ?? "").isEmpty
    }

    /// §11.4 「成果」: shown for the latest submission, whatever the item's state (pending / rework,
    /// in progress, waiting, done…); text-only submissions count (§4.1.4 "有成果").
    static func hasResult(_ item: ItemView) -> Bool { !item.submissions.isEmpty }

    /// The submission 「打开成果」 shows: the latest round the ItemView carries (最近 3 轮, 新的在前).
    static func latestSubmission(_ item: ItemView) -> Submission? { item.submissions.first }

    /// The file 「成果预览」 selects first: a present, previewable one if there is, else the first.
    static func preferredArtifact(_ item: ItemView) -> ArtifactMeta? {
        let files = latestSubmission(item)?.artifacts ?? []
        return files.first { !$0.missing && ArtifactPolicy.actions(for: $0).contains(.quickLook) } ?? files.first
    }

    /// §11.4 table plus one rule from the user: every state with a result offers 「打开成果」 first,
    /// so files an agent handed in can be opened before and after review, not only in `awaiting_review`.
    static func buttons(_ item: ItemView) -> (inline: [DetailAction], secondary: DetailAction?, primary: DetailAction?) {
        let result: [DetailAction] = hasResult(item) ? [.openArtifacts] : []
        let resume: [DetailAction] = item.resume == nil ? [] : [.resume]
        let reply: [DetailAction] = canReplyToSource(item) ? [.replySource] : []
        switch item.state {
        case .pending:
            return (result + [.copyClaimCommand, .dismiss], .takeOver, .assign)
        case .inProgress:
            return (result + resume + [.dismiss], .release, nil)
        case .waitingInput:
            return (result + resume + reply + [.release, .dismiss], .snooze, .answer)
        case .awaitingReview:
            return (result + resume + reply + [.snooze], .reject, .accept)
        case .todo:
            return (result + reply, .snooze, .accept)
        case .alertOpen:
            switch item.alert?.code {
            case .clientApproval: return ([.snooze], .rejectClient, .approveClient)
            case .sourceError: return ([], .snooze, .goToConnectors)
            case .sourceAuth, nil: return ([.goToConnectors], .snooze, .reauthorize)
            }
        case .snoozed, .waitingOn:
            return (result, nil, .wake)
        case .done, .resolved:
            return (result, nil, nil)
        }
    }
}
