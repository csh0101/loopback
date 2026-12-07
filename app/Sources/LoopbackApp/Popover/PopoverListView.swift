import LoopbackClient
import SwiftUI

/// §11.2 toolbar: title, subtitle, 「固定窗口」「快速记录」「设置」.
struct PopoverToolbar: View {
    let controller: PopoverController
    let focus: FocusState<PopoverFocus?>.Binding
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        HStack(spacing: 2) {
            Text(verbatim: "回环")
                .font(.system(size: PopoverMetrics.textMD, weight: .semibold))
                .foregroundStyle(palette.fg)
            Text(verbatim: controller.subtitle)
                .font(.system(size: PopoverMetrics.textSM))
                .foregroundStyle(palette.muted)
                .lineLimit(1)
                .padding(.leading, 8)
            Spacer(minLength: 4)
            let pinned = controller.isPinned
            ToolbarIconButton(symbol: pinned ? "pin.fill" : "pin", label: pinned ? "取消固定" : "固定窗口",
                              focusKey: .pin, focus: focus, tinted: pinned) { controller.togglePin() }
            ToolbarIconButton(symbol: "plus", label: "快速记录", focusKey: .quickRecord, focus: focus) {
                controller.openQuickRecord()
            }
            .disabled(controller.isStale)
            ToolbarIconButton(symbol: "gearshape", label: "设置", focusKey: .settings, focus: focus) {
                controller.openSettings()
            }
        }
        .padding(.leading, 16)
        .padding(.trailing, 8)
        .frame(height: 44)
    }
}

/// §11.2 content area: the four groups.
struct PopoverListView: View {
    let controller: PopoverController
    let focus: FocusState<PopoverFocus?>.Binding
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 0) {
                    ForEach(controller.sections) { section in
                        sectionHeader(section)
                        ForEach(Array(section.visibleRows.enumerated()), id: \.element.id) { index, row in
                            PopoverRowView(controller: controller, row: row, showsSeparator: index > 0, focus: focus)
                                .id(row.id)
                        }
                        if let empty = section.emptyText {
                            HStack(spacing: 8) {
                                if section.kind == .need {
                                    Image(systemName: "checkmark.circle").foregroundStyle(palette.successText)
                                }
                                Text(verbatim: empty)
                            }
                            .font(.system(size: PopoverMetrics.textSM))
                            .foregroundStyle(palette.muted)
                            .padding(.vertical, 14)
                            .padding(.leading, section.kind == .need ? 24 : 12)
                        }
                        if section.truncated {
                            Text(verbatim: "还有 \(max(0, section.displayCount - section.rows.count)) 组未显示，处理当前候选后会出现")
                                .font(.system(size: PopoverMetrics.textXS))
                                .foregroundStyle(palette.muted)
                                .padding(.vertical, 6)
                                .padding(.leading, 12)
                        }
                    }
                }
                .padding(.horizontal, 6)
                .padding(.bottom, 6)
            }
            .scrollIndicators(.automatic)
            .onChange(of: controller.nav.selection, initial: true) { _, selection in
                guard let selection else { return }
                proxy.scrollTo(selection)
            }
        }
    }

    @ViewBuilder
    private func sectionHeader(_ section: PopoverSection) -> some View {
        let label = HStack(spacing: 4) {
            if section.collapsible {
                Image(systemName: "chevron.right")
                    .font(.system(size: 8, weight: .semibold))
                    .rotationEffect(.degrees(section.collapsed ? 0 : 90))
            }
            Text(verbatim: section.title).fontWeight(.semibold)
            Text(verbatim: "\(section.displayCount)").fontWeight(.medium).monospacedDigit()
        }
        .font(.system(size: PopoverMetrics.textXS))
        .foregroundStyle(palette.muted)
        .padding(EdgeInsets(top: 10, leading: 10, bottom: 4, trailing: 10))
        .frame(maxWidth: .infinity, alignment: .leading)

        if section.collapsible {
            let key = section.kind == .research ? "section.research" : "section.later"
            PopoverControl(focusKey: .control(key), focus: focus,
                           accessibilityLabel: "\(section.title) \(section.displayCount)") {
                section.kind == .research ? controller.toggleResearchCandidates() : controller.toggleLater()
            } label: { _ in label }
            .accessibilityValue(Text(verbatim: section.collapsed ? "已折叠" : "已展开"))
        } else {
            label.accessibilityAddTraits(.isHeader)
        }
    }
}

/// §11.3 one row. Quick actions appear on hover or keyboard focus.
struct PopoverRowView: View {
    let controller: PopoverController
    let row: PopoverRow
    let showsSeparator: Bool
    let focus: FocusState<PopoverFocus?>.Binding
    @Environment(\.popoverPalette) private var palette
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @PopoverState private var hovered = false

    private var focusedInside: Bool {
        if case .control(let request) = controller.focusRequest, request.hasPrefix("qa.\(row.id).") { return true }
        guard let current = focus.wrappedValue else { return false }
        if current == .row(row.id) { return true }
        if case .control(let key) = current { return key.hasPrefix("qa.\(row.id).") }
        return false
    }

    private var expanded: Bool { controller.expanded.contains(row.id) }
    private var selected: Bool { controller.nav.selection == row.id }
    private var showsActions: Bool { (hovered || focusedInside) && !row.quickActions.isEmpty && !controller.isStale }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            ZStack(alignment: .topLeading) {
                PopoverControl(focusKey: .row(row.id), focus: focus, accessibilityLabel: "\(row.title)，\(row.meta)",
                               cornerRadius: 12, insetRing: true) {
                    controller.activateRow(row.id)
                } label: { _ in
                    VStack(alignment: .leading, spacing: 1) {
                        Text(verbatim: row.title)
                            .font(.system(size: PopoverMetrics.textMD, weight: .semibold))
                            .foregroundStyle(palette.fg)
                            .lineLimit(2)
                            .fixedSize(horizontal: false, vertical: true)
                        metaLine
                    }
                    .frame(maxWidth: .infinity, minHeight: 42, alignment: .leading)
                    .padding(.leading, 24)
                    .padding(.trailing, 64)
                    .padding(.vertical, 9)
                }
                .accessibilityValue(Text(verbatim: row.clickExpands ? (expanded ? "已展开" : "已收起") : ""))

                leadingMark
                    .frame(width: 12, height: 12)
                    .padding(.leading, row.leading == .spinner || isRing ? 7 : 9)
                    .padding(.top, isRing || row.leading == .spinner ? 19 : 21)
                    .allowsHitTesting(false)
            }
            .overlay(alignment: row.clickExpands ? .topTrailing : .trailing) { trailing }

            if row.clickExpands && expanded, let item = controller.item(row.id) {
                RunningExpansion(controller: controller, item: item, focus: focus)
            }
        }
        .background(RoundedRectangle(cornerRadius: 12).fill(rowBackground))
        .overlay(alignment: .top) {
            if showsSeparator {
                Rectangle().fill(palette.sep).frame(height: 0.5).padding(.leading, 18).padding(.trailing, 10)
            }
        }
        .opacity(controller.isLeaving(row.id) ? 0 : 1)
        .offset(x: controller.isLeaving(row.id) && !reduceMotion ? 10 : 0)
        .animation(PopoverMetrics.motion(260, reduce: reduceMotion), value: controller.isLeaving(row.id))
        .onHover { hovered = $0 }
        .contextMenu { contextMenu }
    }

    private var isRing: Bool { if case .ring = row.leading { true } else { false } }

    private var rowBackground: Color {
        if selected { return palette.selection }
        return hovered || focusedInside ? palette.hover : .clear
    }

    @ViewBuilder private var metaLine: some View {
        let detail = Text(verbatim: row.detail.isEmpty ? "" : (row.status == nil ? row.detail : " · " + row.detail))
            .foregroundColor(palette.muted)
        Group {
            if let status = row.status {
                Text(verbatim: status).fontWeight(.medium)
                    .foregroundColor(row.statusIsWarning ? palette.warnText : palette.fg2) + detail
            } else {
                detail
            }
        }
        .font(.system(size: PopoverMetrics.textXS))
        .lineLimit(1)
        .truncationMode(.tail)
    }

    @ViewBuilder private var leadingMark: some View {
        switch row.leading {
        case .dot: StatusDot(style: .solid)
        case .warnDot: StatusDot(style: .warn)
        case .hollow: StatusDot(style: .hollow)
        case .ring, .spinner:
            ProgressRing(leading: row.leading, offline: row.offline)
        }
    }

    @ViewBuilder private var trailing: some View {
        HStack(spacing: 2) {
            if showsActions {
                ForEach(Array(row.quickActions.enumerated()), id: \.offset) { _, action in
                    quickActionButton(action)
                }
            } else {
                Image(systemName: "chevron.right")
                    .font(.system(size: 10, weight: .semibold))
                    .foregroundStyle(palette.meta)
                    .rotationEffect(.degrees(row.clickExpands && expanded ? 90 : 0))
                    .padding(.trailing, 6)
                    .accessibilityHidden(true)
            }
        }
        .padding(.trailing, 8)
        .padding(.top, row.clickExpands ? 24 : 0)
    }

    @ViewBuilder
    private func quickActionButton(_ action: PopoverRow.QuickAction) -> some View {
        let key = PopoverFocus.control("qa.\(row.id).\(action.label)")
        let label = row.accessibilityLabel(action)
        switch action {
        case .launchResearch, .ignore:
            textAction(action, key: key, label: label) { controller.perform(action, on: row.id, reduceMotion: reduceMotion) }
        case .complete:
            PopoverControl(focusKey: key, focus: focus, accessibilityLabel: label, cornerRadius: 12) {
                controller.perform(.complete, on: row.id, reduceMotion: reduceMotion)
            } label: { state in
                ZStack {
                    Circle().strokeBorder(state.hovered || state.focused ? .clear : palette.meta, lineWidth: 1.5)
                        .background(Circle().fill(state.hovered || state.focused ? palette.accent : .clear))
                    Image(systemName: "checkmark").font(.system(size: 9, weight: .bold))
                        .foregroundStyle(state.hovered || state.focused ? .white : .clear)
                }
                .frame(width: 18, height: 18)
                .frame(width: 24, height: 24)
            }
            .help(label)
            .disabled(controller.isBusy(row.id))
        case .snooze, .wake:
            PopoverControl(focusKey: key, focus: focus, accessibilityLabel: label, cornerRadius: 12) {
                controller.perform(action, on: row.id, reduceMotion: reduceMotion)
            } label: { state in
                Image(systemName: action == .snooze ? "clock" : "arrow.uturn.backward")
                    .font(.system(size: 12))
                    .foregroundStyle(state.hovered ? palette.fg : palette.muted)
                    .frame(width: 24, height: 24)
                    .background(Circle().fill(state.hovered ? palette.press : .clear))
            }
            .help(label)
            .disabled(controller.isBusy(row.id))
        case .answer, .handle:
            textAction(action, key: key, label: label) { controller.perform(action, on: row.id, reduceMotion: reduceMotion) }
        case .assign:
            AssignMenuButton(controller: controller, itemID: row.id, focusKey: key, focus: focus)
        }
    }

    private func textAction(_ action: PopoverRow.QuickAction, key: PopoverFocus, label: String,
                            run: @escaping () -> Void) -> some View {
        PopoverControl(focusKey: key, focus: focus, accessibilityLabel: label, action: run) { state in
            Text(verbatim: action.label)
                .font(.system(size: PopoverMetrics.textSM, weight: .medium))
                .foregroundStyle(palette.accentText)
                .padding(.horizontal, 8)
                .frame(height: 22)
                .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM).fill(state.hovered ? palette.press : .clear))
        }
        .disabled(controller.isBusy(row.id))
    }

    @ViewBuilder private var contextMenu: some View {
        if !controller.isStale {
            ForEach(Array(row.quickActions.enumerated()), id: \.offset) { _, action in
                if action != .assign {
                    Button(action.label) { controller.perform(action, on: row.id, reduceMotion: reduceMotion) }
                }
            }
        }
    }
}

/// §11.3 「指派」 quick action: a menu of all approved agents plus 「我自己处理」.
struct AssignMenuButton: View {
    let controller: PopoverController
    let itemID: ItemID
    let focusKey: PopoverFocus
    let focus: FocusState<PopoverFocus?>.Binding
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        Menu {
            ForEach(controller.assignChoices(itemID)) { choice in
                Button(choice.name) { Task { await controller.assign(itemID, to: choice.clientID) } }
            }
            Divider()
            Button("我自己处理") { Task { await controller.takeOver(itemID) } }
        } label: {
            Text(verbatim: "指派")
                .font(.system(size: PopoverMetrics.textSM, weight: .medium))
                .foregroundStyle(palette.accentText)
        }
        .menuStyle(.borderlessButton)
        .menuIndicator(.hidden)
        .fixedSize()
        .padding(.horizontal, 6)
        .frame(height: 22)
        .focused(focus, equals: focusKey)
        .disabled(controller.isBusy(itemID) || controller.isStale)
        .accessibilityLabel(Text(verbatim: "指派：\(controller.item(itemID)?.title ?? "")"))
    }
}

/// §11.3 expanded in-progress row: bar, steps, `progress_text`, 「查看详情」.
struct RunningExpansion: View {
    let controller: PopoverController
    let item: ItemView
    let focus: FocusState<PopoverFocus?>.Binding
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        let offline = controller.context.isOffline(item.holder)
        VStack(alignment: .leading, spacing: 6) {
            if !item.plan.isEmpty {
                ProgressBar(percent: PopoverListBuilder.progressPercent(item), label: "\(item.title)进度")
                StepList(steps: Array(zip(item.plan.map(\.title), PopoverListBuilder.stepMarkers(item, offline: offline))))
            }
            if !item.progressText.isEmpty {
                Text(verbatim: item.progressText)
                    .font(.system(size: PopoverMetrics.textXS))
                    .foregroundStyle(palette.fg2)
            }
            PopoverControl(focusKey: .control("run.\(item.id).detail"), focus: focus, accessibilityLabel: "查看详情") {
                controller.openDetail(item.id)
            } label: { _ in
                Text(verbatim: "查看详情")
                    .font(.system(size: PopoverMetrics.textSM))
                    .foregroundStyle(palette.accentText)
            }
        }
        .padding(EdgeInsets(top: 0, leading: 24, bottom: 10, trailing: 12))
    }
}

/// Step checklist: done ✓, current spinner (hollow when offline), not started ○ (§11.3).
struct StepList: View {
    let steps: [(String, PopoverListBuilder.StepMarker)]
    @Environment(\.popoverPalette) private var palette
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            ForEach(Array(steps.enumerated()), id: \.offset) { _, step in
                HStack(spacing: 6) {
                    marker(step.1).frame(width: 12, height: 12)
                    Text(verbatim: step.0)
                        .fontWeight(step.1 == .current || step.1 == .currentIdle ? .semibold : .regular)
                        .foregroundStyle(color(step.1))
                }
                .font(.system(size: PopoverMetrics.textXS))
            }
        }
    }

    @ViewBuilder private func marker(_ marker: PopoverListBuilder.StepMarker) -> some View {
        switch marker {
        case .done: Image(systemName: "checkmark").font(.system(size: 9, weight: .bold)).foregroundStyle(palette.successText)
        case .current: Spinner(size: 10, color: palette.accent, animate: !reduceMotion)
        case .currentIdle, .todo: Circle().strokeBorder(palette.meta, lineWidth: 1.2).frame(width: 9, height: 9)
        }
    }

    private func color(_ marker: PopoverListBuilder.StepMarker) -> Color {
        switch marker {
        case .done: palette.fg2
        case .current, .currentIdle: palette.fg
        case .todo: palette.muted
        }
    }
}
