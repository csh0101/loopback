import AppKit
import Foundation
import Testing
import LoopbackClient
@testable import LoopbackApp

/// 视觉对照用的预览 harness，不是断言测试。只有设置 `LOOPBACK_UI_SNAPSHOT_DIR` 时才显示真实的 Popover 与设置窗口
/// （和 P17 外壳在生产里用的同一个 `ShellPopoverController` / `SettingsWindowController`），一步步换状态，等外部截图完再收起：
///
///     LOOPBACK_UI_SNAPSHOT_DIR=/abs/dir swift test --skip-build --filter UISnapshotHarness
///
/// 状态依次是 popover-list → popover-detail → popover-sheet-… → settings-connectors → settings-agents → settings-notifications。
/// 每进入一个状态就写 `<dir>/state.txt`（内容是状态名），然后等 `<dir>/next` 出现才进下一个；看到 `<dir>/done` 立即收起。
/// 超过 `LOOPBACK_UI_SNAPSHOT_TIMEOUT` 秒（默认 120）没有 `next` / `done` 也收起。`<dir>/windows.json` 里有进程号、
/// 各窗口的 windowNumber 与位置，给 cua-driver 绑定 `pid` / `window_id` 用。
///
/// 不启动 App、不连接服务：模型直接用 `server/testdata/protocol/events` 的金样例（三条同名事项按状态改成不同 id，三个分组各有
/// 一条），所以不会碰到正在运行的回环。Popover 是 §11.2 的 372×424，锚点是屏幕右上角菜单栏下方的一个小窗口；设置窗口按原型
/// `.win` 的 720×520 内容区摆放（加上标题栏）。默认先在两个窗口后面铺一块原型深色桌面（`--desk-bg` #141b27）的底
/// （`LOOPBACK_UI_SNAPSHOT_BACKDROP=0` 关掉），这样材质糊的是一块已知颜色，截图取色才能和原型比。
///
/// 这个进程不是带 bundle 的 App，系统的无障碍接口读不到它的窗口树，所以状态切换不走点击，而是 harness 自己持有
/// `PopoverController` 经 `ShellPopoverController(env:controller:)` 注入后直接调用。
@Suite("UI 预览 harness", .serialized)
struct UISnapshotHarness {
    @Test("显示 Popover 与设置窗口供截图")
    @MainActor func showWindows() throws {
        let environment = ProcessInfo.processInfo.environment
        guard let dir = environment["LOOPBACK_UI_SNAPSHOT_DIR"] else { return }
        let timeout = TimeInterval(environment["LOOPBACK_UI_SNAPSHOT_TIMEOUT"] ?? "") ?? 120
        let showsBackdrop = environment["LOOPBACK_UI_SNAPSHOT_BACKDROP"] != "0"
        _ = NSApplication.shared
        let fm = FileManager.default
        try fm.createDirectory(atPath: dir, withIntermediateDirectories: true)
        func path(_ name: String) -> URL { URL(fileURLWithPath: dir).appendingPathComponent(name) }
        for name in ["ready", "done", "next", "state.txt"] { try? fm.removeItem(at: path(name)) }

        let env = try harnessEnvironment()
        let screen = NSScreen.main!
        let visible = screen.visibleFrame
        // 底：盖住两个窗口会出现的区域，先于它们 orderFront，所以留在它们下面。
        var backdrop: NSWindow?
        if showsBackdrop {
            let panel = NSWindow(contentRect: NSRect(x: 40, y: 140, width: visible.maxX - 80, height: visible.maxY - 140),
                                 styleMask: [.borderless], backing: .buffered, defer: false)
            panel.isReleasedWhenClosed = false
            panel.backgroundColor = NSColor(srgbRed: 20 / 255, green: 27 / 255, blue: 39 / 255, alpha: 1)
            panel.isOpaque = true
            panel.hasShadow = false
            panel.level = .normal
            panel.ignoresMouseEvents = true
            panel.orderFrontRegardless()
            backdrop = panel
        }

        // Popover：锚点是屏幕右上角、菜单栏下方的一个小窗口，代表菜单栏图标。「固定」让它不会因外部点击而收起。
        env.isPopoverPinned = true
        env.closePopover = {}
        let anchorWindow = NSWindow(contentRect: NSRect(x: visible.maxX - 260, y: visible.maxY - 24, width: 40, height: 22),
                                    styleMask: [.borderless], backing: .buffered, defer: false)
        let anchor = NSView(frame: NSRect(x: 0, y: 0, width: 40, height: 22))
        anchorWindow.contentView = anchor
        anchorWindow.orderFrontRegardless()
        let controller = PopoverController(env: env)
        controller.rowFadeDuration = .zero
        let shell = ShellPopoverController(env: env, controller: controller)
        shell.show(from: anchor)
        RunLoop.main.run(until: Date().addingTimeInterval(0.5))
        // cua-driver 截带阴影的 Popover 时会把阴影范围一起截再缩到窗口尺寸（内容缩成约 0.95 倍）；要看 1:1 像素时关掉阴影。
        if environment["LOOPBACK_UI_SNAPSHOT_POPOVER_SHADOW"] == "0" { shell.hostingView.window?.hasShadow = false }

        // 设置窗口：不激活本进程，只把窗口摆出来（`show(section:)` 会 NSApp.activate）。
        let settings = SettingsWindowController(env: env, section: .connectors) {}
        if let window = settings.window {
            // 旧版 minSize 填的是内容尺寸，会卡住 720 的宽度；这里按最小内容区重设，再摆成原型 .win 的尺寸。
            window.minSize = NSSize(width: 720, height: 480)
            let titleBar = window.contentView!.frame.height - window.contentLayoutRect.height
            window.setContentSize(NSSize(width: 720, height: 520 + titleBar))
            window.minSize = NSSize(width: 720, height: 480 + titleBar)
            window.setFrameOrigin(NSPoint(x: 60, y: 160))
            env.isSettingsOpen = true
            window.orderFrontRegardless()
        }

        // 详情页要有「稍后」才有稍后提醒面板：优先「需要你」分组里的待处理事项。
        let item = env.model.items(in: .need).first ?? env.model.pending.first ?? env.model.snapshot.items.values.sorted { $0.id < $1.id }.first
        let itemID = try #require(item?.id)
        let buttons = item.map(PopoverDetailBuilder.buttons)
        let sheet: DetailAction? = [.snooze, .assign, .openArtifacts, .answer].first { candidate in
            buttons.map { $0.inline.contains(candidate) || $0.secondary == candidate || $0.primary == candidate } ?? false
        }
        let sheetName: String = sheet.map { String(describing: $0) } ?? "none"

        // 给 cua-driver 绑定用：进程号、窗口号、窗口在屏幕上的位置（左上角为原点，向下为正，与截图一致）。
        func describe(_ window: NSWindow?) -> [String: Any] {
            guard let window else { return [:] }
            let frame = window.frame
            return ["windowNumber": window.windowNumber, "title": window.title,
                    "x": frame.minX, "y": screen.frame.maxY - frame.maxY, "width": frame.width, "height": frame.height]
        }
        var windows: [String: Any] = ["pid": ProcessInfo.processInfo.processIdentifier,
                                      "screen": ["width": screen.frame.width, "height": screen.frame.height, "scale": screen.backingScaleFactor],
                                      "settings": describe(settings.window), "anchor": describe(anchorWindow),
                                      "backdrop": describe(backdrop),
                                      "item": ["id": itemID, "state": item?.state.rawValue ?? "", "sheet": sheetName]]
        if let popoverWindow = shell.hostingView.window {
            var rect = describe(popoverWindow)
            // Popover 内容（372×424）在窗口里的位置：AppKit 窗口坐标原点在左下，换成截图的左上原点。
            let content = shell.hostingView.convert(shell.hostingView.bounds, to: nil)
            rect["content"] = ["x": content.minX, "y": popoverWindow.frame.height - content.maxY,
                               "width": content.width, "height": content.height]
            windows["popover"] = rect
        }
        try JSONSerialization.data(withJSONObject: windows, options: [.prettyPrinted, .sortedKeys]).write(to: path("windows.json"))

        let states: [(String, () -> Void)] = [
            ("popover-list", {}),
            ("popover-detail", { controller.openDetail(itemID) }),
            ("popover-sheet-\(sheetName)", { if let sheet { controller.perform(sheet, on: itemID) } }),
            ("settings-connectors", { controller.dismissSheet(); controller.backToList(); settings.select(.connectors) }),
            ("settings-agents", { settings.select(.agents) }),
            ("settings-notifications", { settings.select(.notifications) }),
        ]
        let limit = Date().addingTimeInterval(timeout)
        // 跑主 RunLoop 而不是 Task.sleep：Popover 的开合动画、SwiftUI 的刷新都在 RunLoop 转动时推进。
        // 这个 harness 单独跑，不进 AppKit 的事件循环也无所谓。
        func pump(_ seconds: TimeInterval) { RunLoop.main.run(until: Date().addingTimeInterval(seconds)) }
        for (name, enter) in states {
            enter()
            pump(0.9)
            try Data(name.utf8).write(to: path("state.txt"))
            while Date() < limit, !fm.fileExists(atPath: path("next").path), !fm.fileExists(atPath: path("done").path) { pump(0.1) }
            try? fm.removeItem(at: path("next"))
            if fm.fileExists(atPath: path("done").path) || Date() >= limit { break }
        }

        shell.close()
        // NSPopover 关闭动画约 0.5 秒，窗口服务器在 RunLoop 转动时推进 isShown / popoverDidClose。
        for _ in 0..<100 where shell.isShown { pump(0.05) }
        settings.window?.orderOut(nil)
        anchorWindow.orderOut(nil)
        backdrop?.orderOut(nil)
    }

    /// 金样例快照（`snapshot.begin/items/meta/end` 四帧）拼成模型，并标成已连接，这样不会出现断线横幅和置灰。
    @MainActor private func harnessEnvironment() throws -> AppEnvironment {
        // 从本文件逐级向上找仓库根目录（含 server/testdata/protocol/events 的那一层），不依赖固定层数。
        var root = URL(fileURLWithPath: #filePath)
        var events = root.appendingPathComponent("server/testdata/protocol/events")
        while !FileManager.default.fileExists(atPath: events.path), root.path != "/" {
            root.deleteLastPathComponent()
            events = root.appendingPathComponent("server/testdata/protocol/events")
        }
        func envelope(_ name: String) throws -> EventEnvelope {
            try JSONDecoder().decode(EventEnvelope.self, from: Data(contentsOf: events.appendingPathComponent("\(name).json")))
        }
        var begin: SnapshotBeginData?, meta: SnapshotMetaData?, end: SnapshotEndData?, items: [ItemView] = []
        for name in ["snapshot.begin", "snapshot.items", "snapshot.meta", "snapshot.end"] {
            switch try envelope(name).payload {
            case .snapshotBegin(let d): begin = d
            case .snapshotItems(let d): items += d.items
            case .snapshotMeta(let d): meta = d
            case .snapshotEnd(let d): end = d
            default: break
            }
        }
        // 金样例里三条事项同名同 id；按状态区分，三个分组各留一条，列表才像真的。
        items = items.map { item in var copy = item; copy.id = "\(item.id)-\(item.state.rawValue)"; return copy }
        let model = LoopbackModel()
        model.replace(with: LoopbackSnapshot(begin: try #require(begin), items: items, meta: try #require(meta), end: try #require(end)))
        model.setConnectionState(.connected)
        let paths = LoopbackPaths(dataDir: "/test/data", socketPath: "/test/socket", uiTokenPath: "/test/token")
        return AppEnvironment(model: model, client: LoopbackAppClient(options: .init(paths: paths, clientVersion: "2"), model: model))
    }
}
