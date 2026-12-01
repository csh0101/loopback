import SwiftUI

/// 占位（主控创建，P19 实现并保留签名）：设置窗口的全部内容（§11.9）。外壳（P17）负责窗口本身，
/// 用 NSHostingController 承载它；`section` 是当前分区，切换分区时由它改写。
struct SettingsRootView: View {
    let env: AppEnvironment
    @Binding var section: SettingsSection

    var body: some View {
        Text(section.title)
            .frame(minWidth: 720, minHeight: 480)
    }
}
