import AppKit
import Foundation
import Testing
import LoopbackClient
@testable import LoopbackApp

/// W4 真实窗口 harness：同步 RunLoop，不让 Swift Testing 的异步主队列在 Quick Look 初始化时提前退出。
/// 只使用合成模型和合成文件；不启动 App、不连接服务、不读取真实数据。
///
///     LOOPBACK_UI_SNAPSHOT_DIR=/abs/dir LOOPBACK_UI_HOLD_SECONDS=180 \
///       swift test --skip-build --filter W4ResearchQuickLookHarness
@Suite("W4 真实 Quick Look 与保存面板", .serialized)
struct W4ResearchQuickLookHarness {
    @Test("显示真实 Quick Look 并保持窗口供保存面板交互")
    @MainActor func showWindow() throws {
        let environment = ProcessInfo.processInfo.environment
        guard let dir = environment["LOOPBACK_UI_SNAPSHOT_DIR"] else { return }
        let holdSeconds = TimeInterval(environment["LOOPBACK_UI_HOLD_SECONDS"] ?? "") ?? 0
        _ = NSApplication.shared
        NSApp.setActivationPolicy(.regular)
        let fm = FileManager.default
        let filesURL = URL(fileURLWithPath: dir).appendingPathComponent("files")
        try fm.createDirectory(at: filesURL, withIntermediateDirectories: true)
        func path(_ name: String) -> URL { URL(fileURLWithPath: dir).appendingPathComponent(name) }
        func pump(_ seconds: TimeInterval) { RunLoop.main.run(until: Date().addingTimeInterval(seconds)) }
        try "# W4 合成研究备忘录\n\n这是真实 Quick Look 验收用的合成文件，不含真实来源内容。\n\n未验证项：无\n"
            .write(to: filesURL.appendingPathComponent("memo.md"), atomically: true, encoding: .utf8)
        try "[{\"key\":\"F1\",\"kind\":\"folo\",\"title\":\"合成来源\",\"url\":\"https://example.test/research\",\"retrieved_at\":\"2026-12-06T00:00:00.000Z\",\"status\":\"read\"}]"
            .write(to: filesURL.appendingPathComponent("citations.json"), atomically: true, encoding: .utf8)

        var root = URL(fileURLWithPath: #filePath)
        while !fm.fileExists(atPath: root.appendingPathComponent("server/testdata/protocol/types/ItemView.full.json").path), root.path != "/" {
            root.deleteLastPathComponent()
        }
        let templates = try UISnapshotFixtures.loadTemplates(root: root)
        let sender = HarnessSender()
        let system = HarnessSystem()
        let paths = LoopbackPaths(dataDir: "/test/data", socketPath: "/test/socket", uiTokenPath: "/test/token")
        let model = UISnapshotFixtures.model(templates, fixture: .research)
        model.noteServerVersion("w4-harness")
        let env = AppEnvironment(model: model, client: LoopbackAppClient(options: .init(paths: paths, clientVersion: "w4"), model: model))
        let item = UISnapshotFixtures.researchAwaitingReview(templates)
        let controller = PopoverController(model: model, runner: .init(sender: sender, retryDelays: [.zero]),
                                           prefs: system, resumeSystem: system, artifactSystem: system)
        controller.rowFadeDuration = .zero
        let screen = NSScreen.main!
        let visible = screen.visibleFrame
        let backdrop = NSWindow(contentRect: NSRect(x: 40, y: 140, width: visible.maxX - 80, height: visible.maxY - 140),
                                styleMask: [.borderless], backing: .buffered, defer: false)
        backdrop.isReleasedWhenClosed = false
        backdrop.backgroundColor = NSColor(srgbRed: 20 / 255, green: 27 / 255, blue: 39 / 255, alpha: 1)
        backdrop.isOpaque = true; backdrop.hasShadow = false; backdrop.ignoresMouseEvents = true
        backdrop.orderFrontRegardless()
        env.isPopoverPinned = true
        env.closePopover = {}
        let anchorWindow = NSWindow(contentRect: NSRect(x: visible.maxX - 260, y: visible.maxY - 24, width: 40, height: 22),
                                    styleMask: [.borderless], backing: .buffered, defer: false)
        let anchor = NSView(frame: NSRect(x: 0, y: 0, width: 40, height: 22))
        anchorWindow.contentView = anchor
        anchorWindow.orderFrontRegardless()
        let shell = ShellPopoverController(env: env, controller: controller)
        shell.show(from: anchor)
        shell.hostingView.window?.hasShadow = false
        shell.hostingView.window?.level = NSWindow.Level(rawValue: 1002)
        shell.hostingView.window?.orderFrontRegardless()
        shell.hostingView.window?.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        pump(0.8)
        controller.perform(.openArtifacts, on: item.id)
        controller.seedArtifactAccessForHarness([
            "art_research_memo": .ready(url: filesURL.appendingPathComponent("memo.md"), openPolicy: .preview),
            "art_research_citations": .ready(url: filesURL.appendingPathComponent("citations.json"), openPolicy: .preview),
        ])
        pump(1.8)
        env.toasts.dismiss()
        pump(0.2)
        // 把成果文件滚动区滚到底，让内嵌 Quick Look 进入可见视口。
        var scrollViews: [NSScrollView] = []
        func findScrolls(_ view: NSView) {
            if let scroll = view as? NSScrollView { scrollViews.append(scroll) }
            for sub in view.subviews { findScrolls(sub) }
        }
        findScrolls(shell.hostingView)
        if let scroll = scrollViews.max(by: {
            ($0.documentView?.bounds.height ?? 0) - $0.contentView.bounds.height
            < ($1.documentView?.bounds.height ?? 0) - $1.contentView.bounds.height
        }), let doc = scroll.documentView {
            let y = max(0, doc.bounds.height - scroll.contentView.bounds.height)
            scroll.contentView.scroll(to: NSPoint(x: 0, y: y))
            scroll.reflectScrolledClipView(scroll.contentView)
        }
        pump(0.4)

        let window = shell.hostingView.window!
        let content = shell.hostingView.convert(shell.hostingView.bounds, to: nil)
        let windowInfo: [String: Any] = [
            "pid": ProcessInfo.processInfo.processIdentifier, "windowNumber": window.windowNumber,
            "title": window.title, "bounds": ["x": window.frame.minX, "y": window.frame.minY,
                                                "width": window.frame.width, "height": window.frame.height],
            "content": ["x": content.minX, "y": window.frame.height - content.maxY, "width": content.width, "height": content.height],
            "artifactAccess": controller.artifactAccess.mapValues { String(describing: $0) },
            "source": "W4ResearchQuickLookHarness", "quickLook": "captured",
        ]
        try JSONSerialization.data(withJSONObject: windowInfo, options: [.prettyPrinted, .sortedKeys]).write(to: path("windows.json"))
        try Data("ready\n".utf8).write(to: path("ready"))
        if let image = UISnapshotHarness.capture(windowNumber: window.windowNumber),
           let png = image.representation(using: .png, properties: [:]) {
            try png.write(to: path("quicklook-app-raw.png"))
            let scale = Double(image.pixelsWide) / max(window.frame.width, 1)
            let px = CGRect(x: content.minX * scale, y: (window.frame.height - content.maxY) * scale,
                            width: content.width * scale, height: content.height * scale)
            if let cg = image.cgImage, let cropped = cg.cropping(to: px) {
                let rep = NSBitmapImageRep(cgImage: cropped)
                if let cpng = rep.representation(using: .png, properties: [:]) {
                    try cpng.write(to: path("quicklook.png"))
                }
            }
        }
        let deadline = Date().addingTimeInterval(holdSeconds)
        while Date() < deadline, !fm.fileExists(atPath: path("done").path) { pump(0.2) }
        try? fm.removeItem(at: path("ready"))
        shell.close()
        for _ in 0..<100 where shell.isShown { pump(0.05) }
        anchorWindow.orderOut(nil)
        backdrop.orderOut(nil)
    }
}
