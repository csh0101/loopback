import Foundation
import UserNotifications
import LoopbackClient

/// App 看到的通知授权状态（§12.1）。系统的 authorized、provisional、ephemeral 都算「允许」。
enum NotificationAuthorization: Equatable, Sendable {
    case notDetermined
    case denied
    case allowed

    init(status: UNAuthorizationStatus) {
        switch status {
        case .notDetermined: self = .notDetermined
        case .denied: self = .denied
        default: self = .allowed
        }
    }
}

/// 一条要投递的系统通知（§6.4 `Notify` → `UNNotificationRequest`）。纯值，测试不必碰 UserNotifications。
struct NotificationRequest: Equatable, Sendable {
    /// §12.1：关闭「显示预览」或锁屏时显示的正文占位。macOS 的 UserNotifications 没有设置占位文字的接口
    /// （`hiddenPreviewsBodyPlaceholder` 只在 iOS 上有），系统按自己的「显示预览」设置隐藏标题和正文；
/// 这里保留文案，供测试和将来的平台能力核对（见 AM 申请）。
    static let hiddenPreviewsBodyPlaceholder = "回环有新事项"
    /// 通知类别。App 只注册这一个类别，且不勾「预览隐藏时仍显示标题/副标题」（§12.1 锁屏不泄露内容）。
    static let categoryIdentifier = "dev.loopback.notify"
    /// `userInfo` 里的事项编号与类别键，点击通知时据此打开事项。
    static let itemIDKey = "item_id"
    static let categoryKey = "category"

    /// 等于 `Notify.id`。同一编号再投递会替换通知中心里那一条，而不是堆两条。
    let identifier: String
    let title: String
    let body: String
    let itemID: ItemID?
    let category: String

    init(_ notify: Notify) {
        identifier = notify.id
        title = notify.title
        body = notify.body
        itemID = notify.itemID
        category = notify.category
    }

    init(identifier: String, title: String, body: String, itemID: ItemID?, category: String) {
        self.identifier = identifier
        self.title = title
        self.body = body
        self.itemID = itemID
        self.category = category
    }

    /// 通知中心里按事项分组（同一事项的验收、再次提醒叠在一起）；没有事项的汇总归一组。
    var threadIdentifier: String { itemID.map { "item:\($0)" } ?? "summary" }
}

/// 用户对一条通知的回应。
struct NotificationResponse: Equatable, Sendable {
    enum Action: Equatable, Sendable {
        /// 点了通知正文。
        case open
        /// 在通知中心里把它划掉。
        case dismiss
        /// 系统通知设置里的「回环内设置」按钮（`providesAppNotificationSettings`）。
        case appSettings
        /// 其他自定义动作。
        case other(String)
    }

    let identifier: String
    let action: Action
    let itemID: ItemID?
    let category: String?

    /// 点击要打开的目标：有 `item_id` 就是该事项；没有（多条汇总）时不导航。
    var clickTarget: NotificationClickTarget {
        guard action == .open else { return action == .appSettings ? .settings : .none }
        return itemID.map(NotificationClickTarget.item) ?? .none
    }
}

/// 通知点击后要打开的地方。
enum NotificationClickTarget: Equatable, Sendable {
    case item(ItemID)
    /// App 自己的「通知」设置分区。
    case settings
    /// 不导航（划掉、没有事项的汇总）。
    case none
}

/// 系统通知中心的边界（§12.1、§12.4）。生产实现是 `UNUserNotificationCenter.current()`，
/// 测试用替身：不弹真实通知，也不改系统设置。
protocol NotificationCenterClient: AnyObject, Sendable {
    /// 首次启动时请求权限（§12.1）。
    func requestAuthorization() async throws -> Bool
    func authorizationStatus() async -> NotificationAuthorization
    /// 显示一条通知；与通知中心里已有通知同编号时替换它。
    func add(_ request: NotificationRequest) async throws
    /// 上次会话留在通知中心里、仍在显示的通知编号。
    func deliveredIdentifiers() async -> [String]
    /// 用户点击、划掉通知时的回调；生产实现在设置 delegate 后转发过来。
    @MainActor var onResponse: @MainActor @Sendable (NotificationResponse) -> Void { get set }
}

/// `UNUserNotificationCenter` 的生产实现。只在 App 正式运行（有 bundle 标识）时创建；
/// 请求权限、显示通知都会走真实系统，测试一律不要构造它。
@MainActor
final class LiveNotificationCenterClient: NSObject, NotificationCenterClient, UNUserNotificationCenterDelegate {
    private let center: UNUserNotificationCenter
    var onResponse: @MainActor @Sendable (NotificationResponse) -> Void = { _ in }

    /// 不是 App bundle（例如 `swift run`）时系统不允许通知，返回 nil，由调用方换用不可用的替身。
    /// delegate 要赶在 applicationDidFinishLaunching 返回之前设好（UN 的要求），所以在这里就设。
    static func makeAvailable() -> LiveNotificationCenterClient? {
        guard Bundle.main.bundleIdentifier != nil else { return nil }
        return LiveNotificationCenterClient(center: UNUserNotificationCenter.current())
    }

    private init(center: UNUserNotificationCenter) {
        self.center = center
        super.init()
        center.delegate = self
        center.setNotificationCategories([Self.category])
    }

    func requestAuthorization() async throws -> Bool {
        try await center.requestAuthorization(options: [.alert, .sound, .providesAppNotificationSettings])
    }

    func authorizationStatus() async -> NotificationAuthorization {
        NotificationAuthorization(status: await center.notificationSettings().authorizationStatus)
    }

    func add(_ request: NotificationRequest) async throws {
        try await center.add(Self.makeRequest(request))
    }

    func deliveredIdentifiers() async -> [String] {
        await center.deliveredNotifications().map(\.request.identifier)
    }

    /// 唯一的类别：没有动作，也不勾「预览隐藏时仍显示标题/副标题」。系统按「显示预览」设置决定显示什么。
    static let category = UNNotificationCategory(identifier: NotificationRequest.categoryIdentifier, actions: [],
                                                 intentIdentifiers: [], options: [])

    /// `Notify` → `UNNotificationRequest`：标题、正文、按事项分组，立即触发。
    static func makeRequest(_ request: NotificationRequest) -> UNNotificationRequest {
        let content = UNMutableNotificationContent()
        content.title = request.title
        content.body = request.body
        content.threadIdentifier = request.threadIdentifier
        content.categoryIdentifier = NotificationRequest.categoryIdentifier
        content.sound = .default
        var info: [String: String] = [:]
        if let itemID = request.itemID { info[NotificationRequest.itemIDKey] = itemID }
        info[NotificationRequest.categoryKey] = request.category
        content.userInfo = info
        return UNNotificationRequest(identifier: request.identifier, content: content, trigger: nil)
    }

    // MARK: - UNUserNotificationCenterDelegate（UN 在任意线程回调，转回主线程）

    /// App 在前台（Popover 是关键窗口）时也照常显示横幅并进通知中心；不实现的话系统会直接不显示。
    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                            withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void) {
        completionHandler([.banner, .list, .sound])
    }

    /// 用户点击或划掉通知。转发给 `NotificationDelivery.handle` 决定打开什么。
    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
                                            withCompletionHandler completionHandler: @escaping () -> Void) {
        let translated = Self.translate(response)
        Task { @MainActor [self] in onResponse(translated) }
        completionHandler()
    }

    /// 系统通知设置里的「回环内设置」按钮。
    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, openSettingsFor notification: UNNotification?) {
        let translated = NotificationResponse(identifier: notification?.request.identifier ?? "", action: .appSettings,
                                              itemID: nil, category: nil)
        Task { @MainActor [self] in onResponse(translated) }
    }

    nonisolated static func translate(_ response: UNNotificationResponse) -> NotificationResponse {
        let action: NotificationResponse.Action
        switch response.actionIdentifier {
        case UNNotificationDefaultActionIdentifier: action = .open
        case UNNotificationDismissActionIdentifier: action = .dismiss
        default: action = .other(response.actionIdentifier)
        }
        let info = response.notification.request.content.userInfo
        return NotificationResponse(
            identifier: response.notification.request.identifier,
            action: action,
            itemID: info[NotificationRequest.itemIDKey] as? String,
            category: info[NotificationRequest.categoryKey] as? String
        )
    }
}

/// 没有 bundle 标识时用的替身：永远「未决定」，什么也不显示，也不 ack（留给正式安装的 App）。
@MainActor
final class NotificationUnavailableCenter: NotificationCenterClient {
    var onResponse: @MainActor @Sendable (NotificationResponse) -> Void = { _ in }

    func requestAuthorization() async throws -> Bool { false }
    func authorizationStatus() async -> NotificationAuthorization { .notDetermined }
    func add(_ request: NotificationRequest) async throws {
        throw CocoaError(.featureUnsupported)
    }
    func deliveredIdentifiers() async -> [String] { [] }
}
