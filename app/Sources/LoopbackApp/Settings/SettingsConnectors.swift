import Foundation
import LoopbackClient

// 「连接器」分区的视图模型（SPEC §11.9）：画廊、飞书卡片、命令行来源与智能体详情。纯数据，视图只渲染。

/// 画廊的分类按钮。
enum SettingsConnectorCategory: String, CaseIterable, Identifiable {
    case all, executors, messageSources, thisMac
    var id: String { rawValue }
    var title: String {
        switch self {
        case .all: "全部"
        case .executors: "执行者"
        case .messageSources: "消息来源"
        case .thisMac: "这台 Mac"
        }
    }
}

/// 连接器的身份：飞书、某个命令行来源、某个智能体。
enum SettingsConnectorID: Hashable {
    case feishu
    case folo
    case cli(sourceID: String, clientID: String)
    case agent(clientID: String)
}

enum SettingsConnectorKind: Equatable {
    case executor, messageSource, thisMac

    var category: SettingsConnectorCategory {
        switch self {
        case .executor: .executors
        case .messageSource: .messageSources
        case .thisMac: .thisMac
        }
    }

    /// 待批准行的类型名（§9.6 meta）。
    static func kindLabel(_ kind: ClientKind) -> String { kind == .agent ? "智能体" : "命令行来源" }
}

/// §11.9 的六种连接状态，加上「未配置」（飞书没有凭据时，不进画廊的「已连接」区）。
enum SettingsConnectorStatus: Equatable {
    case connected, paused, needsReauth, needsAttention, disconnected, testing, unconfigured

    var title: String {
        switch self {
        case .connected: "已连接"
        case .paused: "已暂停"
        case .needsReauth: "需重新授权"
        case .needsAttention: "需要处理"
        case .disconnected: "连接中断"
        case .testing: "测试中"
        case .unconfigured: "未配置"
        }
    }

    /// 需要用户处理的状态（计入「N 个需处理」）。
    var needsHandling: Bool { self == .needsReauth || self == .needsAttention }

    /// 「成功 / 警告 / 普通」三种色调。
    var tone: Tone {
        switch self {
        case .connected: .success
        case .needsReauth, .needsAttention: .warning
        case .paused, .disconnected, .testing, .unconfigured: .neutral
        }
    }

    enum Tone { case success, warning, neutral }

    /// 来源状态到界面状态；`testing` 优先。
    static func from(_ status: SourceStatus?, testing: Bool) -> SettingsConnectorStatus {
        if testing { return Self.testing }
        switch status {
        case .ok, .none: return Self.connected
        case .paused: return Self.paused
        case .authFailed: return Self.needsReauth
        case .secretUnavailable, .error: return Self.needsAttention
        case .disconnected: return Self.disconnected
        case .unconfigured: return Self.unconfigured
        case .removed: return Self.paused
        }
    }
}

enum SettingsConnectorAction: Equatable {
    case manage, reauthorize, handle, connect, unavailable

    var title: String {
        switch self {
        case .manage: "管理"
        case .reauthorize: "重新授权"
        case .handle: "处理"
        case .connect: "连接"
        case .unavailable: "即将支持"
        }
    }

    /// 需要处理时按钮是黄色的。
    var emphasized: Bool { self == .reauthorize || self == .handle }
}

/// 画廊里的一项（已连接、可添加或即将支持）。
struct SettingsConnectorItem: Equatable, Identifiable {
    let id: SettingsConnectorID
    let name: String
    let letter: String
    /// 协议里的规范化客户端名；仅已接入智能体用于选择品牌图标，来源为 nil。
    let clientName: String?
    let kind: SettingsConnectorKind
    /// nil 表示「可添加」或「即将支持」。
    let status: SettingsConnectorStatus?
    /// 状态下面的那行：最近活动或一句描述。
    let detail: String
    let action: SettingsConnectorAction
    /// 只改变字母卡的视觉状态；连接状态仍由现有文字和按钮表达。
    var dimmed = false

    var line: String { status.map { "\($0.title) · \(detail)" } ?? detail }
    var accessibilityLabel: String { SettingsAccessibility.manage(name) }
}

/// 画廊的三段和摘要。
struct SettingsConnectorGallery: Equatable {
    var connected: [SettingsConnectorItem] = []
    var available: [SettingsConnectorItem] = []
    var comingSoon: [SettingsConnectorItem] = []
    var needsHandling = 0

    static let emptyTitle = "没有找到匹配的连接器"
    static let emptyHint = "换个关键词，或切换分类试试"

    var isEmpty: Bool { connected.isEmpty && available.isEmpty && comingSoon.isEmpty }

    /// 「已连接 N 个」，有需要处理的加「 · N 个需处理」。
    var summary: String {
        needsHandling > 0 ? "已连接 \(connected.count) 个 · \(needsHandling) 个需处理" : "已连接 \(connected.count) 个"
    }
}

/// 即将支持的连接器（§11.9）：微信、Slack、钉钉是消息来源，邮件、提醒事项是这台 Mac，都禁用。
enum SettingsComingSoon {
    struct Entry: Equatable {
        let id: String
        let name: String
        let letter: String
        let kind: SettingsConnectorKind
        let description: String
    }

    static let all: [Entry] = [
        Entry(id: "wechat", name: "微信", letter: "微", kind: .messageSource, description: "把聊天和群里的消息转成事项"),
        Entry(id: "slack", name: "Slack", letter: "S", kind: .messageSource, description: "把 @ 和关键词消息转成事项"),
        Entry(id: "dingtalk", name: "钉钉", letter: "钉", kind: .messageSource, description: "接收群聊和待办提醒"),
        Entry(id: "mail", name: "邮件", letter: "邮", kind: .thisMac, description: "读取需要回复的邮件"),
        Entry(id: "reminders", name: "提醒事项", letter: "提", kind: .thisMac, description: "同步系统提醒事项"),
    ]
}

enum SettingsConnectorBuilder {
    static let feishuSourceID = "src_feishu"

    /// 从只读模型生成画廊。
    static func gallery(snapshot: LoopbackSnapshot, query: String, category: SettingsConnectorCategory,
                        feishuTesting: Bool, now: Date, calendar: Calendar = .current) -> SettingsConnectorGallery {
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        let needle = trimmed.lowercased()
        func matches(_ name: String, _ kind: SettingsConnectorKind) -> Bool {
            (category == .all || kind.category == category) && (needle.isEmpty || name.lowercased().contains(needle))
        }

        var gallery = SettingsConnectorGallery()
        let agents = snapshot.sortedClients.filter { $0.kind == .agent && $0.state == .approved }
        let sources = snapshot.sortedSources.filter { $0.sourceStatus != .removed }
        let feishu = sources.first { $0.id == feishuSourceID || $0.type == .feishu }
        let folo = sources.first { $0.id == sourceIDFolo || $0.type == .folo }

        // 已连接：飞书（已配置时）、命令行来源、已批准的智能体。
        if let feishu, feishu.sourceStatus != .unconfigured, matches(feishu.displayName, .messageSource) {
            let status = SettingsConnectorStatus.from(feishu.sourceStatus, testing: feishuTesting)
            gallery.connected.append(SettingsConnectorItem(
                id: .feishu, name: feishu.displayName, letter: feishu.letter, clientName: nil, kind: .messageSource, status: status,
                detail: "最近事件 \(lastEvent(feishu.lastEventAt, now: now, calendar: calendar))", action: action(for: status)))
        }
        for source in sources where source.type == .cli && matches(source.displayName, .messageSource) {
            let status = SettingsConnectorStatus.from(source.sourceStatus, testing: false)
            let clientID = String(source.id.dropFirst("src_cli_".count))
            gallery.connected.append(SettingsConnectorItem(
                id: .cli(sourceID: source.id, clientID: clientID), name: source.displayName, letter: source.letter, clientName: nil,
                kind: .messageSource, status: status,
                detail: "最近投递 \(lastEvent(source.lastEventAt, now: now, calendar: calendar))", action: action(for: status)))
        }
        for client in agents where matches(client.displayName, .executor) {
            gallery.connected.append(SettingsConnectorItem(
                id: .agent(clientID: client.id), name: client.displayName, letter: client.letter, clientName: client.name, kind: .executor,
                status: .connected, detail: activity(client, now: now, calendar: calendar), action: .manage,
                dimmed: client.online == false))
        }
        gallery.needsHandling = gallery.connected.filter { $0.status?.needsHandling == true }.count

        // Folo（AM-041）：仅在新服务带 src_folo 时出现；旧服务没有该来源，不显示卡片。
        if let folo, folo.sourceStatus != .unconfigured, matches(folo.displayName, .messageSource) {
            let status = SettingsConnectorStatus.from(folo.sourceStatus, testing: false)
            gallery.connected.append(SettingsConnectorItem(
                id: .folo, name: folo.displayName, letter: folo.letter, clientName: nil, kind: .messageSource, status: status,
                detail: "最近同步 \(lastEvent(folo.lastEventAt, now: now, calendar: calendar))", action: action(for: status)))
        }
        if let folo, folo.sourceStatus == .unconfigured, matches(folo.displayName, .messageSource) {
            gallery.available.append(SettingsConnectorItem(
                id: .folo, name: folo.displayName, letter: folo.letter, clientName: nil, kind: .messageSource, status: nil,
                detail: "配置后，收藏会进入研究候选", action: .connect))
        }

        // 可添加：飞书（未配置时）。
        let feishuName = feishu?.displayName ?? "飞书"
        let feishuLetter = feishu?.letter ?? "飞"
        if feishu?.sourceStatus == .unconfigured || feishu == nil, matches(feishuName, .messageSource) {
            gallery.available.append(SettingsConnectorItem(
                id: .feishu, name: feishuName, letter: feishuLetter, clientName: nil, kind: .messageSource, status: nil,
                detail: "配置后，飞书里的 @ 和收藏会变成事项", action: .connect))
        }

        // 即将支持。
        gallery.comingSoon = SettingsComingSoon.all.filter { matches($0.name, $0.kind) }.map {
            SettingsConnectorItem(id: .agent(clientID: "coming-\($0.id)"),
                                  name: $0.name, letter: $0.letter, clientName: nil, kind: $0.kind, status: nil, detail: $0.description,
                                  action: .unavailable)
        }
        return gallery
    }

    private static func action(for status: SettingsConnectorStatus) -> SettingsConnectorAction {
        switch status {
        case .needsReauth: .reauthorize
        case .needsAttention: .handle
        default: .manage
        }
    }

    static func lastEvent(_ time: Time?, now: Date, calendar: Calendar) -> String {
        guard let date = time?.date else { return "还没有记录" }
        return PopoverText.relative(date, now: now, calendar: calendar)
    }

    /// 智能体一行：离线时写明，其余给最近活动。
    static func activity(_ client: ClientView, now: Date, calendar: Calendar) -> String {
        let last = lastEvent(client.lastSeenAt, now: now, calendar: calendar)
        if client.online == false { return client.lastSeenAt == nil ? "离线 · 还没有活动过" : "离线 · 最近活动 \(last)" }
        return client.lastSeenAt == nil ? "还没有活动过" : "最近活动 \(last)"
    }

    /// 定位某个来源对应的卡片（AM-031）：飞书来源 → 飞书卡片，命令行来源 → 它的详情，其他按客户端 ID 找。
    static func connectorID(for sourceID: String, snapshot: LoopbackSnapshot) -> SettingsConnectorID? {
        if let source = snapshot.sources[sourceID], source.sourceStatus != .removed {
            if source.type == .feishu { return .feishu }
            if source.type == .folo { return .folo }
            if source.type == .cli { return .cli(sourceID: source.id, clientID: String(source.id.dropFirst("src_cli_".count))) }
        }
        if let client = snapshot.clients[sourceID], client.state == .approved || client.state == .pending {
            return .agent(clientID: client.id)
        }
        return nil
    }
}

/// 飞书卡片的「监听设置」开关（§9.5.1）。
struct SettingsListenToggle: Equatable, Identifiable {
    let key: String
    let title: String
    var isOn: Bool
    var id: String { key }
}

/// 卡片底部的结果文字。
struct SettingsFeishuResult: Equatable {
    let ok: Bool
    let text: String
}

/// 待确认的换绑请求（§9.4.2 第 4 步、AM-029）。
struct SettingsPendingOwner: Equatable {
    let openID: String
    let label: String
    var question: String { "飞书账号 \(label) 想绑定为你，确认吗？" }
}

/// 飞书卡片（§11.9「飞书卡片」、§9.5.1「监听设置」）。
struct SettingsFeishuCard: Equatable {
    static let requiredPermissions = [
        "接收群聊中的所有消息（需要管理员审批）",
        "接收单聊消息",
        "以应用身份发消息和回复",
        "读取群信息",
        "获取单条消息（用于取被加表情的原消息）",
        "读取会话历史消息（用于补齐）",
    ]

    var status: SettingsConnectorStatus
    var botName: String?
    var tenantName: String?
    var ownerLabel: String?
    var pairingActive: Bool
    var pendingOwner: SettingsPendingOwner?
    var listen: [SettingsListenToggle]
    var keywords: String
    var keywordsEnabled: Bool
    var favoriteEmoji: String
    var dmFromOthers: Bool
    var includeBotMessages: Bool
    var lastEvent: String
    var appID: String
    var secretSet: Bool
    /// O-1：飞书只批准了 @机器人 的权限时，服务在 `SourceView.config.scope_degraded` 标记（见变更申请 P19-1）。
    var scopeDegraded: Bool
    var paused: Bool
    /// 没有凭据（§9.4.1 `unconfigured`）：卡片只留「凭据」和「监听设置」，不显示绑定、暂停、测试。
    var unconfigured: Bool
    var testing: Bool
    var result: SettingsFeishuResult?

    static let unboundText = "还没绑定你的飞书账号"
    static let reactionNote = "表情回应不会被补齐（历史接口拿不到）"
    static let degradedText = "当前权限只能收到 @机器人 的消息"
    static let unconfiguredText = "填写 App ID 和 App Secret 后，飞书里的 @ 和收藏会变成事项。"

    var needsReauth: Bool { status == .needsReauth || status == .needsAttention }
    var scopeSummary: String {
        let names = listen.filter(\.isOn).map(\.title)
        return names.isEmpty ? "未选择" : names.joined(separator: " · ")
    }

    /// 帮助文字：权限清单逐项一行、表情回应不补齐、O-1 降级提示。
    var helpLines: [String] {
        var lines = ["需要的权限："] + Self.requiredPermissions + [Self.reactionNote + "。"]
        if scopeDegraded { lines.append(Self.degradedText + "。") }
        return lines
    }

    static let listenKeys = [
        SettingsKey.feishuListenGroup, SettingsKey.feishuListenDM, SettingsKey.feishuListenAt,
        SettingsKey.feishuListenKeywordsEnabled, SettingsKey.feishuListenThread,
    ]

    static func make(source: SourceView, values: SettingsValues, testing: Bool, result: SettingsFeishuResult?,
                     now: Date, calendar: Calendar = .current) -> SettingsFeishuCard {
        let listenTitles = ["群聊", "私聊", "仅 @我", "关键词", "话题回复"]
        return SettingsFeishuCard(
            status: SettingsConnectorStatus.from(source.sourceStatus, testing: testing),
            botName: source.feishu?.botName ?? source.config["bot_name"]?.stringValue,
            tenantName: source.feishu?.tenantName ?? source.config["tenant_name"]?.stringValue,
            ownerLabel: source.feishu?.ownerLabel ?? source.config["owner_label"]?.stringValue,
            pairingActive: source.feishu?.pairingActive ?? source.config["pairing_active"]?.boolValue ?? false,
            pendingOwner: pendingOwner(source),
            listen: zip(listenKeys, listenTitles).map { SettingsListenToggle(key: $0, title: $1, isOn: values.bool($0)) },
            keywords: values.string(SettingsKey.feishuKeywords),
            keywordsEnabled: values.bool(SettingsKey.feishuListenKeywordsEnabled),
            favoriteEmoji: values.string(SettingsKey.feishuFavoriteEmoji),
            dmFromOthers: values.bool(SettingsKey.feishuDMFromOthers),
            includeBotMessages: values.bool(SettingsKey.feishuIncludeBotMessages),
            lastEvent: SettingsConnectorBuilder.lastEvent(source.lastEventAt, now: now, calendar: calendar),
            appID: source.feishu?.appID ?? source.config["app_id"]?.stringValue ?? "",
            secretSet: source.feishu?.secretSet ?? source.config["secret_set"]?.boolValue ?? false,
            scopeDegraded: source.config["scope_degraded"]?.boolValue == true,
            paused: source.sourceStatus == .paused,
            unconfigured: source.sourceStatus == .unconfigured,
            testing: testing,
            result: result
        )
    }

    /// §9.4.2：待确认的换绑请求放在 `config.pending_owner_open_id` / `pending_owner_label`（AM-029）。
    static func pendingOwner(_ source: SourceView) -> SettingsPendingOwner? {
        guard let openID = source.config["pending_owner_open_id"]?.stringValue, !openID.isEmpty,
              let label = source.config["pending_owner_label"]?.stringValue, !label.isEmpty else { return nil }
        return SettingsPendingOwner(openID: openID, label: label)
    }
}

/// 命令行来源详情（§11.9）。
struct SettingsCLISourceDetail: Equatable {
    var sourceID: String
    var clientID: String
    var name: String
    var status: SettingsConnectorStatus
    var lastDelivery: String
    var paused: Bool
}

/// 智能体详情（§11.9「智能体详情」）。
struct SettingsAgentDetail: Equatable {
    var clientID: String
    var clientName: String
    var name: String
    var online: Bool
    var statusText: String
    var lastActivity: String
    /// 「进行中或待验收的自登记任务 N 件」（`tracked_open_count`）。
    var trackedOpenCount: Int

    static func make(_ client: ClientView, now: Date, calendar: Calendar = .current) -> SettingsAgentDetail {
        SettingsAgentDetail(
            clientID: client.id, clientName: client.name, name: client.displayName, online: client.online != false,
            statusText: client.online == false ? "离线" : "在线",
            lastActivity: SettingsConnectorBuilder.lastEvent(client.lastSeenAt, now: now, calendar: calendar),
            trackedOpenCount: client.trackedOpenCount
        )
    }
}
