import AppKit
import Foundation
import Testing
import LoopbackClient
@testable import LoopbackApp

/// 视觉对照用的预览 harness，不是断言测试。只有设置 `LOOPBACK_UI_SNAPSHOT_DIR` 时才显示真实的 Popover 与设置窗口
/// （和 P17 外壳在生产里用的同一个 `ShellPopoverController` / `SettingsWindowController`），等外部截图完成后再收起：
///
///     LOOPBACK_UI_SNAPSHOT_DIR=/abs/dir swift test --skip-build --filter UISnapshotHarness
///
/// 窗口显示并等动画结束后写入 `<dir>/ready`；截图完成后创建 `<dir>/done`，harness 随即收起窗口。
/// 超过 `LOOPBACK_UI_SNAPSHOT_TIMEOUT` 秒（默认 120）没有 `done` 也收起。
///
/// 不启动 App、不连接服务：模型直接用 `server/testdata/protocol/events` 的金样例，所以不会碰到正在运行的回环。
/// 设置窗口按原型 `.win` 的 720×520 内容区摆放（加上标题栏）；Popover 是 §11.2 的 372×424。
@Suite("UI 预览 harness", .serialized)
struct UISnapshotHarness {
    @Test("显示 Popover 与设置窗口供截图")
    @MainActor func showWindows() async throws {
        guard let dir = ProcessInfo.processInfo.environment["LOOPBACK_UI_SNAPSHOT_DIR"] else { return }
        let timeout = TimeInterval(ProcessInfo.processInfo.environment["LOOPBACK_UI_SNAPSHOT_TIMEOUT"] ?? "") ?? 120
        _ = NSApplication.shared
        let env = harnessEnvironment()
        let fm = FileManager.default
        try fm.createDirectory(atPath: dir, withIntermediateDirectories: true)
        let ready = URL(fileURLWithPath: dir).appendingPathComponent("ready")
        let done = URL(fileURLWithPath: dir).appendingPathComponent("done")
        try? fm.removeItem(at: ready)
        try? fm.removeItem(at: done)

        // Popover：锚点是屏幕右上角、菜单栏下方的一个小窗口，代表菜单栏图标。「固定」让它不会因外部点击而收起。
        env.isPopoverPinned = true
        env.closePopover = {}
        let screen = NSScreen.main!
        let anchorWindow = NSWindow(contentRect: NSRect(x: screen.visibleFrame.maxX - 60, y: screen.visibleFrame.maxY - 24, width: 40, height: 22),
                                    styleMask: [.borderless], backing: .buffered, defer: false)
        let anchor = NSView(frame: NSRect(x: 0, y: 0, width: 40, height: 22))
        anchorWindow.contentView = anchor
        anchorWindow.orderFrontRegardless()
        let shell = ShellPopoverController(env: env)
        shell.show(from: anchor)

        // 设置窗口：不激活本进程，只把窗口摆出来（`show(section:)` 会 NSApp.activate）。
        let settings = SettingsWindowController(env: env, section: .connectors) {}
        if let window = settings.window {
            let titleBar = window.contentView!.frame.height - window.contentLayoutRect.height
            window.setContentSize(NSSize(width: 720, height: 520 + titleBar))
            window.setFrameOrigin(NSPoint(x: 60, y: 160))
            env.isSettingsOpen = true
            window.orderFrontRegardless()
        }
        try await Task.sleep(for: .milliseconds(900))
        try Data().write(to: ready)

        let limit = Date().addingTimeInterval(timeout)
        while Date() < limit, !fm.fileExists(atPath: done.path) {
            try await Task.sleep(for: .milliseconds(200))
        }

        shell.close()
        for _ in 0..<100 where shell.isShown { try await Task.sleep(for: .milliseconds(50)) }
        settings.window?.orderOut(nil)
        anchorWindow.orderOut(nil)
    }

    /// 金样例快照（`snapshot.begin/items/meta/end` 四帧）拼成模型，并标成已连接，这样不会出现断线横幅和置灰。
    @MainActor private func harnessEnvironment() -> AppEnvironment {
        // app/Tests/LoopbackAppTests/Shell/UISnapshotHarness.swift → 仓库根目录。
        let root = URL(fileURLWithPath: #filePath).deletingLastPathComponent().deletingLastPathComponent()
            .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
        let events = root.appendingPathComponent("server/testdata/protocol/events")
        var accumulator = SnapshotAccumulator()
        var snapshot = LoopbackSnapshot.empty
        for name in ["snapshot.begin", "snapshot.items", "snapshot.meta", "snapshot.end"] {
            let data = try! Data(contentsOf: events.appendingPathComponent("\(name).json"))
            let envelope = try! JSONDecoder().decode(EventEnvelope.self, from: data)
            if case .snapshot(let assembled, pending: _) = accumulator.feed(envelope) { snapshot = assembled }
        }
        let model = LoopbackModel()
        model.replace(with: snapshot)
        model.setConnectionState(.connected)
        let paths = LoopbackPaths(dataDir: "/test/data", socketPath: "/test/socket", uiTokenPath: "/test/token")
        return AppEnvironment(model: model, client: LoopbackAppClient(options: .init(paths: paths, clientVersion: "2"), model: model))
    }
}
