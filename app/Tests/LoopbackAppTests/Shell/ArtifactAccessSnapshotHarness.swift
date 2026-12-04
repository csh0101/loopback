import AppKit
import Foundation
import Testing
import LoopbackClient
@testable import LoopbackApp

/// 「打开成果」入口的截图 harness（PR：恢复 / 返工 / 进行中 / 等待 / 已闭环 / 归档都能打开已有成果）。
/// 只在设置 `LOOPBACK_UI_SNAPSHOT_DIR` 时显示真实的 Popover（和生产同一个 `ShellPopoverController`），不连服务、
/// 不打开任何文件：命令经假的发送器回答，成果文件是 harness 写进输出目录的真实临时文件，Quick Look 能渲染。
///
///     LOOPBACK_UI_SNAPSHOT_DIR=/abs/dir swift test --skip-build --filter ArtifactAccessSnapshotHarness
///
/// 每个场景写 `<dir>/app-raw/<scene>.popover.png`（整窗）和 `<dir>/<scene>.popover.png`（372×424 内容区），
/// 元数据在 `<dir>/scenes.json`。场景见 `Scene`。
@Suite("成果入口截图 harness", .serialized)
struct ArtifactAccessSnapshotHarness {
    enum Scene: String, CaseIterable {
        /// 返工中（pending 第 2 轮）的详情页，滚到底：行内第一项是「打开成果」。
        case detailRework = "artifact-detail-rework"
        /// 返工中的「成果预览」：上一轮说明、文件（可预览 / 只显示访达 / 缺失）、Quick Look。
        case sheetRework = "artifact-sheet-rework"
        /// 归档列表，焦点在有成果的行上：悬停动作「打开成果」「重新打开」。
        case archive = "artifact-archive"
        /// 从归档进入的已闭环详情，滚到底：只有「打开成果」。
        case detailDone = "artifact-detail-done"
        /// 已闭环事项的「成果预览」：只有「关闭」。
        case sheetDone = "artifact-sheet-done"

        var specRef: String {
            switch self {
            case .detailRework: "SPEC §11.4 pending 行（round>1）＋ 成果入口"
            case .sheetRework: "SPEC §11.5「成果预览」、§17.5"
            case .archive: "SPEC §11.6 归档行"
            case .detailDone: "SPEC §11.4 done（从归档进入）"
            case .sheetDone: "SPEC §11.5「成果预览」（已闭环）"
            }
        }
    }

    @Test("按场景显示 Popover 供截图")
    @MainActor func showScenes() async throws {
        let environment = ProcessInfo.processInfo.environment
        guard let dir = environment["LOOPBACK_UI_SNAPSHOT_DIR"] else { return }
        let commit = environment["LOOPBACK_UI_COMMIT"] ?? "unknown"
        let wanted = environment["LOOPBACK_UI_SCENES"].map { $0.split(separator: ",").map { String($0) } } ?? Scene.allCases.map(\.rawValue)
        let scenes = Scene.allCases.filter { wanted.contains($0.rawValue) }
        _ = NSApplication.shared
        let fm = FileManager.default
        try fm.createDirectory(atPath: dir + "/app-raw", withIntermediateDirectories: true)
        try fm.createDirectory(atPath: dir + "/files", withIntermediateDirectories: true)
        func path(_ name: String) -> URL { URL(fileURLWithPath: dir).appendingPathComponent(name) }
        for name in ["scenes.json"] { try? fm.removeItem(at: path(name)) }

        // 真实文件：Quick Look 要能读；脚本只用于「在访达中显示」，不会被执行。
        let files = dir + "/files"
        try #"""
        # 上线检查清单（第 1 轮）

        - [x] 数据库迁移脚本已复核
        - [x] 回滚步骤：见 deploy.sh 注释
        - [ ] 补充回滚到哪一级的说明

        生成于 2026-12-03 10:20，Cindy。
        """#
        .replacingOccurrences(of: "\n        ", with: "\n")
        .write(toFile: files + "/checklist.md", atomically: true, encoding: .utf8)
        try "#!/bin/sh\n# 部署脚本：回滚到上一版本镜像\nexit 0\n".write(toFile: files + "/deploy.sh", atomically: true, encoding: .utf8)

        let root = repoRoot()
        let templates = try UISnapshotFixtures.loadTemplates(root: root)
        let sender = HarnessSender()
        let system = HarnessSystem()
        let env = try harnessEnvironment(templates: templates, sender: sender, system: system)
        let rework = Self.reworkWithResult(templates)
        let done = Self.doneWithResult(templates)
        await sender.set(paths: ["art_harness_md": files + "/checklist.md", "art_harness_sh": files + "/deploy.sh"],
                         archive: [done], items: [rework, done])
        env.model.replace(with: Self.snapshot(templates, rework: rework))
        env.model.setConnectionState(.connected)
        let controller = PopoverController(model: env.model, runner: .init(sender: sender, retryDelays: [.zero]),
                                           prefs: system, resumeSystem: system, artifactSystem: system)
        controller.rowFadeDuration = .zero

        let screen = NSScreen.main!
        let visible = screen.visibleFrame
        let backdrop = NSWindow(contentRect: NSRect(x: 40, y: 140, width: visible.maxX - 80, height: visible.maxY - 140),
                                styleMask: [.borderless], backing: .buffered, defer: false)
        backdrop.isReleasedWhenClosed = false
        backdrop.backgroundColor = NSColor(srgbRed: 20 / 255, green: 27 / 255, blue: 39 / 255, alpha: 1)
        backdrop.isOpaque = true
        backdrop.hasShadow = false
        backdrop.ignoresMouseEvents = true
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
        /// Popover 内容区里最深的纵向 NSScrollView 滚到底（详情页比 424 高）。
        func scrollPopoverToBottom() -> Bool {
            var found: NSScrollView?
            func find(_ v: NSView) {
                if let sc = v as? NSScrollView, sc.hasVerticalScroller || sc.contentView.bounds.height < sc.documentView?.bounds.height ?? 0 { found = sc }
                for sub in v.subviews { find(sub) }
            }
            find(shell.hostingView)
            guard let sc = found, let doc = sc.documentView else { return false }
            let y = max(0, doc.bounds.height - sc.contentView.bounds.height)
            sc.contentView.scroll(to: NSPoint(x: 0, y: y))
            sc.reflectScrolledClipView(sc.contentView)
            return true
        }
        try await settle(0.8)

        var records: [[String: Any]] = []
        for scene in scenes {
            var extra: [String: Any] = [:]
            switch scene {
            case .detailRework:
                controller.nav = PopoverNavigation()
                controller.openDetail("task_013")
                try await settle(0.8)
                extra["scrolledToBottom"] = scrollPopoverToBottom()
            case .sheetRework:
                controller.perform(.openArtifacts, on: "task_013")
                try await settle(1.5)
            case .archive:
                controller.dismissSheet()
                controller.back()
                controller.openArchive()
                try await settle(0.8)
                controller.handleKey(.down)
                extra["archiveFocus"] = controller.archiveSelection ?? ""
            case .detailDone:
                controller.openDetail("task_020", fromArchive: true)
                try await settle(0.8)
                extra["scrolledToBottom"] = scrollPopoverToBottom()
            case .sheetDone:
                controller.perform(.openArtifacts, on: "task_020")
            }
            try await settle(0.8)
            env.toasts.dismiss()
            try await settle(0.1)

            let window = shell.hostingView.window!
            let content = shell.hostingView.convert(shell.hostingView.bounds, to: nil)
            var record: [String: Any] = [
                "scene": scene.rawValue, "spec": scene.specRef, "source": "app", "commit": commit,
                "screen": String(describing: controller.nav.screen), "sheet": controller.nav.sheet.map { String(describing: $0) } ?? "",
                "artifactAccess": controller.artifactAccess.mapValues { String(describing: $0) },
                "detailInlineActions": controller.detail("task_013")?.inlineActions.map { $0.label(agent: nil) } ?? [],
                "archiveRows": controller.archiveRows.map { ["id": $0.id, "hasResult": $0.hasResult] },
                "opened": system.opened.map(\.path), "revealed": system.revealed.map(\.path),
                "popover_content": ["x": content.minX, "y": window.frame.height - content.maxY, "width": content.width, "height": content.height],
            ]
            for (k, v) in extra { record[k] = v }
            if let image = UISnapshotHarness.capture(windowNumber: window.windowNumber),
               let png = image.representation(using: .png, properties: [:]) {
                try png.write(to: path("app-raw/\(scene.rawValue).popover.png"))
                let scale = Double(image.pixelsWide) / max(window.frame.width, 1)
                let px = CGRect(x: content.minX * scale, y: (window.frame.height - content.maxY) * scale,
                                width: content.width * scale, height: content.height * scale)
                if let cg = image.cgImage, let cropped = cg.cropping(to: px) {
                    let rep = NSBitmapImageRep(cgImage: cropped)
                    if let cpng = rep.representation(using: .png, properties: [:]) {
                        try cpng.write(to: path("\(scene.rawValue).popover.png"))
                        record["content"] = ["file": "\(scene.rawValue).popover.png", "width": rep.pixelsWide, "height": rep.pixelsHigh]
                    }
                }
            } else {
                record["captureError"] = "CGWindowListCreateImage returned nil"
            }
            records.append(record)
        }
        try JSONSerialization.data(withJSONObject: records, options: [.prettyPrinted, .sortedKeys]).write(to: path("scenes.json"))
        shell.close()
        func pump(_ seconds: TimeInterval) { RunLoop.main.run(until: Date().addingTimeInterval(seconds)) }
        for _ in 0..<100 where shell.isShown { pump(0.05) }
        anchorWindow.orderOut(nil)
        backdrop.orderOut(nil)
    }

    // MARK: - Fixtures（由金样例改字段，不含真实用户数据）

    static let md = ArtifactMeta(id: "art_harness_md", round: 1, name: "checklist.md", size: 2048, sha256: "",
                                 uti: "net.daringfireball.markdown", openPolicy: .preview, missing: false)
    static let sh = ArtifactMeta(id: "art_harness_sh", round: 1, name: "deploy.sh", size: 512, sha256: "",
                                 uti: "public.shell-script", openPolicy: .revealOnly, missing: false)
    static let missing = ArtifactMeta(id: "art_harness_missing", round: 1, name: "notes.txt", size: 96, sha256: "",
                                      uti: "public.plain-text", openPolicy: .preview, missing: true)

    /// 返工第 2 轮，带第 1 轮的提交（可预览的 Markdown、只在访达显示的脚本、一个缺失的文件）。
    static func reworkWithResult(_ t: UISnapshotFixtures.Templates) -> ItemView {
        var it = UISnapshotFixtures.rework(t)
        var sub = t.submission
        sub.round = 1; sub.summary = "已整理 12 项检查，附清单和部署脚本。"; sub.by = it.executor ?? sub.by
        sub.artifacts = [md, sh, missing]
        it.submissions = [sub]
        return it
    }

    /// 已闭环（accepted），第 1 轮提交带同一个 Markdown 文件。
    static func doneWithResult(_ t: UISnapshotFixtures.Templates, now: Date = Date()) -> ItemView {
        var it = UISnapshotFixtures.awaitingReview(t, id: "task_020")
        it.state = .done; it.group = .done; it.holder = nil; it.title = "入职指南已生成"
        it.closeReason = .accepted
        it.closedAt = Time(now.addingTimeInterval(-3600))
        it.submissions = it.submissions.map { sub in var s = sub; s.artifacts = [md]; return s }
        it.timeline = [
            TimelineEvent(seq: 1, at: Time(now.addingTimeInterval(-7200)), actor: "source:src_feishu", type: .itemCreated, text: "收到飞书消息", data: [:]),
            TimelineEvent(seq: 2, at: Time(now.addingTimeInterval(-3700)), actor: "agent:\(it.executor?.id ?? "")", type: .taskSubmitted, text: "Cindy 提交成果", data: [:]),
            TimelineEvent(seq: 3, at: Time(now.addingTimeInterval(-3600)), actor: "user", type: .itemAccepted, text: "你确认完成，事项已闭环", data: [:]),
        ]
        return it
    }

    /// 基础列表，把 task_013 换成带提交的返工事项。
    static func snapshot(_ t: UISnapshotFixtures.Templates, rework: ItemView) -> LoopbackSnapshot {
        let base = UISnapshotFixtures.snapshot(t, fixture: .rework)
        var items = base.items
        items[rework.id] = UISnapshotFixtures.shift(rework, to: Date())
        return LoopbackSnapshot(rev: base.rev, counts: base.counts, items: items, clients: base.clients, sources: base.sources,
                                routes: base.routes, settings: base.settings, service: base.service, log: base.log)
    }

    @MainActor private func repoRoot() -> URL {
        var root = URL(fileURLWithPath: #filePath)
        while !FileManager.default.fileExists(atPath: root.appendingPathComponent("server/testdata/protocol/types/ItemView.full.json").path),
              root.path != "/" {
            root.deleteLastPathComponent()
        }
        return root
    }

    @MainActor private func harnessEnvironment(templates: UISnapshotFixtures.Templates, sender: HarnessSender,
                                               system: HarnessSystem) throws -> AppEnvironment {
        let model = UISnapshotFixtures.model(templates, fixture: .rework)
        model.noteServerVersion("harness")
        let paths = LoopbackPaths(dataDir: "/test/data", socketPath: "/test/socket", uiTokenPath: "/test/token")
        return AppEnvironment(model: model, client: LoopbackAppClient(options: .init(paths: paths, clientVersion: "2"), model: model))
    }
}

/// 只回答 `items.get`、`items.archive`、`items.artifact_path`；其他方法（任何变更）都报错。
private actor HarnessSender: PopoverCommandSending {
    var paths: [String: String] = [:]
    var archive: [ItemView] = []
    var items: [ItemView] = []

    func set(paths: [String: String]? = nil, archive: [ItemView]? = nil, items: [ItemView]? = nil) {
        if let paths { self.paths = paths }
        if let archive { self.archive = archive }
        if let items { self.items = items }
    }

    func send<P: Codable & Sendable & Equatable, R: Codable & Sendable & Equatable>(
        _ method: MethodName, params: P, as resultType: R.Type
    ) async throws -> R {
        let data = try JSONEncoder().encode(params)
        let result: any Encodable
        switch method {
        case .itemsArtifactPath:
            let p = try JSONDecoder().decode(ItemsArtifactPathParams.self, from: data)
            guard let file = paths[p.artifactID] else { throw ProtocolError(code: .notFound, message: "成果文件缺失") }
            result = ItemsArtifactPathResult(path: file, openPolicy: file.hasSuffix(".sh") ? .revealOnly : .preview)
        case .itemsGet:
            let p = try JSONDecoder().decode(ItemsGetParams.self, from: data)
            guard let item = items.first(where: { $0.id == p.itemID }) else { throw ProtocolError(code: .notFound, message: "") }
            result = ItemsGetResult(item: item)
        case .itemsArchive:
            result = ItemsArchiveResult(items: archive, next: nil)
        default:
            throw RPCChannelError.cancelled
        }
        return try JSONDecoder().decode(R.self, from: JSONEncoder().encode(result))
    }
}

/// 成果按钮只记录，不调用 NSWorkspace；`isReadable` / `requiresReveal` 按真实文件判断。
@MainActor
private final class HarnessSystem: PopoverPreferenceStore, ResumeSystem, ArtifactSystem {
    var preferences: [String: Bool] = [:]
    var opened: [URL] = []
    var revealed: [URL] = []

    func bool(forKey key: String) -> Bool? { preferences[key] }
    func set(_ value: Bool, forKey key: String) { preferences[key] = value }
    func directoryExists(_ path: String) -> Bool { false }
    func writeCommandFile(_ contents: String) throws -> URL { throw CocoaError(.fileWriteUnknown) }
    func openInTerminal(_ file: URL) throws {}
    func scheduleRemoval(_ file: URL, after seconds: TimeInterval) {}
    func open(_ url: URL) {}
    func isReadable(_ file: URL) -> Bool { FileManager.default.isReadableFile(atPath: file.path) }
    func requiresReveal(_ file: URL) -> Bool { ArtifactPolicy.revealOnlyExtensions.contains(file.pathExtension.lowercased()) }
    func openWithDefaultApp(_ file: URL) { opened.append(file) }
    func revealInFinder(_ file: URL) { revealed.append(file) }
}
