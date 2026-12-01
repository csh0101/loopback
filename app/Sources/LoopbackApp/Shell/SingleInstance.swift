import Foundation

/// 一个正在运行的 App 实例（`NSRunningApplication` 的投影）。
struct RunningInstance: Equatable, Sendable {
    var pid: Int32
    var bundleIdentifier: String

    var launchDate: Date?

    init(pid: Int32, bundleIdentifier: String, launchDate: Date? = nil) {
        self.launchDate = launchDate
        self.pid = pid
        self.bundleIdentifier = bundleIdentifier
    }
}

/// SPEC §3.6：App 单实例。启动时发现同一 bundle id 的另一个实例已在运行，就激活它，然后自己退出。
/// 纯逻辑，便于测试。
enum SingleInstance {
    /// 返回应当被激活的那个实例；没有别的实例时为 nil。
    ///
    /// - Parameters:
    ///   - currentPID: 本进程的 pid。
    ///   - bundleIdentifier: `CFBundleIdentifier`（`dev.loopback.app`）。
    ///   - running: 当前所有同 bundle id 的实例。
    static func otherInstance(
        currentPID: Int32,
        bundleIdentifier: String,
        running: [RunningInstance]
    ) -> RunningInstance? {
        let peers = running.filter { $0.bundleIdentifier == bundleIdentifier }
        let oldest = peers.min { lhs, rhs in
            let left = lhs.launchDate ?? .distantPast
            let right = rhs.launchDate ?? .distantPast
            return left == right ? lhs.pid < rhs.pid : left < right
        }
        return oldest?.pid == currentPID ? nil : oldest
    }
}
