import Foundation

/// The App's connection state (SPEC §15, §11.2, §18.12).
public enum ConnectionState: Sendable, Equatable {
    /// Subscribed and receiving events.
    case connected
    /// Trying to connect, or waiting out the backoff (§18.12: 0.5 s → 10 s).
    case connecting
    /// `connect(2)` failed: the service is not running (§11.2 banner).
    case notRunning
    /// The service answered on the degraded diagnostic socket (AM-003, §16 F8): show its reason and
    /// do not subscribe or send other requests.
    case degraded(reason: String?)
    /// The background service was disabled in Login Items (§3.6, §15).
    case serviceDisabled
    /// `hello` did not negotiate (§6.9): show the version banner and wait for the user.
    case versionMismatch(serverVersion: String?)

    public var isConnected: Bool { self == .connected }

    /// The banner text the App shows above the list (§11.2, A-11).
    public var bannerText: String? {
        switch self {
        case .connected, .connecting:
            nil
        case .notRunning:
            "本地任务服务未运行"
        case .degraded(let reason):
            reason ?? "数据文件无法打开"
        case .serviceDisabled:
            "回环后台服务被系统设置禁用了"
        case .versionMismatch:
            "服务版本不匹配，请重启回环服务"
        }
    }
}
