import Foundation
import LoopbackClient

// 「智能体接入」分区的视图模型（SPEC §10、§9.6、§11.9）：待批准、事件路由、本地任务服务、接入 Skill。纯数据。

/// 路由图里的端点：左栏一个来源，或右栏一个智能体。
enum SettingsEndpoint: Hashable {
    case source(String)
    case agent(String)

    var isSource: Bool { if case .source = self { true } else { false } }
}

struct SettingsRoute: Hashable {
    let sourceID: String
    let clientID: String
}

/// 一次操作的结果；视图模型据此发命令或提示。
enum SettingsRouteOutcome: Equatable {
    case none
    case selected(SettingsEndpoint)
    case deselected
    case connect(sourceID: String, clientID: String)
    case disconnect(sourceID: String, clientID: String)
}

/// §10 「发一条测试事项」的高亮：有资格的智能体所连的线亮 1.5 秒。
struct SettingsRouteFlash: Equatable {
    let sourceID: String
    let clientIDs: Set<String>
    let until: Date

    func isActive(at now: Date) -> Bool { now < until }
}

/// 路由图的操作状态机。三种操作方式（拖拽、点两端、键盘空格）都归到 `tap` / `dragEnded`，
/// 已存在的连线再连一次视为删除；点线删除。拖动不到 5pt 视为点击。
struct SettingsRouteGraph: Equatable {
    static let clickTolerance: CGFloat = 5

    private(set) var routes: Set<SettingsRoute>
    /// 先点下的那一端（显示为选中）。
    private(set) var selected: SettingsEndpoint?
    private(set) var flash: SettingsRouteFlash?

    init(routes: [Route] = []) {
        self.routes = Set(routes.map { SettingsRoute(sourceID: $0.sourceID, clientID: $0.clientID) })
    }

    func hasRoute(sourceID: String, clientID: String) -> Bool { routes.contains(SettingsRoute(sourceID: sourceID, clientID: clientID)) }

    func routes(forSource sourceID: String) -> [String] { routes.filter { $0.sourceID == sourceID }.map(\.clientID).sorted() }

    func isSelected(_ endpoint: SettingsEndpoint) -> Bool { selected == endpoint }

    mutating func sync(routes: [Route]) {
        self.routes = Set(routes.map { SettingsRoute(sourceID: $0.sourceID, clientID: $0.clientID) })
    }

    mutating func clearSelection() { selected = nil }

    /// 点一个端点，或在没有选中时按空格：先选中；已选中另一侧时建立或删除连线；同一侧则改选；同一端点则取消。
    @discardableResult
    mutating func tap(_ endpoint: SettingsEndpoint) -> SettingsRouteOutcome {
        guard let current = selected else {
            selected = endpoint
            return .selected(endpoint)
        }
        guard current != endpoint else {
            selected = nil
            return .deselected
        }
        selected = nil
        guard current.isSource != endpoint.isSource else {
            selected = endpoint
            return .selected(endpoint)
        }
        let sourceID: String, clientID: String
        if case .source(let id) = current { sourceID = id } else { sourceID = endpointSourceID(endpoint) }
        if case .agent(let id) = current { clientID = id } else { clientID = endpointClientID(endpoint) }
        return hasRoute(sourceID: sourceID, clientID: clientID)
            ? .disconnect(sourceID: sourceID, clientID: clientID)
            : .connect(sourceID: sourceID, clientID: clientID)
    }

    /// 从一个端点拖到另一侧的端点上松开；移动不到 5pt 当作点击；没落到另一侧端点上则只选中起点。
    @discardableResult
    mutating func dragEnded(from start: SettingsEndpoint, to drop: SettingsEndpoint?, distance: CGFloat) -> SettingsRouteOutcome {
        guard distance >= Self.clickTolerance else { return tap(start) }
        guard let drop, drop.isSource != start.isSource else {
            selected = start
            return .selected(start)
        }
        selected = nil
        let sourceID = start.isSource ? endpointSourceID(start) : endpointSourceID(drop)
        let clientID = start.isSource ? endpointClientID(drop) : endpointClientID(start)
        return hasRoute(sourceID: sourceID, clientID: clientID)
            ? .disconnect(sourceID: sourceID, clientID: clientID)
            : .connect(sourceID: sourceID, clientID: clientID)
    }

    /// 点击一条已存在的连线：删除。
    @discardableResult
    mutating func tapRoute(_ sourceID: String, _ clientID: String) -> SettingsRouteOutcome {
        guard hasRoute(sourceID: sourceID, clientID: clientID) else { return .none }
        selected = nil
        return .disconnect(sourceID: sourceID, clientID: clientID)
    }

    mutating func startFlash(sourceID: String, clientIDs: [String], now: Date) {
        flash = SettingsRouteFlash(sourceID: sourceID, clientIDs: Set(clientIDs), until: now.addingTimeInterval(1.5))
    }

    mutating func expireFlash(at now: Date) {
        if let flash, !flash.isActive(at: now) { self.flash = nil }
    }

    private func endpointSourceID(_ endpoint: SettingsEndpoint) -> String {
        if case .source(let id) = endpoint { return id }
        return ""
    }

    private func endpointClientID(_ endpoint: SettingsEndpoint) -> String {
        if case .agent(let id) = endpoint { return id }
        return ""
    }

    /// §11.8 文案。
    static func addedToast(source: String, agent: String) -> String { "「\(source)」的事件会路由给 \(agent)" }
    static let removedToast = "已移除路由"
}

/// 路由图左栏的来源（§10：手动记录、飞书（已配置时）、每个已批准的命令行来源）。
struct SettingsRouteSource: Equatable, Identifiable {
    let id: String
    let name: String
    let letter: String
    let type: SourceViewType
    /// 命令行来源对应的客户端 ID（「移除记录」用）。
    let clientID: String?
}

/// 路由图右栏的智能体（§10：已批准的智能体，带状态点的头像，离线变暗）。
struct SettingsRouteAgent: Equatable, Identifiable {
    let id: String
    let clientName: String
    let name: String
    let letter: String
    let online: Bool
    /// 「离线」「处理中」「空闲」之一。
    let activity: String
    /// 它持有的 `in_progress`、`waiting_input`、`awaiting_review` 总数。
    let heldCount: Int
    let lastActivity: String

    /// §10 状态行：「离线」/「处理中」/「空闲」加「N 件事项」加「最近活动 N 分钟前」。
    var statusLine: String {
        [activity, heldCount > 0 ? "\(heldCount) 件事项" : nil, "最近活动 \(lastActivity)"].compactMap { $0 }.joined(separator: " · ")
    }

    var accessibilityLabel: String { SettingsAccessibility.avatar(name, status: statusLine) }
}

enum SettingsRouteBuilder {
    /// 左栏顺序：手动记录、飞书（已配置时）、命令行来源（按显示名）。
    static func sources(_ snapshot: LoopbackSnapshot) -> [SettingsRouteSource] {
        let routable = snapshot.sortedSources.filter { $0.routable && $0.sourceStatus != .removed && $0.sourceStatus != .unconfigured }
        let manual = routable.filter { $0.type == .manual }
        let feishu = routable.filter { $0.type == .feishu }
        let cli = routable.filter { $0.type == .cli }.sorted { $0.displayName.localizedStandardCompare($1.displayName) == .orderedAscending }
        return (manual + feishu + cli).map {
            SettingsRouteSource(id: $0.id, name: $0.displayName, letter: $0.letter, type: $0.type,
                                clientID: $0.type == .cli ? String($0.id.dropFirst("src_cli_".count)) : nil)
        }
    }

    /// 右栏：已批准的智能体，按显示名排序。
    static func agents(snapshot: LoopbackSnapshot, now: Date, calendar: Calendar = .current) -> [SettingsRouteAgent] {
        let clients = snapshot.sortedClients.filter { $0.kind == .agent && $0.state == .approved }
        let running = Set(snapshot.items(in: .running).compactMap { ($0.holder ?? $0.executor)?.id })
        let waiting = Set(snapshot.items(in: .need).filter { $0.state == .waitingInput }.compactMap { ($0.holder ?? $0.executor)?.id })
        return clients
            .sorted { $0.displayName.localizedStandardCompare($1.displayName) == .orderedAscending }
            .map { client in
                let busy = running.contains(client.id) || waiting.contains(client.id)
                return SettingsRouteAgent(
                    id: client.id, clientName: client.name, name: client.displayName, letter: client.letter, online: client.online != false,
                    activity: client.online == false ? "离线" : busy ? "处理中" : "空闲",
                    heldCount: client.heldCount,
                    lastActivity: client.lastSeenAt?.date.map { PopoverText.relative($0, now: now, calendar: calendar) } ?? "还没有记录"
                )
            }
    }

    /// 「发一条测试事项」的提示文字（§10 三选一）：优先用服务端给的 `label`；为空时按结果本地推。
    static func testToast(label: String, eligible: [ClientRef], source: SettingsRouteSource, snapshot: LoopbackSnapshot) -> String {
        if !label.isEmpty { return label }
        if eligible.isEmpty {
            return source.type == .manual ? "这个来源没有指定路由，任一智能体都可领取" : "这个来源没有指定路由，消息会等你指派"
        }
        let names = eligible.map(\.displayName).joined(separator: "、")
        return "新消息会路由给 \(names)"
    }
}

/// 右栏点选智能体后的详情条（§10「智能体详情条」）。
struct SettingsAgentStrip: Equatable {
    var agentID: String
    var name: String
    var statusLine: String
    /// 「查看任务」打开的第一个事项；nil 时提示「X 当前没有任务」。
    var firstItemID: ItemID?
    /// 移除确认框里的 N：`in_progress` 与 `waiting_input` 的数量（搁置中的按 resume_state 计）。
    var unsubmittedCount: Int

    var noTaskToast: String { "\(name) 当前没有任务" }
    var removeTitle: String { "移除 \(name) 的记录？" }
    var removeMessage: String {
        unsubmittedCount > 0 ? "它名下 \(unsubmittedCount) 件未提交的任务会回到待领取。" : "只移除这条接入记录，不影响任何任务。"
    }

    static func make(_ agent: SettingsRouteAgent, snapshot: LoopbackSnapshot) -> SettingsAgentStrip {
        SettingsAgentStrip(agentID: agent.id, name: agent.name, statusLine: agent.statusLine,
                           firstItemID: firstHeldItem(agent.id, snapshot: snapshot)?.id,
                           unsubmittedCount: unsubmittedCount(agent.id, snapshot: snapshot))
    }

    static func effectiveState(_ item: ItemView) -> ItemState {
        item.state == .snoozed ? (item.snooze?.resumeState ?? item.state) : item.state
    }

    static func holderID(_ item: ItemView) -> String? { (item.holder ?? item.executor)?.id }

    /// 它持有的第一个事项（最近更新的）。
    static func firstHeldItem(_ clientID: String, snapshot: LoopbackSnapshot) -> ItemView? {
        snapshot.items.values
            .filter { holderID($0) == clientID && [ItemState.inProgress, .waitingInput, .awaitingReview].contains(effectiveState($0)) }
            .max { $0.updatedAt < $1.updatedAt }
    }

    static func unsubmittedCount(_ clientID: String, snapshot: LoopbackSnapshot) -> Int {
        snapshot.items.values
            .filter { holderID($0) == clientID && [ItemState.inProgress, .waitingInput].contains(effectiveState($0)) }
            .count
    }
}

/// 「待批准」里的一行（§11.9、§9.6 CLIENT_APPROVAL）：显示名为主，附 `name` 与首次出现时间；
/// 显示名与其他客户端相似时单独一行提示（§17.3）。
struct SettingsPendingApproval: Equatable, Identifiable {
    let id: String
    let name: String
    /// 注册时的规范化 `name`，仅用于选择品牌图标。
    let clientName: String
    /// 注册时的 `name`，与显示名相同时不重复显示。
    let loginName: String?
    /// 「智能体」或「命令行来源」。
    let kindLabel: String
    /// 首次出现时间。
    let firstSeen: String
    /// 「名字与已接入的 X 相似」或「名字与等待接入的 X 相似」，不拼进 `metaLine`，单独一行显示。
    let similarHint: String?

    var metaLine: String {
        [kindLabel, loginName, firstSeen].compactMap { $0 }.joined(separator: " · ")
    }

    static func make(_ client: ClientView, snapshot: LoopbackSnapshot? = nil, now: Date, calendar: Calendar = .current) -> SettingsPendingApproval {
        let hint = snapshot.flatMap { SettingsSimilarName.similarClient(client, in: $0)?.hint }
        return SettingsPendingApproval(id: client.id, name: client.displayName, clientName: client.name,
                                      loginName: client.name == client.displayName ? nil : client.name,
                                      kindLabel: SettingsConnectorKind.kindLabel(client.kind),
                                      firstSeen: client.createdAt.date.map { "首次出现 \(PopoverText.relative($0, now: now, calendar: calendar))" } ?? "首次出现 —",
                                      similarHint: hint)
    }
}

/// 「本地任务服务」一行（§11.9 第 3 条、§5.4）。
struct SettingsServiceRow: Equatable {
    let accepting: Bool
    /// 服务视图还没到（没连上）时为 nil，开关不可用。
    let available: Bool

    static let title = "接受新任务"
    var statusText: String { available ? (accepting ? "运行中" : "已暂停领取") : "等待连接" }
    var subtitle: String? { available && !accepting ? "已暂停领取，正在进行的任务不受影响" : nil }

    static func make(_ service: ServiceView?, overrides: SettingsValues) -> SettingsServiceRow {
        guard let service else { return SettingsServiceRow(accepting: true, available: false) }
        let accepting = overrides.overrides[SettingsKey.serviceAccepting]?.boolValue ?? service.accepting
        return SettingsServiceRow(accepting: accepting, available: true)
    }
    static let pausedToast = "本地任务服务已暂停领取"
    static let resumedToast = "本地任务服务已恢复领取"
}

/// 「接入 Skill」一行（§11.9 第 4 条、§8.1、§17.1）。
enum SettingsSkillRow {
    static let title = "回环任务"
    static let subtitle = "让智能体领取、汇报和提交任务；完成后只会进入「等待验收」"
    static let cliPath = "~/.local/bin/loopbackctl"
    /// §17.1 要求在设置页写明的残余风险。
    static let trustBoundary = "信任边界是这台 Mac 上的同一个 macOS 用户。回环不防恶意的同用户本机代码，例如对 App 做动态库注入、伪造一个同 bundle id 的 App、直接读取凭据文件；v1 也不校验 UI 连接方的代码签名。"
    static let copiedToast = "已复制 Skill「回环任务」"
    static let copyFailedToast = "无法读取 Skill 原文"
}
