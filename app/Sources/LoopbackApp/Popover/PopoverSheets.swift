import Foundation
import LoopbackClient

/// §5.5 one row of the 「稍后提醒」 sheet.
struct SnoozeChoice: Equatable, Identifiable {
    let option: SnoozeOption
    /// Menu text, e.g. 「10 分钟后」.
    let title: String
    /// Right-hand time, e.g. 「14:32」.
    let time: String
    /// The `label` the service will store (used in the 「已搁置 · <label>」 toast).
    let label: String
    var id: SnoozeOption { option }

    /// §5.5 options for `now` in the user's time zone; 「今晚」 only before 19:50.
    static func choices(now: Date, calendar: Calendar = .current) -> [SnoozeChoice] {
        let in10 = now.addingTimeInterval(10 * 60)
        let in60 = now.addingTimeInterval(60 * 60)
        let t10 = PopoverText.clock(in10, calendar: calendar)
        let t60 = PopoverText.clock(in60, calendar: calendar)
        var result = [
            SnoozeChoice(option: .tenMinutes, title: "10 分钟后", time: t10, label: "10 分钟后提醒 · \(t10)"),
            SnoozeChoice(option: .oneHour, title: "1 小时后", time: t60, label: "1 小时后提醒 · \(t60)"),
        ]
        let parts = calendar.dateComponents([.hour, .minute], from: now)
        if (parts.hour ?? 0) * 60 + (parts.minute ?? 0) < 19 * 60 + 50 {
            result.append(SnoozeChoice(option: .tonight, title: "今晚", time: "20:00", label: "今晚 20:00 提醒"))
        }
        result.append(SnoozeChoice(option: .tomorrow, title: "明天", time: "09:00", label: "明天 09:00 提醒"))
        return result
    }
}

/// Validation of the text sheets (SPEC §11.5, §9.2, §9.7; A-05). `limit` is in code points (§4.2).
enum SheetValidation {
    enum Form: Equatable {
        case answer(agent: String)
        case reject(agent: String)
        case quickRecord
        case replySource

        var limit: Int {
            switch self {
            case .answer: 2000
            case .reject: 1000
            case .quickRecord: 120
            case .replySource: 2000
            }
        }

        /// The message shown when the required field is empty.
        var emptyMessage: String {
            switch self {
            case .answer(let agent): "请先写一句回复，\(agent) 才能继续执行。"
            case .reject(let agent): "请写一句要改什么，\(agent) 才知道怎么改。"
            case .quickRecord: "请写下这件事是什么，再记录。"
            case .replySource: "请先写回复内容。"
            }
        }
    }

    /// nil when the text may be sent.
    static func error(_ text: String, form: Form) -> String? {
        if PopoverText.isBlank(text) { return form.emptyMessage }
        if PopoverText.length(text) > form.limit { return "最多 \(form.limit) 个字" }
        return nil
    }
}

/// §9.2 「交给谁」 options of the quick-record sheet (A-09).
struct QuickRecordTarget: Equatable, Identifiable, Hashable {
    enum Kind: Equatable, Hashable { case mySelf, agent(clientID: String), pool }
    let kind: Kind
    let label: String
    var id: String {
        switch kind {
        case .mySelf: "self"
        case .agent(let clientID): "agent:\(clientID)"
        case .pool: "pool"
        }
    }

    var assignTo: AssignTo {
        switch kind {
        case .mySelf: AssignTo(kind: .`self`)
        case .agent(let clientID): AssignTo(kind: .agent, clientID: clientID)
        case .pool: AssignTo(kind: .pool)
        }
    }

    /// The §9.2 result toast.
    var successToast: String {
        switch kind {
        case .mySelf: "已记录到「需要你」"
        case .agent: "已交给 \(label)，完成后会请你验收"
        case .pool: "已进入「待领取」，等待智能体领取"
        }
    }

    /// 「我自己」, approved agents by display name, 「待领取」 (default 「我自己」).
    static func options(approvedAgents: [ClientView]) -> [QuickRecordTarget] {
        [QuickRecordTarget(kind: .mySelf, label: "我自己")]
            + approvedAgents.map { QuickRecordTarget(kind: .agent(clientID: $0.id), label: $0.displayName) }
            + [QuickRecordTarget(kind: .pool, label: "待领取")]
    }

    enum Layout: Equatable { case segmented, chips }

    /// §9.2: up to 4 options use a segmented control, more use wrapping chips.
    static func layout(for count: Int) -> Layout { count <= 4 ? .segmented : .chips }
}

/// §11.5 「指派给…」 sheet rows.
struct AssignChoice: Equatable, Identifiable {
    let clientID: String
    let name: String
    /// nil for CLI sources (never listed here), else the presence dot.
    let online: Bool
    /// 「不在路由中」 when the item's source routes elsewhere.
    let notRouted: Bool
    var id: String { clientID }

    static func choices(for item: ItemView, context: PopoverContext) -> [AssignChoice] {
        let routed = Set(context.routedAgents(of: item.origin))
        return context.approvedAgents.map {
            AssignChoice(clientID: $0.id, name: $0.displayName, online: $0.online == true,
                         notRouted: item.origin.sourceID != nil && !routed.contains($0.id))
        }
    }
}

/// §9.7 state of the 「回复来源」 sheet after a send attempt.
enum ReplySourceStatus: Equatable {
    case editing
    case sending
    /// 飞书 refused (SEND_FAILED) or another definite failure: the draft stays, the reason is shown.
    case failed(String)
    /// SEND_OUTCOME_UNKNOWN: offer 「在飞书中查看」 and 「仍要重发」 (a new request_id).
    case unknown
    /// SOURCE_UNAVAILABLE.
    case unavailable

    var message: String? {
        switch self {
        case .editing, .sending: nil
        case .failed(let reason): reason
        case .unknown: "发送结果未知：飞书可能已经收到。请先到飞书确认，再决定是否重发"
        case .unavailable: "飞书未连接，暂时无法回复"
        }
    }
}
