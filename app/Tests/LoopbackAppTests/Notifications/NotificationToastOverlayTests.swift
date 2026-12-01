import AppKit
import Foundation
import Testing
import LoopbackClient
@testable import LoopbackApp

@MainActor
private func waitUntil(_ condition: @MainActor () -> Bool, iterations: Int = 200) async {
    for _ in 0..<iterations {
        if condition() { return }
        await Task.yield()
        try? await Task.sleep(for: .milliseconds(2))
    }
}

/// 记录调用的引用盒（数组是值类型，闭包里 append 不会改到测试手里的拷贝）。
@MainActor
private final class Recorder<Value> {
    private(set) var values: [Value] = []
    func append(_ value: Value) { values.append(value) }
}

/// `reveal` 的记录器；默认不激活 App、不打开窗口（真实的 `NotificationClickRouter.reveal` 会 `NSApp.activate`）。
@MainActor
private func makeOverlay(preferences: AccessibilityPreferences = .standard,
                         reveal: @escaping @MainActor (AppEnvironment) -> Void = { _ in })
    -> (AppEnvironment, NotificationToastOverlayController, NSRect, Recorder<String>, Recorder<AppToast.Action>) {
    _ = NSApplication.shared
    let model = LoopbackModel()
    let env = AppEnvironment(model: model, client: LoopbackAppClient(
        options: .init(paths: LoopbackPaths(dataDir: "/test/data", socketPath: "/test/socket", uiTokenPath: "/test/token"),
                       clientVersion: "1"), model: model))
    env.toasts.autoDismiss = false
    let screen = NSRect(x: 0, y: 0, width: 1440, height: 900)
    let announced = Recorder<String>()
    let actions = Recorder<AppToast.Action>()
    env.toastAction = { actions.append($0) }
    let controller = NotificationToastOverlayController(env: env, visibleFrame: { screen }, preferences: preferences,
                                                        announce: { announced.append($0) }, reveal: reveal)
    return (env, controller, screen, announced, actions)
}

@Suite("Notification 屏幕提示条浮层")
@MainActor
struct NotificationToastOverlayTests {
    @Test("§11.8 位置规则：只在两个窗口都没开时显示")
    func policy() {
        #expect(!NotificationToastOverlayPolicy.shouldShow(toast: nil, isSettingsOpen: false, isPopoverOpen: false))
        let toast = AppToast(id: 1, text: "已闭环：x", action: .none)
        #expect(NotificationToastOverlayPolicy.shouldShow(toast: toast, isSettingsOpen: false, isPopoverOpen: false))
        #expect(!NotificationToastOverlayPolicy.shouldShow(toast: toast, isSettingsOpen: true, isPopoverOpen: false))
        #expect(!NotificationToastOverlayPolicy.shouldShow(toast: toast, isSettingsOpen: false, isPopoverOpen: true))
        #expect(!NotificationToastOverlayPolicy.shouldShow(toast: toast, isSettingsOpen: true, isPopoverOpen: true))
    }

    @Test("屏幕右上角：右边与顶部各留 12pt，宽 320")
    func layout() {
        let origin = NotificationToastOverlayLayout.origin(panelSize: NSSize(width: 320, height: 44),
                                                           visibleFrame: NSRect(x: 100, y: 50, width: 1000, height: 800))
        #expect(origin == NSPoint(x: 100 + 1000 - 12 - 320, y: 50 + 800 - 12 - 44))
        #expect(NotificationToastOverlayLayout.width == 320)
        #expect(NotificationToastOverlayLayout.inset == 12)
    }

    @Test("跟随 toasts.current：出现、窗口打开时隐藏、都关了再出现、消失时隐藏；自动消失由 AppToastCenter 负责")
    func followsToasts() async {
        let (env, controller, screen, announced, _) = makeOverlay()
        controller.start()
        #expect(!controller.isShown)
        env.toasts.show("已闭环：整理周报", action: .undo(token: "undo-1"))
        await waitUntil { controller.isShown }
        #expect(controller.panelIsVisible)
        // 默认带动效（内容升起淡入），面板本身直接在最终位置。
        #expect(controller.lastShowWasAnimated)
        let frame = controller.panelFrame
        #expect(frame.width == NotificationToastOverlayLayout.width)
        #expect(frame.origin.x == screen.maxX - NotificationToastOverlayLayout.inset - frame.width)
        #expect(frame.origin.y == screen.maxY - NotificationToastOverlayLayout.inset - frame.height)
        #expect(frame.height > 20)
        #expect(controller.shownCount == 1)
        #expect(announced.values == ["已闭环：整理周报"])

        env.isPopoverOpen = true
        await waitUntil { !controller.isShown }
        #expect(!controller.panelIsVisible)
        env.isPopoverOpen = false
        env.isSettingsOpen = true
        await waitUntil { !controller.isShown }
        env.isSettingsOpen = false
        await waitUntil { controller.isShown }
        #expect(controller.shownCount == 2)

        // 新提示替换旧提示：同一条提示不重播报（窗口开合导致它在 Popover 与浮层之间搬家时也不重播），换了一条才播报。
        env.toasts.show("Cindy 需要你补充信息", action: .view("task_2"))
        await waitUntil { announced.values.count == 2 }
        #expect(controller.isShown)
        #expect(announced.values == ["已闭环：整理周报", "Cindy 需要你补充信息"])
        #expect(controller.shownToastID == env.toasts.current?.id)
        #expect(controller.shownCount == 3)
        env.toasts.dismiss()
        await waitUntil { !controller.isShown }
        #expect(!controller.panelIsVisible)
    }

    @Test("开启「减少动态效果」时不位移、不淡入，直接出现在最终位置")
    func reduceMotion() async {
        let (env, controller, screen, _, _) = makeOverlay(preferences: .reducedMotion)
        controller.start()
        env.toasts.show("已复制领取命令")
        await waitUntil { controller.isShown }
        #expect(!controller.lastShowWasAnimated)
        #expect(controller.panelAlpha == 1)
        let frame = controller.panelFrame
        #expect(frame.origin.y == screen.maxY - NotificationToastOverlayLayout.inset - frame.height)
    }

    @Test("关闭「减少动态效果」时从下方 20pt 淡入升起")
    func animatesByDefault() async {
        let (env, controller, _, _, _) = makeOverlay(preferences: .standard)
        controller.start()
        env.toasts.show("已固定，点击外部不会收起")
        await waitUntil { controller.isShown }
        #expect(controller.lastShowWasAnimated)
        #expect(controller.panelAlpha == 1)
        #expect(controller.panelFrame.origin.y == 900 - 12 - controller.panelFrame.height)
        // 入场动效只在内容上：未出现时下方 20pt、透明；出现后归位；减少动态效果时从一开始就归位。
        #expect(NotificationToastOverlayLayout.riseOffset(appeared: false, reduceMotion: false) == 20)
        #expect(NotificationToastOverlayLayout.entranceOpacity(appeared: false, reduceMotion: false) == 0)
        #expect(NotificationToastOverlayLayout.riseOffset(appeared: true, reduceMotion: false) == 0)
        #expect(NotificationToastOverlayLayout.entranceOpacity(appeared: true, reduceMotion: false) == 1)
        #expect(NotificationToastOverlayLayout.riseOffset(appeared: false, reduceMotion: true) == 0)
        #expect(NotificationToastOverlayLayout.entranceOpacity(appeared: false, reduceMotion: true) == 1)
        #expect(NotificationToastOverlayLayout.entranceAnimation(reduceMotion: true) == nil)
        #expect(NotificationToastOverlayLayout.entranceAnimation(reduceMotion: false) != nil)
    }

    @Test("「撤销」「查看」调用 env.toastAction，不另存提示条状态")
    func actions() async {
        let (env, controller, _, _, actions) = makeOverlay()
        controller.start()
        env.toasts.show("已闭环：整理周报", action: .undo(token: "undo-1"))
        await waitUntil { controller.isShown }
        controller.perform(.undo(token: "undo-1"))
        await waitUntil { actions.values.count == 1 }
        #expect(actions.values == [.undo(token: "undo-1")])
        controller.perform(.view("task_2"))
        await waitUntil { actions.values.count == 2 }
        #expect(actions.values.last == .view("task_2"))
        // 浮层没有自己的计时器：current 还在，就还显示。
        #expect(controller.isShown)
        #expect(env.toasts.current?.action == .undo(token: "undo-1"))
    }

    @Test("浮层上的「查看」：两个窗口都没开时先让外壳打开 Popover，再进入详情；「撤销」不打开窗口")
    func viewRevealsPopover() async {
        var events: [String] = []
        // 生产实现是 NotificationClickRouter.reveal：激活 App、两个窗口都没开时 env.openPopover；
        // 这里用替身按同样顺序记录，外壳打开 Popover 后会把 isPopoverOpen 置为 true。
        let (env, controller, _, _, _) = makeOverlay(reveal: { env in
            events.append("reveal")
            env.openPopover()
        })
        env.toastAction = { action in
            if case .view(let id) = action { events.append("view:\(id)") } else { events.append("undo") }
        }
        env.openPopover = { events.append("openPopover"); env.isPopoverOpen = true }
        controller.start()
        env.toasts.show("Cindy 需要你补充信息", action: .view("task_2"))
        await waitUntil { controller.isShown }
        controller.perform(.view("task_2"))
        await waitUntil { events.contains("view:task_2") }
        // 顺序不能反：外壳是在打开 Popover 时才创建 P18 的控制器并给 toastAction 赋值的；
        // 不打开 Popover 的话，toastAction(.view) 只会在看不见的 Popover 里切换页面。
        #expect(events == ["reveal", "openPopover", "view:task_2"])

        events.removeAll()
        env.toasts.show("已闭环：整理周报", action: .undo(token: "undo-1"))
        await waitUntil { controller.shownToastID == env.toasts.current?.id }
        controller.perform(.undo(token: "undo-1"))
        await waitUntil { events.count == 1 }
        #expect(events == ["undo"])
    }

    @Test("stop 后不再显示；增强对比度用不透明背景和高对比调色板")
    func stopAndContrast() async {
        let (env, controller, _, announced, _) = makeOverlay(preferences: .increasedContrast)
        controller.start()
        env.toasts.show("已移回「需要你」")
        await waitUntil { controller.isShown }
        #expect(announced.values == ["已移回「需要你」"])
        controller.stop()
        #expect(!controller.isShown)
        env.toasts.show("再来一条")
        for _ in 0..<20 { await Task.yield() }
        #expect(!controller.isShown)
        #expect(announced.values.count == 1)
        #expect(NotificationToastOverlayStyle.palette(increaseContrast: true).muted == PopoverPalette.increased.muted)
        #expect(NotificationToastOverlayStyle.background(palette: .standard, increaseContrast: true)
                == NotificationToastOverlayStyle.increasedContrastBackground)
        #expect(NotificationToastOverlayStyle.background(palette: .standard, increaseContrast: false) == PopoverPalette.standard.toastBg)
    }
}
