import AppKit
import Foundation
import Testing
@testable import LoopbackApp

// 设置窗口「连接应用 › 飞书 › 凭据」的 App ID / App Secret 输入框 ⌘V 无效的根因：App 没有主菜单。AppKit 里 ⌘Z/⌘X/⌘C/⌘V/⌘A
// 由主菜单「编辑」做键等价匹配，再把动作沿响应链发给 key 窗口的 first responder。这里核对菜单结构、键等价认领，
// 以及 SwiftUI TextField / SecureField 底层控件对 paste: 的响应一致。端到端的真实粘贴在真机上验证（测试进程拿不到 key 窗口）。

@Suite("主菜单：标准「编辑」菜单与输入框快捷键")
@MainActor
struct AppMainMenuTests {
    @Test("主菜单：第一项是应用菜单；「编辑」含撤销/重做 ‖ 剪切/拷贝/粘贴/全选，⌘ 系快捷键，target 留给响应链，自动启用")
    func structure() {
        let menu = AppMainMenu.standard()
        let top = menu.items
        #expect(top.count == 2)
        // AppKit 把第一项渲染成粗体应用名；没有它「编辑」会被当成应用菜单。
        #expect(top[0].title == AppMainMenu.appTitle())
        #expect(top[0].title.isEmpty == false)
        #expect(top[0].submenu?.title == top[0].title)
        #expect(top[0].isSeparatorItem == false)
        // 不加「退出」（USAGE：App 没有单独的退出菜单）。
        #expect(top[0].submenu?.items.isEmpty == true)

        let edit = top[1]
        #expect(edit.title == "编辑")
        let submenu = edit.submenu
        #expect(submenu?.autoenablesItems == true)
        #expect(submenu?.items.filter(\.isSeparatorItem).count == 1)
        let lines = submenu?.items.filter { !$0.isSeparatorItem } ?? []
        #expect(lines.map(\.title) == ["撤销", "重做", "剪切", "拷贝", "粘贴", "全选"])
        #expect(lines.map(\.action) == [Selector(("undo:")), Selector(("redo:")), #selector(NSText.cut(_:)),
                                        #selector(NSText.copy(_:)), #selector(NSText.paste(_:)), #selector(NSText.selectAll(_:))])
        #expect(lines.map(\.keyEquivalent) == ["z", "z", "x", "c", "v", "a"])
        #expect(lines.map(\.keyEquivalentModifierMask) == [[.command], [.command, .shift], [.command], [.command], [.command], [.command]])
        // target 为 nil 才会沿响应链发给当前 first responder；写死 target 就只能到那个对象。
        #expect(lines.allSatisfy { $0.target == nil })
        #expect(lines.allSatisfy { $0.isAlternate == false && $0.isHidden == false })
    }

    // 这里只证明菜单认领了这些键：`NSMenu.performKeyEquivalent(with:)` 对匹配到的键等价返回 true，即使该项因测试进程里
    // 没有 key 窗口、找不到 target 而被自动禁用（独立评审探针实测：六项先后被禁用后，⌘C/⇧⌘Z 仍返回 true）。
    // 动作是否真的到达输入框由真机 A/B 验证（IMPLEMENTATION.md §3.9）。
    @Test("主菜单认领 ⌘Z/⇧⌘Z/⌘X/⌘C/⌘V/⌘A；空菜单不认领（没有主菜单时按键落空）")
    func keyEquivalents() {
        let window = offscreenWindow()
        let menu = AppMainMenu.standard()
        let shortcuts: [(keyCode: UInt16, key: String, flags: NSEvent.ModifierFlags, title: String)] = [
            (6, "z", [.command], "撤销"), (6, "z", [.command, .shift], "重做"),
            (7, "x", [.command], "剪切"), (8, "c", [.command], "拷贝"), (9, "v", [.command], "粘贴"), (0, "a", [.command], "全选"),
        ]
        for shortcut in shortcuts {
            let event = keyDown(shortcut.key, keyCode: shortcut.keyCode, flags: shortcut.flags, in: window)
            #expect(menu.performKeyEquivalent(with: event), "「\(shortcut.title)」没有认领 \(shortcut.flags) \(shortcut.key)")
        }
        #expect(!NSMenu().performKeyEquivalent(with: keyDown("v", keyCode: 9, flags: [.command], in: window)))
    }

    @Test("App ID（NSTextField）与 App Secret（NSSecureTextField）的 field editor 都响应编辑菜单的动作，差别只在掩码显示")
    func fieldEditorsAcceptEditActions() throws {
        let window = offscreenWindow()
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 200, height: 24))
        let secure = NSSecureTextField(frame: NSRect(x: 0, y: 30, width: 200, height: 24))
        let container = NSView(frame: NSRect(x: 0, y: 0, width: 200, height: 60))
        container.addSubview(field)
        container.addSubview(secure)
        window.contentView = container

        for control in [field, secure] {
            #expect(window.makeFirstResponder(control))
            let editor = try #require(window.firstResponder)
            // paste:/copy:/cut:/selectAll: 由 field editor 自己处理；undo:/redo: 不是 NSTextView 的方法，
            // 沿响应链到 NSWindow 才有人响应（转发给 undoManager）。两种控件走的是同一条链。
            for action in [#selector(NSText.paste(_:)), #selector(NSText.copy(_:)), #selector(NSText.cut(_:)),
                           #selector(NSText.selectAll(_:)), Selector(("undo:")), Selector(("redo:"))] {
                #expect(responderChain(of: editor, in: window).contains { $0.responds(to: action) },
                        "\(type(of: control)) 的响应链上没有对象响应 \(action)")
            }
            #expect(editor.responds(to: #selector(NSText.paste(_:))))
            #expect(editor.responds(to: #selector(NSText.copy(_:))))
        }
        #expect(!window.isKeyWindow)
    }

    // §11.9：App Secret 掩码输入框「只写不读」。菜单项 target 留 nil、自动启用，所以 ⌘C/⌘X 落到哪个输入框，就由那个输入框的
    // field editor 自己的 validateMenuItem(_:) 决定可用与否。测试进程里菜单的自动启用找不到 target（全部灰掉），
    // 这里直接拿真实菜单项问 field editor——自动启用最终调的就是它。
    @Test("App Secret（NSSecureTextField）聚焦时「拷贝」「剪切」被 field editor 禁用；App ID（NSTextField）照常启用")
    func secureFieldDisablesCopyAndCut() throws {
        let window = offscreenWindow()
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 200, height: 24))
        let secure = NSSecureTextField(frame: NSRect(x: 0, y: 30, width: 200, height: 24))
        let container = NSView(frame: NSRect(x: 0, y: 0, width: 200, height: 60))
        container.addSubview(field)
        container.addSubview(secure)
        window.contentView = container
        field.stringValue = "fake_app_id_for_test"
        secure.stringValue = "fake_secret_for_test"
        let lines = AppMainMenu.editItem().submenu?.items.filter { !$0.isSeparatorItem } ?? []
        let byTitle = Dictionary(uniqueKeysWithValues: lines.map { ($0.title, $0) })
        let copy = try #require(byTitle["拷贝"])
        let cut = try #require(byTitle["剪切"])
        let selectAll = try #require(byTitle["全选"])

        for control in [field, secure] {
            #expect(window.makeFirstResponder(control))
            let editor = try #require(window.firstResponder as? NSTextView)
            editor.selectAll(nil)
            let isSecret = control is NSSecureTextField
            // 普通输入框可拷贝、可剪切；Secret 框的 NSSecureTextView 自己禁掉这两项，与右键菜单一致。粘贴、全选两种都可用。
            #expect(editor.validateMenuItem(copy) == !isSecret, "\(type(of: control))「拷贝」")
            #expect(editor.validateMenuItem(cut) == !isSecret, "\(type(of: control))「剪切」")
            #expect(editor.validateMenuItem(selectAll), "\(type(of: control))「全选」")
        }
    }
}

/// 从 first responder 一直走到窗口（含）的响应链。
@MainActor
private func responderChain(of first: NSResponder, in window: NSWindow) -> [NSResponder] {
    var chain: [NSResponder] = []
    var current: NSResponder? = first
    while let responder = current, chain.count < 32 {
        chain.append(responder)
        if responder === window { break }
        current = responder.nextResponder
    }
    return chain
}

@MainActor
private func offscreenWindow() -> NSWindow {
    NSWindow(contentRect: NSRect(x: 0, y: 0, width: 200, height: 60), styleMask: [.titled], backing: .buffered, defer: false)
}

@MainActor
private func keyDown(_ key: String, keyCode: UInt16, flags: NSEvent.ModifierFlags, in window: NSWindow) -> NSEvent {
    NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: flags, timestamp: ProcessInfo.processInfo.systemUptime,
                     windowNumber: window.windowNumber, context: nil, characters: key, charactersIgnoringModifiers: key,
                     isARepeat: false, keyCode: keyCode)!
}
