import AppKit
import Foundation
import Testing
import LoopbackClient
@testable import LoopbackApp

/// 视觉对照用的预览 harness，不是断言测试。只有设置 `LOOPBACK_UI_SNAPSHOT_DIR` 时才显示真实的 Popover 与设置窗口
/// （和生产里 P17 外壳同一个 `ShellPopoverController` / `SettingsWindowController`），按 `UISnapshotScene` 逐个场景切换，
/// 每个场景写一份元数据，等外部截图完再进下一个：
///
///     LOOPBACK_UI_SNAPSHOT_DIR=/abs/dir swift test --skip-build --filter UISnapshotHarness
///
/// 场景 ID 与 `IMPLEMENTATION_PLAN.md` / `design/current/scenes.json` 同名（第一批 12 个，见 `UISnapshotScene`）。
/// `LOOPBACK_UI_SCENES=popover-list,settings-agents` 只跑子集；缺省全部。
///
/// 每进入一个场景：替换合成模型（`UISnapshotFixtures`，金样例解码后改字段，不含真实用户数据）、重置导航、执行场景动作、
/// 等 0.9 秒让 SwiftUI 刷新，然后写 `<dir>/state.txt`（场景 ID）、追加 `<dir>/scenes.jsonl` 一行（场景、目标窗口、
/// 窗口号、内容区、缩放、fixture、动作），并按下面两种方式之一截图：
///
/// - `LOOPBACK_UI_SELFCAPTURE=1`：harness 自己用 `CGWindowListCreateImage(.optionIncludingWindow, .boundsIgnoreFraming)`
///   按窗口号截目标窗口，存 `<dir>/app-raw/<场景>.<popover|settings>.png`，原生分辩率，不经任何外部工具。配
///   `LOOPBACK_UI_AUTO_ADVANCE=1` 时不再等外部 `next`，截完直接进下一个。
/// - 否则沿用文件协议：等 `<dir>/next` 出现才进下一个；看到 `<dir>/done` 立即收起；超过 `LOOPBACK_UI_SNAPSHOT_TIMEOUT`
///   秒（默认 120）也收起。`<dir>/windows.json` 是最近一个场景的窗口信息，给 cua-driver 绑定 `pid` / `window_id`。
///
/// 不启动 App、不连接服务。Popover 是 §11.2 的 372×424；设置窗口用生产尺寸 760×520（`SettingsWindowController.contentSize`），
/// `LOOPBACK_UI_SETTINGS_WIDTH=720` 可切回旧原型对照尺寸（只作历史对照）。默认在两个窗口后面铺原型深色桌面
/// `--desk-bg` #141b27 的底窗（`LOOPBACK_UI_SNAPSHOT_BACKDROP=0` 关掉），材质糊的是已知颜色。
///
/// 这个进程不是带 bundle 的 App，系统的外部无障碍接口读不到它的窗口树；场景切换不走外部点击，而是 harness 直接持有
/// `PopoverController` 经 `ShellPopoverController(env:controller:)` 注入后调用。路由图的「选中智能体」用进程内的
/// 无障碍树找按钮并 `accessibilityPerformPress()`，找不到就只截连线、元数据记 `agentSelected=false`。
@Suite("UI 预览 harness", .serialized)
struct UISnapshotHarness {
    @Test("按场景显示 Popover 与设置窗口供截图")
    @MainActor func showWindows() async throws {
        let environment = ProcessInfo.processInfo.environment
        guard let dir = environment["LOOPBACK_UI_SNAPSHOT_DIR"] else { return }
        let timeout = TimeInterval(environment["LOOPBACK_UI_SNAPSHOT_TIMEOUT"] ?? "") ?? 120
        let showsBackdrop = environment["LOOPBACK_UI_SNAPSHOT_BACKDROP"] != "0"
        let selfCapture = environment["LOOPBACK_UI_SELFCAPTURE"] == "1"
        let autoAdvance = environment["LOOPBACK_UI_AUTO_ADVANCE"] == "1"
        let settingsWidth = CGFloat(Double(environment["LOOPBACK_UI_SETTINGS_WIDTH"] ?? "") ?? 0)
        let commit = environment["LOOPBACK_UI_COMMIT"] ?? "unknown"
        let scenes = UISnapshotScene.parse(environment["LOOPBACK_UI_SCENES"] ?? "")
        _ = NSApplication.shared
        let fm = FileManager.default
        try fm.createDirectory(atPath: dir, withIntermediateDirectories: true)
        if selfCapture { try fm.createDirectory(atPath: dir + "/app-raw", withIntermediateDirectories: true) }
        func path(_ name: String) -> URL { URL(fileURLWithPath: dir).appendingPathComponent(name) }
        for name in ["ready", "done", "next", "state.txt", "windows.json", "scenes.jsonl", "ax-tree.txt"] { try? fm.removeItem(at: path(name)) }
        try Data("ready\n".utf8).write(to: path("ready"))

        let root = repoRoot()
        let templates = try UISnapshotFixtures.loadTemplates(root: root)
        let sender = UISnapshotHarnessSender()
        let system = UISnapshotHarnessSystem(readableRoot: URL(fileURLWithPath: dir))
        let env = try harnessEnvironment(templates: templates, sender: sender, system: system)
        let screen = NSScreen.main!
        let visible = screen.visibleFrame
        let scale = screen.backingScaleFactor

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
        let controller = PopoverController(model: env.model, runner: .init(sender: sender, retryDelays: [.zero]),
                                           prefs: system, resumeSystem: system, artifactSystem: system)
        controller.rowFadeDuration = .zero
        let shell = ShellPopoverController(env: env, controller: controller)
        shell.show(from: anchor)
        try await settle(0.6)
        // cua-driver 截带阴影的 Popover 时会把阴影范围一起截再缩到窗口尺寸；要看 1:1 像素时关掉阴影。
        if environment["LOOPBACK_UI_SNAPSHOT_POPOVER_SHADOW"] == "0" { shell.hostingView.window?.hasShadow = false }

        // 设置窗口：不激活本进程，只把窗口摆出来（`show(section:)` 会 NSApp.activate）。生产尺寸 760×520，不另外改。
        let settings = SettingsWindowController(env: env, section: .connectors) {}
        if let window = settings.window {
            if settingsWidth > 0, settingsWidth != SettingsWindowController.contentSize.width {
                let titleBar = window.contentView!.frame.height - window.contentLayoutRect.height
                window.setContentSize(NSSize(width: settingsWidth, height: SettingsWindowController.contentSize.height + titleBar))
                window.minSize = NSSize(width: settingsWidth, height: SettingsWindowStyle.minimumSize.height + titleBar)
            }
            window.setFrameOrigin(NSPoint(x: 60, y: 160))
            env.isSettingsOpen = true
            window.orderFrontRegardless()
        }
        let settingsHost = settings.window?.contentViewController?.view

        // W2 研究场景的真实临时文件与离线回答；全部写在截图目录，不涉及用户数据目录。
        let filesURL = URL(fileURLWithPath: dir).appendingPathComponent("files")
        try fm.createDirectory(at: filesURL, withIntermediateDirectories: true)
        try "# 合成研究备忘录\n\n这是 W2 截图 harness 的合成文件，不含真实来源内容。\n"
            .write(to: filesURL.appendingPathComponent("memo.md"), atomically: true, encoding: .utf8)
        try "[{\"source_key\":\"s1\",\"claim\":\"合成引文\"}]"
            .write(to: filesURL.appendingPathComponent("citations.json"), atomically: true, encoding: .utf8)
        await sender.configure(
            candidate: UISnapshotFixtures.researchCandidateDetail(),
            items: [UISnapshotFixtures.researchAwaitingReview(templates), UISnapshotFixtures.researchAccepted(templates)],
            paths: ["art_research_memo": filesURL.appendingPathComponent("memo.md").path,
                    "art_research_citations": filesURL.appendingPathComponent("citations.json").path])

        func pump(_ seconds: TimeInterval) { RunLoop.main.run(until: Date().addingTimeInterval(seconds)) }
        /// 让主线程真正让出：SwiftUI 端点坐标的 preference 回写是 `Task { @MainActor in centers = … }`，
        /// 只转 RunLoop 不够（见 SettingsRouteGraphViewTests），要 await 让主 actor 执行排队的任务，同时 RunLoop 也在转。
        func settle(_ seconds: TimeInterval) async throws {
            let deadline = Date().addingTimeInterval(seconds)
            while Date() < deadline { try await Task.sleep(for: .milliseconds(50)) }
        }
        func describe(_ window: NSWindow?) -> [String: Any] {
            guard let window else { return [:] }
            let frame = window.frame
            return ["windowNumber": window.windowNumber, "title": window.title,
                    "x": frame.minX, "y": screen.frame.maxY - frame.maxY, "width": frame.width, "height": frame.height]
        }
        func contentRect(_ window: NSWindow, of view: NSView) -> [String: Any] {
            let content = view.convert(view.bounds, to: nil)
            return ["x": content.minX, "y": window.frame.height - content.maxY, "width": content.width, "height": content.height]
        }

        // 进程内无障碍树找按钮并按下（路由图的智能体头像）。SwiftUI 的 Button 在进程内的 AX 树里是带 label 的元素，
        // `accessibilityPerformPress()` 等价于点它。走 `NSAccessibilityProtocol`（NSObject 的非正式协议）和
        // `NSAccessibilityElement` 两条路，哪个能强转成功用哪个。返回是否按下，以及遍历到的 (role | label) 清单；
        // 清单由调用方写进 ax-tree.txt，写不写得了都记进场景元数据，不用 try? 吞掉。
        func pressAgentChip(named name: String) -> (found: Bool, dump: String) {
            guard let root = settingsHost else { return (false, "(no settings hosting view)") }
            var found = false
            var seen: [String] = []
            func walk(_ node: Any, depth: Int) {
                guard depth < 80, !found else { return }
                var children: [Any] = []
                if let element = node as? NSAccessibilityProtocol {
                    let label = element.accessibilityLabel() ?? ""
                    let role = element.accessibilityRole()?.rawValue ?? "?"
                    seen.append("\(String(repeating: " ", count: depth))\(role) | \(label)")
                    if label.contains(name), element.accessibilityPerformPress() { found = true; return }
                    children = element.accessibilityChildren() ?? []
                } else if let element = node as? NSAccessibilityElement {
                    let label = element.accessibilityLabel() ?? ""
                    seen.append("\(String(repeating: " ", count: depth))\(element.accessibilityRole()?.rawValue ?? "?") | \(label)")
                    if label.contains(name), element.accessibilityPerformPress() { found = true; return }
                    children = element.accessibilityChildren() ?? []
                }
                for child in children { walk(child, depth: depth + 1) }
            }
            walk(root, depth: 1)
            return (found, seen.joined(separator: "\n"))
        }

        /// 把 AX 树转储落到 <dir>/ax-tree.txt；返回要写进场景元数据的结果（成功带行数，失败带错误）。
        func writeAXDump(_ dump: String, found: Bool) -> [String: Any] {
            let url = path("ax-tree.txt")
            var isDir: ObjCBool = false
            if fm.fileExists(atPath: url.path, isDirectory: &isDir), isDir.boolValue {
                // 以前版本的脚本曾把 ax-tree.txt 建成目录；这里显式删掉再写，不静默失败。
                do { try fm.removeItem(at: url) } catch { return ["written": false, "error": "cannot remove stale directory: \(error)"] }
            }
            do {
                try Data(dump.utf8).write(to: url)
                return ["written": true, "file": "ax-tree.txt", "lines": dump.split(separator: "\n").count, "agentSelected": found,
                        "note": found ? "已按下智能体头像" : "没找到可按的头像；这是进程内 AX 树的全部内容"]
            } catch {
                return ["written": false, "error": "\(error)", "agentSelected": found]
            }
        }

        /// 把 Popover 内容区里最深的纵向 NSScrollView 滚到顶或底（详情页比 424 高时，打回意见、成果在下面）。
        /// SwiftUI 的 ScrollView 在 AppKit 里就是 NSScrollView，这里只滚已有视图，不改生产代码。
        /// 详情页复用同一个 ScrollView，每个详情场景进来后都先回顶，否则会继承上一个场景的滚动位置。
        enum ScrollEdge { case top, bottom }
        /// 发起 Sheet 自己的纵向滚动区：跳过背后的列表/详情滚动区。
        func scrollSheetToBottom() -> Bool {
            var candidates: [NSScrollView] = []
            func find(_ v: NSView) {
                if let sc = v as? NSScrollView { candidates.append(sc) }
                for sub in v.subviews { find(sub) }
            }
            find(shell.hostingView)
            let visible = candidates.filter { $0.contentView.bounds.height > 100 }
            guard let sc = visible.min(by: { $0.contentView.bounds.height < $1.contentView.bounds.height }),
                  let doc = sc.documentView else { return false }
            let y = max(0, doc.bounds.height - sc.contentView.bounds.height)
            sc.contentView.scroll(to: NSPoint(x: 0, y: y))
            sc.reflectScrolledClipView(sc.contentView)
            return true
        }
        func scrollPopover(to edge: ScrollEdge) -> Bool {
            let host = shell.hostingView
            var found: NSScrollView?
            func find(_ v: NSView) {
                if let sc = v as? NSScrollView, sc.hasVerticalScroller || sc.contentView.bounds.height < sc.documentView?.bounds.height ?? 0 { found = sc }
                for sub in v.subviews { find(sub) }
            }
            find(host)
            guard let sc = found, let doc = sc.documentView else { return false }
            let y = edge == .bottom ? max(0, doc.bounds.height - sc.contentView.bounds.height) : 0
            sc.contentView.scroll(to: NSPoint(x: 0, y: y))
            sc.reflectScrolledClipView(sc.contentView)
            return true
        }

        let limit = Date().addingTimeInterval(timeout)
        var captured: [[String: Any]] = []
        for scene in scenes {
            // 每个场景从一份干净的合成模型开始；导航、面板、连接状态都复位。
            env.model.replace(with: UISnapshotFixtures.snapshot(templates, fixture: scene.fixture))
            env.model.noteServerFeatures(scene.fixture == .research ? [featureResearch] : [])
            env.model.setConnectionState(.connected)
            controller.nav = PopoverNavigation()
            controller.dismissSheet()
            controller.back()
            controller.expanded = []
            var extra: [String: Any] = [:]
            switch scene {
            case .popoverList, .popoverListConnectionNotRunning:
                break
            case .popoverListExecutorOffline:
                controller.toggleExpanded("task_014")
                extra["expanded"] = ["task_014"]
            case .popoverDetailAwaitingReview, .popoverSheetSnooze:
                controller.openDetail("task_010")
                _ = scrollPopover(to: .top)
                if scene == .popoverSheetSnooze { controller.perform(.snooze, on: "task_010") }
            case .popoverDetailRework:
                controller.openDetail("task_013")
                try await settle(0.5)
                extra["scrolledToBottom"] = scrollPopover(to: .bottom)
            case .popoverDetailThirdPartyUnassigned:
                controller.openDetail("task_012"); extra["scrolledToTop"] = scrollPopover(to: .top)
            case .popoverDetailArtifactMissing:
                controller.openDetail("task_017"); extra["scrolledToTop"] = scrollPopover(to: .top)
            case .settingsConnectors: settings.select(.connectors)
            case .settingsAgents: settings.select(.agents)
            case .settingsNotifications: settings.select(.notifications)
            case .settingsAgentsRouting:
                settings.select(.agents)
                try await settle(0.6)
                let press = pressAgentChip(named: "Cindy")
                extra["agentSelected"] = press.found
                extra["axTree"] = writeAXDump(press.dump, found: press.found)
                if !press.found { extra["selectionStatus"] = "NOT_RUN" }
            case .popoverResearchList:
                if controller.researchCandidatesCollapsed { controller.toggleResearchCandidates() }
                extra["candidateCount"] = controller.model.researchCandidates.count
            case .popoverResearchLaunch, .popoverResearchLaunchConfig:
                controller.openResearchLaunch(UISnapshotFixtures.researchCandidateID)
                if scene == .popoverResearchLaunchConfig {
                    try await settle(0.4)
                    extra["scrolledToExecutionConfig"] = scrollSheetToBottom()
                }
            case .popoverResearchDetail:
                controller.openDetail("task_031")
                try await settle(0.4)
                extra["scrolledToBottom"] = scrollPopover(to: .bottom)
                extra["timelineCount"] = controller.timeline("task_031").count
                extra["fetchedDetailVersion"] = controller.fetchedDetails["task_031"]?.version ?? -1
            case .popoverResearchReject:
                controller.openDetail("task_030")
                controller.perform(.reject, on: "task_030")
            case .settingsFolo:
                settings.select(.connectors)
                settings.settingsController.open(.folo)
            }
            // 让 SwiftUI 完成布局，并让端点坐标的 preference 回写（`Task { @MainActor in centers = … }`）真正执行：
            // 连线只在主线程让出之后才画（SettingsRouteGraphViewTests）。
            try await settle(1.2)
            if scene == .popoverResearchDetail { extra["scrolledToBottomAfterRefresh"] = scrollPopover(to: .bottom) }
            if scene == .popoverResearchLaunch || scene == .popoverResearchLaunchConfig { extra["candidateVersion"] = controller.researchLaunchVersion ?? 0 }
            if scene == .popoverListConnectionNotRunning {
                // §11.2「连不上服务时」：横幅 + 最后一次快照置灰。和真实断线路径一样，同时标 stale。
                env.model.setConnectionState(.notRunning)
                env.model.markDisconnected()
                try await settle(0.5)
            }
            // 换模型会触发「新消息已进入待领取」之类的提示条，截图前关掉，它不是场景的一部分。
            env.toasts.dismiss()
            try await settle(0.1)
            if scene == .popoverResearchLaunchConfig { extra["scrolledToExecutionConfigBeforeCapture"] = scrollSheetToBottom() }

            let targetWindow: NSWindow? = scene.target == .popover ? shell.hostingView.window : settings.window
            // App 侧 fixture 的内容摘要（事项 ID、状态、标题；详情页打开的是哪一件），给 manifest 登记两侧 fixture 差异用。
            let snapshot = env.model.snapshot
            var appFixture: [String: Any] = [
                "items": snapshot.items.values.sorted { $0.id < $1.id }.map { ["id": $0.id, "state": $0.state.rawValue, "title": $0.title] },
                "clients": snapshot.clients.values.sorted { $0.id < $1.id }.map { ["name": $0.name, "kind": $0.kind.rawValue, "state": $0.state.rawValue] },
                "sources": snapshot.sources.count, "routes": snapshot.routes.count,
                "connection": String(describing: env.model.connection),
            ]
            if case .detail(let did) = controller.nav.screen { appFixture["detail"] = did }
            var record: [String: Any] = [
                "scene": scene.rawValue, "spec": scene.specRef, "source": "app", "commit": commit,
                "fixture": scene.fixture.rawValue, "action": scene.action, "target": scene.target.rawValue,
                "appFixture": appFixture,
                "scale": scale, "screen": ["width": screen.frame.width, "height": screen.frame.height],
                "pid": ProcessInfo.processInfo.processIdentifier,
                "settings_content": settings.window.map { contentRect($0, of: settingsHost ?? $0.contentView!) } ?? [:],
                // 生产内容区（排除 32pt 标题栏）：fullSizeContentView 让 contentViewController 的视图铺满整窗，所以另记 contentLayoutRect。
                "settings_layout": settings.window.map { w -> [String: Any] in
                    let r = w.contentLayoutRect, f = w.frame
                    return ["x": r.minX, "y": f.height - r.maxY, "width": r.width, "height": r.height] } ?? [:],
                "settings_window": describe(settings.window),
                "popover_content": shell.hostingView.window.map { contentRect($0, of: shell.hostingView) } ?? [:],
                "popover_window": describe(shell.hostingView.window),
            ]
            for (k, v) in extra { record[k] = v }
            var windows: [String: Any] = [
                "pid": ProcessInfo.processInfo.processIdentifier, "scene": scene.rawValue, "target": scene.target.rawValue,
                "screen": ["width": screen.frame.width, "height": screen.frame.height, "scale": scale],
                "settings": describe(settings.window), "anchor": describe(anchorWindow), "backdrop": describe(backdrop),
            ]
            if let popoverWindow = shell.hostingView.window {
                var rect = describe(popoverWindow)
                rect["content"] = contentRect(popoverWindow, of: shell.hostingView)
                windows["popover"] = rect
            }
            try JSONSerialization.data(withJSONObject: windows, options: [.prettyPrinted, .sortedKeys]).write(to: path("windows.json"))
            try Data(scene.rawValue.utf8).write(to: path("state.txt"))

            if selfCapture, let window = targetWindow {
                let file = "app-raw/\(scene.rawValue).\(scene.target.rawValue).png"
                if let image = Self.capture(windowNumber: window.windowNumber),
                   let png = image.representation(using: .png, properties: [:]) {
                    try png.write(to: path(file))
                    record["selfCapture"] = ["file": file, "width": image.pixelsWide, "height": image.pixelsHigh,
                                             "windowNumber": window.windowNumber, "method": "CGWindowListCreateImage(.optionIncludingWindow, .boundsIgnoreFraming)"]
                    // 内容区：Popover 按 hostingView 在窗口里的框（372×424，左上原点），设置按 contentLayoutRect（排除 32pt 标题栏，760×520）。
                    // 用 CGImage.cropping 裁，不经 sips（sips --cropOffset 的 x 为 0 时会整段忽略裁切）。
                    let scaleN = Double(image.pixelsWide) / max(window.frame.width, 1)
                    let rect: NSRect
                    if scene.target == .popover {
                        let c = shell.hostingView.convert(shell.hostingView.bounds, to: nil)
                        rect = NSRect(x: c.minX, y: window.frame.height - c.maxY, width: c.width, height: c.height)
                    } else {
                        let r = window.contentLayoutRect
                        rect = NSRect(x: r.minX, y: window.frame.height - r.maxY, width: r.width, height: r.height)
                    }
                    let px = CGRect(x: rect.minX * scaleN, y: rect.minY * scaleN, width: rect.width * scaleN, height: rect.height * scaleN)
                    if let cg = image.cgImage, let cropped = cg.cropping(to: px) {
                        let rep = NSBitmapImageRep(cgImage: cropped)
                        if let cpng = rep.representation(using: .png, properties: [:]) {
                            let cfile = "\(scene.rawValue).\(scene.target.rawValue).png"
                            try cpng.write(to: path(cfile))
                            record["contentCapture"] = ["file": cfile, "width": rep.pixelsWide, "height": rep.pixelsHigh, "rect": ["x": rect.minX, "y": rect.minY, "width": rect.width, "height": rect.height], "scale": scaleN]
                        }
                    }
                } else {
                    record["selfCapture"] = ["error": "CGWindowListCreateImage returned nil"]
                }
            }
            captured.append(record)
            let line = String(decoding: try JSONSerialization.data(withJSONObject: record, options: [.sortedKeys]), as: UTF8.self)
            if let handle = FileHandle(forWritingAtPath: path("scenes.jsonl").path) {
                handle.seekToEndOfFile(); handle.write(Data((line + "\n").utf8)); handle.closeFile()
            } else {
                try Data((line + "\n").utf8).write(to: path("scenes.jsonl"))
            }

            if autoAdvance { try await settle(0.2); continue }
            while Date() < limit, !fm.fileExists(atPath: path("next").path), !fm.fileExists(atPath: path("done").path) { try await settle(0.1) }
            try? fm.removeItem(at: path("next"))
            if fm.fileExists(atPath: path("done").path) || Date() >= limit { break }
        }

        // 汇总：每场景一条，含 harness 侧能证明的一切。
        let summary: [String: Any] = [
            "schema": "loopback-ui-harness/scenes/1", "commit": commit, "source": "app",
            "harness": "UISnapshotHarness", "scale": scale,
            "screen": ["width": screen.frame.width, "height": screen.frame.height],
            "settingsSize": ["width": settings.window?.contentView?.frame.width ?? 0, "height": settings.window?.contentLayoutRect.height ?? 0],
            "popoverSize": ["width": shell.hostingView.bounds.width, "height": shell.hostingView.bounds.height],
            "selfCapture": selfCapture, "autoAdvance": autoAdvance,
            "scenes": captured,
            "finishedAt": ISO8601DateFormatter().string(from: Date()),
        ]
        try JSONSerialization.data(withJSONObject: summary, options: [.prettyPrinted, .sortedKeys]).write(to: path("harness-scenes.json"))

        shell.close()
        // NSPopover 关闭动画约 0.5 秒，窗口服务器在 RunLoop 转动时推进 isShown / popoverDidClose。
        for _ in 0..<100 where shell.isShown { pump(0.05) }
        settings.window?.orderOut(nil)
        anchorWindow.orderOut(nil)
        backdrop?.orderOut(nil)
        try? fm.removeItem(at: path("ready"))
    }

    /// 用窗口服务器合成后的像素截目标窗口（含材质、阴影以外的内容）。截自己进程的窗口不需要屏幕录制权限（实测见 ui-evidence 日志）。
    @MainActor static func capture(windowNumber: Int) -> NSBitmapImageRep? {
        guard let image = CGWindowListCreateImage(.null, .optionIncludingWindow, CGWindowID(windowNumber),
                                                  [.boundsIgnoreFraming, .bestResolution]) else { return nil }
        return NSBitmapImageRep(cgImage: image)
    }

    @MainActor private func repoRoot() -> URL {
        var root = URL(fileURLWithPath: #filePath)
        while !FileManager.default.fileExists(atPath: root.appendingPathComponent("server/testdata/protocol/types/ItemView.full.json").path),
              root.path != "/" {
            root.deleteLastPathComponent()
        }
        return root
    }

    /// 金样例只用来建客户端和连接；事项由 `UISnapshotFixtures` 合成。
    @MainActor private func harnessEnvironment(templates: UISnapshotFixtures.Templates, sender: UISnapshotHarnessSender,
                                                system: UISnapshotHarnessSystem) throws -> AppEnvironment {
        let model = UISnapshotFixtures.model(templates, fixture: .base)
        model.noteServerVersion("harness")
        let paths = LoopbackPaths(dataDir: "/test/data", socketPath: "/test/socket", uiTokenPath: "/test/token")
        return AppEnvironment(model: model, client: LoopbackAppClient(options: .init(paths: paths, clientVersion: "2"), model: model))
    }
}
