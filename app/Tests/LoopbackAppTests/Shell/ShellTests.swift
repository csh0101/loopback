import AppKit
import Foundation
import Testing
import LoopbackClient
@testable import LoopbackApp

@Suite("P17 外壳")
struct ShellTests {
    @Test("A-11 未运行、禁用、版本不匹配、降级和恢复动作")
    func banners() {
        let cases: [(ConnectionState, String, String, ShellBannerAction)] = [
            (.notRunning, "本地任务服务未运行", "启动服务", .startService),
            (.serviceDisabled, "回环后台服务被系统设置禁用了", "打开登录项设置", .openLoginItems),
            (.versionMismatch(serverVersion: "9"), "服务版本不匹配，请重启回环服务", "重启服务", .reinstallService),
            (.degraded(reason: nil), "数据文件无法打开", "在访达中显示备份", .revealBackup)
        ]
        for (connection, title, button, action) in cases {
            let banner = ShellBannerPresentation.banner(connection: connection)
            #expect(banner?.title == title)
            #expect(banner?.primary == ShellBannerButton(title: button, action: action))
        }
        #expect(ShellBannerPresentation.banner(connection: .notRunning, startFailure: true)?.secondary?.title == "查看日志")
        #expect(ShellBannerPresentation.banner(connection: .connected) == nil)
        #expect(ShellBannerPresentation.banner(connection: .notRunning, lastError: "无法验证身份，请重启回环")?.title == "无法验证身份，请重启回环")
    }

    @Test("A-11 暂停领取与来源告警打开各自的设置分区")
    func warnings() {
        let then = Date()
        let source = SourceHealth(displayName: "飞书", status: .disconnected, disconnectedSince: then)
        #expect(StatusBarPresentation.warnings(serviceAccepting: nil, sources: [source], now: then.addingTimeInterval(120)).isEmpty)
        let alerts = StatusBarPresentation.warnings(serviceAccepting: false, sources: [source], now: then.addingTimeInterval(121))
        #expect(alerts.map(\.label) == ["本地任务服务已暂停领取", "飞书连接异常"])
        #expect(alerts.map(\.settingsTarget) == [.agents, .connectors])
    }

    @Test("A-02 菜单栏数字、动态效果和无障碍名称")
    func badge() {
        func state(_ n: Int, _ connected: Bool = true, _ reduced: Bool = false) -> StatusItemState {
            StatusItemPresentation.state(needCount: n, isConnected: connected, previousNeedCount: 0, reduceMotion: reduced)
        }
        #expect(state(0).accessibilityLabel == "回环，没有需要你处理的事项")
        #expect(state(2).accessibilityLabel == "回环，2 件事项需要你处理")
        #expect(state(2).badgeText == "2")
        #expect(state(2).bumpsBadge)
        #expect(!state(2, true, true).bumpsBadge)
        #expect(state(2, false).showsWarning)
        #expect(state(2, false).badgeText == nil)
    }

    @Test("P17-01 安装、升级、单实例与禁用检测")
    func installation() {
        func decision(_ daemon: String?, _ cli: String?) -> ServiceInstallDecision {
            ServiceInstallation.decide(bundledVersion: "2", state: .init(hasDaemon: daemon != nil, hasCLI: cli != nil,
                daemonVersion: daemon, cliVersion: cli))
        }
        #expect(decision("2", nil) == .install(.missingBinaries))
        #expect(decision("2", "1") == .install(.versionMismatch(installed: "1")))
        #expect(decision("2", "2") == .upToDate)
        #expect(ServiceInstallation.isDisabled(printDisabledOutput: #""dev.loopback.loopbackd" => disabled"#))
        #expect(!ServiceInstallation.isDisabled(printDisabledOutput: #""dev.loopback.loopbackd" => enabled"#))
        let other = RunningInstance(pid: 2, bundleIdentifier: "app")
        #expect(SingleInstance.otherInstance(currentPID: 1, bundleIdentifier: "app", running: [other]) == other)
        #expect(SingleInstance.otherInstance(currentPID: 2, bundleIdentifier: "app", running: [other]) == nil)
    }
}

private struct DisabledRunner: ShellProcessRunner {
    func run(executable: String, arguments: [String]) -> ShellCommandResult {
        #expect(executable == "/bin/launchctl")
        switch arguments.first {
        case "print": return .init(exitCode: 113)
        case "bootstrap": return .init(exitCode: 5)
        case "print-disabled": return .init(exitCode: 0, standardOutput: #""dev.loopback.loopbackd" => disabled"#)
        default:
            Issue.record("禁用后仍然尝试启动")
            return .init(exitCode: 1)
        }
    }
}

extension ShellTests {
    @Test("P17-02 bootstrap 被拒后检查准确标签，并停止启动操作")
    func disabled() {
        let installer = ServiceInstaller(context: .init(dataDir: "/test/data", homeDirectory: "/test/home",
            userID: 42, bundledVersion: "2"), files: LiveShellFileSystem(), runner: DisabledRunner())
        #expect(installer.startService() == .disabledInLoginItems)
    }

    @Test("P17-03 LaunchAgent 的路径、启动与崩溃恢复参数")
    func plist() throws {
        let xml = ServiceInstallation.launchAgentPlist(programPath: "/a & b/loopbackd", stderrPath: "/a & b/log")
        let plist = try #require(PropertyListSerialization.propertyList(from: Data(xml.utf8), format: nil) as? [String: Any])
        #expect(plist["Label"] as? String == "dev.loopback.loopbackd")
        #expect(plist["ProgramArguments"] as? [String] == ["/a & b/loopbackd"])
        #expect(plist["StandardErrorPath"] as? String == "/a & b/log")
        #expect(plist["KeepAlive"] as? [String: Bool] == ["SuccessfulExit": false])
        #expect(plist["RunAtLoad"] as? Bool == true)
        #expect(plist["ThrottleInterval"] as? Int == 10)
    }
}

extension ShellTests {
    @Test("同时启动的实例选出同一位保留者")
    func simultaneousLaunch() {
        let old = RunningInstance(pid: 60, bundleIdentifier: "app", launchDate: Date(timeIntervalSince1970: 1))
        let new = RunningInstance(pid: 10, bundleIdentifier: "app", launchDate: Date(timeIntervalSince1970: 2))
        #expect(SingleInstance.otherInstance(currentPID: 60, bundleIdentifier: "app", running: [new, old]) == nil)
        #expect(SingleInstance.otherInstance(currentPID: 10, bundleIdentifier: "app", running: [old, new]) == old)
    }

    @Test("服务已加载时只 kickstart，保留正在运行的任务")
    func loadedJob() {
        struct LoadedRunner: ShellProcessRunner {
            func run(executable: String, arguments: [String]) -> ShellCommandResult {
                #expect(["print", "kickstart"].contains(arguments.first))
                #expect(arguments.count == 2 && arguments.last == "gui/42/dev.loopback.loopbackd")
                return .init(exitCode: 0)
            }
        }
        let installer = ServiceInstaller(context: .init(dataDir: "/test/data", homeDirectory: "/test/home", userID: 42,
            bundledVersion: "2"), files: LiveShellFileSystem(), runner: LoadedRunner())
        #expect(installer.startService() == .started)
    }

    @Test("无法确认旧服务已卸载时中止升级")
    func failedStop() {
        struct Denied: ShellProcessRunner {
            func run(executable: String, arguments: [String]) -> ShellCommandResult { .init(exitCode: 1) }
        }
        let installer = ServiceInstaller(context: .init(dataDir: "/test/data", homeDirectory: "/test/home",
            userID: 42, bundledVersion: "2"), files: LiveShellFileSystem(), runner: Denied())
        #expect(throws: ServiceInstallError.couldNotStopService) { try installer.stopService() }
    }

    @Test("实际文件系统执行首次安装、升级和路径权限检查")
    func temporaryInstallation() throws {
        struct UnloadedRunner: ShellProcessRunner {
            func run(executable: String, arguments: [String]) -> ShellCommandResult {
                switch arguments.first {
                case "print", "bootout": return .init(exitCode: 113)
                case "print-disabled", "bootstrap", "kickstart": return .init(exitCode: 0)
                default: Issue.record("意外的 launchctl 命令"); return .init(exitCode: 1)
                }
            }
        }
        let fm = FileManager.default
        let root = fm.temporaryDirectory.appendingPathComponent(UUID().uuidString).path
        let fs = LiveShellFileSystem()
        let bundle = root + "/bundle"
        try fs.createDirectory(atPath: bundle)
        defer { try? fm.removeItem(atPath: root) }
        for name in ["loopbackctl", "loopbackd"] {
            try fs.writeFile("fixture", toPath: bundle + "/" + name)
            try fm.setAttributes([.posixPermissions: 0o755], ofItemAtPath: bundle + "/" + name)
        }
        let data = root + "/data"
        let installer = ServiceInstaller(context: .init(dataDir: data, homeDirectory: root, userID: geteuid(),
            bundledVersion: "2", bundledBinaryDirectory: bundle), files: fs, runner: UnloadedRunner())
        #expect(try installer.installIfNeeded() == .install(.missingBinaries))
        #expect(try installer.installIfNeeded() == .upToDate)
        #expect(installer.activate(userRequested: false) == .started)
        #expect(fs.readSymbolicLink(atPath: root + "/.local/bin/loopbackctl") == data + "/bin/loopbackctl")
        try fm.setAttributes([.posixPermissions: 0o777], ofItemAtPath: data + "/bin/loopbackd")
        #expect(try installer.installIfNeeded() == .install(.versionMismatch(installed: nil)))
        #expect(try installer.installIfNeeded() == .upToDate)
        let log = ServiceInstallation.stderrLogPath(dataDir: data)
        try fs.createSymbolicLink(atPath: log, destination: bundle + "/loopbackctl")
        #expect(throws: (any Error).self) { try installer.installIfNeeded() }
        try fm.removeItem(atPath: log)
        try fm.moveItem(atPath: data + "/bin", toPath: root + "/moved")
        try fs.createSymbolicLink(atPath: data + "/bin", destination: root + "/moved")
        #expect(throws: (any Error).self) { try installer.installIfNeeded() }
    }
}

extension ShellTests {
    @Test("外壳主类、Popover 固定策略及设置窗口承载")
    @MainActor func nativeHosting() throws {
        _ = NSApplication.shared
        #expect(NSClassFromString("LoopbackApp.LoopbackShellApplication") == LoopbackShellApplication.self)
        let model = LoopbackModel()
        let paths = LoopbackPaths(dataDir: "/test/data", socketPath: "/test/socket", uiTokenPath: "/test/token")
        let env = AppEnvironment(model: model, client: LoopbackAppClient(options: .init(paths: paths, clientVersion: "2"), model: model))
        let controller = ShellPopoverController(env: env)
        #expect(ShellPopoverController.size(availableHeight: 400) == NSSize(width: 372, height: 352))
        // AM-035：NSPopover 不再自行关闭（Esc、外部点击、App 失活都由外壳处理），behavior 固定为 .applicationDefined。
        #expect(controller.behavior == .applicationDefined)
        env.isPopoverPinned = true
        #expect(controller.behavior == .applicationDefined)
        let settings = SettingsWindowController(env: env, section: .agents, onClose: {})
        let window = try #require(settings.window)
        #expect(window.title == "智能体接入")
        #expect(window.appearance?.name == .darkAqua)
        #expect(window.standardWindowButton(.closeButton)?.accessibilityLabel() == "关闭设置窗口")
    }

    /// 窗口透明、标题栏透明、内容铺到标题栏下面（磨砂窗口）：磨砂底必须连标题栏一起盖住，内容则避开标题栏。
    /// 离屏窗口（不显示）；SwiftUI 的图层用 `layer.render(in:)` 读像素，材质在离屏渲染里是平的，这里只看「画没画」。
    @Test("设置窗口磨砂：底铺到标题栏，内容避开标题栏，尺寸按标题栏下的布局区")
    @MainActor func settingsWindowGlassCoversTitleBar() async throws {
        _ = NSApplication.shared
        let settings = SettingsWindowController(env: makeShellEnvironment(), section: .connectors, onClose: {})
        let window = try #require(settings.window)
        let content = try #require(window.contentView)
        let titleBar = content.bounds.height - window.contentLayoutRect.height
        #expect(titleBar > 0)
        // 窗口本身透明：标题栏那一条只能靠 SwiftUI 的底来盖。
        #expect(window.styleMask.contains(.fullSizeContentView))
        #expect(window.titlebarAppearsTransparent && !window.isOpaque)
        #expect(window.backgroundColor.alphaComponent == 0)
        // 尺寸：内容区 760×520，最小 720×480，都是标题栏下面的布局区。
        #expect(window.contentLayoutRect.size == SettingsWindowController.contentSize)
        #expect(window.minSize == NSSize(width: SettingsWindowStyle.minimumSize.width, height: SettingsWindowStyle.minimumSize.height + titleBar))
        // 内容避开标题栏：宿主视图的安全区就是标题栏那一条。
        #expect(content.safeAreaInsets.top == titleBar)

        // 像素：等 SwiftUI 把图层提交出来，再离屏渲染宿主视图的图层树。
        let layer = try #require(content.layer)
        let width = Int(content.bounds.width), height = Int(content.bounds.height)
        let context = try #require(CGContext(data: nil, width: width, height: height, bitsPerComponent: 8, bytesPerRow: width * 4,
                                             space: CGColorSpace(name: CGColorSpace.sRGB)!,
                                             bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue))
        func render() -> (Int, Int) -> [Int] {
            context.clear(CGRect(x: 0, y: 0, width: width, height: height))
            layer.render(in: context)
            let pixels = Array(UnsafeRawBufferPointer(start: context.data!, count: width * height * 4))
            // CG 原点在左下；按「y 从上往下」取样。
            return { x, y in
                let offset = ((height - 1 - y) * width + x) * 4
                return [Int(pixels[offset]), Int(pixels[offset + 1]), Int(pixels[offset + 2]), Int(pixels[offset + 3])]
            }
        }
        var pixel = render()
        let limit = Date().addingTimeInterval(3)
        while Date() < limit, pixel(width - 20, height - 20)[3] < 160 {
            try await Task.sleep(for: .milliseconds(50))
            content.layoutSubtreeIfNeeded()
            pixel = render()
        }
        // 内容区与标题栏那一条的右侧（远离侧栏）都有底：底色 0.66 → alpha ≥ 168。
        #expect(pixel(width - 20, height - 20)[3] >= 160, "内容区没有磨砂底")
        #expect(pixel(width - 20, Int(titleBar) / 2)[3] >= 160, "标题栏那一条没有被磨砂底盖住")
    }
}

@MainActor
private func makeShellEnvironment() -> AppEnvironment {
    let model = LoopbackModel()
    let paths = LoopbackPaths(dataDir: "/test/data", socketPath: "/test/socket", uiTokenPath: "/test/token")
    return AppEnvironment(model: model, client: LoopbackAppClient(options: .init(paths: paths, clientVersion: "2"), model: model))
}

/// 不显示的离屏窗口，只用来给 Esc 事件一个 windowNumber。
@MainActor
private func offscreenWindow() -> NSWindow {
    NSWindow(contentRect: NSRect(x: 0, y: 0, width: 372, height: 424), styleMask: [.borderless], backing: .buffered, defer: false)
}

@MainActor
private func keyDown(_ keyCode: UInt16, in window: NSWindow) -> NSEvent {
    NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: [], timestamp: 0, windowNumber: window.windowNumber,
                     context: nil, characters: "", charactersIgnoringModifiers: "", isARepeat: false, keyCode: keyCode)!
}

extension ShellTests {
    @Test("RI1 Esc 监听只把 Popover 窗口的 Esc 交给 popoverEscape，消费了才吞掉，外壳自己不收起（AM-034）")
    @MainActor func escapeRouting() {
        _ = NSApplication.shared
        let env = makeShellEnvironment()
        let controller = ShellPopoverController(env: env)
        let window = offscreenWindow()
        window.contentView = controller.hostingView
        let elsewhere = offscreenWindow()
        var asked = 0
        var consumed = true
        env.popoverEscape = { asked += 1; return consumed }

        // P18 消费（退一层或收起）：事件吞掉，不再像以前那样由外壳直接 close。
        #expect(controller.handleKeyDown(keyDown(ShellPopoverController.escapeKeyCode, in: window)) == nil)
        #expect(asked == 1)
        // P18 没接上或没消费：原样放行给响应链。AM-035 起 Popover 内容没有 onExitCommand、NSPopover 也不自行关闭，
        // 所以放行的 Esc 不会收起 Popover（见 escapeNeverClosesPopoverItself）。
        consumed = false
        let escape = keyDown(ShellPopoverController.escapeKeyCode, in: window)
        #expect(controller.handleKeyDown(escape) === escape)
        #expect(asked == 2)
        // 其他键、其他窗口的 Esc：不问 P18，原样放行。
        #expect(controller.handleKeyDown(keyDown(36, in: window)) != nil)
        #expect(controller.handleKeyDown(keyDown(ShellPopoverController.escapeKeyCode, in: elsewhere)) != nil)
        #expect(asked == 2)
        #expect(!controller.isShown && !env.isPopoverOpen)
    }

    @Test("RI1 生产接线：根列表 Esc 经 closePopover 收起，固定时不收起（AM-034）")
    @MainActor func escapeWiring() {
        _ = NSApplication.shared
        let env = makeShellEnvironment()
        // 创建 ShellPopoverController 时就建好了 PopoverRootView 的控制器，popoverEscape 已接好。
        // 要持有到测试结束：控制器随外壳释放后 popoverEscape 会退回 false（见下一个测试）。
        let shell = ShellPopoverController(env: env)
        var closed = 0
        env.closePopover = { closed += 1 }
        #expect(env.popoverEscape())
        #expect(closed == 1)
        env.isPopoverPinned = true
        #expect(env.popoverEscape())
        #expect(closed == 1)
        env.isPopoverPinned = false
        #expect(env.popoverEscape())
        #expect(closed == 2)
        #expect(!shell.isShown)
    }

    @Test("RI1 popoverEscape 指向最新的 PopoverController；控制器释放后 env 不持有它，事件原样放行（AM-034）")
    @MainActor func escapeWiringReplacement() {
        _ = NSApplication.shared
        let env = makeShellEnvironment()
        var closed = 0
        env.closePopover = { closed += 1 }
        // 同一环境先后建两个控制器（例如重建 PopoverRootView）：Esc 只走最新的那个。
        // 最新那个在详情页，Esc 只退回列表；若仍指向停在根列表的旧控制器，closed 会变成 1。
        let old = PopoverController(env: env)
        let current = PopoverController(env: env)
        current.nav.openDetail("x")
        #expect(env.popoverEscape())
        #expect(current.nav.screen == .list && closed == 0)
        #expect(old.nav.screen == .list)
        // 闭包不强持有控制器：控制器释放后 env.popoverEscape 返回 false，外壳把事件放行给响应链。
        weak var released: PopoverController?
        do { released = PopoverController(env: env) }
        #expect(released == nil)
        #expect(!env.popoverEscape())
        #expect(closed == 0)
    }
}

// MARK: - AM-035：真实事件路径（显示的 Popover + 事件派发）

/// 屏幕右上角、菜单栏下方的一个很小的可见窗口，当 Popover 的锚点（模拟菜单栏图标）。
@MainActor
private func visibleAnchor() -> (NSWindow, NSView) {
    let screen = NSScreen.main!
    let window = NSWindow(contentRect: NSRect(x: screen.visibleFrame.maxX - 60, y: screen.visibleFrame.maxY - 24, width: 40, height: 22),
                          styleMask: [.borderless], backing: .buffered, defer: false)
    let anchor = NSView(frame: NSRect(x: 0, y: 0, width: 40, height: 22))
    window.contentView = anchor
    window.orderFrontRegardless()
    return (window, anchor)
}

/// 带一条事项「x」的外壳环境，Popover 内容由真实的 `PopoverRootView` 承载。
@MainActor
private func shellEnvironmentWithItem() -> AppEnvironment {
    let env = makeShellEnvironment()
    let now = Time(Date(timeIntervalSince1970: 1_766_000_000))
    let item = ItemView(id: "x", kind: .task, state: .todo, group: .need, title: "事项", summary: "",
                        origin: Origin(sourceID: nil, sourceType: .manual, channelLabel: "手动", senderLabel: nil, url: nil, ref: nil,
                                       trust: .owner, contentTrust: .owner, receivedAt: now),
                        assignee: nil, holder: nil, executor: nil, round: 1, plan: [], progressText: "", progressAt: nil, progressRev: 0,
                        question: nil, reworkFeedback: nil, submissions: [], resume: nil, snooze: nil, waitOnLabel: nil, alert: nil,
                        tracked: false, eligibilityLabel: nil, closeReason: nil, createdAt: now, updatedAt: now, stateEnteredAt: now,
                        groupEnteredAt: now, closedAt: nil, version: 1)
    env.model.replace(with: LoopbackSnapshot(rev: 1, counts: .init(need: 1, pending: 0, running: 0, later: 0), items: ["x": item],
                                             clients: [:], sources: [:], routes: [], settings: [:], service: nil, log: []))
    return env
}

/// 让出主执行器一段时间（或直到 `done` 成立）。期间 Swift concurrency 的主执行器照常驱动 AppKit：Popover 的打开、关闭动画，
/// 以及 `popoverDidShow` / `popoverDidClose` 都在这里推进。
///
/// 不要在 swift-testing 进程里用 `NSApp.postEvent` + `NSApp.nextEvent` + `NSApp.sendEvent` 手动泵事件：那样当前测试一结束，
/// 进程就以 0 退出，后面的测试不再运行、也没有汇总行，`check.sh` 却仍显示 ok（RI1 第二轮评审复现）。
/// 事件直接经 `NSApp.sendEvent` 派发，外壳的本地监听同样会先收到。
@MainActor
private func wait(_ seconds: TimeInterval, until done: () -> Bool = { false }) async {
    let limit = Date().addingTimeInterval(seconds)
    while Date() < limit {
        if done() { return }
        try? await Task.sleep(for: .milliseconds(10))
    }
}

/// 经 `NSApp.sendEvent` 派发到 Popover 窗口的 Esc：外壳的本地监听先收到。注意这套进程里监听返回 nil 之后，同一个事件
/// 仍会派发到窗口（比真机 run loop 更严，第二轮评审用装回 `onExitCommand` 的变异确认过：一次按键会退两层），
/// 所以「单次 Esc 只处理一次」在这里是被真正执行过的。
@MainActor
private func sendEscape(to window: NSWindow) {
    let event = NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: [], timestamp: ProcessInfo.processInfo.systemUptime,
                                 windowNumber: window.windowNumber, context: nil, characters: "\u{1b}", charactersIgnoringModifiers: "\u{1b}",
                                 isARepeat: false, keyCode: ShellPopoverController.escapeKeyCode)!
    NSApp.sendEvent(event)
}

@MainActor
private func sendMouseDown(of type: NSEvent.EventType, in window: NSWindow, at point: NSPoint) {
    let event = NSEvent.mouseEvent(with: type, location: point, modifierFlags: [], timestamp: ProcessInfo.processInfo.systemUptime,
                                   windowNumber: window.windowNumber, context: nil, eventNumber: 1, clickCount: 1, pressure: 1)!
    NSApp.sendEvent(event)
}

/// 显示中的外壳 Popover：接上生产接线（`closePopover` 收起外壳的 Popover），并计数 `popoverEscape` 与 `closePopover` 的调用。
@MainActor
private struct ShownShell {
    let shell: ShellPopoverController
    let env: AppEnvironment
    let anchorWindow: NSWindow
    let anchorView: NSView
    let escapes: () -> Int
    let closes: () -> Int

    /// 收起并等关闭动画结束，再隐藏锚点窗口：监听随之拆掉，不留给后面的测试。
    func finish() async {
        shell.close()
        await wait(2) { !shell.isShown }
        anchorWindow.orderOut(nil)
    }
}

/// 显示 Popover 并等打开动画结束（`popoverDidShow` 已到），让后面的关闭 / Esc 都发生在「已完全显示」的状态。
@MainActor
private func shownShell(pinned: Bool = false, settle: TimeInterval = 0.8) async -> ShownShell {
    _ = NSApplication.shared
    let env = shellEnvironmentWithItem()
    let shell = ShellPopoverController(env: env)
    var escapes = 0, closes = 0
    let inner = env.popoverEscape
    env.popoverEscape = { escapes += 1; return inner() }
    env.closePopover = { closes += 1; shell.close() }
    env.isPopoverPinned = pinned
    let (window, view) = visibleAnchor()
    shell.show(from: view)
    await wait(settle)
    return ShownShell(shell: shell, env: env, anchorWindow: window, anchorView: view, escapes: { escapes }, closes: { closes })
}

/// 这些测试都显示真实的 Popover，而外壳的事件监听、App 失活通知是进程级的：并行时会互相收起对方的 Popover。
/// 所以放在单独的套件里串行跑；每个测试结束前都把 Popover 收起、拆掉监听，不留给下一个。
@Suite("P17 外壳：Popover 真实事件路径", .serialized)
struct ShellPopoverEventTests {
    /// 经 P18 的生产接线打开详情页：提示条的「查看」动作调用 `openDetail`。
    @MainActor private func openDetail(env: AppEnvironment) async {
        await env.toastAction(.view("x"))
        await wait(0.3)
    }

    @Test("RI1 真实事件路径：未固定时详情页 Esc 只退一层、Popover 不关闭，根列表 Esc 才收起，每次按键只处理一次（AM-035）")
    @MainActor func escapePathUnpinned() async {
        let shown = await shownShell()
        #expect(shown.shell.isShown && shown.env.isPopoverOpen && shown.shell.isMonitoringEvents)
        await openDetail(env: shown.env)
        guard let window = shown.shell.hostingView.window else { Issue.record("Popover 没有窗口"); await shown.finish(); return }

        sendEscape(to: window)
        await wait(0.3)
        // 第一按：监听调用 popoverEscape 恰好一次，退回列表；没有经 closePopover 收起，NSPopover 也没有自己关闭。
        // Popover 内容已没有 onExitCommand，所以同一按键不会退两层：若装回 onExitCommand，这一按就会再退到根列表并经
        // closePopover 收起（变异验证过，closes 会变成 1）。
        #expect(shown.escapes() == 1)
        #expect(shown.closes() == 0)
        #expect(shown.shell.isShown && shown.env.isPopoverOpen)

        sendEscape(to: window)
        await wait(2) { !shown.shell.isShown }
        // 第二按：已经在根列表，经 closePopover 收起；popoverDidClose 拆掉监听。
        #expect(shown.escapes() == 2)
        #expect(shown.closes() == 1)
        #expect(!shown.shell.isShown && !shown.env.isPopoverOpen)
        #expect(!shown.shell.isMonitoringEvents)
        shown.anchorWindow.orderOut(nil)
    }

    @Test("RI1 真实事件路径：固定时 Esc 退层不收起，根列表也不收起（AM-035）")
    @MainActor func escapePathPinned() async {
        let shown = await shownShell(pinned: true)
        await openDetail(env: shown.env)
        guard let window = shown.shell.hostingView.window else { Issue.record("Popover 没有窗口"); await shown.finish(); return }
        sendEscape(to: window)
        await wait(0.3)
        #expect(shown.escapes() == 1 && shown.closes() == 0 && shown.shell.isShown && shown.env.isPopoverOpen)
        sendEscape(to: window)
        await wait(0.3)
        #expect(shown.escapes() == 2 && shown.closes() == 0 && shown.shell.isShown && shown.env.isPopoverOpen)
        await shown.finish()
    }

    @Test("RI1 真实事件路径：Esc 落到 Popover 窗口时 NSPopover 也不关闭（监听放行、未固定）（AM-035）")
    @MainActor func escapeNeverClosesPopoverItself() async {
        let shown = await shownShell()
        guard let window = shown.shell.hostingView.window else { Issue.record("Popover 没有窗口"); await shown.finish(); return }
        #expect(shown.shell.behavior == .applicationDefined)
        // 模拟监听放行（例如 P18 的控制器已释放，popoverEscape 返回 false）：事件原样进入 Popover 窗口。
        // 这里能证明的是：当前实现里 Esc 进了窗口也不会收起（Popover 内容没有 onExitCommand，NSPopover 也不自行关闭）。
        // 证明不了「`.transient` 会因 Esc 自关」：测试进程里 App 不活跃、Popover 窗口不是 key 窗口，`_NSPopoverWindow`
        // 那条路走不到（第二轮评审用 `.transient` 变异验证过，只有 behavior 断言失败）；那条根因以真机实验为准，
        // behavior 断言负责钉住设计。
        shown.env.popoverEscape = { false }
        sendEscape(to: window)
        await wait(1)
        #expect(shown.closes() == 0)
        #expect(shown.shell.isShown && shown.env.isPopoverOpen)
        await shown.finish()
    }

    @Test("RI1 真实事件路径：点击 Popover 自身不收起；点击外部未固定收起、固定不收起（§11.2，AM-035）")
    @MainActor func outsideClickDismissal() async {
        for pinned in [false, true] {
            let shown = await shownShell(pinned: pinned)
            guard let window = shown.shell.hostingView.window else { Issue.record("Popover 没有窗口"); await shown.finish(); continue }
            // 点 Popover 自己的窗口：不算外部点击。
            sendMouseDown(of: .rightMouseDown, in: window, at: NSPoint(x: 8, y: 8))
            await wait(0.3)
            #expect(shown.shell.isShown && shown.closes() == 0)
            // 点本 App 的另一个窗口（这里是锚点窗口）：外部点击。收起走外壳自己的 close()，不经 closePopover。
            sendMouseDown(of: .leftMouseDown, in: shown.anchorWindow, at: NSPoint(x: 20, y: 11))
            await wait(2) { !shown.shell.isShown }
            #expect(shown.closes() == 0)
            #expect(shown.shell.isShown == pinned)
            #expect(shown.env.isPopoverOpen == pinned)
            #expect(shown.shell.isMonitoringEvents == pinned)
            await shown.finish()
        }
    }

    /// 其他 App 里的点击在测试进程里无法模拟（全局监听只收其他进程的事件）；App 失活（Cmd-Tab、点其他 App 窗口）走
    /// `NSApplication.didResignActiveNotification`，这条可以在进程内发出来验证。
    @Test("RI1 真实事件路径：App 失活（Cmd-Tab、点其他 App）未固定收起、固定不收起（§11.2，AM-035）")
    @MainActor func resignActiveDismissal() async {
        for pinned in [false, true] {
            let shown = await shownShell(pinned: pinned)
            NotificationCenter.default.post(name: NSApplication.didResignActiveNotification, object: NSApp)
            await wait(2) { !shown.shell.isShown }
            #expect(shown.closes() == 0)
            #expect(shown.shell.isShown == pinned)
            #expect(shown.env.isPopoverOpen == pinned)
            #expect(shown.shell.isMonitoringEvents == pinned)
            await shown.finish()
        }
    }

    @Test("RI1 真实事件路径：关闭动画未结束就重新打开，迟到的 popoverDidClose 不拆监听，Esc 仍只处理一次（AM-035）")
    @MainActor func monitorSurvivesQuickReopen() async {
        let shown = await shownShell()
        // 记录「已经请求重新显示之后」到来的关闭通知（也就是上一次关闭补发的那条）：那时监听与 isPopoverOpen 都必须还在。
        var showRequested = false
        var stateAtStaleClose: Bool?
        let observer = NotificationCenter.default.addObserver(forName: NSPopover.didCloseNotification, object: nil, queue: .main) { _ in
            MainActor.assumeIsolated {
                if showRequested { stateAtStaleClose = shown.shell.isMonitoringEvents && shown.env.isPopoverOpen }
            }
        }
        defer { NotificationCenter.default.removeObserver(observer) }
        shown.shell.close()
        // 关闭动画还在进行（isShown 仍为 true）就再次打开；AppKit 稍后会补发上一次关闭的 popoverDidClose。
        showRequested = true
        shown.shell.show(from: shown.anchorView)
        #expect(shown.shell.isShown && shown.env.isPopoverOpen && shown.shell.isMonitoringEvents)
        await wait(1.2)
        #expect(shown.shell.isShown)
        #expect(shown.env.isPopoverOpen)
        #expect(shown.shell.isMonitoringEvents)
        // 系统关闭了动画时（「减少动态效果」）关闭会同步完成、不会补发通知，这一条才允许是 nil。
        #expect(stateAtStaleClose == nil || stateAtStaleClose == true)
        await openDetail(env: shown.env)
        guard let window = shown.shell.hostingView.window else { Issue.record("Popover 没有窗口"); await shown.finish(); return }
        sendEscape(to: window)
        await wait(0.3)
        #expect(shown.escapes() == 1)
        #expect(shown.closes() == 0)
        #expect(shown.shell.isShown && shown.env.isPopoverOpen)
        await shown.finish()
    }

    @Test("RI1 真实事件路径：关闭动画期间点击菜单栏图标是重新打开，不是再次关闭（AM-036）")
    @MainActor func toggleDuringCloseReopens() async {
        let shown = await shownShell()
        shown.shell.close()
        // isShown 在动画期间仍为 true；toggle 必须走 show，而不是再次 close。
        shown.shell.toggle(from: shown.anchorView)
        #expect(shown.shell.isShown && shown.env.isPopoverOpen && shown.shell.isMonitoringEvents)
        await wait(1.2)
        #expect(shown.shell.isShown && shown.env.isPopoverOpen && shown.shell.isMonitoringEvents)
        await shown.finish()
    }

    /// 反向的迟到回调：打开动画还没结束就收起（打开后立刻点外部、或在根列表按 Esc）。之后 AppKit 若再补发
    /// popoverDidClose / popoverDidShow，不能把已经隐藏的 Popover 标成打开、也不能把监听装回去。
    @Test("RI1 真实事件路径：打开动画未结束就收起，之后不会残留「打开」状态与监听（AM-035）")
    @MainActor func closeDuringOpeningAnimation() async {
        let shown = await shownShell(settle: 0)
        #expect(shown.shell.isShown && shown.shell.isMonitoringEvents)
        shown.shell.close()
        await wait(2) { !shown.shell.isShown }
        // 再让出一段时间，若有迟到的 popoverDidClose / popoverDidShow，会在这里到达。
        await wait(0.8)
        #expect(!shown.shell.isShown)
        #expect(!shown.env.isPopoverOpen)
        #expect(!shown.shell.isMonitoringEvents)
        shown.anchorWindow.orderOut(nil)
    }
}
