import Foundation
import Testing
import LoopbackClient
@testable import LoopbackApp

/// 系统通知中心替身：记录请求权限和显示的请求，可注入失败。不碰真实系统。
@MainActor
private final class NotificationCenterStub: NotificationCenterClient {
    var authorization: NotificationAuthorization
    var requestResult: Result<Bool, any Error> = .success(true)
    private(set) var requestCount = 0
    var addError: any Error = LoopbackClientError.notConnected
    var addFailuresRemaining = 0
    private(set) var added: [NotificationRequest] = []
    var delivered: [String] = []
    var onResponse: @MainActor @Sendable (NotificationResponse) -> Void = { _ in }

    init(_ authorization: NotificationAuthorization = .allowed) {
        self.authorization = authorization
    }

    func requestAuthorization() async throws -> Bool {
        requestCount += 1
        let granted = try requestResult.get()
        authorization = granted ? .allowed : .denied
        return granted
    }

    func authorizationStatus() async -> NotificationAuthorization { authorization }

    func add(_ request: NotificationRequest) async throws {
        if addFailuresRemaining > 0 {
            addFailuresRemaining -= 1
            throw addError
        }
        added.append(request)
    }

    func deliveredIdentifiers() async -> [String] { delivered }
}

/// `notify.ack` 替身：记录每次 ack 的编号，可注入失败。
@MainActor
private final class AckRecorder {
    private(set) var calls: [[String]] = []
    var failuresRemaining = 0

    func acknowledge(_ ids: [String]) async throws {
        calls.append(ids)
        if failuresRemaining > 0 {
            failuresRemaining -= 1
            throw LoopbackClientError.notConnected
        }
    }
}

@MainActor
private final class OpeningRecorder {
    private(set) var opened: [NotificationClickTarget] = []
    func open(_ target: NotificationClickTarget) { opened.append(target) }
}

private func notify(_ id: String, item: String? = "task_1", category: String = "review") -> Notify {
    Notify(id: id, category: category, itemID: item, title: "Cindy 已提交成果，等待你验收", body: "整理周报 \(id)")
}

/// 让主线程上排队的 Task 跑完（观察回调 → enqueue → flush 都在 Task 里）。
@MainActor
private func waitUntil(_ condition: @MainActor () -> Bool, iterations: Int = 200) async {
    for _ in 0..<iterations {
        if condition() { return }
        await Task.yield()
        try? await Task.sleep(for: .milliseconds(2))
    }
}

@Suite("Notification 投递、ack 与点击")
@MainActor
struct NotificationDeliveryTests {
    private func make(center: NotificationCenterStub = NotificationCenterStub(),
                      status: NotificationPermissionStatus = NotificationPermissionStatus(),
                      retry: [Duration] = [.seconds(60)]) -> (NotificationDelivery, AckRecorder, OpeningRecorder) {
        let ack = AckRecorder()
        let opening = OpeningRecorder()
        let delivery = NotificationDelivery(center: center, acknowledge: { try await ack.acknowledge($0) },
                                            open: { opening.open($0) }, status: status, retryDelays: retry)
        return (delivery, ack, opening)
    }

    @Test("显示后 ack：三条一次显示、一次 ack，队列清空")
    func deliverThenAck() async {
        let center = NotificationCenterStub()
        let (delivery, ack, _) = make(center: center)
        delivery.enqueue([notify("ntf_a"), notify("ntf_b"), notify("ntf_c")])
        await delivery.settle()
        #expect(center.added.map(\.identifier) == ["ntf_a", "ntf_b", "ntf_c"])
        #expect(ack.calls == [["ntf_a", "ntf_b", "ntf_c"]])
        #expect(delivery.entries.isEmpty)
        #expect(delivery.ackedHistory == ["ntf_a", "ntf_b", "ntf_c"])
        #expect(delivery.deliveryFailures == 0 && delivery.ackFailures == 0)
    }

    @Test("§12.4 重推去重：在队列里或已显示的不重复；ack 过的只补 ack")
    func dedupe() async {
        let center = NotificationCenterStub()
        let (delivery, ack, _) = make(center: center)
        delivery.enqueue([notify("ntf_a"), notify("ntf_a"), notify("ntf_b")])
        await delivery.settle()
        #expect(center.added.map(\.identifier) == ["ntf_a", "ntf_b"])
        #expect(ack.calls == [["ntf_a", "ntf_b"]])
        delivery.enqueue([notify("ntf_a")])
        await delivery.settle()
        #expect(center.added.count == 2)
        #expect(ack.calls.last == ["ntf_a"])
        #expect(delivery.entries.isEmpty)
    }

    @Test("权限未决定时扣住，决定后再投递")
    func holdsWhileUndetermined() async {
        let center = NotificationCenterStub(.notDetermined)
        let (delivery, ack, _) = make(center: center)
        delivery.enqueue([notify("ntf_a")])
        await delivery.settle()
        #expect(center.added.isEmpty)
        #expect(ack.calls.isEmpty)
        #expect(delivery.queuedCount == 1)
        center.authorization = .allowed
        await delivery.applicationDidBecomeActive()
        #expect(center.added.map(\.identifier) == ["ntf_a"])
        #expect(ack.calls == [["ntf_a"]])
    }

    @Test("§12.1 被拒绝：不显示，但 ack 掉免得每次重连重推；设置页读到「已关闭」")
    func deniedSuppresses() async {
        let center = NotificationCenterStub(.denied)
        let status = NotificationPermissionStatus()
        let (delivery, ack, _) = make(center: center, status: status)
        delivery.enqueue([notify("ntf_a")])
        await delivery.settle()
        #expect(center.added.isEmpty)
        #expect(ack.calls == [["ntf_a"]])
        #expect(delivery.entries.isEmpty)
        await delivery.refreshAuthorization()
        #expect(status.isDenied)
    }

    @Test("add 失败不丢：留在队列里等重试，期间不 ack；重试成功后再 ack")
    func addFailureRetries() async {
        let center = NotificationCenterStub()
        center.addFailuresRemaining = 1
        let (delivery, ack, _) = make(center: center)
        delivery.enqueue([notify("ntf_a")])
        await delivery.settle()
        #expect(center.added.isEmpty)
        #expect(ack.calls.isEmpty)
        #expect(delivery.queuedCount == 1)
        #expect(delivery.deliveryFailures == 1)
        #expect(delivery.isWaitingToRetry)
        await delivery.applicationDidBecomeActive()
        #expect(center.added.map(\.identifier) == ["ntf_a"])
        #expect(ack.calls == [["ntf_a"]])
        #expect(!delivery.isWaitingToRetry)
    }

    @Test("ack 失败不丢：保留到下次，与新显示的合并成一次 ack，编号不重复")
    func ackFailureMerges() async {
        let center = NotificationCenterStub()
        let (delivery, ack, _) = make(center: center)
        ack.failuresRemaining = 1
        delivery.enqueue([notify("ntf_a")])
        await delivery.settle()
        #expect(center.added.map(\.identifier) == ["ntf_a"])
        #expect(ack.calls.count == 1)
        #expect(delivery.awaitingAckCount == 1)
        #expect(delivery.ackFailures == 1)
        delivery.enqueue([notify("ntf_b")])
        await delivery.settle()
        #expect(center.added.map(\.identifier) == ["ntf_a", "ntf_b"])
        #expect(ack.calls.count == 2)
        #expect(ack.calls.last == ["ntf_a", "ntf_b"])
        #expect(delivery.entries.isEmpty)
        // 服务端此时再推一次 ntf_a：本会话已 ack，只补 ack，不再显示。
        delivery.enqueue([notify("ntf_a")])
        await delivery.settle()
        #expect(center.added.count == 2)
        #expect(ack.calls.last == ["ntf_a"])
    }

    @Test("notify.ack 一批最多 1000 个编号")
    func ackChunking() async {
        let center = NotificationCenterStub()
        let (delivery, ack, _) = make(center: center)
        delivery.enqueue((0..<2500).map { notify("ntf_\($0)") })
        await delivery.settle()
        #expect(center.added.count == 2500)
        #expect(ack.calls.map(\.count) == [1000, 1000, 500])
    }

    @Test("点击通知打开事项；划掉不导航；没有事项的汇总打开列表；内设置按钮打开「通知」分区")
    func clickRouting() {
        let (delivery, _, opening) = make()
        delivery.handle(NotificationResponse(identifier: "ntf_a", action: .open, itemID: "task_7", category: "review"))
        delivery.handle(NotificationResponse(identifier: "ntf_a", action: .dismiss, itemID: "task_7", category: "review"))
        delivery.handle(NotificationResponse(identifier: "ntf_s", action: .open, itemID: nil, category: "summary"))
        delivery.handle(NotificationResponse(identifier: "", action: .appSettings, itemID: nil, category: nil))
        delivery.handle(NotificationResponse(identifier: "ntf_a", action: .other("reply"), itemID: "task_7", category: "input"))
        #expect(opening.opened == [.item("task_7"), .list, .settings])
        #expect(NotificationResponse(identifier: "x", action: .appSettings, itemID: "task_1", category: nil).clickTarget == .settings)
        #expect(NotificationResponse(identifier: "x", action: .dismiss, itemID: "task_1", category: nil).clickTarget == .none)
    }

    @Test("首次启动请求一次权限，之后按系统状态；拒绝时设置页能读到")
    func requestsAuthorizationOnce() async {
        let center = NotificationCenterStub(.notDetermined)
        let status = NotificationPermissionStatus()
        let (delivery, _, _) = make(center: center, status: status)
        delivery.start(requestAuthorization: true)
        await delivery.settle()
        #expect(center.requestCount == 1)
        #expect(delivery.didRequestAuthorization)
        #expect(delivery.authorizationGranted == true)
        #expect(status.authorization == .allowed)
        delivery.start(requestAuthorization: true)
        await delivery.settle()
        #expect(center.requestCount == 1)

        let deniedCenter = NotificationCenterStub(.notDetermined)
        deniedCenter.requestResult = .success(false)
        let deniedStatus = NotificationPermissionStatus()
        let (denied, _, _) = make(center: deniedCenter, status: deniedStatus)
        denied.start(requestAuthorization: true)
        await denied.settle()
        #expect(deniedStatus.authorization == .denied)
        #expect(deniedStatus.isDenied)
    }

    @Test("请求权限时系统直接报错（没登记 LaunchServices 的 App）：不算拒绝，不显示也不 ack，扣着等下次启动再请求")
    func requestFailureHolds() async {
        let center = NotificationCenterStub(.notDetermined)
        center.requestResult = .failure(CocoaError(.featureUnsupported))
        let status = NotificationPermissionStatus()
        let (delivery, ack, _) = make(center: center, status: status)
        delivery.enqueue([notify("ntf_a")])
        delivery.start(requestAuthorization: true)
        await delivery.settle()
        #expect(delivery.requestError != nil)
        // 系统状态仍是「未决定」：没有「系统通知已关闭」，更不能把没显示过的通知 ack 掉。
        #expect(status.authorization == .notDetermined)
        #expect(!status.isDenied)
        #expect(status.requestFailed)
        #expect(center.added.isEmpty)
        #expect(ack.calls.isEmpty)
        #expect(delivery.queuedCount == 1)
        // 同一次会话里权限被决定后（例如用户在系统设置里打开），照常显示并 ack。
        center.authorization = .allowed
        await delivery.applicationDidBecomeActive()
        #expect(center.added.map(\.identifier) == ["ntf_a"])
        #expect(ack.calls == [["ntf_a"]])
    }

    @Test("没有 bundle 时不请求权限，队列一直扣着（留给正式安装的 App）")
    func noBundleHolds() async {
        let center = NotificationCenterStub(.notDetermined)
        let status = NotificationPermissionStatus()
        let (delivery, ack, _) = make(center: center, status: status)
        delivery.enqueue([notify("ntf_a")])
        delivery.start(requestAuthorization: false)
        await delivery.settle()
        #expect(center.requestCount == 0)
        #expect(!delivery.didRequestAuthorization)
        #expect(status.authorization == .notDetermined)
        #expect(delivery.queuedCount == 1)
        #expect(ack.calls.isEmpty)
    }

    @Test("上次会话留在通知中心里的通知当作已显示：启动即 ack，重推时不再弹")
    func preExistingDelivered() async {
        let center = NotificationCenterStub()
        center.delivered = ["ntf_old", "ntf_gone"]
        let (delivery, ack, _) = make(center: center)
        delivery.start(requestAuthorization: false)
        await delivery.settle()
        #expect(ack.calls.first == ["ntf_old", "ntf_gone"])
        delivery.enqueue([notify("ntf_old")])
        await delivery.settle()
        #expect(center.added.isEmpty)
        #expect(ack.calls.last == ["ntf_old"])
    }

    @Test("通知内容：标题、正文、事项编号进 userInfo，按事项分组；类别不泄露预览")
    func requestContent() {
        let request = NotificationRequest(notify("ntf_a"))
        #expect(request.identifier == "ntf_a")
        #expect(request.title == "Cindy 已提交成果，等待你验收")
        #expect(request.body == "整理周报 ntf_a")
        #expect(request.itemID == "task_1")
        #expect(request.category == "review")
        #expect(request.threadIdentifier == "item:task_1")
        #expect(NotificationRequest(notify("ntf_s", item: nil, category: "summary")).threadIdentifier == "summary")

        let live = LiveNotificationCenterClient.makeRequest(request)
        #expect(live.identifier == "ntf_a")
        #expect(live.content.title == request.title)
        #expect(live.content.body == request.body)
        #expect(live.content.threadIdentifier == "item:task_1")
        #expect(live.content.categoryIdentifier == NotificationRequest.categoryIdentifier)
        #expect(live.content.userInfo[NotificationRequest.itemIDKey] as? String == "task_1")
        #expect(live.content.userInfo[NotificationRequest.categoryKey] as? String == "review")
        #expect(live.trigger == nil)
        // §12.1 锁屏不泄露内容：macOS 没有 hiddenPreviewsBodyPlaceholder，App 不能勾「预览隐藏时仍显示标题/副标题」。
        #expect(!LiveNotificationCenterClient.category.options.contains(.hiddenPreviewsShowTitle))
        #expect(!LiveNotificationCenterClient.category.options.contains(.hiddenPreviewsShowSubtitle))
        #expect(LiveNotificationCenterClient.category.actions.isEmpty)
    }

    @Test("观察 model.notifications：新序号的 notify 投递，快照内的旧事件不投递")
    func observesModel() async throws {
        let center = NotificationCenterStub()
        let (delivery, ack, _) = make(center: center)
        let model = LoopbackModel()
        model.replace(with: LoopbackSnapshot(rev: 1, counts: .init(need: 0, pending: 0, running: 0, later: 0), items: [:],
                                             clients: [:], sources: [:], routes: [], settings: [:], service: nil, log: []))
        delivery.observe(model)
        #expect(model.apply(event: .notify(NotifyData(notify: notify("ntf_old"))), seq: 1) == .alreadyInSnapshot)
        #expect(model.apply(event: .notify(NotifyData(notify: notify("ntf_new"))), seq: 2) == .applied)
        await waitUntil { delivery.ackedHistory.contains("ntf_new") }
        #expect(center.added.map(\.identifier) == ["ntf_new"])
        #expect(ack.calls == [["ntf_new"]])
        #expect(model.notifications.isEmpty)
        model.apply(event: .notify(NotifyData(notify: notify("ntf_more"))), seq: 3)
        await waitUntil { delivery.ackedHistory.contains("ntf_more") }
        #expect(center.added.map(\.identifier) == ["ntf_new", "ntf_more"])
    }

    @Test("点击路由：有事项先打开 Popover 再走 toastAction(.view)；汇总打开 Popover 列表；设置分区走 openSettings")
    func clickRouter() async {
        let model = LoopbackModel()
        let env = AppEnvironment(model: model, client: LoopbackAppClient(
            options: .init(paths: LoopbackPaths(dataDir: "/test/data", socketPath: "/test/socket", uiTokenPath: "/test/token"),
                           clientVersion: "1"), model: model))
        var events: [String] = []
        env.toastAction = { action in
            if case .view(let id) = action { events.append("view:\(id)") }
        }
        var activations = 0
        let previous = NotificationClickRouter.activateApp
        NotificationClickRouter.activateApp = { activations += 1 }
        defer { NotificationClickRouter.activateApp = previous }
        // 与外壳一致：打开 Popover 后 isPopoverOpen 为 true，所以后到的 .list 不会再开一次。
        env.openPopover = { events.append("openPopover"); env.isPopoverOpen = true }
        var opened: [SettingsSection] = []
        env.openSettings = { section, _ in opened.append(section) }
        NotificationClickRouter.open(.item("task_9"), env: env)
        NotificationClickRouter.open(.list, env: env)
        NotificationClickRouter.open(.none, env: env)
        NotificationClickRouter.open(.settings, env: env)
        await waitUntil { events.contains("view:task_9") }
        // 打开 Popover 在 toastAction(.view) 之前：外壳是打开 Popover 时才给 toastAction 赋值的。
        #expect(events == ["openPopover", "view:task_9"])
        #expect(activations == 3)
        #expect(opened == [.notifications])

        // Popover 已开（或设置窗口开着，关闭后会重新打开 Popover）时不再重复打开。
        events.removeAll()
        env.isPopoverOpen = true
        NotificationClickRouter.open(.item("task_1"), env: env)
        NotificationClickRouter.open(.list, env: env)
        await waitUntil { events.count == 1 }
        #expect(events == ["view:task_1"])
        env.isPopoverOpen = false
        env.isSettingsOpen = true
        NotificationClickRouter.open(.item("task_1"), env: env)
        #expect(!events.contains("openPopover"))
    }

    @Test("权限状态对象：设置页读 isDenied、调 openSystemSettings / refresh")
    func permissionStatus() async {
        let status = NotificationPermissionStatus()
        #expect(status.authorization == .notDetermined)
        status.update(.denied, at: Date(timeIntervalSince1970: 10))
        #expect(status.isDenied)
        #expect(status.updatedAt == Date(timeIntervalSince1970: 10))
        var opened: [URL] = []
        NotificationSystemSettings.open(workspace: { opened.append($0) })
        #expect(opened == [NotificationSystemSettings.notificationsPaneURL])
        #expect(NotificationSystemSettings.notificationsPaneURL.scheme == "x-apple.systempreferences")
        var refreshed = false
        status.refresh = { refreshed = true }
        await status.refresh()
        #expect(refreshed)
    }
}
