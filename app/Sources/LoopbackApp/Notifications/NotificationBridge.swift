import AppKit
import LoopbackClient

/// 把 `model.notifications` 投递为系统通知并 ack（§12.1、§12.4）。外壳（P17）在连接启动后调用一次 `start`，
/// 签名冻结（AM-023）。
///
/// 这里只做接线：创建投递器、权限状态、点击路由和屏幕提示条浮层，并把它们留在 `NotificationRuntime.shared`。
/// 全部系统边界都在 `NotificationCenterClient` 之后；测试用替身，不经过这里，不弹真实通知。
@MainActor
enum NotificationBridge {
    static func start(env: AppEnvironment) {
        let runtime = NotificationRuntime.shared
        guard runtime.delivery == nil else { return }
        let status = NotificationPermissionStatus.shared
        let live = LiveNotificationCenterClient.makeAvailable()
        let center: any NotificationCenterClient = live ?? NotificationUnavailableCenter()
        let delivery = NotificationDelivery(
            center: center,
            acknowledge: { ids in try await env.client.acknowledge(ids: ids) },
            open: { target in NotificationClickRouter.open(target, env: env) },
            status: status
        )
        center.onResponse = { response in delivery.handle(response) }
        status.openSystemSettings = { NotificationSystemSettings.open() }
        status.refresh = { await delivery.refreshAuthorization() }
        delivery.observe(env.model)
        let overlay = NotificationToastOverlayController(env: env)
        overlay.start()
        runtime.delivery = delivery
        runtime.overlay = overlay
        runtime.activationObserver = NotificationCenter.default.addObserver(forName: NSApplication.didBecomeActiveNotification,
                                                                             object: nil, queue: .main) { _ in
            Task { @MainActor in await delivery.applicationDidBecomeActive() }
        }
        delivery.start(requestAuthorization: live != nil)
    }
}

/// 持有 P20 的运行时对象，保证外壳调用一次 `NotificationBridge.start` 之后它们一直活着；也供诊断读取。
@MainActor
final class NotificationRuntime {
    static let shared = NotificationRuntime()
    var delivery: NotificationDelivery?
    var overlay: NotificationToastOverlayController?
    var activationObserver: NSObjectProtocol?
}

/// 通知点击后打开对应事项（§12.1「用户点击通知时打开对应事项的详情页」）。
///
/// 使用 AM-031/032 接缝：`env.toastAction(.view(id))` 让 Popover 进入该事项的详情，设置窗口开着时
/// 先关掉它（外壳随后按 §11.9 重新打开 Popover）；两个窗口都没开时由 `openPopover` 主动显示。
/// 屏幕提示条浮层上的「查看」也走这里的 `reveal`，因为两个窗口都关着时 `toastAction(.view)`
/// 只会在看不见的 Popover 里切换页面。
@MainActor
enum NotificationClickRouter {
    static var activateApp: @MainActor () -> Void = { NSApp.activate(ignoringOtherApps: true) }

    /// 把 App 带到前面；两个窗口都没开时打开 Popover（AM-032 的 `env.openPopover`）。
    /// 必须在 `toastAction(.view)` 之前同步调用：外壳在这时才创建 Popover 并给 `toastAction` 赋值。
    static func reveal(env: AppEnvironment) {
        activateApp()
        if !env.isPopoverOpen && !env.isSettingsOpen { env.openPopover() }
    }

    static func open(_ target: NotificationClickTarget, env: AppEnvironment) {
        switch target {
        case .item(let id):
            reveal(env: env)
            Task { await env.toastAction(.view(id)) }
        case .list:
            // 没有单一事项的汇总（§12.4「离开期间：N 件事项需要你」）：打开 Popover 列表，「需要你」在最上面。
            reveal(env: env)
        case .settings:
            activateApp()
            env.openSettings(.notifications, nil)
        case .none:
            break
        }
    }
}
