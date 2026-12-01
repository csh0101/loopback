import SwiftUI

/// 占位（主控创建，P17 实现并保留签名）：Popover 底部 30pt 的状态栏——左侧归档按钮、右侧警告图标
/// （§11.2）。`openArchive` 由 P18 传入，用来切到「已闭环事项」。P18 把它放在 Popover 最下方。
struct ShellStatusBarView: View {
    let env: AppEnvironment
    let openArchive: () -> Void

    var body: some View { EmptyView() }
}
