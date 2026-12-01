import Foundation
import Observation
import LoopbackClient

/// 一条通知在 App 里的进度（§12.4：pushed → 显示 → ack）。
struct NotificationDeliveryEntry: Equatable {
    enum Phase: Equatable {
        /// 还没显示：等权限结果，或上一次 `add` 失败在等重试。
        case queued
        /// 已经显示（或上次会话留在通知中心里，或 ack 过却又被重推），只需要 ack。
        case awaitingAck
        /// 没有权限，显示不了。仍 ack 掉，否则服务端会在每次重连时重推（§12.4）；应用内提示条不受影响（§12.1）。
        case suppressed
    }

    /// `Notify.id`。上次会话留下的通知只有编号，等它被重推时再补内容。
    let id: String
    var notify: Notify?
    var phase: Phase
    var attempts = 0
}

/// 把 `model.notifications` 投递为系统通知，显示后调用 `notify.ack`；点击通知打开事项（§12.1、§12.4、§18.12）。
///
/// 只通过注入的通知中心、ack 和打开闭包碰外界，测试全部用替身，不弹真实通知。
/// 规则：
/// - 同一编号只显示一次：在队列里或已显示的再次到达不重投；本会话 ack 过的再次到达只补一次 ack。
/// - `add` 失败不丢：保留在队列里按退避重试，期间绝不 ack。
/// - ack 失败不丢：保留到下一次重试；期间新显示的通知合并进同一次 ack，不重复编号。
/// - 权限未决定时先扣住；被拒绝时不显示、直接 ack；请求权限时系统报错不算拒绝，仍按「未决定」扣住，
///   等下次启动再请求，服务端重推的就是这些没 ack 的通知。
@MainActor
final class NotificationDelivery {
    /// 服务端一次 `notify.ack` 最多 1000 个编号（docs/IMPLEMENTATION.md §6.5.4）。
    static let ackBatchSize = 1000
    /// 本会话 ack 过的编号记忆上限，用来识别重推。
    static let ackedHistoryLimit = 1000
    /// 第 n 次失败后等 `retryDelays[min(n, count-1)]` 再试。
    static let defaultRetryDelays: [Duration] = [.seconds(1), .seconds(2), .seconds(5), .seconds(15), .seconds(30), .seconds(60)]

    let center: any NotificationCenterClient
    let acknowledge: @MainActor ([String]) async throws -> Void
    let open: @MainActor (NotificationClickTarget) -> Void
    let status: NotificationPermissionStatus
    let retryDelays: [Duration]

    private(set) var entries: [NotificationDeliveryEntry] = []
    private(set) var ackedHistory: [String] = []
    private(set) var isStarted = false
    /// 首次启动请求过权限（§12.1）。
    private(set) var didRequestAuthorization = false
    private(set) var authorizationGranted: Bool?
    private(set) var requestError: (any Error)?
    /// 诊断计数。
    private(set) var deliveryFailures = 0
    private(set) var ackFailures = 0
    private(set) var addedCount = 0
    private(set) var retryCount = 0

    private var flushTask: Task<Void, Never>?
    private var startTask: Task<Void, Never>?
    private var retryTask: Task<Void, Never>?
    private var modelObserver: NotificationModelObserver?
    private var running = false
    private var dirty = false

    init(center: any NotificationCenterClient,
         acknowledge: @escaping @MainActor ([String]) async throws -> Void,
         open: @escaping @MainActor (NotificationClickTarget) -> Void,
         status: NotificationPermissionStatus,
         retryDelays: [Duration] = NotificationDelivery.defaultRetryDelays) {
        self.center = center
        self.acknowledge = acknowledge
        self.open = open
        self.status = status
        self.retryDelays = retryDelays
    }

    /// 测试用：等启动和当前这轮冲队列结束。
    func settle() async {
        while let task = startTask { await task.value; startTask = nil }
        for _ in 0..<50 where flushTask != nil {
            if let task = flushTask { await task.value }
            await Task.yield()
        }
    }

    var queuedCount: Int { entries.filter { $0.phase == .queued }.count }
    var awaitingAckCount: Int { entries.filter { $0.phase != .queued }.count }
    var isWaitingToRetry: Bool { retryTask != nil }

    // MARK: - Lifecycle

    /// 启动：读权限，首次请求权限，把通知中心里上次留下的通知当作「已显示、待 ack」，然后冲一次队列。
    /// `requestAuthorization` 为 false 时只查询不请求（没有 bundle 的开发运行）。
    func start(requestAuthorization: Bool) {
        guard !isStarted else { return }
        isStarted = true
        startTask = Task { [self] in
            await refreshAuthorization()
            if status.authorization == .notDetermined, requestAuthorization {
                didRequestAuthorization = true
                var failed = false
                do {
                    authorizationGranted = try await center.requestAuthorization()
                } catch {
                    failed = true
                    requestError = error
                }
                status.noteRequestFailure(failed)
                await refreshAuthorization()
            }
            if status.authorization == .allowed {
                for id in await center.deliveredIdentifiers() where !entries.contains(where: { $0.id == id }) {
                    entries.append(NotificationDeliveryEntry(id: id, notify: nil, phase: .awaitingAck))
                }
            }
            await runFlush()
        }
    }

    /// App 被激活（用户可能刚在系统设置里改了权限）：重新读权限并冲一次队列。
    func applicationDidBecomeActive() async {
        await refreshAuthorization()
        await runFlush()
    }

    /// 向系统查询权限并写进 `status`。请求权限时系统报错不改写成「已拒绝」：那是系统故障不是用户的决定，
    /// 系统状态仍是「未决定」，队列照旧扣住、不 ack（`status.requestFailed` 留给设置页提示）。
    func refreshAuthorization() async {
        status.update(await center.authorizationStatus())
    }

    // MARK: - Intake

    /// 新到的通知（来自 `model.takeNotifications()`）。
    func enqueue(_ notifications: [Notify]) {
        for notify in notifications {
            if let index = entries.firstIndex(where: { $0.id == notify.id }) {
                // §12.4：60 秒没收到 ack，服务端在下次连上时重推。已经在队列里或已显示的不重复显示；
                // 上次会话留下的编号这时补上内容，之后也只 ack。
                if entries[index].notify == nil { entries[index].notify = notify }
                continue
            }
            if ackedHistory.contains(notify.id) {
                // 本会话 ack 过却又推来，说明那次 ack 没到服务端：不再显示，补一次 ack。
                entries.append(NotificationDeliveryEntry(id: notify.id, notify: notify, phase: .awaitingAck))
                continue
            }
            entries.append(NotificationDeliveryEntry(id: notify.id, notify: notify, phase: .queued))
        }
        scheduleFlush()
    }

    /// 开始观察 `model.notifications`（§18.12）。调用一次。
    func observe(_ model: LoopbackModel) {
        guard modelObserver == nil else { return }
        let observer = NotificationModelObserver(model: model, delivery: self)
        modelObserver = observer
        observer.drain()
    }

    /// 通知被点击、划掉：按 `NotificationResponse.clickTarget` 打开事项或设置分区（§12.1）。
    func handle(_ response: NotificationResponse) {
        switch response.action {
        case .open: open(response.clickTarget)
        case .appSettings: open(.settings)
        case .dismiss, .other: break
        }
    }

    // MARK: - Flush

    /// 立即冲一次队列；正在冲时记一笔，冲完再冲一次。
    func scheduleFlush() {
        guard flushTask == nil else {
            dirty = true
            return
        }
        flushTask = Task { [weak self] in
            guard let self else { return }
            await runFlush()
            flushTask = nil
        }
    }

    private func runFlush() async {
        guard !running else {
            dirty = true
            return
        }
        running = true
        defer { running = false }
        repeat {
            dirty = false
            await flush()
        } while dirty
    }

    private func flush() async {
        // 每次冲队列都重读系统权限：用户在系统设置里改过的话，下一条通知立刻按新状态处理。
        await refreshAuthorization()
        let authorization = status.authorization
        var failed = false
        // 1) 投递。权限未决定时扣住；被拒绝时改为「压掉」，只走 ack。
        if authorization != .notDetermined {
            delivery: for index in entries.indices where entries[index].phase == .queued {
                guard let notify = entries[index].notify else { continue }
                if authorization == .denied {
                    entries[index].phase = .suppressed
                    continue
                }
                do {
                    try await center.add(NotificationRequest(notify))
                    entries[index].phase = .awaitingAck
                    addedCount += 1
                } catch {
                    entries[index].attempts += 1
                    deliveryFailures += 1
                    failed = true
                    // 可能是用户刚在系统设置里关掉了；重读权限，剩下的等重试。
                    await refreshAuthorization()
                    break delivery
                }
            }
        }
        // 2) ack。显示过的、压掉的、上次留下的、重推的，一起确认；每块成功后立刻移除。
        let awaiting = entries.filter { $0.phase != .queued }.map(\.id)
        ack: for chunk in Self.chunks(awaiting, size: Self.ackBatchSize) {
            do {
                try await acknowledge(chunk)
                let done = Set(chunk)
                entries.removeAll { done.contains($0.id) }
                rememberAcked(chunk)
            } catch {
                ackFailures += 1
                failed = true
                break ack
            }
        }
        if failed {
            scheduleRetry()
        } else {
            retryTask?.cancel()
            retryTask = nil
            retryCount = 0
        }
    }

    /// 失败后按退避重试；期间新到的事件仍会立即触发 `scheduleFlush`。
    private func scheduleRetry() {
        let delay = retryDelays.isEmpty ? .seconds(1) : retryDelays[min(retryCount, retryDelays.count - 1)]
        retryCount += 1
        retryTask?.cancel()
        retryTask = Task { [weak self] in
            try? await Task.sleep(for: delay)
            guard !Task.isCancelled, let self else { return }
            self.scheduleFlush()
        }
    }

    private func rememberAcked(_ ids: [String]) {
        ackedHistory.append(contentsOf: ids)
        if ackedHistory.count > Self.ackedHistoryLimit {
            ackedHistory.removeFirst(ackedHistory.count - Self.ackedHistoryLimit)
        }
    }

    private static func chunks(_ ids: [String], size: Int) -> [[String]] {
        guard !ids.isEmpty else { return [] }
        return stride(from: 0, to: ids.count, by: size).map { Array(ids[$0..<min($0 + size, ids.count)]) }
    }
}

/// 观察 `model.notifications`，把新到的 `Notify` 交给投递器（§18.12 "on notify: show + notify.ack"）。
/// 取走（`takeNotifications`）本身也会改动数组，所以先取再重新登记，避免自己触发自己。
@MainActor
private final class NotificationModelObserver {
    private let model: LoopbackModel
    private let delivery: NotificationDelivery

    init(model: LoopbackModel, delivery: NotificationDelivery) {
        self.model = model
        self.delivery = delivery
    }

    func drain() {
        if !model.notifications.isEmpty { delivery.enqueue(model.takeNotifications()) }
        withObservationTracking {
            _ = model.notifications
        } onChange: { [weak self] in
            Task { @MainActor in self?.drain() }
        }
    }
}
