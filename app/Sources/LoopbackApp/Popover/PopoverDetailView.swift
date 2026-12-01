import LoopbackClient
import SwiftUI

/// §11.4 / §11.6 navigation bar: 「‹ 回环」 and the page title.
struct PopoverNavBar: View {
    let title: String
    let focus: FocusState<PopoverFocus?>.Binding
    let back: () -> Void
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        HStack(spacing: 2) {
            PopoverControl(focusKey: .back, focus: focus, accessibilityLabel: "返回回环", action: back) { state in
                HStack(spacing: 2) {
                    Image(systemName: "chevron.left").font(.system(size: 13, weight: .semibold))
                    Text(verbatim: "回环")
                }
                .font(.system(size: PopoverMetrics.textMD))
                .foregroundStyle(palette.accentText)
                .padding(.leading, 2)
                .padding(.trailing, 8)
                .frame(height: 28)
                .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM).fill(state.hovered ? palette.hover : .clear))
            }
            Text(verbatim: title)
                .font(.system(size: PopoverMetrics.textMD, weight: .semibold))
                .foregroundStyle(palette.fg)
                .padding(.leading, 4)
                .accessibilityAddTraits(.isHeader)
            Spacer()
        }
        .padding(.leading, 4)
        .padding(.trailing, 8)
        .frame(height: 44)
        .overlay(alignment: .bottom) { Rectangle().fill(palette.sep).frame(height: 0.5) }
    }
}

/// §11.4 detail page.
struct PopoverDetailView: View {
    let controller: PopoverController
    let itemID: ItemID
    let focus: FocusState<PopoverFocus?>.Binding
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        if let detail = controller.detail(itemID) {
            VStack(spacing: 0) {
                ScrollView {
                    VStack(alignment: .leading, spacing: 0) {
                        Text(verbatim: detail.title)
                            .font(.system(size: PopoverMetrics.textLG, weight: .semibold))
                            .foregroundStyle(palette.fg)
                            .fixedSize(horizontal: false, vertical: true)
                            .textSelection(.enabled)
                        HStack(spacing: 6) {
                            StatusDot(style: dotStyle(detail.dot))
                            Text(verbatim: detail.statusText)
                        }
                        .font(.system(size: PopoverMetrics.textSM))
                        .foregroundStyle(palette.muted)
                        .padding(.top, 2)
                        if let flow = detail.flow { FlowView(states: flow).padding(.top, 12).padding(.bottom, 4) }
                        VStack(alignment: .leading, spacing: 0) {
                            ForEach(Array(detail.fields.enumerated()), id: \.offset) { _, field in
                                fieldRow(field, detail: detail)
                            }
                        }
                        .padding(.top, 8)
                        timeline
                        if !detail.inlineActions.isEmpty { inlineActions(detail) }
                    }
                    .padding(EdgeInsets(top: 12, leading: 16, bottom: 12, trailing: 16))
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
                if detail.secondary != nil || detail.primary != nil { bottomBar(detail) }
            }
            .disabled(!detail.actionsEnabled)
        } else {
            Text(verbatim: "事项已不存在")
                .font(.system(size: PopoverMetrics.textSM))
                .foregroundStyle(palette.muted)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    private func dotStyle(_ dot: PopoverDetail.Dot) -> StatusDot.Style {
        switch dot {
        case .solid: .solid
        case .warn: .warn
        case .hollow: .hollow
        }
    }

    // MARK: Key–value rows

    @ViewBuilder
    private func fieldRow(_ field: DetailField, detail: PopoverDetail) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 12) {
            Text(verbatim: field.key)
                .font(.system(size: PopoverMetrics.textXS))
                .foregroundStyle(palette.muted)
                .frame(width: 52, alignment: .leading)
            fieldValue(field, detail: detail)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(.vertical, 8)
        .overlay(alignment: .top) { Rectangle().fill(palette.sep).frame(height: 0.5) }
    }

    @ViewBuilder
    private func fieldValue(_ field: DetailField, detail: PopoverDetail) -> some View {
        let body = Font.system(size: PopoverMetrics.textMD)
        switch field {
        case .source(let label, let url):
            HStack(alignment: .firstTextBaseline) {
                Text(verbatim: label).font(body).foregroundStyle(palette.fg)
                Spacer(minLength: 8)
                if url != nil {
                    linkButton("查看原始消息", key: "detail.origin") { controller.openOriginal(itemID) }
                }
            }
        case .summary(let text), .rework(let text):
            quote(text)
        case .created(let text), .executor(let text), .heartbeat(let text), .claimRule(let text):
            Text(verbatim: text).font(body).foregroundStyle(palette.fg).fixedSize(horizontal: false, vertical: true)
        case .taskID(let id):
            Text(verbatim: id).font(.system(size: PopoverMetrics.textSM, design: .monospaced))
                .foregroundStyle(palette.fg).textSelection(.enabled)
        case .round(let round):
            Text(verbatim: "第 \(round) 轮").font(body).foregroundStyle(palette.fg)
        case .progress(let percent, let steps, let text):
            VStack(alignment: .leading, spacing: 6) {
                if !steps.isEmpty {
                    ProgressBar(percent: percent, label: "任务进度").padding(.top, 6)
                    StepList(steps: steps.map { ($0.title, $0.marker) })
                }
                if !text.isEmpty { quote(text) }
            }
        case .result(let summary, let files, let placeholder):
            VStack(alignment: .leading, spacing: 4) {
                if let placeholder {
                    Text(verbatim: placeholder).font(body).foregroundStyle(palette.muted)
                }
                if let summary { quote(summary) }
                ForEach(files, id: \.id) { file in ArtifactLine(meta: file) }
            }
        case .question(let question, let choices):
            VStack(alignment: .leading, spacing: 4) {
                quote(question)
                ForEach(Array(choices.enumerated()), id: \.offset) { _, choice in
                    Text(verbatim: "· \(choice)").font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.fg2)
                }
            }
        case .affected(let list):
            VStack(alignment: .leading, spacing: 2) {
                ForEach(Array(list.enumerated()), id: \.offset) { _, line in
                    Text(verbatim: line).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.fg)
                }
            }
        }
    }

    private func quote(_ text: String) -> some View {
        Text(verbatim: text)
            .font(.system(size: PopoverMetrics.textSM))
            .foregroundStyle(palette.fg2)
            .lineSpacing(2)
            .fixedSize(horizontal: false, vertical: true)
            .textSelection(.enabled)
    }

    private func linkButton(_ title: String, key: String, action: @escaping () -> Void) -> some View {
        PopoverControl(focusKey: .control(key), focus: focus, accessibilityLabel: title, cornerRadius: 4, action: action) { state in
            Text(verbatim: title)
                .font(.system(size: PopoverMetrics.textSM))
                .foregroundStyle(palette.accentText)
                .underline(state.hovered)
        }
    }

    // MARK: Timeline

    @ViewBuilder private var timeline: some View {
        let events = controller.timeline(itemID)
        Text(verbatim: "时间线")
            .font(.system(size: PopoverMetrics.textXS, weight: .semibold))
            .foregroundStyle(palette.muted)
            .padding(.top, 12)
            .padding(.bottom, 4)
            .accessibilityAddTraits(.isHeader)
        VStack(alignment: .leading, spacing: 0) {
            ForEach(Array(events.enumerated()), id: \.offset) { index, event in
                let last = index == events.count - 1
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    Circle().fill(last ? palette.accent : palette.sepStrong).frame(width: 5, height: 5)
                    Text(verbatim: PopoverText.clock(event.at, calendar: controller.calendar))
                        .font(.system(size: PopoverMetrics.textXS).monospacedDigit())
                        .foregroundStyle(palette.muted)
                        .frame(width: 34, alignment: .leading)
                    Text(verbatim: event.text)
                        .font(.system(size: PopoverMetrics.textSM, weight: last ? .semibold : .regular))
                        .foregroundStyle(palette.fg)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .padding(.vertical, 2)
            }
        }
    }

    // MARK: Actions

    private func inlineActions(_ detail: PopoverDetail) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            ForEach(detail.inlineActions, id: \.self) { action in
                PopoverControl(focusKey: .detail(action), focus: focus, accessibilityLabel: action.label(agent: detail.agentName),
                               cornerRadius: 6, insetRing: true) {
                    controller.perform(action, on: itemID)
                } label: { state in
                    HStack(spacing: 8) {
                        Image(systemName: symbol(action)).font(.system(size: 12)).frame(width: 14)
                        Text(verbatim: action.label(agent: detail.agentName))
                        Spacer()
                    }
                    .font(.system(size: PopoverMetrics.textMD))
                    .foregroundStyle(palette.accentText)
                    .padding(.horizontal, 4)
                    .frame(height: 32)
                    .background(state.hovered ? palette.hover : .clear)
                    .overlay(alignment: .top) { Rectangle().fill(palette.sep).frame(height: 0.5) }
                }
                .disabled(controller.isBusy(itemID))
            }
        }
        .padding(.top, 12)
    }

    private func bottomBar(_ detail: PopoverDetail) -> some View {
        HStack(spacing: 8) {
            Spacer()
            if let secondary = detail.secondary {
                PopoverButton(title: secondary.label(agent: detail.agentName), symbol: symbol(secondary).nilIfEmpty,
                              focusKey: .detail(secondary), focus: focus) { controller.perform(secondary, on: itemID) }
                    .disabled(controller.isBusy(itemID))
            }
            if let primary = detail.primary {
                PopoverButton(title: primary.label(agent: detail.agentName), kind: .primary,
                              focusKey: .detail(primary), focus: focus) { controller.perform(primary, on: itemID) }
                    .disabled(controller.isBusy(itemID))
            }
        }
        .padding(.horizontal, 12)
        .frame(height: 44)
        .overlay(alignment: .top) { Rectangle().fill(palette.sep).frame(height: 0.5) }
    }

    private func symbol(_ action: DetailAction) -> String {
        switch action {
        case .copyClaimCommand: "doc.on.doc"
        case .dismiss: "xmark.circle"
        case .resume: "arrow.up.forward.app"
        case .release: "arrow.uturn.backward"
        case .replySource: "bubble.left"
        case .snooze: "clock"
        case .openArtifacts: "doc"
        case .goToConnectors: "powerplug"
        case .reject: "arrow.uturn.left"
        case .takeOver, .assign, .answer, .accept, .wake, .reauthorize, .approveClient, .rejectClient: ""
        }
    }
}

private extension String {
    var nilIfEmpty: String? { isEmpty ? nil : self }
}

/// 「来源 — 执行 — 成果 — 验收」 (§11.4).
struct FlowView: View {
    let states: [PopoverDetail.FlowState]
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        HStack(spacing: 6) {
            ForEach(Array(zip(PopoverDetail.flowNames, states).enumerated()), id: \.offset) { index, pair in
                HStack(spacing: 4) {
                    Circle().fill(dotColor(pair.1)).frame(width: 6, height: 6)
                    Text(verbatim: pair.0)
                        .fontWeight(pair.1 == .current ? .semibold : .regular)
                        .foregroundStyle(textColor(pair.1))
                }
                if index < states.count - 1 { Rectangle().fill(palette.sepStrong).frame(width: 14, height: 0.5) }
            }
        }
        .font(.system(size: PopoverMetrics.textXS))
        .accessibilityElement(children: .combine)
        .accessibilityLabel(Text(verbatim: "闭环进度"))
    }

    private func dotColor(_ state: PopoverDetail.FlowState) -> Color {
        switch state {
        case .done: palette.fg2
        case .current: palette.accent
        case .empty: palette.sepStrong
        }
    }

    private func textColor(_ state: PopoverDetail.FlowState) -> Color {
        switch state {
        case .done: palette.fg2
        case .current: palette.accentText
        case .empty: palette.meta
        }
    }
}

/// One artifact line: name and size, or 「成果文件缺失」 (§11.4).
struct ArtifactLine: View {
    let meta: ArtifactMeta
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "doc").font(.system(size: 11)).foregroundStyle(palette.muted)
            Text(verbatim: meta.name).font(.system(size: PopoverMetrics.textSM, design: .monospaced))
                .foregroundStyle(palette.fg).lineLimit(1).truncationMode(.middle)
            Text(verbatim: meta.missing ? "成果文件缺失" : PopoverText.fileSize(meta.size))
                .font(.system(size: PopoverMetrics.textXS))
                .foregroundStyle(meta.missing ? palette.dangerText : palette.muted)
        }
    }
}
