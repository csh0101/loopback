import SwiftUI

/// 占位（主控创建，P17 实现并保留签名）：Popover 内容区顶部的横幅——服务未运行、后台服务被禁用、
/// 版本不匹配等（§11.2、§3.6）。P18 把它放在内容区最上方。
struct ShellBannerView: View {
    let env: AppEnvironment

    var body: some View { EmptyView() }
}
