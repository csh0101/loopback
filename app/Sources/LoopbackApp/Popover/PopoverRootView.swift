import SwiftUI

/// 占位（主控创建，P18 实现并保留签名）：Popover 的全部内容——工具栏、分组列表、详情、面板、归档、
/// 提示条（§11.2–§11.8）。外壳（P17）用 NSHostingController 把它放进 NSPopover。
struct PopoverRootView: View {
    let env: AppEnvironment

    var body: some View {
        Text("回环")
            .frame(width: 372, height: 424)
    }
}
