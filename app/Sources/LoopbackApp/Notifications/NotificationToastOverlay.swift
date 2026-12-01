import AppKit
import SwiftUI

/// §11.8 提示条浮层的显示条件（AM-031）：设置窗口打开时由 P19 显示、Popover 打开时由 P18 显示，
/// 两个窗口都没开时才由这里显示在屏幕右上角。
enum NotificationToastOverlayPolicy {
    static func shouldShow(toast: AppToast?, isSettingsOpen: Bool, isPopoverOpen: Bool) -> Bool {
        toast != nil && !isSettingsOpen && !isPopoverOpen
    }
}

/// §11.8 浮层的位置与尺寸：屏幕右上角，宽 320pt（原型 `.toast-desk`），右边与顶部各留 12pt。
enum NotificationToastOverlayLayout {
    static let width: CGFloat = 320
    static let inset: CGFloat = 12
    /// 原型 `rise` 动画从下方 20px 升起；开启「减少动态效果」时不位移、不淡入。
    static let riseDistance: CGFloat = 20
    static let animationMilliseconds: Double = 220

    /// 入场动画的位移（§11.11）。面板本身直接放在最终位置，位移只发生在内容上。
    static func riseOffset(appeared: Bool, reduceMotion: Bool) -> CGFloat {
        appeared || reduceMotion ? 0 : riseDistance
    }

    static func entranceOpacity(appeared: Bool, reduceMotion: Bool) -> Double {
        appeared || reduceMotion ? 1 : 0
    }

    /// §11.10 动效曲线 cubic-bezier(0.28,0,0.22,1)。
    static func entranceAnimation(reduceMotion: Bool) -> Animation? {
        reduceMotion ? nil : .timingCurve(0.28, 0, 0.22, 1, duration: animationMilliseconds / 1000)
    }

    static func origin(panelSize: NSSize, visibleFrame: NSRect) -> NSPoint {
        NSPoint(x: visibleFrame.maxX - inset - panelSize.width, y: visibleFrame.maxY - inset - panelSize.height)
    }
}

/// 承载浮层的面板：不激活 App、不抢键盘焦点、所有桌面空间和全屏辅助里都可见、不能拖动。
/// 面板一出现就在最终位置；入场动效（升起、淡入）由内容的 SwiftUI 动画负责，减少动态效果时关闭。
final class NotificationToastPanel: NSPanel {
    init() {
        super.init(contentRect: .zero, styleMask: [.nonactivatingPanel, .borderless], backing: .buffered, defer: true)
        isOpaque = false
        backgroundColor = .clear
        hasShadow = true
        level = .floating
        collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .ignoresCycle, .transient]
        hidesOnDeactivate = false
        isMovable = false
        isMovableByWindowBackground = false
        becomesKeyOnlyIfNeeded = true
        isReleasedWhenClosed = false
        animationBehavior = .none
        appearance = NSAppearance(named: .darkAqua)
    }

    override var canBecomeMain: Bool { false }
    /// 里面的「撤销」「查看」要能拿到键盘焦点，所以允许成为 key；不激活 App（`.nonactivatingPanel`）。
    override var canBecomeKey: Bool { true }
}

/// 屏幕右上角的提示条浮层。只读 `env.toasts.current`，不另存一份提示条状态；自动消失由 `AppToastCenter`
/// 的计时器负责，浮层跟着 `current` 变化显示和隐藏。动作经 `env.toastAction(action)` 执行（AM-031）。
@MainActor
final class NotificationToastOverlayController {
    private let env: AppEnvironment
    private let panel: NotificationToastPanel
    private let hosting: NSHostingController<AnyView>
    private let visibleFrame: @MainActor () -> NSRect
    private let preferences: AccessibilityPreferences
    private let announce: @MainActor @Sendable (String) -> Void
    /// 「查看」前把 App 带到前面并打开 Popover（AM-032）；生产实现走 `NotificationClickRouter.reveal`，测试注入替身。
    private let reveal: @MainActor (AppEnvironment) -> Void
    private var observing = false

    private(set) var isShown = false
    /// 最近一次出现是否带动效（减少动态效果时为 false）。
    private(set) var lastShowWasAnimated = false
    private(set) var shownCount = 0
    /// 正在显示的提示条编号：同一条不重绘、不重播报。
    private(set) var shownToastID: Int?
    /// 最近一次向 VoiceOver 播报的提示条编号：窗口开合导致同一条提示在 Popover 与浮层之间搬家时不重播。
    private var announcedToastID: Int?

    init(env: AppEnvironment,
         panel: NotificationToastPanel = NotificationToastPanel(),
         visibleFrame: @escaping @MainActor () -> NSRect = { NSScreen.main?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1440, height: 900) },
         preferences: AccessibilityPreferences = .live,
         announce: @escaping @MainActor @Sendable (String) -> Void = AccessibilityAnnouncer.makeLive(),
         reveal: @escaping @MainActor (AppEnvironment) -> Void = NotificationClickRouter.reveal(env:)) {
        self.env = env
        self.panel = panel
        self.visibleFrame = visibleFrame
        self.preferences = preferences
        self.announce = announce
        self.reveal = reveal
        hosting = NSHostingController(rootView: AnyView(EmptyView()))
        hosting.sizingOptions = []
        hosting.view.appearance = NSAppearance(named: .darkAqua)
        panel.contentViewController = hosting
    }

    /// 开始跟随 `env.toasts.current`、`env.isSettingsOpen`、`env.isPopoverOpen`。
    func start() {
        guard !observing else { return }
        observing = true
        update()
        arm()
    }

    func stop() {
        observing = false
        hide()
    }

    /// 面板的实际状态（测试用）。
    var panelIsVisible: Bool { panel.isVisible }
    var panelFrame: NSRect { panel.frame }
    var panelAlpha: CGFloat { panel.alphaValue }

    /// 执行浮层上的动作：撤销或查看都走 P18 提供的 `env.toastAction`。
    /// 浮层只在两个窗口都没开时显示，而 `toastAction(.view)` 只在已经显示的 Popover 里切换页面，
    /// 所以「查看」先经 `reveal`（`NotificationClickRouter.reveal`）打开 Popover，再进入详情；顺序不能反，
    /// 外壳是在打开 Popover 时才创建 P18 的控制器并给 `toastAction` 赋值的。「撤销」是纯命令，不需要窗口。
    func perform(_ action: AppToast.Action) {
        if case .view = action { reveal(env) }
        Task { await env.toastAction(action) }
    }

    /// 按当前状态重新判断显示还是隐藏；观察回调里会调用，测试也可以直接调。
    func update() {
        let toast = env.toasts.current
        guard NotificationToastOverlayPolicy.shouldShow(toast: toast, isSettingsOpen: env.isSettingsOpen,
                                                        isPopoverOpen: env.isPopoverOpen), let toast else {
            hide()
            return
        }
        if isShown, shownToastID == toast.id { return }
        show(toast)
    }

    private func arm() {
        withObservationTracking {
            _ = env.toasts.current
            _ = env.isSettingsOpen
            _ = env.isPopoverOpen
        } onChange: { [weak self] in
            Task { @MainActor [weak self] in
                guard let self, self.observing else { return }
                self.update()
                self.arm()
            }
        }
    }

    private func show(_ toast: AppToast) {
        let reduceMotion = preferences.reduceMotion()
        let increaseContrast = preferences.increaseContrast()
        let palette = NotificationToastOverlayStyle.palette(increaseContrast: increaseContrast)
        hosting.rootView = AnyView(
            NotificationToastOverlayView(toast: toast, palette: palette, increaseContrast: increaseContrast,
                                         reduceMotion: reduceMotion, perform: perform)
                .frame(width: NotificationToastOverlayLayout.width)
                .environment(\.popoverPalette, palette)
                .preferredColorScheme(.dark)
        )
        var size = hosting.sizeThatFits(in: NSSize(width: NotificationToastOverlayLayout.width, height: 10_000))
        size.width = NotificationToastOverlayLayout.width
        size.height = max(1, size.height)
        panel.setContentSize(size)
        // 面板始终直接放在最终位置（§11.8 右上角）；新提示替换旧提示时只挪位置（高度可能变了）。
        panel.setFrameOrigin(NotificationToastOverlayLayout.origin(panelSize: size, visibleFrame: visibleFrame()))
        panel.alphaValue = 1
        if !panel.isVisible { panel.orderFrontRegardless() }
        lastShowWasAnimated = !reduceMotion
        shownToastID = toast.id
        isShown = true
        shownCount += 1
        if announcedToastID != toast.id {
            announce(toast.text)
            announcedToastID = toast.id
        }
    }

    private func hide() {
        guard isShown else { return }
        panel.orderOut(nil)
        panel.alphaValue = 1
        isShown = false
    }
}

/// 浮层配色（§11.11「增强对比度」）：背景改为不透明，文字与按钮色用高对比调色板。
enum NotificationToastOverlayStyle {
    static let increasedContrastBackground = Color(hex: 0x1C1C28)

    static func palette(increaseContrast: Bool) -> PopoverPalette {
        increaseContrast ? .increased : .standard
    }

    static func background(palette: PopoverPalette, increaseContrast: Bool) -> Color {
        increaseContrast ? increasedContrastBackground : palette.toastBg
    }
}

/// 浮层内容：与 P18 的 `PopoverToastView` 同一套样式（图标、文案、「撤销」/「查看」）。
/// 按钮复用 P18 的 `PopoverControl`：可聚焦、有焦点环、带 VoiceOver 标签（CR-4）。
struct NotificationToastOverlayView: View {
    /// 动作按钮的文字，也就是它的 VoiceOver 标签；`.none` 没有按钮。
    static func buttonTitle(for action: AppToast.Action) -> String? {
        switch action {
        case .none: nil
        case .undo: "撤销"
        case .view: "查看"
        }
    }

    let toast: AppToast
    let palette: PopoverPalette
    let increaseContrast: Bool
    /// §11.11「减少动态效果」：不升起、不淡入，直接出现。
    let reduceMotion: Bool
    let perform: (AppToast.Action) -> Void
    @PopoverState private var appeared = false
    @FocusState private var focus: PopoverFocus?

    var body: some View {
        HStack(spacing: 8) {
            Image(systemName: "checkmark.circle").font(.system(size: 14)).foregroundStyle(palette.toastLink)
                .accessibilityHidden(true)
            Text(verbatim: toast.text)
                .font(.system(size: PopoverMetrics.textSM))
                .foregroundStyle(.white)
                .lineLimit(3)
                .fixedSize(horizontal: false, vertical: true)
            switch toast.action {
            case .none:
                EmptyView()
            case .undo(let token):
                button(Self.buttonTitle(for: toast.action) ?? "撤销") { perform(.undo(token: token)) }
            case .view(let id):
                button(Self.buttonTitle(for: toast.action) ?? "查看") { perform(.view(id)) }
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 10)
        .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusMD, style: .continuous)
            .fill(NotificationToastOverlayStyle.background(palette: palette, increaseContrast: increaseContrast)))
        .accessibilityElement(children: .contain)
        // 原型 `rise`：从下方 20pt 升起并淡入（§11.10 曲线、220ms）。
        .offset(y: NotificationToastOverlayLayout.riseOffset(appeared: appeared, reduceMotion: reduceMotion))
        .opacity(NotificationToastOverlayLayout.entranceOpacity(appeared: appeared, reduceMotion: reduceMotion))
        .onAppear {
            withAnimation(NotificationToastOverlayLayout.entranceAnimation(reduceMotion: reduceMotion)) { appeared = true }
        }
    }

    private func button(_ title: String, action: @escaping () -> Void) -> some View {
        PopoverControl(focusKey: .control("toast.\(title)"), focus: $focus, accessibilityLabel: title, cornerRadius: 4, action: action) { _ in
            Text(verbatim: title).font(.system(size: PopoverMetrics.textSM, weight: .semibold)).foregroundStyle(palette.toastLink)
                .padding(.horizontal, 4)
        }
    }
}
