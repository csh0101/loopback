import Foundation
import Observation

/// 外壳与 SwiftUI 视图之间共享的少量运行时状态。
///
/// `ShellBannerView(env:)` 与 `ShellStatusBarView(env:openArchive:)` 的签名由主控冻结（AM-023），
/// 只拿得到 `AppEnvironment`；「启动服务失败」这类外壳状态与需要 AppKit 的动作因此放在这里，
/// 由外壳赋值、视图读取。判断规则本身在 `ShellBannerPresentation` 等纯逻辑里，可以单测。
@MainActor
@Observable
final class ShellRuntime {
    static let shared = ShellRuntime()

    var disconnectedSince: [String: Date] = [:]

    /// 上一次「启动服务」失败了（§16 F6：显示「服务启动失败」和「查看日志」）。
    private(set) var startServiceFailed = false

    /// 横幅按钮要执行的 AppKit 侧动作，由外壳赋值。
    var openLoginItems: @MainActor () -> Void = {}
    var revealBackup: @MainActor () -> Void = {}
    var viewLog: @MainActor () -> Void = {}
    var reinstallService: @MainActor () -> Void = {}

    /// 记录一次「启动服务」的结果。
    func noteStartResult(succeeded: Bool) {
        startServiceFailed = !succeeded
    }

    /// 执行横幅按钮（§11.2）。
    func perform(_ action: ShellBannerAction) {
        switch action {
        case .startService: return // 由视图直接调用 env.startService()，见 ShellBannerView
        case .openLoginItems: openLoginItems()
        case .reinstallService: reinstallService()
        case .revealBackup: revealBackup()
        case .viewLog: viewLog()
        }
    }
}
