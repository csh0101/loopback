import Foundation
import LoopbackClient

/// 横幅上的按钮所触发的动作（§11.2、§3.6、§16 F6/F8/F15）。由外壳执行。
enum ShellBannerAction: Equatable, Sendable {
    /// 「启动服务」：安装或重新加载后台服务（§16 F6）。
    case startService
    /// 「打开登录项设置」：打开“系统设置 › 通用 › 登录项”（§3.6）。
    case openLoginItems
    /// 版本不匹配时重新安装服务（§16 F15 的恢复步骤，§3.6）。
    case reinstallService
    /// 降级模式下在访达中显示备份目录（§16 F8）。
    case revealBackup
    /// 降级模式和启动失败时查看日志（§16 F6、F8）。
    case viewLog
}

/// 横幅上的一个按钮。文案取自 SPEC 原文。
struct ShellBannerButton: Equatable, Sendable {
    var title: String
    var action: ShellBannerAction
}

/// Popover 内容区顶部的横幅（§11.2）。`nil` 表示不显示横幅。
struct ShellBanner: Equatable, Sendable {
    var title: String
    var detail: String?
    var primary: ShellBannerButton?
    var secondary: ShellBannerButton?

    init(
        title: String,
        detail: String? = nil,
        primary: ShellBannerButton? = nil,
        secondary: ShellBannerButton? = nil
    ) {
        self.title = title
        self.detail = detail
        self.primary = primary
        self.secondary = secondary
    }
}

/// SPEC §11.2、§3.6、§16 F6/F8/F15、A-11。把连接状态翻译成横幅。
///
/// 文案与 `ConnectionState.bannerText`（P06 冻结）必须一致——A-11 的测试同时核对两者。
enum ShellBannerPresentation {
    /// - Parameters:
    ///   - connection: `model.connection`。
    ///   - startFailure: 上一次「启动服务」失败了（§16 F6）。
    static func banner(connection: ConnectionState, startFailure: Bool = false, lastError: String? = nil) -> ShellBanner? {
        switch connection {
        case _ where lastError == "无法验证身份，请重启回环" && connection != .serviceDisabled && connection != .connected:
            return ShellBanner(title: "无法验证身份，请重启回环")
        case .connected, .connecting:
            return nil
        case .notRunning:
            if startFailure {
                // §16 F6：失败时显示「服务启动失败」和「查看日志」。
                return ShellBanner(
                    title: "服务启动失败",
                    primary: ShellBannerButton(title: "启动服务", action: .startService),
                    secondary: ShellBannerButton(title: "查看日志", action: .viewLog)
                )
            }
            return ShellBanner(
                title: "本地任务服务未运行",
                primary: ShellBannerButton(title: "启动服务", action: .startService)
            )
        case .serviceDisabled:
            // §3.6：检测到被禁用后显示规定文案与按钮，MUST NOT 反复重试。
            return ShellBanner(
                title: "回环后台服务被系统设置禁用了",
                primary: ShellBannerButton(title: "打开登录项设置", action: .openLoginItems)
            )
        case .versionMismatch:
            // §16 F15：检测到版本不匹配，恢复方式是重新安装（§3.6）。
            return ShellBanner(
                title: "服务版本不匹配，请重启回环服务",
                primary: ShellBannerButton(title: "重启服务", action: .reinstallService)
            )
        case .degraded(let reason):
            // §16 F8：显示具体原因，并提供「在访达中显示备份」「查看日志」。
            return ShellBanner(
                title: reason ?? "数据文件无法打开",
                primary: ShellBannerButton(title: "在访达中显示备份", action: .revealBackup),
                secondary: ShellBannerButton(title: "查看日志", action: .viewLog)
            )
        }
    }
}
