import Foundation

/// 占位（主控创建，P20 实现并保留签名）：把 `model.notifications` 投递为系统通知，并调用
/// `client.acknowledge(ids:)`（§12.1、§12.4）。外壳（P17）在连接启动后调用一次 `start`。
@MainActor
enum NotificationBridge {
    static func start(env: AppEnvironment) {}
}
