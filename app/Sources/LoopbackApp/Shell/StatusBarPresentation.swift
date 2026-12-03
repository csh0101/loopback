import Foundation
import LoopbackClient

/// 状态栏警告点击后要打开的设置分区（§11.2）。用独立枚举，避免这条纯逻辑依赖 `SettingsSection`
/// 所在的 AppKit 文件。
enum StatusBarSettingsTarget: Equatable, Sendable {
    /// 「智能体接入」。
    case agents
    /// 「连接器」。
    case connectors
}

/// Popover 底部状态栏右侧的一条警告（§11.2）。
enum StatusBarWarning: Equatable, Sendable {
    /// 服务已暂停领取：标签「本地任务服务已暂停领取」，点击打开「智能体接入」。
    case servicePaused
    /// 来源连接异常：标签「<来源名>连接异常」，点击打开「连接器」。
    case source(String)

    /// §11.2 规定的标签文案。
    var label: String {
        switch self {
        case .servicePaused: return "本地任务服务已暂停领取"
        case .source(let name): return "\(name)连接异常"
        }
    }

    var settingsTarget: StatusBarSettingsTarget {
        switch self {
        case .servicePaused: return .agents
        case .source: return .connectors
        }
    }
}

/// 判断来源是否异常所需的字段（`SourceView` 的投影）。
struct SourceHealth: Equatable, Sendable {
    var displayName: String
    var status: SourceStatus
    var disconnectedSince: Date?

    init(displayName: String, status: SourceStatus, disconnectedSince: Date? = nil) {
        self.displayName = displayName
        self.status = status
        self.disconnectedSince = disconnectedSince
    }

    init(_ source: SourceView, since: Date?) {
        self.displayName = source.displayName
        self.status = source.sourceStatus ?? .ok
        self.disconnectedSince = since
    }
}

/// SPEC §11.2 的状态栏警告规则。与 AppKit 无关，便于测试（A-11）。
enum StatusBarPresentation {
    /// `disconnected` 超过 2 分钟算异常（§11.2）。
    static let disconnectedGrace: TimeInterval = 120

    /// - Parameters:
    ///   - serviceAccepting: `model.service?.accepting`；未知（未连接或没有快照）时传 nil，
    ///     此时不显示「已暂停领取」——文案区分要求“连不上服务”用「未运行」，不能说成“已暂停领取”。
    ///   - sources: 全部来源。
    ///   - now: 当前时间，用来判断 disconnected 是否超过 2 分钟。
    static func warnings(
        serviceAccepting: Bool?,
        sources: [SourceHealth],
        now: Date
    ) -> [StatusBarWarning] {
        var result: [StatusBarWarning] = []
        if serviceAccepting == false {
            result.append(.servicePaused)
        }
        let unhealthy = sources
            .filter { isUnhealthy($0, now: now) }
            .map(\.displayName)
            .sorted()
        result.append(contentsOf: unhealthy.map { .source($0) })
        return result
    }

    /// §11.2：处于 `auth_failed`、`secret_unavailable` 或 `error`，或 `disconnected` 超过 2 分钟。
    static func isUnhealthy(_ source: SourceHealth, now: Date) -> Bool {
        switch source.status {
        case .authFailed, .secretUnavailable, .error:
            return true
        case .disconnected:
            guard let last = source.disconnectedSince else { return false }
            return now.timeIntervalSince(last) > disconnectedGrace
        default:
            return false
        }
    }
}
