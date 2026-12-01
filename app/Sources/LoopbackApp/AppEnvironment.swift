import AppKit
import Observation
import LoopbackClient

/// 全局提示条内容（§11.8）。动作由 Popover 的控制器经 AppEnvironment.toastAction 执行，
/// 因而同一条提示在设置窗口或屏幕浮层里也能撤销或查看。
struct AppToast: Equatable, Identifiable {
    enum Action: Equatable {
        case none
        case undo(token: String)
        case view(ItemID)
    }

    let id: Int
    let text: String
    let action: Action
    var duration: TimeInterval { action == .none ? 2.8 : 5 }
}

/// 全 App 共用一份提示条状态；新提示替换旧提示。
@MainActor
@Observable
final class AppToastCenter {
    private(set) var current: AppToast?
    @ObservationIgnored private var counter = 0
    @ObservationIgnored private var timer: Task<Void, Never>?
    /// 测试可关闭自动消失，检查文案和时长。
    @ObservationIgnored var autoDismiss = true

    func show(_ text: String, action: AppToast.Action = .none) {
        counter += 1
        let toast = AppToast(id: counter, text: text, action: action)
        current = toast
        timer?.cancel()
        guard autoDismiss else { return }
        timer = Task { [weak self] in
            try? await Task.sleep(for: .seconds(toast.duration))
            guard !Task.isCancelled else { return }
            self?.dismiss(id: toast.id)
        }
    }

    func dismiss(id: Int? = nil) {
        guard let current, id == nil || current.id == id else { return }
        self.current = nil
        timer?.cancel()
    }
}

/// App 各部分之间的冻结接缝（主控维护；AM-031 扩展第 4 波接缝）：
/// 外壳（P17，Shell/**）创建它并持有；Popover（P18）、设置窗口（P19）、通知（P20）只通过它读模型、发命令、
/// 请外壳打开或收起窗口。新增成员走变更申请。SPEC §11、§18.12。
@MainActor
@Observable
final class AppEnvironment {
    /// 只读模型（P06）。界面只读它，命令一律经 `client`。
    let model: LoopbackModel
    /// 到 loopbackd 的连接（P06）。
    let client: LoopbackAppClient

    /// 「固定窗口」是否开启（§11.2）。开启时点击外部、App 失活、按 Esc 都不收起 Popover；外壳在收起时读取它。
    var isPopoverPinned = false
    /// 窗口可见性由外壳维护，供 §11.8 选择提示条位置。
    var isPopoverOpen = false
    var isSettingsOpen = false
    /// 设置页需要定位的来源；普通打开时为 nil。由外壳在打开前更新。
    var settingsSourceID: String?

    /// 全局提示条及其动作。P18 提供动作执行，P19/P20 负责在各自窗口或浮层展示。
    let toasts = AppToastCenter()
    var toastAction: (AppToast.Action) async -> Void = { _ in }

    /// 打开设置窗口并定位到分区，可选定位到具体来源（§9.6、§11.9）；同时收起 Popover。
    var openSettings: (SettingsSection, String?) -> Void = { _, _ in }
    /// 关闭设置窗口；外壳会按 §11.9 重新打开 Popover。
    var closeSettings: () -> Void = {}
    /// 打开 Popover（通知点击时）。由外壳赋值；重复调用应安全。
    var openPopover: () -> Void = {}
    /// 收起 Popover（例如执行「回到 X」之后）。由外壳赋值。
    var closePopover: () -> Void = {}
    /// Popover 窗口里按 Esc（§11.7，AM-034、AM-035）。由 P18 赋值为 `handleKey(.escape)`：按确认框 → 面板 → 详情或归档 → 根列表
    /// 逐层返回，只在根列表且未固定时经 `closePopover` 收起；返回 true 表示事件已消费（固定时在根列表也消费）。
    /// 这是 Esc 唯一的入口：外壳 `ShellPopoverController` 的本地监听调用它，消费了就吞掉事件；Popover 内容不再挂 `onExitCommand`，
    /// NSPopover 也不再自己处理 Esc（behavior 固定 `.applicationDefined`）。
    var popoverEscape: () -> Bool = { false }
    /// 横幅里的「启动服务」：启动或重新加载后台服务（§3.6、§11.2）。由外壳赋值。
    var startService: () -> Void = {}

    init(model: LoopbackModel, client: LoopbackAppClient) {
        self.model = model
        self.client = client
    }
}

/// 设置窗口左侧的五个分区（§11.9）。窗口标题等于 `title`。
enum SettingsSection: String, CaseIterable, Sendable {
    case connectors
    case agents
    case rules
    case notifications
    case privacy

    var title: String {
        switch self {
        case .connectors: return "连接器"
        case .agents: return "智能体接入"
        case .rules: return "生成规则"
        case .notifications: return "通知"
        case .privacy: return "数据与隐私"
        }
    }
}
