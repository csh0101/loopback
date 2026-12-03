import Foundation
import LoopbackClient

// 设置窗口的纯逻辑支撑（SPEC §11.9、§14.2、§9.5.1、§12.2、§13.4）：设置键、取值、校验、文案。
// 这里不碰 UI 状态，视图模型（SettingsController）和视图都只读这些定义。

/// §14.2 的用户设置键。服务端是源头，这里只列出设置页用到的键。
enum SettingsKey {
    static let serviceAccepting = "service.accepting"
    static let rulesMention = "rules.mention"
    static let rulesFavorite = "rules.favorite"
    static let rulesTrackAgentTasks = "rules.track_agent_tasks"
    static let rulesQuietGroup = "rules.quiet_group"
    static let rulesRequireReview = "rules.require_review"
    static let notifyReview = "notify.review"
    static let notifyInput = "notify.input"
    static let notifyFail = "notify.fail"
    static let notifySnooze = "notify.snooze"
    static let notifyRemind24 = "notify.remind24"
    static let notifyDND = "notify.dnd"
    static let notifyReply = "notify.reply"
    static let notifyDNDFrom = "notify.dnd_from"
    static let notifyDNDTo = "notify.dnd_to"
    static let notifyDigest = "notify.digest"
    static let notifyDigestFreq = "notify.digest_freq"
    static let notifyOfflineAlertMinutes = "notify.offline_alert_minutes"
    static let privacyStoreSummary = "privacy.store_summary"
    static let privacyRetention = "privacy.retention"
    static let feishuListenGroup = "feishu.listen.group"
    static let feishuListenDM = "feishu.listen.dm"
    static let feishuListenAt = "feishu.listen.at"
    static let feishuListenKeywordsEnabled = "feishu.listen.keywords_enabled"
    static let feishuListenThread = "feishu.listen.thread"
    static let feishuKeywords = "feishu.keywords"
    static let feishuFavoriteEmoji = "feishu.favorite_emoji"
    static let feishuDMFromOthers = "feishu.dm_from_others"
    static let feishuIncludeBotMessages = "feishu.include_bot_messages"
}

/// §14.2 的默认值；服务端通常返回完整设置，这里只在快照缺失某个键时使用。
enum SettingsDefaults {
    static let values: Settings = [
        SettingsKey.serviceAccepting: .bool(true),
        SettingsKey.rulesMention: .bool(true),
        SettingsKey.rulesFavorite: .bool(true),
        SettingsKey.rulesTrackAgentTasks: .bool(true),
        SettingsKey.rulesQuietGroup: .bool(true),
        SettingsKey.rulesRequireReview: .bool(true),
        SettingsKey.notifyReview: .bool(true),
        SettingsKey.notifyInput: .bool(true),
        SettingsKey.notifyFail: .bool(true),
        SettingsKey.notifySnooze: .bool(true),
        SettingsKey.notifyRemind24: .bool(true),
        SettingsKey.notifyDND: .bool(true),
        SettingsKey.notifyReply: .bool(false),
        SettingsKey.notifyDNDFrom: .string("22:00"),
        SettingsKey.notifyDNDTo: .string("08:00"),
        SettingsKey.notifyDigest: .bool(false),
        SettingsKey.notifyDigestFreq: .string("daily_18"),
        SettingsKey.privacyStoreSummary: .bool(true),
        SettingsKey.privacyRetention: .string("30d"),
        SettingsKey.feishuListenGroup: .bool(true),
        SettingsKey.feishuListenDM: .bool(true),
        SettingsKey.feishuListenAt: .bool(true),
        SettingsKey.feishuListenKeywordsEnabled: .bool(true),
        SettingsKey.feishuListenThread: .bool(false),
        SettingsKey.feishuKeywords: .string("验收, 上线, 紧急"),
        SettingsKey.feishuFavoriteEmoji: .string("Fire"),
        SettingsKey.feishuDMFromOthers: .bool(false),
        SettingsKey.feishuIncludeBotMessages: .bool(false),
    ]
}

/// 读一份设置（服务端值 + 乐观覆盖 + 默认值）。
struct SettingsValues {
    var raw: Settings
    var overrides: Settings = [:]

    func value(_ key: String) -> SettingValue? { overrides[key] ?? raw[key] }

    func bool(_ key: String) -> Bool { value(key)?.boolValue ?? SettingsDefaults.values[key]?.boolValue ?? false }

    func string(_ key: String) -> String { value(key)?.stringValue ?? SettingsDefaults.values[key]?.stringValue ?? "" }
}

/// 通知摘要频率（§14.2 `notify.digest_freq`）。
enum SettingsDigestFrequency: String, CaseIterable, Identifiable {
    case hourly, daily18 = "daily_18"
    var id: String { rawValue }
    var title: String { self == .hourly ? "每小时" : "每天 18:00" }
}

/// 内容保留时长（§14.2 `privacy.retention`、§11.9）。
enum SettingsRetention: String, CaseIterable, Identifiable {
    case sevenDays = "7d", thirtyDays = "30d", ninetyDays = "90d", forever
    var id: String { rawValue }
    var title: String {
        switch self {
        case .sevenDays: "7 天"
        case .thirtyDays: "30 天"
        case .ninetyDays: "90 天"
        case .forever: "永久"
        }
    }
}

/// 收藏表情（§9.5.1、O-7）：协议值是飞书 `emoji_type` 枚举，区分大小写。
enum SettingsEmoji {
    struct Option: Equatable, Identifiable {
        let type: String
        let glyph: String
        let name: String
        var id: String { type }
        var title: String { "\(glyph) \(name)" }
    }

    /// 下拉里提供的选项；O-7 的默认值 🔥 火 排第一。
    static let options: [Option] = [
        Option(type: "Fire", glyph: "🔥", name: "火"),
        Option(type: "THUMBSUP", glyph: "👍", name: "点赞"),
        Option(type: "CLAP", glyph: "👏", name: "鼓掌"),
        Option(type: "HEART", glyph: "❤️", name: "心"),
        Option(type: "OK", glyph: "👌", name: "OK"),
        Option(type: "DONE", glyph: "✅", name: "完成"),
    ]

    /// 界面显示名：已知选项给「🔥 火」，其余给协议值本身；空串表示尚未挑定。
    static func title(for type: String) -> String {
        if type.isEmpty { return "未选择" }
        return options.first { $0.type == type }?.title ?? type
    }

    /// 下拉的选项：固定选项加上当前值（当前值不在列表里时也要能原样显示）。
    static func options(including current: String) -> [Option] {
        guard !current.isEmpty, !options.contains(where: { $0.type == current }) else { return options }
        return options + [Option(type: current, glyph: "", name: current)]
    }
}

/// §14.2 的客户端预校验。服务端仍然整体校验（`settings.patch` 任一字段不合法就整体拒绝）；
/// 这里只为了在发请求前给出同样的文字，失败时保留用户的输入。
enum SettingsValidation {
    static let keywordsMaxCount = 20
    static let keywordMaxRunes = 20

    /// 与服务端一致：按英文或中文逗号拆开，去掉首尾空白，丢弃空项。
    static func splitKeywords(_ text: String) -> [String] {
        text.components(separatedBy: CharacterSet(charactersIn: ",，"))
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }
    }

    static func keywordsError(_ text: String) -> String? {
        let keywords = splitKeywords(text)
        if keywords.count > keywordsMaxCount {
            return "关键词最多 \(keywordsMaxCount) 个，现在有 \(keywords.count) 个"
        }
        for keyword in keywords where keyword.unicodeScalars.count > keywordMaxRunes {
            return "关键词「\(keyword)」有 \(keyword.unicodeScalars.count) 个字符，每个最多 \(keywordMaxRunes) 个"
        }
        return nil
    }

    static func isValidClock(_ text: String) -> Bool {
        guard text.count == 5, text.dropFirst(2).first == ":" else { return false }
        let digits = text.filter { $0 != ":" }
        guard digits.count == 4, digits.allSatisfy(\.isNumber) else { return false }
        let hour = Int(digits.prefix(2)) ?? 99, minute = Int(digits.suffix(2)) ?? 99
        return (0...23).contains(hour) && (0...59).contains(minute)
    }

    /// 免打扰的开始和结束不能相同（§14.2）；返回出错的一方。
    static func dndError(from: String, to: String) -> String? {
        guard isValidClock(from), isValidClock(to) else { return "时间格式应为 HH:MM" }
        return from == to ? "免打扰的开始和结束时间不能相同" : nil
    }

    static func emojiError(_ type: String) -> String? {
        type.isEmpty || SettingsEmoji.options.contains { $0.type == type } ? nil : "必须是飞书的 emoji_type 枚举值"
    }

    static func appIDError(_ text: String) -> String? {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty { return "请填写 App ID" }
        if trimmed.utf8.count > 128 { return "App ID 过长" }
        return nil
    }

    /// 与服务端一致：首尾空白会被去掉再保存，但原文里含换行、回车或 NUL 一律无效。
    static func appSecretError(_ text: String) -> String? {
        guard !text.isEmpty else { return nil }
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty { return "App Secret 无效" }
        if trimmed.utf8.count > 4096 { return "App Secret 无效" }
        // 按Unicode 标量判断：CRLF 在 Swift 里是一个字素簇，按 Character 比较会漏掉。
        if text.unicodeScalars.contains(where: { $0 == "\r" || $0 == "\n" || $0 == "\0" }) { return "App Secret 无效" }
        return nil
    }
}

/// 失败文案（§6.8、§14.2 `details.field`）。
enum SettingsErrorText {
    static func protocolError(_ error: any Error) -> ProtocolError? {
        if let error = error as? ProtocolError { return error }
        if case .protocolError(let inner) = error as? LoopbackClientError { return inner }
        return nil
    }

    /// `details.field` 指出的字段，转成界面上的设置名。
    static func field(_ error: any Error) -> String? {
        protocolError(error)?.details?[ProtocolError.DetailKey.field]?.stringValue
    }

    static func text(for error: any Error) -> String {
        if let error = error as? SettingsExportError {
            switch error {
            case .invalidDocument: return "导出内容不是一份完整的文档"
            case .tooManyPages: return "导出分片过多，服务端异常"
            }
        }
        if let error = protocolError(error) {
            switch error.code {
            case .notFound: return "操作未完成：记录已不存在"
            case .invalidState: return "操作未完成：状态已经变了"
            case .sourceUnavailable, .storageUnavailable: return "操作未完成：\(error.message)"
            default: return error.message.isEmpty ? "操作未完成" : "操作未完成：\(error.message)"
            }
        }
        if let error = error as? LoopbackClientError { return error.message }
        if error is RPCChannelError || error is CancellationError { return "操作未完成" }
        return "操作未完成：\(error.localizedDescription)"
    }

    /// 保存设置失败：带上出错的设置名，方便定位到行。
    static func patchFailure(_ error: any Error, fieldNames: [String: String]) -> String {
        let base = text(for: error)
        guard let field = field(error), let name = fieldNames[field] else { return base }
        return "\(name)：\(protocolError(error)?.message ?? base)"
    }

    /// 同意或拒绝接入失败（§6.5.4、AM-020）：显示名与已批准客户端重复时，服务端的消息里已点名那个客户端。
    static func approvalFailure(_ error: any Error, name: String, approve: Bool) -> String {
        let verb = approve ? "同意" : "拒绝"
        guard let failure = protocolError(error) else { return "无法\(verb) \(name) 接入：\(text(for: error))" }
        return "无法\(verb) \(name) 接入：\(failure.message)"
    }
}

/// §9.6、§17.3：审批时以 `name` 为主要标识，显示名与已接入（或等待接入）的客户端相似时要提示。
/// 相似的判定与服务端一致（Implementation-defined）：两边都转小写、只保留字母和数字后，相等，
/// 或编辑距离不超过 1（较短一方至少 3 个字符）/ 不超过 2（较短一方至少 8 个字符）。
enum SettingsSimilarName {
    static func fold(_ text: String) -> [Character] {
        text.lowercased().filter { $0.isLetter || $0.isNumber }
    }

    static func editDistance(_ a: [Character], _ b: [Character]) -> Int {
        guard !a.isEmpty else { return b.count }
        guard !b.isEmpty else { return a.count }
        var previous = Array(0...b.count)
        var current = [Int](repeating: 0, count: b.count + 1)
        for i in 1...a.count {
            current[0] = i
            for j in 1...b.count {
                current[j] = min(previous[j] + 1, current[j - 1] + 1, previous[j - 1] + (a[i - 1] == b[j - 1] ? 0 : 1))
            }
            swap(&previous, &current)
        }
        return previous[b.count]
    }

    static func similar(_ a: String, _ b: String) -> Bool {
        let fa = fold(a), fb = fold(b)
        guard !fa.isEmpty, !fb.isEmpty else { return false }
        let shortest = min(fa.count, fb.count)
        let limit: Int
        switch shortest {
        case 8...: limit = 2
        case 3...: limit = 1
        default: limit = 0
        }
        guard abs(fa.count - fb.count) <= limit else { return false }
        return editDistance(fa, fb) <= limit
    }

    /// 与 `client` 相似的其他客户端：先比已批准的，再比同样在等待同意的；都没有时为 nil。
    static func similarClient(_ client: ClientView, in snapshot: LoopbackSnapshot) -> (client: ClientView, hint: String)? {
        let others = snapshot.sortedClients.filter { $0.id != client.id && ($0.state == .approved || $0.state == .pending) }
        for approved in [true, false] {
            if let other = others.first(where: { ($0.state == .approved) == approved && resembles(client, $0) }) {
                let which = approved ? "已接入" : "等待接入"
                return (other, "名字与\(which)的 \(other.displayName) 相似")
            }
        }
        return nil
    }

    private static func resembles(_ a: ClientView, _ b: ClientView) -> Bool {
        [a.displayName, a.name].contains { x in [b.displayName, b.name].contains { y in similar(x, y) } }
    }
}

/// 附录 D 无障碍清单里属于设置窗口的标签。
enum SettingsAccessibility {
    static let sidebar = "设置分区"
    static let categories = "分类"
    static let connectorSearch = "搜索连接器"
    static func manage(_ name: String) -> String { "管理 \(name)" }
    static func testItem(from source: String) -> String { "发一条来自 \(source) 的测试事项" }
    static func sourcePort(_ source: String) -> String { "从 \(source) 拉线，到智能体" }
    static func agentPort(_ agent: String) -> String { "从来源拉线到 \(agent)" }
    static func avatar(_ agent: String, status: String) -> String { "\(agent)，\(status)" }
    static func deleteRoute(_ source: String, _ agent: String) -> String { "断开 \(source) 到 \(agent) 的路由" }
    static let dndStart = "免打扰开始时间"
    static let dndEnd = "免打扰结束时间"
    static let digestFrequency = "摘要频率"
    static let retention = "内容保留时长"
    static let favoriteEmoji = "收藏表情"
}

/// 「HH:MM」字符串与某个参考日期之间的换算，给 DatePicker 用。
enum SettingsClock {
    static func date(from text: String, calendar: Calendar = .current) -> Date {
        let parts = text.split(separator: ":").compactMap { Int($0) }
        let hour = parts.count == 2 ? parts[0] : 0, minute = parts.count == 2 ? parts[1] : 0
        var components = calendar.dateComponents([.year, .month, .day], from: Date(timeIntervalSince1970: 0))
        components.hour = hour
        components.minute = minute
        components.second = 0
        return calendar.date(from: components) ?? Date(timeIntervalSince1970: 0)
    }

    static func text(from date: Date, calendar: Calendar = .current) -> String {
        let parts = calendar.dateComponents([.hour, .minute], from: date)
        return String(format: "%02d:%02d", parts.hour ?? 0, parts.minute ?? 0)
    }
}

/// 系统通知的授权状态（§12.1：被拒绝时「通知」页顶部提示）。
enum SettingsNotificationAuthorization: Equatable {
    case unknown, authorized, denied, requestFailed
}
