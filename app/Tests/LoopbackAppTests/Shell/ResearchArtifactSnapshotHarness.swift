import AppKit
import Foundation
import Testing
import LoopbackClient
@testable import LoopbackApp

/// AM-041 W2 成果预览截图：与现有 `ArtifactAccessSnapshotHarness` 相同的独立进程，只显示 Popover，
/// 不创建设置窗口，不启动 App、不连接服务。Quick Look 在当前环境会让测试进程提前退出（HEAD 基线也可复现），
/// 因此这里故意不提供文件路径，截真实的「文件不可用」状态与验收操作；Quick Look 本身记为 NOT_RUN。
///
///     LOOPBACK_UI_SNAPSHOT_DIR=/abs/dir swift test --skip-build --filter ResearchArtifactSnapshotHarness
@Suite("AM-041 成果预览截图 harness", .serialized)
struct ResearchArtifactSnapshotHarness {
    @Test("显示研究备忘录、来源区、轮次与验收按钮供截图")
    @MainActor func showScene() async throws {
        let environment = ProcessInfo.processInfo.environment
        guard let dir = environment["LOOPBACK_UI_SNAPSHOT_DIR"] else { return }
        let commit = environment["LOOPBACK_UI_COMMIT"] ?? "unknown"
        let readOnly = environment["LOOPBACK_UI_RESEARCH_ARTIFACT_SCENE"] == "readonly"
        let sceneName = readOnly ? "popover-research-artifacts-readonly" : "popover-research-artifacts"
        let spec = readOnly ? "AM-041 §7.4–7.7 旧轮只读与轮次切换" : "AM-041 §7.4–7.7 成果验收与只读历史"
        let action = readOnly ? "task_031 + perform(.openArtifacts) + selectSubmissionRound(1)" : "task_030 + perform(.openArtifacts)"
        _ = NSApplication.shared
        let fm = FileManager.default
        try fm.createDirectory(atPath: dir + "/app-raw", withIntermediateDirectories: true)
        let filesURL = URL(fileURLWithPath: dir).appendingPathComponent("files")
        try fm.createDirectory(at: filesURL, withIntermediateDirectories: true)
        func path(_ name: String) -> URL { URL(fileURLWithPath: dir).appendingPathComponent(name) }
        for name in ["scenes.json", "scenes.jsonl", "harness-scenes.json"] { try? fm.removeItem(at: path(name)) }
        try "# 合成研究备忘录\n\n这是 W2 截图 harness 的合成文件，不含真实来源内容。\n"
            .write(to: filesURL.appendingPathComponent("memo.md"), atomically: true, encoding: .utf8)
        try "[{\"source_key\":\"s1\",\"claim\":\"合成引文\"}]"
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
        model.noteServerVersion("harness")
        let env = AppEnvironment(model: model, client: LoopbackAppClient(options: .init(paths: paths, clientVersion: "2"), model: model))
        let item = UISnapshotFixtures.researchAwaitingReview(templates)
        let accepted = UISnapshotFixtures.researchAccepted(templates)
        await sender.set(paths: [:], items: [item, accepted])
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
        func settle(_ seconds: TimeInterval) async throws {
            let deadline = Date().addingTimeInterval(seconds)
            while Date() < deadline { try await Task.sleep(for: .milliseconds(50)) }
        }
        try await settle(0.8)
        controller.perform(.openArtifacts, on: readOnly ? accepted.id : item.id)
        try await settle(1.0)
        if readOnly {
            controller.selectSubmissionRound(1)
            try await settle(0.6)
        }
        try await settle(0.5)
        env.toasts.dismiss()
        try await settle(0.1)

        let window = shell.hostingView.window!
        let content = shell.hostingView.convert(shell.hostingView.bounds, to: nil)
        var record: [String: Any] = [
            "scene": sceneName, "spec": spec,
            "source": "app", "commit": commit, "fixture": "research", "action": action,
            "quickLook": "NOT_RUN", "quickLookReason": "Quick Look terminates the Swift Testing process on this host; reproduced on the HEAD baseline",
            "artifactAccess": controller.artifactAccess.mapValues { String(describing: $0) },
            "selectedSubmissionRound": controller.selectedSubmissionRound ?? NSNull(),
            "status": "captured", "popover_content": ["x": content.minX, "y": window.frame.height - content.maxY,
                                                       "width": content.width, "height": content.height],
        ]
        if let image = UISnapshotHarness.capture(windowNumber: window.windowNumber),
           let png = image.representation(using: .png, properties: [:]) {
            try png.write(to: path("app-raw/\(sceneName).popover.png"))
            let scale = Double(image.pixelsWide) / max(window.frame.width, 1)
            let px = CGRect(x: content.minX * scale, y: (window.frame.height - content.maxY) * scale,
                            width: content.width * scale, height: content.height * scale)
            if let cg = image.cgImage, let cropped = cg.cropping(to: px) {
                let rep = NSBitmapImageRep(cgImage: cropped)
                if let cpng = rep.representation(using: .png, properties: [:]) {
                    try cpng.write(to: path("\(sceneName).popover.png"))
                    record["content"] = ["file": "\(sceneName).popover.png", "width": rep.pixelsWide, "height": rep.pixelsHigh]
                }
            }
        } else {
            record["status"] = "NOT_RUN"
            record["captureError"] = "CGWindowListCreateImage returned nil"
        }
        let records = [record]
        try JSONSerialization.data(withJSONObject: records, options: [.prettyPrinted, .sortedKeys]).write(to: path("scenes.json"))
        let line = String(decoding: try JSONSerialization.data(withJSONObject: record, options: [.sortedKeys]), as: UTF8.self)
        try Data((line + "\n").utf8).write(to: path("scenes.jsonl"))
        let summary: [String: Any] = [
            "schema": "loopback-ui-harness/scenes/1", "commit": commit, "source": "app", "harness": "ResearchArtifactSnapshotHarness",
            "scenes": records, "finishedAt": ISO8601DateFormatter().string(from: Date()),
        ]
        try JSONSerialization.data(withJSONObject: summary, options: [.prettyPrinted, .sortedKeys]).write(to: path("harness-scenes.json"))
        shell.close()
        func pump(_ seconds: TimeInterval) { RunLoop.main.run(until: Date().addingTimeInterval(seconds)) }
        for _ in 0..<100 where shell.isShown { pump(0.05) }
        anchorWindow.orderOut(nil)
        backdrop.orderOut(nil)
    }
}
