import SwiftUI

// 事件路由图（SPEC §10）：左栏来源、右栏智能体，中间画线。三种等价操作：拖拽、点两端、键盘空格。

/// 端点中心点的收集（`PreferenceKey`），连线按它画。
private struct SettingsEndpointCenterKey: PreferenceKey {
    static var defaultValue: [SettingsEndpoint: CGPoint] { [:] }
    static func reduce(value: inout [SettingsEndpoint: CGPoint], nextValue: () -> [SettingsEndpoint: CGPoint]) {
        value.merge(nextValue(), uniquingKeysWith: { _, new in new })
    }
}

/// 连线的几何：三次贝塞尔，两端各向外伸 40pt。
enum SettingsWireMath {
    static let bend: CGFloat = 40
    static let dropTolerance: CGFloat = 28

    static func path(from a: CGPoint, to b: CGPoint) -> Path {
        var path = Path()
        path.move(to: a)
        path.addCurve(to: b, control1: CGPoint(x: a.x + bend, y: a.y), control2: CGPoint(x: b.x - bend, y: b.y))
        return path
    }

    static func point(from a: CGPoint, to b: CGPoint, t: CGFloat) -> CGPoint {
        let c1 = CGPoint(x: a.x + bend, y: a.y), c2 = CGPoint(x: b.x - bend, y: b.y)
        let mt = 1 - t
        let x = mt * mt * mt * a.x + 3 * mt * mt * t * c1.x + 3 * mt * t * t * c2.x + t * t * t * b.x
        let y = mt * mt * mt * a.y + 3 * mt * mt * t * c1.y + 3 * mt * t * t * c2.y + t * t * t * b.y
        return CGPoint(x: x, y: y)
    }

    /// 点击连线的命中区域（§10「点击连线也删除」）：以 14pt 宽的描边轮廓填充，而不是细线本身围成的面积。
    static let hitLineWidth: CGFloat = 14

    static func hitPath(from a: CGPoint, to b: CGPoint) -> Path {
        path(from: a, to: b).strokedPath(StrokeStyle(lineWidth: hitLineWidth, lineCap: .round))
    }

    static func hitTest(_ point: CGPoint, from a: CGPoint, to b: CGPoint) -> Bool {
        hitPath(from: a, to: b).contains(point)
    }

    /// 松开点落在哪个端点的容差范围内（同侧不算）。
    static func nearest(to point: CGPoint, in centers: [SettingsEndpoint: CGPoint], side: SettingsEndpoint.Side?) -> SettingsEndpoint? {
        var best: (SettingsEndpoint, CGFloat)?
        for (endpoint, center) in centers {
            if let side, endpoint.side == side { continue }
            let distance = hypot(point.x - center.x, point.y - center.y)
            if distance <= dropTolerance, distance < (best?.1 ?? .greatestFiniteMagnitude) { best = (endpoint, distance) }
        }
        return best?.0
    }
}

extension SettingsEndpoint {
    var side: Side { isSource ? .source : .agent }
    enum Side { case source, agent }
}

/// 沿线移动的圆点（§10「有圆点沿线移动」）；「减少动态效果」时只高亮。
private struct SettingsTravelingDot: Shape {
    let from: CGPoint
    let to: CGPoint
    var progress: CGFloat
    var animatableData: CGFloat {
        get { progress }
        set { progress = newValue }
    }

    func path(in rect: CGRect) -> Path {
        let center = SettingsWireMath.point(from: from, to: to, t: progress)
        return Path(ellipseIn: CGRect(x: center.x - 4, y: center.y - 4, width: 8, height: 8))
    }
}

private struct SettingsFlashDot: View {
    let from: CGPoint
    let to: CGPoint
    @SettingsState private var progress: CGFloat = 0

    var body: some View {
        SettingsTravelingDot(from: from, to: to, progress: progress)
            .fill(Color(hex: 0x6CB4FF))
            .onAppear { withAnimation(.linear(duration: 0.9)) { progress = 1 } }
    }
}

struct SettingsRouteGraphView: View {
    @Bindable var controller: SettingsController
    let reduceMotion: Bool
    @Environment(\.popoverPalette) private var palette
    @SettingsState private var centers: [SettingsEndpoint: CGPoint] = [:]
    @SettingsState private var dragWire: (from: CGPoint, to: CGPoint)?
    @FocusState private var focused: SettingsEndpoint?

    private let coordinateSpace = "settings.route.graph"
    private let rowHeight: CGFloat = 40

    var body: some View {
        let sources = controller.routeSources, agents = controller.routeAgents
        let rows = CGFloat(max(sources.count, agents.count, 1))
        GeometryReader { geo in
            ZStack(alignment: .top) {
                lines
                if let dragWire {
                    SettingsWireMath.path(from: dragWire.from, to: dragWire.to)
                        .stroke(palette.accentText.opacity(0.6), style: StrokeStyle(lineWidth: 1.5, lineCap: .round, dash: [4, 3]))
                }
                HStack(alignment: .top, spacing: 0) {
                    column(title: "来源", empty: "没有可路由的来源") {
                        ForEach(sources) { source in sourceRow(source) }
                    }
                    Spacer(minLength: 96)
                    column(title: "智能体", empty: "还没有接入智能体") {
                        ForEach(agents) { agent in agentNode(agent) }
                    }
                }
                .onPreferenceChange(SettingsEndpointCenterKey.self) { newCenters in
                    Task { @MainActor in centers = newCenters }
                }
            }
            .coordinateSpace(name: coordinateSpace)
            .frame(width: geo.size.width, height: max(120, rows * rowHeight + 28), alignment: .top)
        }
        .frame(height: max(120, CGFloat(max(controller.routeSources.count, controller.routeAgents.count, 1)) * rowHeight + 28))
        .accessibilityElement(children: .contain)
        .accessibilityLabel(Text(verbatim: "事件路由"))
    }

    // MARK: - Lines

    @ViewBuilder
    private var lines: some View {
        let flash = controller.routeGraph.flash
        ForEach(Array(controller.model.routes.enumerated()), id: \.offset) { _, route in
            if let a = centers[.source(route.sourceID)], let b = centers[.agent(route.clientID)] {
                let highlighted = flash.map { $0.sourceID == route.sourceID && $0.clientIDs.contains(route.clientID) && $0.isActive(at: controller.now) } ?? false
                let path = SettingsWireMath.path(from: a, to: b)
                path.stroke(highlighted ? palette.accentText : palette.fg2.opacity(0.75),
                            style: StrokeStyle(lineWidth: highlighted ? 2.5 : 1.5, lineCap: .round))
                // 点击连线删除：命中区域是 14pt 宽的描边轮廓（`strokedPath`），不是细线围出的面积。
                SettingsWireMath.hitPath(from: a, to: b)
                    .fill(Color.white.opacity(0.001))
                    .contentShape(.interaction, SettingsWireMath.hitPath(from: a, to: b))
                    .onTapGesture { controller.routeLineTapped(sourceID: route.sourceID, clientID: route.clientID) }
                    .accessibilityElement()
                    .accessibilityAddTraits(.isButton)
                    .accessibilityLabel(Text(verbatim: SettingsAccessibility.deleteRoute(
                        controller.routeSource(id: route.sourceID)?.name ?? route.sourceID,
                        controller.routeAgent(id: route.clientID)?.name ?? route.clientID)))
                if highlighted && !reduceMotion { SettingsFlashDot(from: a, to: b) }
            }
        }
    }

    // MARK: - Columns

    private func column<Rows: View>(title: String, empty: String, @ViewBuilder rows: () -> Rows) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            Text(verbatim: title).font(.system(size: PopoverMetrics.textXS, weight: .semibold)).foregroundStyle(palette.meta)
                .padding(.bottom, 6)
                .frame(height: rowHeight, alignment: .topLeading)
                .accessibilityAddTraits(.isHeader)
            rows()
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private func sourceRow(_ source: SettingsRouteSource) -> some View {
        HStack(spacing: 8) {
            if source.type == .feishu {
                SettingsFeishuIcon()
            } else {
                SettingsLetterIcon(letter: source.letter)
            }
            Text(verbatim: source.name).font(.system(size: PopoverMetrics.textMD)).foregroundStyle(palette.fg).lineLimit(1).truncationMode(.tail)
            Spacer(minLength: 4)
            Button("发一条测试事项") { controller.sendTestItem(source) }
                .buttonStyle(.link)
                .font(.system(size: PopoverMetrics.textSM))
                .accessibilityLabel(Text(verbatim: SettingsAccessibility.testItem(from: source.name)))
            port(.source(source.id), label: SettingsAccessibility.sourcePort(source.name))
        }
        .frame(height: rowHeight)
    }

    private func agentNode(_ agent: SettingsRouteAgent) -> some View {
        HStack(spacing: 8) {
            port(.agent(agent.id), label: SettingsAccessibility.agentPort(agent.name))
            agentChip(agent)
        }
        .frame(height: rowHeight)
    }

    /// 头像（带状态点）加名字；点选后显示详情条（§10）。
    private func agentChip(_ agent: SettingsRouteAgent) -> some View {
        let selected = controller.selectedAgentID == agent.id
        return Button { controller.selectAgent(agent.id) } label: {
            agentChipLabel(agent, selected: selected)
        }
        .buttonStyle(.plain)
        .accessibilityElement(children: .ignore)
        .accessibilityAddTraits(selected ? [.isSelected] : [])
        .accessibilityLabel(Text(verbatim: agent.accessibilityLabel))
        .help(agent.statusLine)
    }

    private func agentChipLabel(_ agent: SettingsRouteAgent, selected: Bool) -> some View {
        HStack(spacing: 6) {
            ZStack(alignment: .bottomTrailing) {
                SettingsAgentBrandIcon(clientName: agent.clientName, fallbackLetter: agent.letter, dimmed: !agent.online)
                // 原型 `.adot` 的描边（box-shadow 用了渐变变量）在浏览器里整条失效，所以这里也不画。
                Circle().fill(agent.online ? palette.successText : palette.meta).frame(width: 7, height: 7)
            }
            Text(verbatim: agent.name)
                .font(.system(size: PopoverMetrics.textMD))
                .foregroundStyle(agent.online ? palette.fg : palette.muted)
                .lineLimit(1)
                .truncationMode(.tail)
        }
        .padding(.horizontal, 6)
        .frame(height: 30)
        .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM).fill(selected ? palette.selection : Color.clear))
        .contentShape(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM))
    }

    /// 端点：拖拽起点、点击选中、可聚焦（空格选中）；选中时显示为实心。
    private func port(_ endpoint: SettingsEndpoint, label: String) -> some View {
        let selected = controller.routeGraph.isSelected(endpoint)
        return portShape(selected: selected)
            .contentShape(Circle().inset(by: -8))
            .overlay {
                if focused == endpoint {
                    Circle().inset(by: -3).strokeBorder(palette.accent.opacity(0.6), lineWidth: 3)
                }
            }
            .focusable()
            .focused($focused, equals: endpoint)
            .focusEffectDisabled()
            .modifier(SettingsPortKeys(endpoint: endpoint, controller: controller))
            .gesture(dragGesture(endpoint), including: .all)
            .background {
                GeometryReader { geo in
                    let frame = geo.frame(in: .named(coordinateSpace))
                    Color.clear.preference(key: SettingsEndpointCenterKey.self,
                                           value: [endpoint: CGPoint(x: frame.midX, y: frame.midY)])
                }
            }
            .modifier(SettingsPortAccessibility(label: label, selected: selected))
    }

    private func portShape(selected: Bool) -> some View {
        Circle()
            .strokeBorder(selected ? palette.accent : palette.fg2.opacity(0.7), lineWidth: selected ? 2 : 1.5)
            .background(Circle().fill(selected ? palette.accent : Color.clear))
            .frame(width: 14, height: 14)
    }

    private func dragGesture(_ endpoint: SettingsEndpoint) -> some Gesture {
        DragGesture(minimumDistance: 0, coordinateSpace: .named(coordinateSpace))
            .onChanged { value in
                if dragWire == nil { dragWire = (from: value.startLocation, to: value.startLocation) }
                dragWire = (from: value.startLocation, to: value.location)
            }
            .onEnded { value in
                dragWire = nil
                let drop = SettingsWireMath.nearest(to: value.location, in: centers, side: endpoint.side)
                let distance = hypot(value.translation.width, value.translation.height)
                controller.endpointDragEnded(from: endpoint, to: drop, distance: distance)
            }
    }
}

/// 端点的键盘处理（§10 方式 3）：空格或回车选中，Esc 取消选中。映射本身是纯函数，便于测试。
enum SettingsPortKey: Equatable {
    case space, `return`, escape, other

    enum Action: Equatable {
        case tap(SettingsEndpoint)
        case clearSelection
        case ignore
    }

    /// 按键字符（`KeyEquivalent.character`）：空格、回车（CR）、Esc（U+001B）。
    init(_ character: Character) {
        switch character {
        case " ": self = .space
        case "\r": self = .return
        case "\u{1b}": self = .escape
        default: self = .other
        }
    }

    func action(for endpoint: SettingsEndpoint) -> Action {
        switch self {
        case .space, .return: .tap(endpoint)
        case .escape: .clearSelection
        case .other: .ignore
        }
    }
}

private struct SettingsPortKeys: ViewModifier {
    let endpoint: SettingsEndpoint
    let controller: SettingsController

    func body(content: Content) -> some View {
        content.onKeyPress(phases: [.down]) { press in
            switch SettingsPortKey(press.key.character).action(for: endpoint) {
            case .tap(let target): controller.endpointTapped(target)
            case .clearSelection: controller.clearRouteSelection()
            case .ignore: return .ignored
            }
            return .handled
        }
    }
}

/// 端点的 VoiceOver 标签与选中状态。
private struct SettingsPortAccessibility: ViewModifier {
    let label: String
    let selected: Bool

    func body(content: Content) -> some View {
        content
            .accessibilityElement()
            .accessibilityAddTraits(.isButton)
            .accessibilityLabel(Text(verbatim: label))
            .accessibilityValue(Text(verbatim: selected ? "已选中" : ""))
            .help(label)
    }
}
