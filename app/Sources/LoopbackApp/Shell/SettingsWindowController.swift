import AppKit
import Observation
import SwiftUI

/// 设置窗口当前分区的持有者（§11.9）。`SettingsRootView` 通过 Binding 读写它，窗口标题跟着变。
@MainActor
@Observable
final class SettingsSectionModel {
    var section: SettingsSection

    init(_ section: SettingsSection) {
        self.section = section
    }
}

/// 设置窗口的承载（§11.9、AM-023）：用 `NSHostingController` 放 `SettingsRootView(env:section:)`。
/// 与 Popover 一样始终是深色；窗口标题等于当前分区名。
/// 窗口是磨砂的（原型 `.win` 的 `backdrop-filter`）：标题栏透明、内容铺到标题栏下面，窗口本身透明；底色和材质由
/// `SettingsRootView` 的背景（`GlassSurfaceStyle.popover`）负责，SwiftUI 的内容自动避开标题栏那一条。
@MainActor
final class SettingsWindowController: NSWindowController, NSWindowDelegate {
    static let contentSize = NSSize(width: 760, height: 520)

    private let env: AppEnvironment
    private let sectionModel: SettingsSectionModel
    private let onClose: @MainActor () -> Void
    /// 图标／路由预览 harness 使用同一实例驱动生产视图；生产调用不传，仍由窗口自行创建。
    let settingsController: SettingsController

    init(env: AppEnvironment, section: SettingsSection, controller: SettingsController? = nil,
         onClose: @escaping @MainActor () -> Void) {
        self.env = env
        self.sectionModel = SettingsSectionModel(section)
        self.onClose = onClose
        let resolvedController = controller ?? SettingsController(env: env)
        self.settingsController = resolvedController

        let window = NSWindow(
            contentRect: NSRect(origin: .zero, size: Self.contentSize),
            styleMask: [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView],
            backing: .buffered,
            defer: false
        )
        window.title = section.title
        window.standardWindowButton(.closeButton)?.setAccessibilityLabel("关闭设置窗口")
        window.isReleasedWhenClosed = false
        window.appearance = NSAppearance(named: .darkAqua)
        window.titlebarAppearsTransparent = true
        window.titlebarSeparatorStyle = .none
        window.isOpaque = false
        window.backgroundColor = .clear
        super.init(window: window)
        window.delegate = self

        let binding = Binding(
            get: { [weak self] in self?.sectionModel.section ?? section },
            set: { [weak self] newValue in self?.sectionModel.section = newValue }
        )
        let hosting = NSHostingController(
            rootView: SettingsRootView(env: env, section: binding, controller: resolvedController)
                .preferredColorScheme(.dark)
        )
        hosting.view.appearance = NSAppearance(named: .darkAqua)
        // 挂上 contentViewController 时 AppKit 会按 SwiftUI 的 fitting size 改窗口大小，之后再定尺寸：
        // `contentSize` 是标题栏下面的布局区，加上标题栏高度才是内容视图的大小。
        window.contentViewController = hosting
        window.setContentSize(Self.contentSize)
        let titleBarHeight = window.contentView!.frame.height - window.contentLayoutRect.height
        window.setContentSize(NSSize(width: Self.contentSize.width, height: Self.contentSize.height + titleBarHeight))
        window.minSize = NSSize(width: SettingsWindowStyle.minimumSize.width,
                                height: SettingsWindowStyle.minimumSize.height + titleBarHeight)
        window.center()
        observeSection()
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) 不使用")
    }

    var currentSection: SettingsSection { sectionModel.section }

    /// 只切换分区（窗口标题跟着变），不激活 App、不改窗口次序：预览 harness 用它翻页截图。
    func select(_ section: SettingsSection) {
        sectionModel.section = section
    }

    /// §11.9：打开设置并定位到某个分区；窗口标题随之更新。
    func show(section: SettingsSection) {
        env.isSettingsOpen = true
        sectionModel.section = section
        window?.title = section.title
        if let window {
            NSApp.activate(ignoringOtherApps: true)
            window.makeKeyAndOrderFront(nil)
        }
    }

    /// 观察分区变化，让窗口标题始终等于当前分区名（§11.9）。
    private func observeSection() {
        withObservationTracking {
            _ = sectionModel.section
        } onChange: { [weak self] in
            Task { @MainActor [weak self] in
                guard let self else { return }
                self.window?.title = self.sectionModel.section.title
                self.observeSection()
            }
        }
    }

    func windowWillClose(_ notification: Notification) {
        env.isSettingsOpen = false
        onClose()
    }
}
