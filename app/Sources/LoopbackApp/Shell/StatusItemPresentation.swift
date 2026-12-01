import Foundation

/// SPEC §11.1：菜单栏图标的可见状态。纯值类型，与 AppKit 无关，便于测试（A-02 的图标数字、
/// §11.1 的 VoiceOver 标签、连不上服务时的警告叠加）。
struct StatusItemState: Equatable, Sendable {
    /// 「需要你」数量 N（N > 0 时显示）。连不上服务时隐藏，为 nil。
    var badgeText: String?
    /// §11.1 规定的 VoiceOver 标签。
    var accessibilityLabel: String
    /// 连不上服务时叠加的小警告标记（§11.1）。
    var showsWarning: Bool
    /// N 增加时数字轻微放大一次（§11.1）；开启“减少动态效果”时不放大。
    var bumpsBadge: Bool
}

/// SPEC §11.1。把模型里的数量与连接状态翻译成菜单栏图标的显示状态。
enum StatusItemPresentation {
    /// §11.1：图标与数字的 VoiceOver 名称。
    static let appName = "回环"

    /// - Parameters:
    ///   - needCount: `model.counts.need`（§11.2「需要你 N」）。
    ///   - isConnected: 已订阅、能收到事件时为 true（`ConnectionState.connected`）。
    ///   - previousNeedCount: 上一次显示的数量；nil 表示首次加载，不算“增加”，不放大。
    ///   - reduceMotion: 系统“减少动态效果”（§11.11）。
    static func state(
        needCount: Int,
        isConnected: Bool,
        previousNeedCount: Int?,
        reduceMotion: Bool
    ) -> StatusItemState {
        let need = max(0, needCount)
        // §11.1：连不上服务时隐藏数字，改为叠加警告标记。
        guard isConnected else {
            return StatusItemState(
                badgeText: nil,
                accessibilityLabel: "\(appName)，本地任务服务未运行",
                showsWarning: true,
                bumpsBadge: false
            )
        }
        let label = need > 0
            ? "\(appName)，\(need) 件事项需要你处理"
            : "\(appName)，没有需要你处理的事项"
        let increased = previousNeedCount.map { need > $0 } ?? false
        return StatusItemState(
            badgeText: need > 0 ? String(need) : nil,
            accessibilityLabel: label,
            showsWarning: false,
            // §11.1：N 增加时数字轻微放大一次；减少动态效果时不放大。
            bumpsBadge: need > 0 && increased && !reduceMotion
        )
    }
}
