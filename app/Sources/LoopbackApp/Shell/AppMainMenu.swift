import AppKit

/// 标准主菜单。App 是 `LSUIElement` 的菜单栏应用，没有 nib，之前也没有任何地方设置 `NSApp.mainMenu`。
///
/// AppKit 里 ⌘Z / ⌘X / ⌘C / ⌘V / ⌘A 不是输入框自己处理的：`NSApplication.sendEvent` 先把带 ⌘ 的按键交给主菜单做
/// 键等价匹配，命中的菜单项再把 `undo:` / `cut:` / `copy:` / `paste:` / `selectAll:` 沿响应链发给 key 窗口的
/// first responder（输入框的 field editor）。没有主菜单，这几个快捷键就没有任何东西认领，设置窗口「连接应用 › 飞书 › 凭据」
/// 的 App ID / App Secret（SwiftUI `TextField` / `SecureField`，底层是 `NSTextField` / `NSSecureTextField`）⌘V 无效；
/// 右键菜单的「粘贴」由控件自己提供，不经主菜单，所以能用。
///
/// - 第一项按 AppKit 约定是应用菜单，只放标题（AppKit 会把它渲染成粗体应用名）。不加「退出」：USAGE 写明 App 没有单独的
///   退出菜单，后台服务由 launchd 常驻。
/// - 「编辑」菜单项的 `target` 留 nil，由响应链决定目标；`autoenablesItems` 保持默认，没有能接收命令的 first responder 时自动灰掉。
@MainActor
enum AppMainMenu {
    static let editMenuTitle = "编辑"

    /// 应用菜单标题：`CFBundleName`，拿不到时用「回环」。
    static func appTitle(bundle: Bundle = .main) -> String {
        bundle.object(forInfoDictionaryKey: "CFBundleName") as? String ?? "回环"
    }

    /// 装到 `NSApp.mainMenu` 上的菜单：应用菜单 + 「编辑」。
    static func standard(bundle: Bundle = .main) -> NSMenu {
        let main = NSMenu()
        let title = appTitle(bundle: bundle)
        let appItem = NSMenuItem(title: title, action: nil, keyEquivalent: "")
        appItem.submenu = NSMenu(title: title)
        main.addItem(appItem)
        main.addItem(editItem())
        return main
    }

    /// 「编辑」：撤销、重做 ‖ 剪切、拷贝、粘贴、全选。选择器与快捷键和系统标准一致。
    /// `undo:` / `redo:` 在 AppKit 公开头文件里没有声明，是 Interface Builder「第一响应者」上的标准动作，按名字写。
    static func editItem() -> NSMenuItem {
        let item = NSMenuItem(title: editMenuTitle, action: nil, keyEquivalent: "")
        let menu = NSMenu(title: editMenuTitle)
        menu.addItem(editLine("撤销", Selector(("undo:")), "z", shift: false))
        menu.addItem(editLine("重做", Selector(("redo:")), "z", shift: true))
        menu.addItem(.separator())
        menu.addItem(editLine("剪切", #selector(NSText.cut(_:)), "x", shift: false))
        menu.addItem(editLine("拷贝", #selector(NSText.copy(_:)), "c", shift: false))
        menu.addItem(editLine("粘贴", #selector(NSText.paste(_:)), "v", shift: false))
        menu.addItem(editLine("全选", #selector(NSText.selectAll(_:)), "a", shift: false))
        item.submenu = menu
        return item
    }

    private static func editLine(_ title: String, _ action: Selector, _ key: String, shift: Bool) -> NSMenuItem {
        let line = NSMenuItem(title: title, action: action, keyEquivalent: key)
        line.keyEquivalentModifierMask = shift ? [.command, .shift] : [.command]
        return line
    }
}
