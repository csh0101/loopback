import AppKit

/// 菜单栏图标（§11.1）。持有 `NSStatusItem`，按 `StatusItemState` 更新数字、警告标记和 VoiceOver 标签。
///
/// 显示规则全部在 `StatusItemPresentation`（纯逻辑）里；这里只负责把结果画到菜单栏。
@MainActor
final class StatusItemController {
    private let item: NSStatusItem
    private let button: NSStatusBarButton
    private let onToggle: @MainActor () -> Void
    private var state = StatusItemState(
        badgeText: nil,
        accessibilityLabel: StatusItemPresentation.appName,
        showsWarning: false,
        bumpsBadge: false
    )

    /// §11.1 的数字字号；「增加时轻微放大一次」时临时用 `bumpFontSize`。
    private static let badgeFontSize: CGFloat = 11.5
    private static let bumpFontSize: CGFloat = 14

    init(onToggle: @escaping @MainActor () -> Void) {
        self.onToggle = onToggle
        item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        button = item.button ?? NSStatusBarButton()
        button.target = self
        button.action = #selector(togglePopover)
        button.imagePosition = .imageLeading
        button.bezelStyle = .regularSquare
        button.isBordered = false
        button.font = .monospacedDigitSystemFont(ofSize: Self.badgeFontSize, weight: .medium)
        apply(state, animateBump: false)
    }

    deinit {
        // `NSStatusBar` 是进程级的；App 退出时自动清理。
    }

    /// 按最新状态更新菜单栏。
    func apply(_ newState: StatusItemState, animateBump: Bool = true) {
        state = newState
        button.font = .monospacedDigitSystemFont(ofSize: Self.badgeFontSize, weight: .medium)
        button.image = newState.showsWarning
            ? ShellIcon.warningTemplate()
            : ShellIcon.loopbackTemplate()
        button.title = newState.badgeText ?? ""
        button.setAccessibilityLabel(newState.accessibilityLabel)
        button.toolTip = newState.accessibilityLabel
        if newState.showsWarning {
            // 连不上服务时隐藏数字（§11.1）。
            button.title = ""
        }
        if animateBump && newState.bumpsBadge {
            bumpBadge()
        }
    }

    /// §11.1：N 增加时数字轻微放大一次；开启“减少动态效果”时不放大。
    /// `StatusItemPresentation` 已经按系统设置算好 `bumpsBadge`。
    private func bumpBadge() {
        guard let text = state.badgeText else { return }
        button.font = .monospacedDigitSystemFont(ofSize: Self.bumpFontSize, weight: .semibold)
        Task { @MainActor [weak self] in
            try? await Task.sleep(for: .milliseconds(160))
            guard let self, self.state.badgeText == text else { return }
            self.button.font = .monospacedDigitSystemFont(ofSize: Self.badgeFontSize, weight: .medium)
        }
    }

    @objc private func togglePopover() {
        onToggle()
    }

    /// Popover 定位用的按钮视图。
    var anchorView: NSView { button }
}
