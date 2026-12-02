import SwiftUI

// 设置窗口的共用样式（SPEC §11.10）：沿用 Popover 的深色 token（`PopoverPalette`），优先用系统控件再按 token 调整。

/// 设置窗口的尺寸与底色 token（原型 `.win`）：窗口底是 `GlassSurfaceStyle.popover`（`--pop-bg`），侧栏叠一层 `--win-side`。
enum SettingsWindowStyle {
    static let minimumSize = CGSize(width: 720, height: 480)
    static let sidebarWidth: CGFloat = 168
    /// 原型 `--win-side`：rgba(255, 255, 255, 0.04)。
    static let sidebarTint = Color.white.opacity(0.04)
}

/// 分区里的小标题（原型 `.sec`），如「已连接」「事件路由」。
struct SettingsSectionHeader: View {
    let title: String
    var count: Int?
    var trailing: String?
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        HStack(alignment: .firstTextBaseline) {
            Text(verbatim: title)
                .font(.system(size: PopoverMetrics.textLG, weight: .semibold))
                .foregroundStyle(palette.fg)
                .accessibilityAddTraits(.isHeader)
            if let count { Text(verbatim: "\(count)").font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.meta) }
            if let trailing {
                Spacer()
                Text(verbatim: trailing).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted)
            }
        }
        .padding(.top, 4)
    }
}

/// 圆角分组（原型 `.group`）。
struct SettingsGroup<Content: View>: View {
    @ViewBuilder let content: () -> Content
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            content()
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 14)
        .padding(.vertical, 6)
        .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusMD, style: .continuous).fill(palette.groupBg))
        .overlay(RoundedRectangle(cornerRadius: PopoverMetrics.radiusMD, style: .continuous).strokeBorder(palette.sep, lineWidth: 0.5))
    }
}

/// 一行：左边名字和副标题，右边控件；行与行之间一条细线。
struct SettingsRow<Controls: View>: View {
    let title: String
    var subtitle: String?
    var locked: Bool = false
    var error: String? = nil
    @ViewBuilder let controls: () -> Controls
    @Environment(\.popoverPalette) private var palette

    init(_ title: String, subtitle: String? = nil, locked: Bool = false, error: String? = nil,
         @ViewBuilder controls: @escaping () -> Controls) {
        self.title = title
        self.subtitle = subtitle
        self.locked = locked
        self.error = error
        self.controls = controls
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(alignment: .center, spacing: 12) {
                VStack(alignment: .leading, spacing: 2) {
                    Text(verbatim: title).font(.system(size: PopoverMetrics.textMD)).foregroundStyle(palette.fg)
                    if let subtitle {
                        Text(verbatim: subtitle).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    if locked {
                        Label("固定开启", systemImage: "lock.fill")
                            .font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.meta)
                            .labelStyle(.titleAndIcon)
                    }
                }
                Spacer(minLength: 8)
                controls()
            }
            if let error {
                Text(verbatim: error).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.dangerText)
            }
        }
        .padding(.vertical, 8)
    }
}

/// 开关行：系统 Toggle，VoiceOver 读名字；`extra` 是开关旁边的控件（时间框、频率）。
struct SettingsSwitchRow<Extra: View>: View {
    let item: SettingsSwitchItem
    let toggle: @MainActor (Bool) -> Void
    @ViewBuilder let extra: () -> Extra

    init(_ item: SettingsSwitchItem, toggle: @escaping @MainActor (Bool) -> Void, @ViewBuilder extra: @escaping () -> Extra) {
        self.item = item
        self.toggle = toggle
        self.extra = extra
    }

    var body: some View {
        SettingsRow(item.title, subtitle: item.subtitle, locked: item.locked) {
            extra()
            Toggle(item.title, isOn: Binding(get: { item.isOn }, set: toggle))
                .toggleStyle(.switch)
                .labelsHidden()
                .disabled(!item.enabled)
                .accessibilityLabel(Text(verbatim: item.title))
                .help(item.enabled ? item.title : (item.subtitle ?? item.title))
        }
    }
}

extension SettingsSwitchRow where Extra == EmptyView {
    init(_ item: SettingsSwitchItem, toggle: @escaping @MainActor (Bool) -> Void) {
        self.init(item, toggle: toggle) { EmptyView() }
    }
}

/// 行之间的分隔线。
struct SettingsRowDivider: View {
    @Environment(\.popoverPalette) private var palette
    var body: some View { Divider().overlay(palette.sep) }
}

/// 连接状态标记：小圆点加文字（§11.10「状态用小圆点加文字表示」）。
struct SettingsStatusBadge: View {
    let status: SettingsConnectorStatus
    var symbol: String? = nil
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        HStack(spacing: 5) {
            Circle().fill(color).frame(width: 7, height: 7).accessibilityHidden(true)
            if let symbol { Image(systemName: symbol).font(.system(size: 10)) }
            Text(verbatim: status.title).font(.system(size: PopoverMetrics.textSM, weight: .medium))
        }
        .foregroundStyle(color)
        .accessibilityElement(children: .combine)
        .accessibilityLabel(Text(verbatim: status.title))
    }

    private var color: Color {
        switch status.tone {
        case .success: palette.successText
        case .warning: palette.warnText
        case .neutral: palette.muted
        }
    }
}

/// 圆形字母头像（原型 `.gic`）。
struct SettingsLetterIcon: View {
    let letter: String
    var dimmed = false
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        Text(verbatim: letter)
            .font(.system(size: PopoverMetrics.textSM, weight: .semibold))
            .foregroundStyle(dimmed ? palette.meta : palette.fg)
            .frame(width: 28, height: 28)
            .background(Circle().fill(dimmed ? palette.groupBg : palette.accentTint))
            .accessibilityHidden(true)
    }
}

/// 普通按钮与主按钮：系统样式，固定高度。
struct SettingsButton: View {
    enum Kind { case normal, primary, quiet, danger, warning }
    let title: String
    var kind: Kind = .normal
    var symbol: String? = nil
    var busy = false
    let action: () -> Void

    init(_ title: String, kind: Kind = .normal, symbol: String? = nil, busy: Bool = false, action: @escaping () -> Void) {
        self.title = title
        self.kind = kind
        self.symbol = symbol
        self.busy = busy
        self.action = action
    }

    var body: some View {
        Button(action: action) {
            HStack(spacing: 4) {
                if busy { ProgressView().controlSize(.small) }
                else if let symbol { Image(systemName: symbol).font(.system(size: 11)) }
                Text(verbatim: title).lineLimit(1)
            }
        }
        .buttonStyle(.bordered)
        .tint(kind == .danger ? .red : kind == .warning ? .orange : kind == .quiet ? nil : kind == .primary ? Color(hex: 0x0071E3) : nil)
        .controlSize(.regular)
        .disabled(busy)
    }
}

/// 一段说明文字。
struct SettingsCaption: View {
    let text: String
    @Environment(\.popoverPalette) private var palette
    var body: some View {
        Text(verbatim: text).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted)
            .fixedSize(horizontal: false, vertical: true)
    }
}

/// 错误文字。
struct SettingsFieldError: View {
    let text: String?
    @Environment(\.popoverPalette) private var palette
    var body: some View {
        if let text {
            Text(verbatim: text).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.dangerText)
        }
    }
}
