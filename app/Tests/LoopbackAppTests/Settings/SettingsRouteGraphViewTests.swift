import AppKit
import LoopbackClient
import SwiftUI
import Testing

@testable import LoopbackApp

// 路由图的连线要用 onPreferenceChange 把两端端点的中心点回写到 @State 才画得出来。c3a9093 把这次赋值推迟到
// 主线程的下一个 tick（Task { @MainActor in }），避免在视图更新过程中改状态。这里用真实的托管视图验证两件事：
// 布局刚完成时连线还没画（赋值确实被推迟，不是在更新过程中改状态）；让出主线程后连线出现（推迟没有把更新丢掉）。
// 观察手段是渲染位图：两列之间 96pt 的空白 Spacer 里只有连线会留下像素。

private actor NoopSender: PopoverCommandSending {
    func send<P: Codable & Sendable & Equatable, R: Codable & Sendable & Equatable>(
        _ method: MethodName, params: P, as resultType: R.Type
    ) async throws -> R {
        throw RPCChannelError.cancelled
    }
}

@Suite("P19 路由图视图")
@MainActor
struct SettingsRouteGraphViewTests {
    private static let size = NSSize(width: 480, height: 160)

    private func makeController(routes: [Route]) -> SettingsController {
        let now = Date(timeIntervalSince1970: 1_766_000_000)
        let manual = SourceView(id: "src_manual", type: .manual, displayName: "手动记录", letter: "记", status: SourceStatus.ok.rawValue,
                                statusMessage: "", lastEventAt: nil, routable: true, config: [:], feishu: nil)
        let cindy = ClientView(id: "cli_cindy", kind: .agent, name: "Cindy", displayName: "Cindy", letter: "C", state: .approved, online: true,
                               lastSeenAt: Time(now), heldCount: 0, trackedOpenCount: 0, createdAt: Time(now), approvedAt: Time(now))
        let model = LoopbackModel()
        model.replace(with: LoopbackSnapshot(rev: 1, counts: Counts(need: 0, pending: 0, running: 0, later: 0), items: [:],
                                             clients: [cindy.id: cindy], sources: [manual.id: manual], routes: routes,
                                             settings: SettingsDefaults.values,
                                             service: ServiceView(accepting: true, mode: .normal, degradedReason: nil, serverVersion: "1"), log: []))
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(secondsFromGMT: 0)!
        return SettingsController(model: model, runner: .init(sender: NoopSender(), retryDelays: []), clock: { now }, calendar: calendar)
    }

    /// 两列之间（x ∈ [200, 280]）不透明像素的个数；连线是唯一会画进这个区域的元素。
    private func wirePixels(_ hosting: NSView) -> Int {
        hosting.layoutSubtreeIfNeeded()
        guard let rep = hosting.bitmapImageRepForCachingDisplay(in: hosting.bounds) else { return -1 }
        hosting.cacheDisplay(in: hosting.bounds, to: rep)
        let scaleX = Double(rep.pixelsWide) / max(hosting.bounds.width, 1)
        let scaleY = Double(rep.pixelsHigh) / max(hosting.bounds.height, 1)
        var count = 0
        for y in stride(from: 0, to: rep.pixelsHigh, by: max(1, Int(scaleY))) {
            for x in stride(from: Int(200 * scaleX), to: Int(280 * scaleX), by: max(1, Int(scaleX))) {
                if let color = rep.colorAt(x: x, y: y), color.alphaComponent > 0.02 { count += 1 }
            }
        }
        return count
    }

    @Test("端点坐标推迟到主线程回写：布局刚完成时没有连线，让出主线程后连线出现；没有路由时始终没有连线")
    func wiresFollowDeferredPreferenceUpdates() async throws {
        _ = NSApplication.shared
        let cases: [(routes: [Route], expectWire: Bool)] = [
            ([Route(sourceID: "src_manual", clientID: "cli_cindy")], true),
            ([], false),
        ]
        for (routes, expectWire) in cases {
            let controller = makeController(routes: routes)
            let hosting = NSHostingView(rootView: SettingsRouteGraphView(controller: controller, reduceMotion: true)
                .frame(width: Self.size.width, height: Self.size.height))
            let window = NSWindow(contentRect: NSRect(origin: .zero, size: Self.size), styleMask: [.borderless], backing: .buffered, defer: false)
            window.contentView = hosting
            window.orderFrontRegardless()
            defer { window.orderOut(nil) }

            // 第一次布局同步完成：preference 已经回传，但 Task 里的赋值要等主线程让出才会执行。
            let beforeYield = wirePixels(hosting)
            #expect(beforeYield == 0, "routes=\(routes)：布局刚完成就让出了 \(beforeYield) 个连线像素，状态在视图更新过程中被改了")

            var after = 0
            for _ in 0..<100 {
                try await Task.sleep(for: .milliseconds(20))
                after = wirePixels(hosting)
                if (after > 0) == expectWire { break }
            }
            #expect((after > 0) == expectWire, "routes=\(routes) 时期待连线=\(expectWire)，实际中间带像素=\(after)")
        }
    }
}
