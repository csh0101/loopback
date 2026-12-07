import AppKit
import CryptoKit
import Foundation
import QuartzCore
import SwiftUI
import Testing
import LoopbackClient
@testable import LoopbackApp

private enum IconScene: String, CaseIterable {
    case galleryConnected = "gallery-connected"
    case galleryOffline = "gallery-offline"
    case galleryError = "gallery-error"
    case galleryUnconfigured = "gallery-unconfigured"
    case galleryDisabled = "gallery-disabled"
    case galleryStale = "gallery-stale"
    case feishuDetail = "feishu-detail"
    case feishuDetailError = "feishu-detail-error"
    case agentDetailOffline = "agent-detail-offline"
    case routeSelected = "route-selected"
    case routeUnselected = "route-unselected"
    case routeOffline = "route-offline"

    var section: SettingsSection {
        switch self {
        case .routeSelected, .routeUnselected, .routeOffline: .agents
        default: .connectors
        }
    }
}

/// Agent 品牌图标证据视图只复用生产图标组件；浅色背景不表示设置窗口新增浅色主题。
private struct IconEvidenceMatrixView: View {
    let light: Bool
    let sizes: [CGFloat] = [16, 20, 24, 28, 32, 48]
    static let width: CGFloat = 760
    static let height: CGFloat = 640
    /// 前后对比用的标题覆盖：同一生产组件、同一份代码，只换 Brand/Cindy.png 资源时，用环境变量标明这一轮是“前”还是“后”。
    var titleOverride: String? = nil

    private var label: Color { light ? Color(hex: 0x17243B) : Color(hex: 0xF5F5F7) }
    private var secondary: Color { light ? Color(hex: 0x5E6470) : Color(hex: 0xA9A9B3) }

    var body: some View {
        VStack(alignment: .leading, spacing: 15) {
            Text(titleOverride ?? "B · 飞书与 Agent 正式品牌图标")
                .font(.system(size: 20, weight: .semibold)).foregroundStyle(label)
            Text("生产调用 28pt；其余尺寸用于缩放检查。Cindy 使用官方 1024px 原件，显示辨识度仍须逐尺寸真实看图。")
                .font(.system(size: 12)).foregroundStyle(secondary)
            row("飞书") { SettingsFeishuIcon(size: $0) }
            row("Cindy") { SettingsAgentBrandIcon(clientName: "cindy", fallbackLetter: "C", size: $0) }
            row("Codex") { SettingsAgentBrandIcon(clientName: "codex", fallbackLetter: "Cx", size: $0) }
            row("Claude Code") { SettingsAgentBrandIcon(clientName: "claude-code", fallbackLetter: "CC", size: $0) }
            row("Dsh") { SettingsAgentBrandIcon(clientName: "dsh", fallbackLetter: "Dsh", size: $0) }
            VStack(alignment: .leading, spacing: 8) {
                Text("28pt 状态").font(.system(size: 12, weight: .semibold)).foregroundStyle(secondary)
                HStack(spacing: 22) {
                    state("正常") { SettingsAgentBrandIcon(clientName: "cindy", fallbackLetter: "C") }
                    state("离线") { SettingsAgentBrandIcon(clientName: "cindy", fallbackLetter: "C", dimmed: true) }
                    state("选中") {
                        SettingsAgentBrandIcon(clientName: "cindy", fallbackLetter: "C")
                            .padding(3)
                            .background(RoundedRectangle(cornerRadius: 8).fill(Color(hex: 0x0071E3).opacity(0.18)))
                    }
                    state("禁用") { SettingsAgentBrandIcon(clientName: "cindy", fallbackLetter: "C").opacity(0.55) }
                    HStack(spacing: 8) {
                        SettingsFeishuIcon()
                        Text("需要处理").font(.system(size: 12)).foregroundStyle(light ? Color(hex: 0x9A6700) : Color(hex: 0xFFD60A))
                    }
                }
            }
            Text("离线只去色并降透明度，品牌形状仍须可辨认。错误继续由状态文字和按钮表达；菜单栏不参与本次资源复用。")
                .font(.system(size: 11)).foregroundStyle(secondary)
        }
        .padding(24)
        // 640 高：五条尺寸行 + 28pt 状态行（正常／离线／选中／禁用／错误）必须完整落在截图里；500 时状态行会被裁掉。
        .frame(width: 760, height: IconEvidenceMatrixView.height, alignment: .topLeading)
        .background(light ? Color(hex: 0xE7E9EE) : Color(hex: 0x141B27))
        .environment(\.popoverPalette, .standard)
        .preferredColorScheme(light ? .light : .dark)
    }

    private func row<Content: View>(_ title: String, @ViewBuilder icon: @escaping (CGFloat) -> Content) -> some View {
        HStack(spacing: 16) {
            Text(title).font(.system(size: 13, weight: .medium)).foregroundStyle(label).frame(width: 84, alignment: .leading)
            ForEach(sizes, id: \.self) { size in
                VStack(spacing: 5) {
                    icon(size)
                    Text("\(Int(size))").font(.system(size: 10)).foregroundStyle(secondary)
                }
                .frame(width: 64)
            }
        }
    }

    private func state<Content: View>(_ title: String, @ViewBuilder icon: () -> Content) -> some View {
        VStack(spacing: 6) {
            icon().frame(width: 36, height: 36)
            Text(title).font(.system(size: 10)).foregroundStyle(secondary)
        }
    }
}

@Suite("Agent 品牌图标真实预览 harness", .serialized)
struct IconSnapshotHarness {
    @Test("生产设置窗口与图标尺寸／背景矩阵")
    @MainActor func captureIcons() async throws {
        let environment = ProcessInfo.processInfo.environment
        guard let dir = environment["LOOPBACK_ICON_SNAPSHOT_DIR"] else { return }
        _ = NSApplication.shared
        _ = try #require(BrandResources.feishuImage)
        for resource in AgentBrandIconResource.allCases {
            _ = try #require(BrandResources.agentImage(named: resource.rawValue), "缺少 \(resource.fileName).png")
        }
        var agentIconHashes: [String: String] = [:]
        for resource in AgentBrandIconResource.allCases {
            let url = try #require(Bundle.module.url(forResource: resource.fileName, withExtension: "png", subdirectory: "Brand"))
            agentIconHashes[resource.rawValue] = try sha256(url)
        }
        let fm = FileManager.default
        let out = URL(fileURLWithPath: dir, isDirectory: true)
        try fm.createDirectory(at: out, withIntermediateDirectories: true)
        let root = repoRoot()
        let templates = try UISnapshotFixtures.loadTemplates(root: root)
        let initial = UISnapshotFixtures.snapshot(templates, fixture: .base)
        let model = LoopbackModel()
        model.replace(with: initial)
        model.noteServerVersion("icon-harness")
        let paths = LoopbackPaths(dataDir: "/test/data", socketPath: "/test/socket", uiTokenPath: "/test/token")
        let env = AppEnvironment(model: model, client: LoopbackAppClient(options: .init(paths: paths, clientVersion: "2"), model: model))
        env.toasts.autoDismiss = false
        let controller = SettingsController(env: env)
        let settings = SettingsWindowController(env: env, section: .connectors, controller: controller) {}
        let window = try #require(settings.window)
        // 关掉“窗口出现”的缩放动画：本 harness 不跑 NSApp.run()，只转 RunLoop，窗口服务器上的出现动画不会收尾，
        // 窗口会停在约 0.98 倍（760×552 的窗被报成 744×540），CGWindowListCreateImage 跟着缩，证据就不是 760×520 了。
        // 这是取证侧设置；真实 App 跑完整事件循环，动画正常结束。captureWindow 还会核对窗口服务器报的 bounds。
        window.animationBehavior = .none
        window.setFrameOrigin(NSPoint(x: 60, y: 160))
        window.orderFrontRegardless()
        env.isSettingsOpen = true
        defer { window.orderOut(nil) }

        let screen = try #require(NSScreen.main)
        let commit = environment["LOOPBACK_UI_COMMIT"] ?? "unknown"
        let selected = (environment["LOOPBACK_ICON_SCENES"] ?? "")
            .split(separator: ",").map { $0.trimmingCharacters(in: .whitespaces) }
        let scenes = IconScene.allCases.filter { selected.isEmpty || selected.contains($0.rawValue) }
        var records: [[String: Any]] = []

        for scene in scenes {
            model.replace(with: fixture(templates, scene: scene))
            model.setConnectionState(.connected)
            controller.backToGallery()
            controller.connectorQuery = ""
            controller.connectorCategory = .all
            controller.selectAgent(nil)
            controller.clearRouteSelection()
            settings.select(scene.section)

            switch scene {
            case .feishuDetail, .feishuDetailError:
                controller.open(.feishu)
            case .agentDetailOffline:
                controller.open(.agent(clientID: UISnapshotFixtures.cindyID))
            case .routeSelected:
                controller.selectAgent(UISnapshotFixtures.cindyID)
                _ = controller.endpointTapped(.agent(UISnapshotFixtures.cindyID))
            case .routeOffline:
                controller.selectAgent(UISnapshotFixtures.codexID)
            case .galleryDisabled:
                break
            default:
                break
            }
            try await settle(1.0)
            // 滚动位置是场景的一部分：disabled 看底部的「即将支持」行，其余都从顶部截，避免继承上一个场景的滚动位置。
            var scrollEvidence = "not-requested"
            if scene == .galleryDisabled {
                scrollEvidence = scrollSettings(window, toBottom: true) ? "bottom" : "FAIL"
            } else {
                scrollEvidence = scrollSettings(window, toBottom: false) ? "top" : "FAIL"
            }
            try await settle(0.2)
            if scene == .galleryStale {
                model.setConnectionState(.notRunning)
                model.markDisconnected()
                try await settle(0.3)
            }
            env.toasts.dismiss()
            try await settle(0.1)

            let content = window.contentLayoutRect
            let file = "\(scene.rawValue).png"
            let fileURL = out.appendingPathComponent(file)
            let size = try captureWindow(window, rect: content, to: fileURL)
            let digest = try sha256(fileURL)
            let snapshot = model.snapshot
            let feishuStatus = snapshot.sources[SettingsConnectorBuilder.feishuSourceID]?.sourceStatus?.rawValue ?? "missing"
            let detail: String
            switch controller.connectorDetail {
            case .feishu: detail = "feishu"
            case .folo: detail = "folo"
            case .cli(let sourceID, _): detail = "cli:\(sourceID)"
            case .agent(let id): detail = "agent:\(id)"
            case nil: detail = "gallery"
            }
            records.append([
                "scene": scene.rawValue, "file": file, "width": size.width, "height": size.height, "sha256": digest,
                "pointWidth": 760, "pointHeight": 520,
                "scale": screen.backingScaleFactor, "method": "生产 SettingsWindowController + CGWindowListCreateImage + CGImage.cropping",
                "commit": commit, "section": scene.section.rawValue, "detail": detail,
                "selectedAgentID": controller.selectedAgentID ?? NSNull(),
                "selectedEndpoint": controller.routeGraph.selected.map { String(describing: $0) } ?? NSNull(),
                "feishuStatus": feishuStatus,
                "cindyOnline": snapshot.clients[UISnapshotFixtures.cindyID]?.online ?? NSNull(),
                "codexOnline": snapshot.clients[UISnapshotFixtures.codexID]?.online ?? NSNull(),
                "galleryDimmed": controller.gallery.connected.filter(\.dimmed).map(\.name),
                "stale": model.isStale,
                "scroll": scrollEvidence,
            ])
        }

        // 交叉验证用：让最后一个场景的窗口多停几秒，好让 cua-driver 按 pid 截同一个窗口（只截，不点）。
        if let hold = environment["LOOPBACK_ICON_HOLD_SECONDS"], let seconds = Double(hold), seconds > 0 {
            try await settle(seconds)
        }

        // 同一生产图标组件的深色／浅色矩阵。window 文件保留屏幕原生倍数；1x／2x 是明确标注的离屏渲染。
        for light in [false, true] {
            let name = light ? "light" : "dark"
            let view = IconEvidenceMatrixView(light: light, titleOverride: environment["LOOPBACK_ICON_MATRIX_LABEL"])
            let mw = IconEvidenceMatrixView.width, mh = IconEvidenceMatrixView.height
            let matrixWindow = NSWindow(contentRect: NSRect(x: 90, y: 120, width: mw, height: mh),
                                        styleMask: [.borderless], backing: .buffered, defer: false)
            matrixWindow.isReleasedWhenClosed = false
            matrixWindow.animationBehavior = .none
            let hosting = NSHostingView(rootView: view)
            hosting.frame = NSRect(x: 0, y: 0, width: mw, height: mh)
            hosting.wantsLayer = true
            matrixWindow.contentView = hosting
            matrixWindow.orderFrontRegardless()
            try await settle(0.4)
            let native = out.appendingPathComponent("icon-matrix-\(name)-window.png")
            let nativeSize = try captureWindow(matrixWindow, rect: NSRect(x: 0, y: 0, width: mw, height: mh), to: native)
            let oneX = out.appendingPathComponent("icon-matrix-\(name)-1x.png")
            let size1x = try render(view: hosting, scale: 1, to: oneX)
            let twoX = out.appendingPathComponent("icon-matrix-\(name)-2x.png")
            let size2x = try render(view: hosting, scale: 2, to: twoX)
            records.append([
                "scene": "icon-matrix-\(name)", "file": native.lastPathComponent,
                "width": nativeSize.width, "height": nativeSize.height, "sha256": try sha256(native),
                "scale": screen.backingScaleFactor, "method": "生产图标组件 + CGWindowListCreateImage（屏幕原生倍数）",
                "pointWidth": mw, "pointHeight": mh,
                "file1x": oneX.lastPathComponent, "width1x": size1x.width, "height1x": size1x.height, "sha2561x": try sha256(oneX),
                "method1x": "NSHostingView.layer.render(in:) @1x（离屏）",
                "file2x": twoX.lastPathComponent, "width2x": size2x.width, "height2x": size2x.height, "sha2562x": try sha256(twoX),
                "method2x": "NSHostingView.layer.render(in:) @2x（离屏 2 倍补充，不是 2 倍屏截图）",
            ])
            matrixWindow.orderOut(nil)
        }

        let manifest: [String: Any] = [
            "schema": "loopback-icon-evidence/1", "commit": commit, "source": "IconSnapshotHarness",
            "sourceTree": environment["LOOPBACK_SOURCE_TREE"] ?? "unknown",
            "sourceDirty": (environment["LOOPBACK_SOURCE_DIRTY"] ?? "1") == "1",
            // git write-tree 只覆盖已跟踪文件；未跟踪的品牌 PNG 由 sourceWorktreeFingerprint（含未跟踪文件的内容哈希）覆盖。
            "sourceWorktreeFingerprint": environment["LOOPBACK_SOURCE_WORKTREE_FP"] ?? "unknown",
            "designCurrentHash": environment["LOOPBACK_DESIGN_HASH"] ?? "unknown",
            "feishuSHA256": environment["LOOPBACK_FEISHU_SHA"] ?? "unknown",
            "agentIconResources": AgentBrandIconResource.allCases.map(\.rawValue),
            "agentIconMapping": "ClientView.name",
            "agentIconSHA256": agentIconHashes,
            "cindyAvatarSourcePixels": 1024,
            "cindyAvatarSourceBytes": 1542691,
            "cindyUserReferenceSHA256": "c749f73fadba8a0022c9cb67ea5f14197790b25c833c3ca319d457d1484b76c6",
            // 小尺寸真实看图的结论不在 manifest 里，在 visual-observations.json；这里只记“已做/未做”的指针，由 icon-evidence.sh 传入。
            "cindySmallSizeReview": environment["LOOPBACK_CINDY_SMALL_SIZE_REVIEW"] ?? "REQUIRED_WORKER_B_REAL_IMAGE_REVIEW",
            "appIconSHA256": environment["LOOPBACK_APP_ICON_SHA"] ?? "unknown",
            "host": ProcessInfo.processInfo.hostName, "screenScale": screen.backingScaleFactor,
            "productionIconSize": 28, "appLaunched": false, "daemonContacted": false,
            "lightModeBoundary": "浅色仅为图标组件背景压力测试；生产设置窗口仍固定深色",
            "scenes": records,
            "finishedAt": ISO8601DateFormatter().string(from: Date()),
        ]
        try JSONSerialization.data(withJSONObject: manifest, options: [.prettyPrinted, .sortedKeys]).write(to: out.appendingPathComponent("manifest.json"))
        print("B icon evidence: \(records.count) entries at \(dir)")
    }

    @MainActor private func fixture(_ t: UISnapshotFixtures.Templates, scene: IconScene) -> LoopbackSnapshot {
        let base = UISnapshotFixtures.snapshot(t, fixture: .base)
        var clients = base.clients
        var sources = base.sources
        // 本 harness 自带 Claude Code／Dsh，避免把品牌图标资源耦合进共享快照夹具。
        if clients["claude-code"] == nil {
            var claude = t.clientAgent
            claude.id = "cli_icon_claude_code"; claude.name = "claude-code"
            claude.displayName = "Claude Code"; claude.letter = "CC"
            claude.online = true; claude.heldCount = 0; claude.trackedOpenCount = 0
            claude.createdAt = Time(Date().addingTimeInterval(-86400)); claude.approvedAt = Time(Date().addingTimeInterval(-86300))
            clients["claude-code"] = claude
        }
        if clients["dsh"] == nil {
            var dsh = t.clientAgent
            dsh.id = "cli_icon_dsh"; dsh.name = "dsh"
            dsh.displayName = "Dsh"; dsh.letter = "Dsh"
            dsh.online = true; dsh.heldCount = 0; dsh.trackedOpenCount = 0
            dsh.createdAt = Time(Date().addingTimeInterval(-86400)); dsh.approvedAt = Time(Date().addingTimeInterval(-86300))
            clients["dsh"] = dsh
        }
        if [.galleryOffline, .agentDetailOffline].contains(scene), var cindy = clients[UISnapshotFixtures.cindyID] {
            cindy.online = false
            cindy.lastSeenAt = Time(Date().addingTimeInterval(-3600))
            clients[UISnapshotFixtures.cindyID] = cindy
        }
        if var feishu = sources[SettingsConnectorBuilder.feishuSourceID] {
            if scene == .galleryError || scene == .feishuDetailError {
                feishu.status = SourceStatus.error.rawValue
                feishu.statusMessage = "合成连接错误"
            }
            if scene == .galleryUnconfigured {
                feishu.status = SourceStatus.unconfigured.rawValue
                feishu.routable = false
            }
            sources[SettingsConnectorBuilder.feishuSourceID] = feishu
        }
        return LoopbackSnapshot(rev: base.rev, counts: base.counts, items: base.items, clients: clients, sources: sources,
                                routes: base.routes, settings: base.settings, service: base.service, log: base.log)
    }

    @MainActor private func settle(_ seconds: TimeInterval) async throws {
        let deadline = Date().addingTimeInterval(seconds)
        while Date() < deadline { try await Task.sleep(for: .milliseconds(50)) }
    }

    @MainActor private func captureWindow(_ window: NSWindow, rect: NSRect, to url: URL) throws -> NSSize {
        // 窗口服务器认定的尺寸必须和 AppKit 的 frame 一致，否则截图像素会被整体缩放（见 animationBehavior 的说明）。
        if let info = CGWindowListCopyWindowInfo([.optionIncludingWindow], CGWindowID(window.windowNumber)) as? [[String: Any]],
           let b = info.first?[kCGWindowBounds as String] as? NSDictionary {
            let server = CGSize(width: (b["Width"] as? CGFloat) ?? 0, height: (b["Height"] as? CGFloat) ?? 0)
            if abs(server.width - window.frame.width) > 0.5 || abs(server.height - window.frame.height) > 0.5 {
                throw IconHarnessError.windowServerScaleMismatch(server: server, frame: window.frame.size)
            }
        }
        guard let image = UISnapshotHarness.capture(windowNumber: window.windowNumber), let cg = image.cgImage else {
            throw IconHarnessError.captureFailed
        }
        let scale = Double(image.pixelsWide) / max(window.frame.width, 1)
        let crop = CGRect(x: rect.minX * scale, y: (window.frame.height - rect.maxY) * scale,
                          width: rect.width * scale, height: rect.height * scale)
        guard let content = cg.cropping(to: crop) else { throw IconHarnessError.captureFailed }
        let rep = NSBitmapImageRep(cgImage: content)
        guard let png = rep.representation(using: .png, properties: [:]) else { throw IconHarnessError.captureFailed }
        try png.write(to: url)
        return NSSize(width: rep.pixelsWide, height: rep.pixelsHigh)
    }

    @MainActor private func sha256(_ url: URL) throws -> String {
        SHA256.hash(data: try Data(contentsOf: url)).map { String(format: "%02x", $0) }.joined()
    }

    @MainActor @discardableResult
    private func render(view: NSView, scale: CGFloat, to url: URL) throws -> NSSize {
        view.layoutSubtreeIfNeeded()
        guard let layer = view.layer else { throw IconHarnessError.renderFailed }
        // 只放大 CGContext 会把 1x layer 位图放大；同步整棵 layer 树的 contentsScale 才是真 2x。
        func setContentsScale(_ layer: CALayer) {
            layer.contentsScale = scale
            layer.sublayers?.forEach { setContentsScale($0) }
        }
        setContentsScale(layer)
        let width = Int(view.bounds.width * scale), height = Int(view.bounds.height * scale)
        guard let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: width, pixelsHigh: height,
                                         bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
                                         colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0),
              let context = NSGraphicsContext(bitmapImageRep: rep) else { throw IconHarnessError.renderFailed }
        let cg = context.cgContext
        // AppKit layer 的 y 轴与 PNG 位图相反；显式翻转，避免 2x 证据上下倒置。
        cg.translateBy(x: 0, y: view.bounds.height * scale)
        cg.scaleBy(x: scale, y: -scale)
        layer.render(in: cg)
        context.flushGraphics()
        guard let png = rep.representation(using: .png, properties: [:]) else { throw IconHarnessError.renderFailed }
        try png.write(to: url)
        return NSSize(width: rep.pixelsWide, height: rep.pixelsHigh)
    }

    @MainActor private func scrollSettings(_ window: NSWindow, toBottom: Bool) -> Bool {
        guard let root = window.contentViewController?.view else { return false }
        var found: NSScrollView?
        func walk(_ view: NSView) {
            if let scroll = view as? NSScrollView, scroll.hasVerticalScroller { found = scroll }
            for child in view.subviews { walk(child) }
        }
        walk(root)
        guard let scroll = found, let document = scroll.documentView else { return false }
        // 顶部要停在 contentInsets 之上（y = -insets.top）：滚到 0 会把「连接应用」标题顶出内容区上沿，被裁掉半个字。
        let top = -scroll.contentInsets.top
        let y = toBottom ? max(top, document.bounds.height - scroll.contentView.bounds.height + scroll.contentInsets.bottom) : top
        scroll.contentView.scroll(to: NSPoint(x: 0, y: y))
        scroll.reflectScrolledClipView(scroll.contentView)
        return true
    }

    @MainActor private func repoRoot() -> URL {
        var root = URL(fileURLWithPath: #filePath)
        while !FileManager.default.fileExists(atPath: root.appendingPathComponent("server/testdata/protocol/types/ItemView.full.json").path), root.path != "/" {
            root.deleteLastPathComponent()
        }
        return root
    }
}

private enum IconHarnessError: Error {
    case captureFailed, renderFailed
    case windowServerScaleMismatch(server: CGSize, frame: CGSize)
}
