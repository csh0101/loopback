import AppKit
import SwiftUI

/// Popover 的承载（§11.2、AM-023）：用 `NSHostingController` 放 `PopoverRootView(env:)`，
/// 负责尺寸、始终深色、点击外部或 Esc 收起，以及「固定」时不收起。
@MainActor
final class ShellPopoverController: NSObject, NSPopoverDelegate {
    /// §11.2：宽 372pt。
    static let width: CGFloat = 372
    /// §11.2：高 `min(424pt, 屏幕可用高度 − 48pt)`。
    static let maximumHeight: CGFloat = 424
    static let screenInset: CGFloat = 48

    private var escapeMonitor: Any?
    private let env: AppEnvironment
    private let popover = NSPopover()
    private let hosting: NSHostingController<AnyView>

    init(env: AppEnvironment) {
        self.env = env
        let surface = PopoverRootView(env: env)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background {
                LinearGradient(colors: [.blue.opacity(0.05), .orange.opacity(0.03), .red.opacity(0.04)],
                               startPoint: .topLeading, endPoint: .bottomTrailing)
                    .background(.ultraThinMaterial)
            }
            .clipShape(RoundedRectangle(cornerRadius: 22, style: .continuous))
            .preferredColorScheme(.dark)
        hosting = NSHostingController(rootView: AnyView(surface))
        super.init()
        popover.delegate = self
        hosting.sizingOptions = []
        hosting.view.appearance = NSAppearance(named: .darkAqua)
        hosting.view.setAccessibilityLabel("回环")
        popover.contentViewController = hosting
        // §11.2：始终是深色（与设置窗口共用深色 token）。
        popover.appearance = NSAppearance(named: .darkAqua)
        popover.behavior = .transient
        popover.animates = true
        popover.contentSize = Self.size(availableHeight: NSScreen.main?.visibleFrame.height)
    }

    var isShown: Bool { popover.isShown }

    /// §11.1：点击图标打开或收起 Popover。
    func toggle(from anchor: NSView) {
        if popover.isShown {
            close()
        } else {
            show(from: anchor)
        }
    }

    func show(from anchor: NSView) {
        guard let window = anchor.window else { return }
        popover.contentSize = Self.size(availableHeight: window.screen?.visibleFrame.height)
        popover.animates = !NSWorkspace.shared.accessibilityDisplayShouldReduceMotion
        applyPinned(env.isPopoverPinned)
        popover.show(relativeTo: anchor.bounds, of: anchor, preferredEdge: .minY)
        env.isPopoverOpen = popover.isShown
        if escapeMonitor == nil, popover.isShown {
            escapeMonitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] event in
                guard let self, event.keyCode == 53,
                      event.window === self.hosting.view.window else { return event }
                if !self.env.isPopoverPinned { self.close() }
                return nil
            }
        }
        popover.contentViewController?.view.window?.makeKey()
    }

    func close() {
        guard popover.isShown else { return }
        popover.close()
        env.isPopoverOpen = false
    }

    /// §11.2： 「固定」开启时，点击外部和 Esc 都不收起。
    func applyPinned(_ pinned: Bool) {
        popover.behavior = pinned ? .applicationDefined : .transient
    }

    func popoverDidClose(_ notification: Notification) {
        env.isPopoverOpen = false
        if let escapeMonitor {
            NSEvent.removeMonitor(escapeMonitor)
            self.escapeMonitor = nil
        }
    }

    func popoverShouldClose(_ popover: NSPopover) -> Bool { !env.isPopoverPinned }

    /// §11.2 的尺寸规则。
    static func size(availableHeight: CGFloat?) -> NSSize {
        let height: CGFloat
        if let availableHeight {
            height = min(maximumHeight, availableHeight - screenInset)
        } else {
            height = maximumHeight
        }
        return NSSize(width: width, height: max(1, height))
    }
}
