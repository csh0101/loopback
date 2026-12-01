import AppKit
import Foundation
import Observation

/// §12.1 的通知权限状态。设置页「通知」分区读它：被拒绝时顶部显示「系统通知已关闭」和「打开系统设置」按钮；
/// 应用内的提示条照常显示，与此无关。
///
/// 放在 `AppEnvironment` 之外（AM-031 没有给它留成员），由 `NotificationBridge.start` 赋值动作闭包；
/// P19 通过 `NotificationPermissionStatus.shared` 读取。
@MainActor
@Observable
final class NotificationPermissionStatus {
    static let shared = NotificationPermissionStatus()

    private(set) var authorization: NotificationAuthorization = .notDetermined
    private(set) var updatedAt: Date?
    /// 请求权限时系统直接报错（例如 App 没有登记到 LaunchServices，RI-0 见过）。这是系统故障不是用户拒绝：
    /// 系统状态仍是「未决定」，投递器扣住不 ack；设置页可据此提示用户，而不是显示「系统通知已关闭」。
    private(set) var requestFailed = false

    var isDenied: Bool { authorization == .denied }

    /// 「打开系统设置」按钮的动作，打开「系统设置 › 通知」。由通知桥接赋值；测试替换。
    var openSystemSettings: @MainActor () -> Void = {}
    /// 设置页出现时重新向系统查询一次（用户可能刚在系统设置里改过）。由通知桥接赋值。
    var refresh: @MainActor () async -> Void = {}

    init() {}

    func update(_ authorization: NotificationAuthorization, at date: Date = Date()) {
        self.authorization = authorization
        updatedAt = date
    }

    func noteRequestFailure(_ failed: Bool) {
        requestFailed = failed
    }
}

/// 「打开系统设置」（§12.1）。macOS 没有直达某个 App 通知页的公开接口，打开「通知」面板；
/// 测试不要调用生产实现。
enum NotificationSystemSettings {
    static let notificationsPaneURL = URL(string: "x-apple.systempreferences:com.apple.Notifications-Settings.extension")!

    @MainActor
    static func open(workspace: @MainActor (URL) -> Void = { NSWorkspace.shared.open($0) }) {
        workspace(notificationsPaneURL)
    }
}
