import AppKit
import LoopbackClient

/// §3.6 / §11.1 的入口：`Info.plist` 的 `NSPrincipalClass` 指向这个类，`main.swift`（冻结）用
/// `NSApplicationMain` 启动它。委托在这里装上，因为 Info.plist 里没有 nib。
final class LoopbackShellApplication: NSApplication {
    private let shellDelegate = AppDelegate()

    required init?(coder: NSCoder) {
        super.init(coder: coder)
        delegate = shellDelegate
    }

    override init() {
        super.init()
        self.delegate = shellDelegate
    }
}

/// App 生命周期：单实例检查（§3.6）、创建外壳、开始连接。
@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
    private var shell: AppShell?

    func applicationDidFinishLaunching(_ notification: Notification) {
        // 菜单栏 App，不在 Dock 显示（§3.6 的 LSUIElement 之外再保险一次）。
        NSApp.setActivationPolicy(.accessory)

        if let duplicate = Self.duplicateInstance() {
            // §3.6：激活已经在运行的实例，然后自己退出。
            duplicate.activate()
            NSApp.terminate(nil)
            return
        }

        // 没有 nib 也没有别处设置主菜单；装上标准「编辑」菜单，否则 ⌘V/⌘C/⌘X/⌘A/⌘Z 到不了设置窗口的输入框。
        NSApp.mainMenu = AppMainMenu.standard()

        let shell = AppShell()
        self.shell = shell
        shell.start()
    }

    /// §3.6 的单实例判定；同时返回对应的 `NSRunningApplication` 以便激活它。
    static func duplicateInstance() -> NSRunningApplication? {
        let bundleIdentifier = Bundle.main.bundleIdentifier
            ?? ProcessInfo.processInfo.environment["LOOPBACK_BUNDLE_ID"]
            ?? "dev.loopback.app"
        let running = NSRunningApplication.runningApplications(withBundleIdentifier: bundleIdentifier)
        let instances = running.map {
            RunningInstance(pid: $0.processIdentifier, bundleIdentifier: bundleIdentifier, launchDate: $0.launchDate)
        }
        guard let duplicate = SingleInstance.otherInstance(
            currentPID: ProcessInfo.processInfo.processIdentifier,
            bundleIdentifier: bundleIdentifier,
            running: instances
        ) else { return nil }
        return running.first { $0.processIdentifier == duplicate.pid }
    }

    func applicationDidBecomeActive(_ notification: Notification) {
        shell?.refreshDisabledStatus()
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        false
    }
}
