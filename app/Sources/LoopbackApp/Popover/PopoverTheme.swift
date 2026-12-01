import SwiftUI

/// Visual tokens of the always-dark popover (SPEC §11.10; prototype `.pop-wrap` dark tokens).
struct PopoverPalette {
    var fg = Color(hex: 0xF5F5F7)
    var fg2 = Color(hex: 0xD6D6DC)
    var muted = Color(hex: 0xA9A9B3)
    var meta = Color(hex: 0x8E8E98)
    var sep = Color.white.opacity(0.10)
    var sepStrong = Color.white.opacity(0.20)
    var hover = Color.white.opacity(0.08)
    var press = Color.white.opacity(0.14)
    var groupBg = Color.white.opacity(0.07)
    var accent = Color(hex: 0x0071E3)
    var accentText = Color(hex: 0x6CB4FF)
    var accentTint = Color(red: 41 / 255, green: 151 / 255, blue: 1).opacity(0.2)
    var selection = Color(hex: 0x0071E3).opacity(0.18)
    var warnDot = Color(hex: 0xFFB340)
    var warnText = Color(hex: 0xFFD60A)
    var successText = Color(hex: 0x4ADE80)
    var dangerText = Color(hex: 0xFF7B7B)
    var danger = Color(hex: 0xDC2626)
    var toastBg = Color(red: 60 / 255, green: 58 / 255, blue: 84 / 255).opacity(0.95)
    var toastLink = Color(hex: 0x64B5FF)
    var sheetBg = Color(red: 28 / 255, green: 28 / 255, blue: 40 / 255).opacity(0.96)

    static let standard = PopoverPalette()

    /// §11.11 「增强对比度」.
    static let increased: PopoverPalette = {
        var p = PopoverPalette()
        p.muted = Color(hex: 0xCFCFD6)
        p.meta = Color(hex: 0xB8B8C2)
        p.sep = Color.white.opacity(0.28)
        p.sepStrong = Color.white.opacity(0.45)
        p.accentText = Color(hex: 0x9CCBFF)
        return p
    }()
}

enum PopoverMetrics {
    static let width: CGFloat = 372
    static let preferredHeight: CGFloat = 424
    static let textXS: CGFloat = 11
    static let textSM: CGFloat = 12
    static let textMD: CGFloat = 13
    static let textLG: CGFloat = 15
    static let radiusSM: CGFloat = 10
    static let radiusMD: CGFloat = 14
    static let radiusLG: CGFloat = 22

    /// §11.2 height: min(424pt, available screen height − 48pt).
    @MainActor static var height: CGFloat {
        let available = NSScreen.main?.visibleFrame.height ?? 900
        return min(preferredHeight, available - 48)
    }

    /// §11.10 motion: 150 / 220 ms, cubic-bezier(0.28, 0, 0.22, 1).
    static func motion(_ milliseconds: Double, reduce: Bool) -> Animation? {
        reduce ? nil : .timingCurve(0.28, 0, 0.22, 1, duration: milliseconds / 1000)
    }
}

extension Color {
    init(hex: UInt32) {
        self.init(red: Double((hex >> 16) & 0xFF) / 255, green: Double((hex >> 8) & 0xFF) / 255,
                  blue: Double(hex & 0xFF) / 255)
    }
}

private struct PaletteKey: EnvironmentKey {
    static let defaultValue = PopoverPalette.standard
}

/// False for controls behind a sheet or dialog: they leave the focus loop (§11.5 focus trap).
private struct LayerActiveKey: EnvironmentKey {
    static let defaultValue = true
}

extension EnvironmentValues {
    var popoverPalette: PopoverPalette {
        get { self[PaletteKey.self] }
        set { self[PaletteKey.self] = newValue }
    }

    var popoverLayerActive: Bool {
        get { self[LayerActiveKey.self] }
        set { self[LayerActiveKey.self] = newValue }
    }
}

struct PopoverControlState {
    let focused: Bool
    let hovered: Bool
    let enabled: Bool
}

/// A control that is always keyboard-focusable and draws a focus ring (§11.7 「所有图标按钮 MUST 能获得
/// 焦点，并显示焦点环」, CR-4). Space and Return activate it.
struct PopoverControl<Label: View>: View {
    let focusKey: PopoverFocus
    let focus: FocusState<PopoverFocus?>.Binding
    var accessibilityLabel: String?
    var cornerRadius: CGFloat = PopoverMetrics.radiusSM
    /// Rows use an inset ring; buttons an outer glow.
    var insetRing = false
    let action: () -> Void
    @ViewBuilder let label: (_ state: PopoverControlState) -> Label

    @Environment(\.isEnabled) private var isEnabled
    @Environment(\.popoverLayerActive) private var layerActive
    @Environment(\.popoverPalette) private var palette
    @PopoverState private var hovered = false

    private var focused: Bool { focus.wrappedValue == focusKey }

    var body: some View {
        label(PopoverControlState(focused: focused, hovered: hovered, enabled: isEnabled))
            .contentShape(RoundedRectangle(cornerRadius: cornerRadius))
            .opacity(isEnabled ? 1 : 0.5)
            .overlay {
                if focused {
                    RoundedRectangle(cornerRadius: cornerRadius)
                        .strokeBorder(palette.accent.opacity(insetRing ? 1 : 0.6), lineWidth: insetRing ? 2 : 3)
                        .padding(insetRing ? 0 : -2)
                        .allowsHitTesting(false)
                }
            }
            .onHover { hovered = $0 && isEnabled }
            .onTapGesture { if isEnabled && layerActive { action() } }
            .focusable(isEnabled && layerActive)
            .focusEffectDisabled()
            .focused(focus, equals: focusKey)
            .onKeyPress(.space) { activate() }
            .onKeyPress(.return) { activate() }
            .accessibilityElement(children: .combine)
            .accessibilityAddTraits(.isButton)
            .accessibilityLabel(accessibilityLabel.map { Text(verbatim: $0) } ?? Text(verbatim: ""))
            .accessibilityAction { if isEnabled { action() } }
    }

    private func activate() -> KeyPress.Result {
        guard isEnabled, layerActive else { return .ignored }
        action()
        return .handled
    }
}

/// 28pt toolbar icon button (prototype `.tbtn`).
struct ToolbarIconButton: View {
    let symbol: String
    let label: String
    let focusKey: PopoverFocus
    let focus: FocusState<PopoverFocus?>.Binding
    var tinted = false
    var size: CGFloat = 28
    let action: () -> Void
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        PopoverControl(focusKey: focusKey, focus: focus, accessibilityLabel: label, action: action) { state in
            Image(systemName: symbol)
                .font(.system(size: size > 24 ? 14 : 12, weight: .regular))
                .foregroundStyle(tinted ? palette.accentText : palette.fg2)
                .frame(width: size, height: size)
                .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM)
                    .fill(tinted ? palette.accentTint : (state.hovered ? palette.hover : .clear)))
        }
        .help(label)
    }
}

/// Text buttons (prototype `.btn`, `.btn-primary`, `.btn-quiet`).
struct PopoverButton: View {
    enum Kind { case normal, primary, quiet, danger }
    let title: String
    var kind: Kind = .normal
    var symbol: String?
    let focusKey: PopoverFocus
    let focus: FocusState<PopoverFocus?>.Binding
    let action: () -> Void
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        PopoverControl(focusKey: focusKey, focus: focus, accessibilityLabel: title, action: action) { state in
            HStack(spacing: 4) {
                if let symbol { Image(systemName: symbol).font(.system(size: 11)) }
                Text(verbatim: title).lineLimit(1)
            }
            .font(.system(size: PopoverMetrics.textMD, weight: .medium))
            .foregroundStyle(foreground)
            .padding(.horizontal, 10)
            .frame(height: 24)
            .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM).fill(background(state)))
            .overlay(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM)
                .strokeBorder(kind == .normal || kind == .danger ? palette.sepStrong : .clear, lineWidth: 0.5))
        }
        .fixedSize()
    }

    private var foreground: Color {
        switch kind {
        case .normal: palette.fg
        case .primary: .white
        case .quiet: palette.accentText
        case .danger: palette.dangerText
        }
    }

    private func background(_ state: PopoverControlState) -> Color {
        switch kind {
        case .primary: state.hovered ? Color(hex: 0x0077ED) : palette.accent
        case .quiet: state.hovered ? palette.hover : .clear
        case .normal, .danger: state.hovered ? palette.hover : palette.groupBg
        }
    }
}

/// Status dot of rows and the detail status line (prototype `.ldot`).
struct StatusDot: View {
    enum Style { case solid, warn, hollow }
    let style: Style
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        switch style {
        case .solid: Circle().fill(palette.accent).frame(width: 7, height: 7)
        case .warn: Circle().fill(palette.warnDot).frame(width: 7, height: 7)
        case .hollow: Circle().strokeBorder(palette.meta, lineWidth: 1.25).frame(width: 7, height: 7)
        }
    }
}

/// Thin progress bar with a percentage for VoiceOver (§11.11).
struct ProgressBar: View {
    let percent: Int
    let label: String
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        GeometryReader { geo in
            ZStack(alignment: .leading) {
                Capsule().fill(palette.sep)
                Capsule().fill(palette.accent).frame(width: geo.size.width * CGFloat(percent) / 100)
            }
        }
        .frame(height: 3)
        .accessibilityElement()
        .accessibilityLabel(Text(verbatim: label))
        .accessibilityValue(Text(verbatim: "\(percent)%"))
    }
}

/// §11.3 progress ring (completed steps over all steps) or a spinner when there is no plan.
struct ProgressRing: View {
    let leading: PopoverRow.Leading
    let offline: Bool
    @Environment(\.popoverPalette) private var palette
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        switch leading {
        case .ring(let done, let total):
            ZStack {
                Circle().stroke(palette.sepStrong, lineWidth: 2)
                Circle()
                    .trim(from: 0, to: total == 0 ? 0 : CGFloat(done) / CGFloat(total))
                    .stroke(offline ? palette.meta : palette.accent, style: StrokeStyle(lineWidth: 2, lineCap: .round))
                    .rotationEffect(.degrees(-90))
            }
            .frame(width: 11, height: 11)
        default:
            Spinner(size: 11, color: offline ? palette.meta : palette.accent, animate: !offline && !reduceMotion)
        }
    }
}

struct Spinner: View {
    let size: CGFloat
    let color: Color
    var animate = true
    @PopoverState private var spinning = false

    var body: some View {
        Circle()
            .trim(from: 0.15, to: 0.85)
            .stroke(color, style: StrokeStyle(lineWidth: 1.6, lineCap: .round))
            .frame(width: size, height: size)
            .rotationEffect(.degrees(spinning ? 360 : 0))
            .animation(animate ? .linear(duration: 1.1).repeatForever(autoreverses: false) : nil, value: spinning)
            .onAppear { if animate { spinning = true } }
    }
}
