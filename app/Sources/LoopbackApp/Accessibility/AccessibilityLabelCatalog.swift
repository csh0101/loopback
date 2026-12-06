import Foundation

/// 附录 D「无障碍清单」与 CR-4（§11.11）：原型 `index.html` 里每个 `aria-label` 在 App 里对应的 VoiceOver 标签。
///
/// 每条记录四处信息：原型原文、附录 D 要求的文案、App 里实际的文案、以及一段能在 `app/Sources/LoopbackApp`
/// 里核对源码的片段。`AccessibilityAuditTests` 用它做两件事：原型的每个 aria-label 都在表里（没有遗漏）；
/// 有 `sourceMarker` 的条目在源码里确实存在（P17/P18/P20 的标签不会被改没）。P19 的标签等它合并后再核对。
struct AccessibilityLabelRequirement: Identifiable, Equatable {
    enum Area: String, CaseIterable {
        case menuBarIcon, popoverContainer, settingsWindow, toolbar, statusBar, navigation, rowActions
        case progress, sheets, settings, routes, notificationSettings, overlay
    }

    /// 负责实现这个标签的包。
    enum Owner: String, CaseIterable {
        case shell = "P17"
        case popover = "P18"
        case settings = "P19"
        case notifications = "P20"
        case system = "系统"
    }

    let id: String
    let area: Area
    let owner: Owner
    /// 原型里的 aria-label 原文（含模板表达式）；原型没有、附录 D 有时写附录 D 的条目。
    let prototype: String
    /// 附录 D 要求的文案。
    let spec: String
    /// App 里实际的文案（插值写成 `<名>` 这类占位）。
    let app: String
    /// 在源码里核对用的字面片段；nil 表示不在源码里核对（系统提供，或由其他包负责）。
    let sourceMarker: String?
    /// App 文案与附录 D 不一致时的原因；nil 表示一致。
    let discrepancy: String?

    init(_ id: String, _ area: Area, _ owner: Owner, prototype: String, spec: String, app: String,
         marker sourceMarker: String? = nil, discrepancy: String? = nil) {
        self.id = id
        self.area = area
        self.owner = owner
        self.prototype = prototype
        self.spec = spec
        self.app = app
        self.sourceMarker = sourceMarker
        self.discrepancy = discrepancy
    }
}

enum AccessibilityLabelCatalog {
    /// 原型里 aria-label 的模板表达式统一写成 `${…}`，与 `index.html` 一致。
    static let all: [AccessibilityLabelRequirement] = [
        // 菜单栏图标（§11.1）
        .init("icon.count", .menuBarIcon, .shell,
              prototype: "回环，${n} 件事项需要你处理", spec: "回环，<N> 件事项需要你处理", app: "回环，<N> 件事项需要你处理",
              marker: #"件事项需要你处理""#),
        .init("icon.none", .menuBarIcon, .shell,
              prototype: "回环，没有需要你处理的事项", spec: "没有需要你处理的事项", app: "没有需要你处理的事项",
              marker: "没有需要你处理的事项"),
        .init("icon.name", .menuBarIcon, .shell,
              prototype: "回环", spec: "回环", app: "回环",
              marker: #"static let appName = "回环""#),
        .init("menubar", .menuBarIcon, .system,
              prototype: "菜单栏", spec: "—", app: "系统菜单栏，不需要标签"),
        // 容器
        .init("popover.container", .popoverContainer, .shell,
              prototype: "回环", spec: "—", app: "回环",
              marker: #"setAccessibilityLabel("回环")"#),
        .init("settings.container", .settingsWindow, .shell,
              prototype: "回环设置", spec: "—", app: "<分区名>（窗口标题）",
              marker: "window.title = section.title",
              discrepancy: "按 §11.9，设置窗口标题等于当前分区名，不叫「回环设置」"),
        // 工具栏与状态栏（§11.2）
        .init("toolbar.pin", .toolbar, .popover, prototype: "${state.pinned ? '取消固定' : '固定窗口'}",
              spec: "固定窗口 / 取消固定", app: "固定窗口 / 取消固定", marker: #""取消固定" : "固定窗口""#),
        .init("toolbar.quickRecord", .toolbar, .popover, prototype: "快速记录", spec: "快速记录", app: "快速记录",
              marker: #"label: "快速记录""#),
        .init("toolbar.settings", .toolbar, .popover, prototype: "设置", spec: "设置", app: "设置", marker: #"label: "设置""#),
        .init("status.archive", .statusBar, .shell, prototype: "查看已闭环事项", spec: "查看已闭环事项", app: "查看已闭环事项",
              marker: #"accessibilityLabel("查看已闭环事项")"#),
        .init("status.service", .statusBar, .shell, prototype: "本地任务服务已停止", spec: "服务与连接器警告", app: "本地任务服务已暂停领取",
              marker: "本地任务服务已暂停领取",
              discrepancy: "按 §11.2 区分「未运行」（横幅、菜单栏图标）与「已暂停领取」（状态栏），不用「已停止」"),
        .init("status.source", .statusBar, .shell, prototype: "连接器异常：微信连接器需要重新授权", spec: "服务与连接器警告",
              app: "<来源名>连接异常", marker: "return \"\\(name)连接异常\"",
              discrepancy: "按 §11.2 改为「<来源名>连接异常」，点击后打开连接器分区定位"),
        // 行内操作与返回（§11.3、§11.7）
        .init("row.complete", .rowActions, .popover, prototype: "完成：${it.title}", spec: "完成：<标题>", app: "完成：<标题>",
              marker: #""\(action.label)：\(title)""#),
        .init("row.snooze", .rowActions, .popover, prototype: "稍后：${it.title}", spec: "稍后：<标题>", app: "稍后：<标题>",
              marker: #"case .snooze: "稍后""#),
        .init("row.wake", .rowActions, .popover, prototype: "现在处理：${it.title}", spec: "现在处理：<标题>", app: "现在处理：<标题>",
              marker: #"case .wake: "现在处理""#),
        .init("row.generic", .rowActions, .popover, prototype: "${esc(label)}", spec: "<动作>：<标题>", app: "<动作>：<标题>",
              marker: #"func accessibilityLabel(_ action: QuickAction) -> String"#),
        .init("nav.back", .navigation, .popover, prototype: "返回回环", spec: "返回回环", app: "返回回环", marker: "返回回环"),
        // 进度（§11.11）
        .init("progress.row", .progress, .popover, prototype: "${esc(it.title)}进度", spec: "<标题>进度", app: "<标题>进度",
              marker: #""\(item.title)进度""#),
        .init("progress.detail", .progress, .popover, prototype: "任务进度", spec: "任务进度", app: "任务进度", marker: "任务进度"),
        .init("progress.percent", .progress, .popover, prototype: "—", spec: "<N>%", app: "<N>%",
              marker: #""\(percent)%""#),
        .init("progress.flow", .progress, .popover, prototype: "闭环进度", spec: "—", app: "闭环进度", marker: "闭环进度"),
        // 面板与设置窗口（§11.5、§11.9）
        .init("sheet.close", .sheets, .popover, prototype: "关闭", spec: "关闭", app: "关闭", marker: #"label: "关闭""#),
        .init("quickRecord.who", .sheets, .popover, prototype: "交给谁", spec: "—", app: "交给谁", marker: "交给谁"),
        .init("settings.close", .settingsWindow, .shell, prototype: "关闭设置窗口", spec: "关闭设置窗口", app: "关闭设置窗口",
              marker: "关闭设置窗口"),
        .init("settings.sections", .settings, .settings, prototype: "设置分区", spec: "设置分区", app: "设置分区",
              marker: "SettingsAccessibility.sidebar"),
        .init("settings.category", .settings, .settings, prototype: "分类", spec: "分类", app: "分类",
              marker: "SettingsAccessibility.categories"),
        .init("settings.search", .settings, .settings, prototype: "搜索连接器", spec: "搜索连接器", app: "搜索连接器",
              marker: "SettingsAccessibility.connectorSearch"),
        .init("settings.manage", .settings, .settings, prototype: "管理 ${esc(c.name)}", spec: "管理 <名>", app: "管理 <名>",
              marker: "static func manage(_ name: String)"),
        // 路由图（§10）
        .init("route.simulate", .routes, .settings, prototype: "模拟一条来自 ${esc(r.name)} 的新消息",
              spec: "发一条来自 <来源> 的测试事项", app: "发一条来自 <来源> 的测试事项",
              marker: "static func testItem(from source: String)",
              discrepancy: "按附录 D 与 D-46，「模拟新消息」改为「发一条测试事项」，不建真实事项"),
        .init("route.source", .routes, .settings, prototype: "从 ${esc(r.name)} 拉线，到智能体", spec: "从 <来源> 拉线，到智能体",
              app: "从 <来源> 拉线，到智能体", marker: "static func sourcePort(_ source: String)"),
        .init("route.agent", .routes, .settings, prototype: "从来源拉线到 ${esc(a.name)}", spec: "从来源拉线到 <智能体>",
              app: "从来源拉线到 <智能体>", marker: "static func agentPort(_ agent: String)"),
        .init("route.avatar", .routes, .settings, prototype: "${esc(a.name)}，${esc(lineOf(a))}", spec: "<名字>，<状态>",
              app: "<名字>，<状态>", marker: "static func avatar(_ agent: String, status: String)"),
        // 通知设置（§11.9）
        .init("notify.dndStart", .notificationSettings, .settings, prototype: "免打扰开始时间", spec: "免打扰开始时间", app: "免打扰开始时间",
              marker: "SettingsAccessibility.dndStart"),
        .init("notify.dndEnd", .notificationSettings, .settings, prototype: "免打扰结束时间", spec: "—", app: "免打扰结束时间",
              marker: "SettingsAccessibility.dndEnd"),
        .init("notify.digest", .notificationSettings, .settings, prototype: "摘要频率", spec: "摘要频率", app: "摘要频率",
              marker: "SettingsAccessibility.digestFrequency"),
        // CR-4 机制：所有图标按钮都走 P18 的 PopoverControl——可聚焦、自绘焦点环、按钮特征加标签
        .init("control.focusable", .toolbar, .popover, prototype: "—", spec: "—", app: "PopoverControl 可聚焦",
              marker: ".focusable(isEnabled && layerActive)"),
        .init("control.focusRing", .toolbar, .popover, prototype: "—", spec: "—", app: "PopoverControl 焦点环",
              marker: "strokeBorder(palette.accent"),
        .init("control.buttonTrait", .toolbar, .popover, prototype: "—", spec: "—", app: "PopoverControl 按钮特征与标签",
              marker: ".accessibilityAddTraits(.isButton)"),
        // AM-041：研究候选、发起、结构化打回与成果轮次
        .init("research.candidates", .rowActions, .popover, prototype: "—", spec: "—", app: "研究候选",
              marker: #"title: "研究候选""#),
        .init("research.launch", .rowActions, .popover, prototype: "—", spec: "—", app: "发起研究：<标题>",
              marker: #"case .launchResearch: "发起研究""#),
        .init("research.ignore", .rowActions, .popover, prototype: "—", spec: "—", app: "忽略：<标题>",
              marker: #"case .ignore: "忽略""#),
        .init("research.question", .progress, .popover, prototype: "—", spec: "—", app: "研究问题",
              marker: #"case .researchQuestion: "研究问题""#),
        .init("research.decision", .progress, .popover, prototype: "—", spec: "—", app: "要做的决策",
              marker: #"case .researchDecision: "要做的决策""#),
        .init("research.rejectReason", .sheets, .popover, prototype: "—", spec: "—", app: "打回原因：<原因>",
              marker: #""打回原因：\(reason)""#),
        .init("artifacts.round", .sheets, .popover, prototype: "—", spec: "—", app: "成果轮次",
              marker: #"accessibilityLabel(Text(verbatim: "成果轮次"))"#),
        // P20：屏幕提示条浮层（原型 .toast-host 为 role="status" aria-live="polite")
        .init("overlay.text", .overlay, .notifications, prototype: "—", spec: "提示条文案", app: "提示条文案",
              marker: "announce(toast.text)"),
        .init("overlay.undo", .overlay, .notifications, prototype: "—", spec: "撤销", app: "撤销",
              marker: #"button("撤销")"#),
        .init("overlay.view", .overlay, .notifications, prototype: "—", spec: "查看", app: "查看", marker: #"button("查看")"#),
    ]

    static func requirement(id: String) -> AccessibilityLabelRequirement? {
        all.first { $0.id == id }
    }
}

/// CR-4 核对结果。
struct AccessibilityAuditFinding: Equatable {
    enum Severity: Equatable {
        /// 源码里找不到应有标签的片段。
        case missingLabel
        /// App 文案与附录 D 不一致但目录里没有登记原因。
        case unlistedDiscrepancy
        /// 原型里的 aria-label 在目录里没有条目。
        case unmappedPrototypeLabel
    }

    let severity: Severity
    let requirementID: String
    let detail: String
}

/// 对源码做 CR-4 核对：有 `sourceMarker` 的条目必须能在源码里找到；与附录 D 不一致的必须登记原因。
/// `owners` 用来只核对部分包（P19 合并前它的标签还不存在）。
enum AccessibilityAudit {
    static func run(requirements: [AccessibilityLabelRequirement] = AccessibilityLabelCatalog.all,
                    owners: Set<AccessibilityLabelRequirement.Owner>,
                    sources: String,
                    prototypeLabels: [String] = []) -> [AccessibilityAuditFinding] {
        var findings: [AccessibilityAuditFinding] = []
        for requirement in requirements where owners.contains(requirement.owner) {
            if let marker = requirement.sourceMarker, !sources.contains(marker) {
                findings.append(.init(severity: .missingLabel, requirementID: requirement.id,
                                      detail: "源码里找不到「\(marker)」"))
            }
            if requirement.spec != "—", requirement.discrepancy == nil, !matches(requirement.spec, requirement.app) {
                findings.append(.init(severity: .unlistedDiscrepancy, requirementID: requirement.id,
                                      detail: "「\(requirement.app)」与附录 D 的「\(requirement.spec)」不一致"))
            }
        }
        let mapped = Set(requirements.map(\.prototype))
        for label in prototypeLabels where !mapped.contains(label) {
            findings.append(.init(severity: .unmappedPrototypeLabel, requirementID: "", detail: "原型 aria-label「\(label)」没有对应条目"))
        }
        return findings
    }

    /// 从原型 HTML 里抽出全部 aria-label 的值（含 JS 里的）。
    static func prototypeLabels(in html: String) -> [String] {
        var result: [String] = []
        var rest = html[...]
        while let open = rest.range(of: "aria-label=") {
            rest = rest[open.upperBound...]
            let quote = rest.first
            guard quote == "\"" || quote == "'" else { continue }
            let endQuote = rest.dropFirst().firstIndex(of: quote!) ?? rest.endIndex
            result.append(String(rest[rest.index(after: rest.startIndex)..<endQuote]))
            rest = rest[endQuote...]
        }
        return result
    }

    /// 附录 D 的占位（<标题>、<名>、<来源>、<智能体>、<N>）与 App 文案比对；两边都按占位切开后逐段相等才算一致。
    private static func matches(_ spec: String, _ app: String) -> Bool {
        let placeholder = /<[^>]+>/
        let specParts = spec.split(separator: " / ").map { $0.split(separator: "、").map(String.init) }.flatMap { $0 }
        let appParts = app.split(separator: " / ").map { $0.split(separator: "、").map(String.init) }.flatMap { $0 }
        func normalize(_ s: String) -> [String] { s.replacing(_: placeholder, with: "<>").components(separatedBy: "<>").map { $0.trimmingCharacters(in: .whitespaces) } }
        return specParts.count == appParts.count && zip(specParts, appParts).allSatisfy { normalize($0) == normalize($1) }
    }
}
