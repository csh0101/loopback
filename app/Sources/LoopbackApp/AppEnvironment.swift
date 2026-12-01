import AppKit
import Observation
import LoopbackClient

/// App 各部分之间的冻结接缝（主控维护，第 3 波开工前冻结）：
/// 外壳（P17，Shell/**）创建它并持有；Popover（P18）、设置窗口（P19）、通知（P20）只通过它读模型、发命令、
/// 请外壳打开或收起窗口。新增成员走变更申请。SPEC §11、§18.12。
@MainActor
@Observable
final class AppEnvironment {
    /// 只读模型（P06）。界面只读它，命令一律经 `client`。
    let model: LoopbackModel
    /// 到 loopbackd 的连接（P06）。
    let client: LoopbackAppClient

    /// 「固定窗口」是否开启（§11.2）。开启时点击外部、按 Esc 都不收起 Popover；外壳读取它。
    var isPopoverPinned = false

    /// 打开设置窗口并定位到某个分区（§11.9）；同时收起 Popover。由外壳赋值。
    var openSettings: (SettingsSection) -> Void = { _ in }
    /// 收起 Popover（例如执行「回到 X」之后）。由外壳赋值。
    var closePopover: () -> Void = {}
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
