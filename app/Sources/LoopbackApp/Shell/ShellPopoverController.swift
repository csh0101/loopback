import AppKit
import SwiftUI

/// Popover 的承载（§11.2、AM-023、AM-034、AM-035）：用 `NSHostingController` 放 `PopoverRootView(env:)`，
/// 负责尺寸、始终深色、点击外部收起，以及「固定」时不收起。
///
/// `NSPopover.behavior` 固定为 `.applicationDefined`：NSPopover 自己不再处理 Esc、外部点击或 App 失活，
/// 这三种情况都由这里决定（AM-035）。原因：`.transient` 会把到达 Popover 窗口的 Esc 当成关闭请求
/// （经 `popoverShouldClose` 放行），而监听一旦没装上（关闭动画未结束就重新打开时，迟到的 `popoverDidClose`
/// 会把监听拆掉），Esc 就会落到窗口上。Popover 窗口里的 Esc 只经一条路径处理：这里的事件监听调用
/// `AppEnvironment.popoverEscape`（P18 按导航状态逐层返回，只在根列表且未固定时经 `closePopover` 收起）。
@MainActor
final class ShellPopoverController: NSObject, NSPopoverDelegate {
    /// §11.2：宽 372pt。
    static let width: CGFloat = 372
    /// §11.2：高 `min(424pt, 屏幕可用高度 − 48pt)`。
    static let maximumHeight: CGFloat = 424
    static let screenInset: CGFloat = 48

    /// Esc 的 `keyCode`。
    static let escapeKeyCode: UInt16 = 53

    private let env: AppEnvironment
    private let popover = NSPopover()
    private let hosting: NSHostingController<AnyView>
    /// Popover 显示期间安装的本地监听：Popover 窗口里的 Esc，以及本 App 其他窗口里的鼠标按下（外部点击）。
    private var eventMonitor: Any?
    /// 其他 App 里的鼠标按下（外部点击）；全局监听只观察，不吞事件。
    private var globalMonitor: Any?
    /// App 失活时收起（与 `.transient` 一致）。
    private var resignObserver: NSObjectProtocol?
    /// `close()` 已调用、`popoverDidClose` 还没到的期间；此时再 `show` 会被 AppKit 排到关闭完成之后。
    private var isClosing = false
    /// 关闭动画期间又请求了 `show`：接着到来的 `popoverDidClose` 属于上一次关闭，不能拆掉监听。
    private var reopenRequested = false

    init(env: AppEnvironment) {
        self.env = env
        let surface = PopoverRootView(env: env)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background {
                LinearGradient(colors: [.blue.opacity(0.05), .orange.opacity(0.03), .red.opacity(0.04)],
                               startPoint: .topLeading, endPoint: .bottomTrailing)
                    .background(.ultraThinMaterial)
            }
            .clipShape(RoundedRectangle(cornerRadius: 22, style: .continuous))
            .preferredColorScheme(.dark)
        hosting = NSHostingController(rootView: AnyView(surface))
        super.init()
        popover.delegate = self
        hosting.sizingOptions = []
        hosting.view.appearance = NSAppearance(named: .darkAqua)
        hosting.view.setAccessibilityLabel("回环")
        popover.contentViewController = hosting
        // §11.2：始终是深色（与设置窗口共用深色 token）。
        popover.appearance = NSAppearance(named: .darkAqua)
        // AM-035：NSPopover 不自行关闭；Esc、外部点击、App 失活都在这里处理。
        popover.behavior = .applicationDefined
        popover.animates = true
        popover.contentSize = Self.size(availableHeight: NSScreen.main?.visibleFrame.height)
    }

    var isShown: Bool { popover.isShown }

    /// 承载 `PopoverRootView` 的视图；测试把它放进离屏窗口来构造 Esc 事件。
    var hostingView: NSView { hosting.view }

    /// 测试用：监听是否随 Popover 显示安装着。
    var isMonitoringEvents: Bool { eventMonitor != nil }

    /// 测试用：AM-035 固定为 `.applicationDefined`，NSPopover 不自行关闭。
    var behavior: NSPopover.Behavior { popover.behavior }

    /// §11.1：点击图标打开或收起 Popover。
    func toggle(from anchor: NSView) {
        // 关闭动画期间 isShown 仍为 true；这次点击是在请求重新打开，不是再关闭一次（AM-036）。
        if popover.isShown && !isClosing {
            close()
        } else {
            show(from: anchor)
        }
    }

    func show(from anchor: NSView) {
        guard let window = anchor.window else { return }
        popover.contentSize = Self.size(availableHeight: window.screen?.visibleFrame.height)
        popover.animates = !NSWorkspace.shared.accessibilityDisplayShouldReduceMotion
        if isClosing { reopenRequested = true }
        popover.show(relativeTo: anchor.bounds, of: anchor, preferredEdge: .minY)
        env.isPopoverOpen = popover.isShown
        // 显示后立刻装监听：打开动画期间按 Esc 也要能逐层返回。
        installMonitors()
        popover.contentViewController?.view.window?.makeKey()
    }

    /// Esc 监听的处理（§11.7、AM-034）：只接 Popover 窗口里的 Esc，交给 `popoverEscape`（P18 按导航状态逐层返回，
    /// 只在根列表且未固定时经 `closePopover` 收起）。它消费了就返回 nil 吞掉事件，其余原样放行。
    /// 这是 Esc 唯一的入口（AM-035）：`PopoverRootView` 不再挂 `onExitCommand`，SwiftUI 的响应链不会再处理第二次。
    func handleKeyDown(_ event: NSEvent) -> NSEvent? {
        guard event.keyCode == Self.escapeKeyCode, event.window === hosting.view.window else { return event }
        return env.popoverEscape() ? nil : event
    }

    /// 本地监听的处理：Esc 见 `handleKeyDown`；鼠标按下落在 Popover 窗口之外就是「点击外部」（§11.2）。
    /// 事件一律照常派发：与 `.transient` 一样，收起的同时被点的控件仍会收到这次点击。
    func handleEvent(_ event: NSEvent) -> NSEvent? {
        switch event.type {
        case .keyDown:
            return handleKeyDown(event)
        case .leftMouseDown, .rightMouseDown, .otherMouseDown:
            if let window = event.window, window !== hosting.view.window { dismissOnOutsideInteraction() }
            return event
        default:
            return event
        }
    }

    /// §11.2：点击外部（本 App 的其他窗口、其他 App）或 App 失活时收起；「固定」开启时不收起。
    func dismissOnOutsideInteraction() {
        guard !env.isPopoverPinned else { return }
        close()
    }

    func close() {
        guard popover.isShown else { return }
        isClosing = true
        popover.close()
        env.isPopoverOpen = false
    }

    /// 保留给外壳的 §11.2 接线。AM-035 起 `NSPopover.behavior` 固定为 `.applicationDefined`，
    /// 「固定」只在 `dismissOnOutsideInteraction` 收起时读取，这里没有需要切换的东西。
    func applyPinned(_ pinned: Bool) {}

    private func installMonitors() {
        guard eventMonitor == nil else { return }
        eventMonitor = NSEvent.addLocalMonitorForEvents(matching: [.keyDown, .leftMouseDown, .rightMouseDown, .otherMouseDown]) { [weak self] event in
            self?.handleEvent(event) ?? event
        }
        globalMonitor = NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown]) { [weak self] _ in
            Task { @MainActor in self?.dismissOnOutsideInteraction() }
        }
        resignObserver = NotificationCenter.default.addObserver(forName: NSApplication.didResignActiveNotification,
                                                                object: nil, queue: .main) { [weak self] _ in
            Task { @MainActor in self?.dismissOnOutsideInteraction() }
        }
    }

    private func removeMonitors() {
        if let eventMonitor { NSEvent.removeMonitor(eventMonitor); self.eventMonitor = nil }
        if let globalMonitor { NSEvent.removeMonitor(globalMonitor); self.globalMonitor = nil }
        if let resignObserver { NotificationCenter.default.removeObserver(resignObserver); self.resignObserver = nil }
    }

    func popoverDidShow(_ notification: Notification) {
        env.isPopoverOpen = true
        installMonitors()
    }

    func popoverDidClose(_ notification: Notification) {
        isClosing = false
        // 关闭动画未结束又 show 过：AppKit 先完成这次关闭（isShown 短暂为 false），紧接着执行那次 show。
        // 这条通知属于上一次关闭，监听与 isPopoverOpen 都要留给马上回来的显示。
        if reopenRequested {
            reopenRequested = false
            // AppKit 紧接着执行那次 show；若它没有成功（例如锚点已不在窗口里），下一轮 run loop 收尾。
            Task { @MainActor [weak self] in self?.settleIfHidden() }
            return
        }
        env.isPopoverOpen = false
        removeMonitors()
    }

    private func settleIfHidden() {
        guard !popover.isShown else { return }
        env.isPopoverOpen = false
        removeMonitors()
    }

    /// §11.2 的尺寸规则。
    static func size(availableHeight: CGFloat?) -> NSSize {
        let height: CGFloat
        if let availableHeight {
            height = min(maximumHeight, availableHeight - screenInset)
        } else {
            height = maximumHeight
        }
        return NSSize(width: width, height: max(1, height))
    }
}
