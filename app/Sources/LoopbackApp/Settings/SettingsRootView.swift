import SwiftUI

// 用 macOS 14 自带的 State 属性包装器（只有 Command Line Tools 时也能编译），与 P18 的做法一致。
typealias SettingsState<Value> = SwiftUI.State<Value>

/// 设置窗口的全部内容（§11.9）：左侧五个分区，右侧当前分区；窗口本身由外壳（P17）承载，窗口标题跟着 `section` 变。
struct SettingsRootView: View {
    let env: AppEnvironment
    @Binding var section: SettingsSection
    @SettingsState private var controller: SettingsController
    @Environment(\.colorSchemeContrast) private var contrast
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    init(env: AppEnvironment, section: Binding<SettingsSection>, controller: SettingsController? = nil) {
        self.env = env
        _section = section
        // 预览 harness 可注入同一个控制器来驱动详情与选中态；生产缺省时保持原创建路径。
        _controller = SettingsState(initialValue: controller ?? SettingsController(env: env))
    }

    var body: some View {
        @Bindable var controller = controller
        HStack(spacing: 0) {
            SettingsSidebar(section: $section)
            Divider()
            ZStack(alignment: .bottom) {
                VStack(spacing: 0) {
                    switch section {
                    case .connectors: SettingsConnectorsPage(controller: controller)
                    case .agents: SettingsAgentsPage(controller: controller, reduceMotion: reduceMotion)
                    case .rules: SettingsRulesPageView(controller: controller)
                    case .notifications: SettingsNotificationsPageView(controller: controller)
                    case .privacy: SettingsPrivacyPageView(controller: controller)
                    }
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .disabled(controller.isStale)
                .opacity(controller.isStale ? 0.55 : 1)
                if let toast = controller.toasts.current {
                    SettingsToastView(toast: toast) { action in
                        Task { await controller.hooks.toastAction(action) }
                    }
                    .padding(.bottom, 12)
                    .allowsHitTesting(!controller.isStale)
                }
            }
        }
        .frame(minWidth: SettingsWindowStyle.minimumSize.width, minHeight: SettingsWindowStyle.minimumSize.height)
        // 原型 `.win` 的 `--pop-bg`：与 Popover 同一套底色和蓝/橙/红径向渐变，叠在系统材质上；材质糊的是窗口后面的桌面，
        // 窗口本身的透明设置在 SettingsWindowController。标题栏透明、内容铺到标题栏下面（fullSizeContentView），
        // 所以底要 ignoresSafeArea 连标题栏一起盖住，否则那一条会直接露出桌面；内容本身仍避开标题栏安全区。
        .background { GlassSurfaceBackground(style: .popover).ignoresSafeArea() }
        .overlay {
            if let confirm = controller.confirm {
                // 断线时确认框里的「移除」/「清除」也不可用（§11.2 整体置灰）。
                SettingsConfirmView(controller: controller, confirm: confirm).disabled(controller.isStale)
            }
        }
        .onAppear {
            locate(env.settingsSourceID)
            controller.refreshNotificationAuthorization()
        }
        .onChange(of: env.settingsSourceID) { _, id in locate(id) }
        .onChange(of: controller.model.snapshot) { _, _ in controller.modelDidChange() }
        .task {
            // 相对时间、测试事项高亮的过期、乐观覆盖的回收。
            while !Task.isCancelled {
                controller.tick()
                let delay: Duration = controller.routeGraph.flash == nil ? .seconds(30) : .milliseconds(250)
                do { try await Task.sleep(for: delay) } catch { return }
            }
        }
        .onExitCommand { controller.confirm.map { _ in controller.dismissConfirm() } }
        .preferredColorScheme(.dark)
        .environment(\.popoverPalette, contrast == .increased ? .increased : .standard)
    }

    /// AM-031：外壳写入 `settingsSourceID` 后定位到对应卡片，用完即清，下次同一个来源还能再触发。
    private func locate(_ sourceID: String?) {
        guard let sourceID else { return }
        section = controller.locate(sourceID: sourceID)
        env.settingsSourceID = nil
    }
}

/// 左侧边栏（§11.9「左侧边栏五个分区」），VoiceOver 读作「设置分区」。
struct SettingsSidebar: View {
    @Binding var section: SettingsSection
    @Environment(\.popoverPalette) private var palette

    private static let symbols: [SettingsSection: String] = [
        .connectors: "cable.connector", .agents: "terminal", .rules: "slider.horizontal.3",
        .notifications: "bell", .privacy: "shield",
    ]

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            ForEach(SettingsSection.allCases, id: \.self) { candidate in
                Button { section = candidate } label: {
                    HStack(spacing: 8) {
                        Image(systemName: Self.symbols[candidate] ?? "circle").frame(width: 16)
                        Text(verbatim: candidate.title)
                        Spacer()
                    }
                    .font(.system(size: PopoverMetrics.textMD))
                    .foregroundStyle(section == candidate ? palette.fg : palette.muted)
                    .padding(.horizontal, 10)
                    .frame(height: 30)
                    .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM).fill(section == candidate ? palette.selection : .clear))
                    .contentShape(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM))
                }
                .buttonStyle(.plain)
                .accessibilityAddTraits(section == candidate ? [.isSelected] : [])
                .accessibilityLabel(Text(verbatim: candidate.title))
            }
            Spacer()
        }
        .padding(12)
        .frame(width: SettingsWindowStyle.sidebarWidth)
        .background(SettingsWindowStyle.sidebarTint)
        .accessibilityElement(children: .contain)
        .accessibilityLabel(Text(verbatim: SettingsAccessibility.sidebar))
    }
}

/// §11.8 提示条：设置窗口打开时显示在设置窗口里；动作经 `toastAction` 执行（AM-031）。
struct SettingsToastView: View {
    let toast: AppToast
    let perform: (AppToast.Action) -> Void
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        HStack(spacing: 8) {
            Text(verbatim: toast.text).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(.white).lineLimit(2)
            switch toast.action {
            case .none:
                EmptyView()
            case .undo:
                button("撤销") { perform(toast.action) }
            case .view:
                button("查看") { perform(toast.action) }
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 8)
        .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusMD).fill(palette.toastBg))
        .shadow(color: .black.opacity(0.35), radius: 10, y: 4)
        .accessibilityElement(children: .contain)
    }

    private func button(_ title: String, action: @escaping () -> Void) -> some View {
        Button(title, action: action)
            .buttonStyle(.link)
            .font(.system(size: PopoverMetrics.textSM, weight: .semibold))
            .foregroundStyle(palette.toastLink)
    }
}

/// 确认框（§10「移除记录」、§11.9「清除全部数据？」）：取消 + 红色的确认按钮。
struct SettingsConfirmView: View {
    let controller: SettingsController
    let confirm: SettingsConfirm
    @Environment(\.popoverPalette) private var palette
    @FocusState private var focused: Bool

    var body: some View {
        ZStack {
            // 确认框的幕布连标题栏一起盖住（内容铺到标题栏下面，见 SettingsWindowController）。
            Color.black.opacity(0.45).ignoresSafeArea()
            VStack(alignment: .leading, spacing: 10) {
                Text(verbatim: title).font(.system(size: PopoverMetrics.textLG, weight: .semibold)).foregroundStyle(palette.fg)
                    .accessibilityAddTraits(.isHeader)
                Text(verbatim: message).font(.system(size: PopoverMetrics.textMD)).foregroundStyle(palette.fg2)
                    .fixedSize(horizontal: false, vertical: true)
                HStack {
                    Spacer()
                    SettingsButton("取消") { controller.dismissConfirm() }
                        .focused($focused)
                    SettingsButton(confirmTitle, kind: .danger) { controller.confirmClearOrRemove() }
                }
            }
            .padding(16)
            .frame(width: 360, alignment: .leading)
            // 原型 `.confirm .box` 的 `--sheet-bg`。
            .background { GlassSurfaceBackground(style: .sheet).clipShape(RoundedRectangle(cornerRadius: PopoverMetrics.radiusMD)) }
            .overlay(RoundedRectangle(cornerRadius: PopoverMetrics.radiusMD).strokeBorder(Color.white.opacity(0.16), lineWidth: 0.5))
            .shadow(color: .black.opacity(0.5), radius: 20, y: 8)
        }
        .accessibilityElement(children: .contain)
        .accessibilityAddTraits(.isModal)
        .onAppear { focused = true }
    }

    private var title: String {
        switch confirm {
        case .removeClient(let id): return controller.snapshot.clients[id].map { "移除 \($0.displayName) 的记录？" } ?? "移除记录？"
        case .clearData: return SettingsPrivacyPage.clearTitle
        }
    }

    private var message: String {
        switch confirm {
        case .removeClient(let id):
            if let strip = agentStrip(id) { return strip.removeMessage }
            return "只移除这条接入记录，不影响任何任务。"
        case .clearData: return controller.privacyPage.clearMessage
        }
    }

    private var confirmTitle: String {
        switch confirm {
        case .removeClient: return "移除"
        case .clearData: return "清除"
        }
    }

    private func agentStrip(_ id: String) -> SettingsAgentStrip? {
        controller.routeAgents.first { $0.id == id }.map { SettingsAgentStrip.make($0, snapshot: controller.snapshot) }
    }
}

extension SettingsController {
    /// 确认框的确认按钮：按当前确认的操作执行。
    func confirmClearOrRemove() {
        switch confirm {
        case .removeClient: confirmRemoveClient()
        case .clearData: confirmClear()
        case nil: break
        }
    }
}
