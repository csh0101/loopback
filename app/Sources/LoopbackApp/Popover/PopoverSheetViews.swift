import LoopbackClient
import Quartz
import SwiftUI

/// §11.6 「已闭环事项」.
struct PopoverArchiveView: View {
    let controller: PopoverController
    let focus: FocusState<PopoverFocus?>.Binding
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 0) {
                    if controller.archive.loaded && controller.archive.items.isEmpty {
                        Text(verbatim: "还没有已闭环事项")
                            .font(.system(size: PopoverMetrics.textSM))
                            .foregroundStyle(palette.muted)
                            .padding(EdgeInsets(top: 14, leading: 12, bottom: 14, trailing: 12))
                    }
                    ForEach(Array(controller.archiveRows.enumerated()), id: \.element.id) { index, row in
                        ArchiveRowView(controller: controller, row: row, showsSeparator: index > 0, focus: focus)
                            .onAppear {
                                if index == controller.archive.items.count - 1 {
                                    Task { await controller.loadArchive(reset: false) }
                                }
                            }
                    }
                    if let message = controller.archive.errorMessage {
                        Text(verbatim: message)
                        PopoverButton(title: "重试", focusKey: .control("archive.retry"), focus: focus) {
                            Task { await controller.loadArchive(reset: false) }
                        }
                    }
                    if controller.archive.loading {
                        ProgressView().controlSize(.small).frame(maxWidth: .infinity).padding(8)
                    }
                }
                .padding(.horizontal, 6)
                .padding(.vertical, 6)
            }
            .onChange(of: controller.archiveSelection) { _, id in
                if let id { proxy.scrollTo(id) }
            }
        }
    }
}

/// §11.6 one archived item. The row opens the item's detail page (click, Space or Enter), where the
/// result files can be opened like in any other state; on hover it also offers 「打开成果」 directly
/// when the item has a submission, next to 「重新打开」.
struct ArchiveRowView: View {
    let controller: PopoverController
    let row: ArchiveRow
    let showsSeparator: Bool
    let focus: FocusState<PopoverFocus?>.Binding
    @Environment(\.popoverPalette) private var palette
    @PopoverState private var hovered = false

    private var rowKey: PopoverFocus { .archiveRow(row.id) }
    private var reopenKey: PopoverFocus { .control("archive.\(row.id).reopen") }
    private var artifactsKey: PopoverFocus { .control("archive.\(row.id).artifacts") }
    /// Trailing room kept free for the hover actions so the title does not re-wrap when they appear.
    private var reservedTrailing: CGFloat { row.hasResult ? 148 : 78 }

    var body: some View {
        let focusInside = [rowKey, reopenKey, artifactsKey].contains(focus.wrappedValue)
        let showAction = (hovered || focusInside) && !controller.isStale
        HStack(alignment: .top, spacing: 0) {
            Image(systemName: "checkmark")
                .font(.system(size: 10, weight: .bold))
                .foregroundStyle(palette.successText)
                .frame(width: 24, alignment: .center)
                .padding(.top, 3)
            PopoverControl(focusKey: rowKey, focus: focus, accessibilityLabel: "\(row.title)，\(row.meta)",
                           cornerRadius: 12, insetRing: true) {
                controller.openDetail(row.id, fromArchive: true)
            } label: { _ in
                VStack(alignment: .leading, spacing: 1) {
                    Text(verbatim: row.title)
                        .font(.system(size: PopoverMetrics.textMD, weight: .semibold))
                        .foregroundStyle(palette.fg)
                        .lineLimit(2)
                    Text(verbatim: row.meta)
                        .font(.system(size: PopoverMetrics.textXS))
                        .foregroundStyle(palette.muted)
                        .lineLimit(1)
                }
                .frame(maxWidth: .infinity, minHeight: 42, alignment: .leading)
                .padding(.trailing, reservedTrailing)
                .padding(.vertical, 9)
            }
            .accessibilityHint(Text(verbatim: "查看详情"))
        }
        .padding(EdgeInsets(top: 9, leading: 0, bottom: 9, trailing: 8))
        .frame(minHeight: 60)
        .overlay(alignment: .topTrailing) {
            if showAction {
                HStack(spacing: 2) {
                    if row.hasResult {
                        rowAction("打开成果", key: artifactsKey) { controller.openArchiveArtifacts(row.id) }
                    }
                    rowAction("重新打开", key: reopenKey) { Task { await controller.reopen(row.id) } }
                }
                .padding(.top, 9)
                .padding(.trailing, 8)
            }
        }
        .background(RoundedRectangle(cornerRadius: 12).fill(hovered ? palette.hover : .clear))
        .overlay(alignment: .top) {
            if showsSeparator { Rectangle().fill(palette.sep).frame(height: 0.5).padding(.leading, 18).padding(.trailing, 10) }
        }
        .onHover { hovered = $0 }
        .accessibilityElement(children: .contain)
    }

    private func rowAction(_ title: String, key: PopoverFocus, action: @escaping () -> Void) -> some View {
        PopoverControl(focusKey: key, focus: focus, accessibilityLabel: "\(title)：\(row.title)", action: action) { state in
            Text(verbatim: title)
                .font(.system(size: PopoverMetrics.textSM, weight: .medium))
                .foregroundStyle(palette.accentText)
                .padding(.horizontal, 8)
                .frame(height: 22)
                .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM).fill(state.hovered ? palette.press : .clear))
        }
        .disabled(controller.isBusy(row.id))
    }
}

// MARK: - Sheets (§11.5)

/// The sheet container: scrim, rising panel, header with 「关闭」.
struct PopoverSheetContainer<Content: View>: View {
    let title: String
    let focus: FocusState<PopoverFocus?>.Binding
    let close: () -> Void
    @ViewBuilder let content: () -> Content
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text(verbatim: title)
                    .font(.system(size: PopoverMetrics.textMD, weight: .semibold))
                    .foregroundStyle(palette.fg)
                    .accessibilityAddTraits(.isHeader)
                Spacer()
                ToolbarIconButton(symbol: "xmark", label: "关闭", focusKey: .control("sheet.close"), focus: focus,
                                  size: 24, action: close)
            }
            ViewThatFits(in: .vertical) {
                VStack(alignment: .leading, spacing: 8, content: content).fixedSize(horizontal: false, vertical: true)
                ScrollView { VStack(alignment: .leading, spacing: 8, content: content) }
            }
        }
        .padding(EdgeInsets(top: 14, leading: 16, bottom: 16, trailing: 16))
        .frame(maxWidth: .infinity, alignment: .leading)
        // 原型 `.sheet` 的 `--sheet-bg`（蓝/红径向渐变 + 0.94 底色），裁到面板的上圆角。
        .background {
            GlassSurfaceBackground(style: .sheet)
                .clipShape(UnevenRoundedRectangle(topLeadingRadius: PopoverMetrics.radiusLG, topTrailingRadius: PopoverMetrics.radiusLG))
        }
        .overlay {
            UnevenRoundedRectangle(topLeadingRadius: PopoverMetrics.radiusLG, topTrailingRadius: PopoverMetrics.radiusLG)
                .strokeBorder(Color.white.opacity(0.16), lineWidth: 0.5)
        }
        .accessibilityElement(children: .contain)
        .accessibilityAddTraits(.isModal)
    }
}

/// Routes the current sheet to its content.
struct PopoverSheetView: View {
    let controller: PopoverController
    let sheet: PopoverSheet
    let focus: FocusState<PopoverFocus?>.Binding

    var body: some View {
        switch sheet {
        case .snooze(let id): SnoozeSheet(controller: controller, itemID: id, focus: focus)
        case .artifacts(let id): ArtifactsSheet(controller: controller, itemID: id, focus: focus)
        case .answer(let id): TextFormSheet(controller: controller, itemID: id, kind: .answer, focus: focus)
        case .reject(let id): TextFormSheet(controller: controller, itemID: id, kind: .reject, focus: focus)
        case .quickRecord: QuickRecordSheet(controller: controller, focus: focus)
        case .assign(let id): AssignSheet(controller: controller, itemID: id, focus: focus)
        case .replySource(let id): ReplySourceSheet(controller: controller, itemID: id, focus: focus)
        case .researchLaunch(let candidateID): ResearchLaunchSheet(controller: controller, candidateID: candidateID, focus: focus)
        }
    }
}

/// A full-width menu option (prototype `.opt`).
struct SheetOption: View {
    let title: String
    var trailing: String?
    var subtitle: String?
    let focusKey: PopoverFocus
    let focus: FocusState<PopoverFocus?>.Binding
    let action: () -> Void
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        PopoverControl(focusKey: focusKey, focus: focus, accessibilityLabel: [title, subtitle, trailing].compactMap { $0 }.joined(separator: "，"),
                       cornerRadius: 6, insetRing: true, action: action) { state in
            HStack(spacing: 8) {
                Text(verbatim: title).foregroundStyle(palette.fg)
                if let subtitle {
                    Text(verbatim: subtitle).font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.muted)
                }
                Spacer()
                if let trailing {
                    Text(verbatim: trailing).font(.system(size: PopoverMetrics.textSM).monospacedDigit()).foregroundStyle(palette.muted)
                }
            }
            .font(.system(size: PopoverMetrics.textMD))
            .padding(.horizontal, 8)
            .frame(height: 34)
            .background(state.hovered ? palette.hover : .clear)
        }
    }
}

/// 「稍后提醒」 (§5.5).
struct SnoozeSheet: View {
    let controller: PopoverController
    let itemID: ItemID
    let focus: FocusState<PopoverFocus?>.Binding
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        PopoverSheetContainer(title: "稍后提醒", focus: focus, close: controller.dismissSheet) {
            VStack(spacing: 0) {
                ForEach(Array(controller.snoozeChoices.enumerated()), id: \.element.id) { index, choice in
                    if index > 0 { Rectangle().fill(palette.sep).frame(height: 0.5) }
                    SheetOption(title: choice.title, trailing: choice.time, focusKey: .control("snooze.\(choice.option.rawValue)"),
                                focus: focus) {
                        Task { await controller.snooze(itemID, choice: choice) }
                    }
                }
            }
        }
        .onAppear { focus.wrappedValue = .control("snooze.\(controller.snoozeChoices.first?.option.rawValue ?? "")") }
    }
}

/// 「继续回答」 and 「打回修改」 (§11.5).
struct TextFormSheet: View {
    enum Kind { case answer, reject }
    static let researchRejectReasons = ["证据不足", "结论偏差", "范围不对", "需补查未验证项"]
    let controller: PopoverController
    let itemID: ItemID
    let kind: Kind
    let focus: FocusState<PopoverFocus?>.Binding
    @State private var selectedReasons: Set<String> = []
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        let item = controller.item(itemID)
        let agent = (kind == .answer ? (item?.holder ?? item?.executor) : item?.executor)?.displayName ?? "智能体"
        @Bindable var controller = controller
        PopoverSheetContainer(title: kind == .answer ? "继续回答" : "打回修改", focus: focus, close: controller.dismissSheet) {
            if kind == .answer {
                Text(verbatim: "\(agent) 在问：\(item?.question?.question ?? "")")
                    .font(.system(size: PopoverMetrics.textSM))
                    .foregroundStyle(palette.muted)
                    .fixedSize(horizontal: false, vertical: true)
            } else {
                Text(verbatim: "告诉 \(agent) 要改什么")
                    .font(.system(size: PopoverMetrics.textSM))
                    .foregroundStyle(palette.muted)
                if item?.research != nil {
                    Text(verbatim: "结构化打回，不是对话。\(agent) 只会按下面的要求开启下一轮，本轮成果保留为只读快照。")
                        .font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.muted)
                        .fixedSize(horizontal: false, vertical: true)
                    ChipFlow(spacing: 6) {
                        ForEach(Self.researchRejectReasons, id: \.self) { reason in
                            let selected = selectedReasons.contains(reason)
                            PopoverButton(title: reason, kind: selected ? .primary : .normal,
                                          focusKey: .control("reject.reason.\(reason)"), focus: focus) {
                                if selected { selectedReasons.remove(reason) } else { selectedReasons.insert(reason) }
                            }
                            .accessibilityLabel(Text(verbatim: "打回原因：\(reason)"))
                            .accessibilityAddTraits(selected ? .isSelected : [])
                        }
                    }
                }
            }
            FieldLabel(text: kind == .answer ? "你的回复" : "修改意见", required: true)
            SheetTextEditor(text: $controller.draftText, limit: kind == .answer ? 2000 : 1000,
                            invalid: controller.draftError != nil, focusKey: .control("sheet.text"), focus: focus)
                .accessibilityLabel(Text(verbatim: kind == .answer ? "你的回复，必填" : "修改意见，必填"))
            if let error = controller.draftError { FieldError(text: error) }
            if kind == .answer, let choices = item?.question?.choices, !choices.isEmpty {
                ChipFlow(spacing: 8) {
                    ForEach(Array(choices.enumerated()), id: \.offset) { index, choice in
                        PopoverButton(title: choice, focusKey: .control("sheet.choice.\(index)"), focus: focus) {
                            controller.draftText = choice
                            focus.wrappedValue = .control("sheet.text")
                        }
                    }
                }
            }
            HStack(spacing: 8) {
                Spacer()
                PopoverButton(title: "取消", focusKey: .control("sheet.cancel"), focus: focus) { controller.dismissSheet() }
                PopoverButton(title: kind == .answer ? "发送给 \(agent)" : "发回给 \(agent)", kind: .primary,
                              focusKey: .control("sheet.submit"), focus: focus) { submit() }
                    .disabled(controller.sheetBusy)
            }
            .padding(.top, 4)
            .background {
                // §11.5: Cmd+Enter sends.
                Button("") { submit() }.keyboardShortcut(.return, modifiers: .command).hidden()
            }
        }
        .onAppear {
            selectedReasons.removeAll()
            focus.wrappedValue = .control("sheet.text")
        }
    }

    private func submit() {
        Task {
            if kind == .answer {
                controller.requestSend(itemID)
            } else {
                await controller.submitReject(itemID, reasons: kind == .reject ? Array(selectedReasons) : [])
            }
            if controller.draftError != nil { focus.wrappedValue = .control("sheet.text") }
        }
    }
}

/// 「快速记录」 (§9.2).
struct QuickRecordSheet: View {
    let controller: PopoverController
    let focus: FocusState<PopoverFocus?>.Binding
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        @Bindable var controller = controller
        let targets = controller.quickRecordTargets
        PopoverSheetContainer(title: "快速记录", focus: focus, close: controller.dismissSheet) {
            FieldLabel(text: "事项", required: true)
            TextField(text: Binding(get: { controller.draftText },
                                    set: { controller.draftText = PopoverText.clamp($0, to: 120) })) {
                Text(verbatim: "例如：整理 Q4 路演素材")
            }
            .textFieldStyle(.plain)
            .font(.system(size: PopoverMetrics.textMD))
            .foregroundStyle(palette.fg)
            .padding(.horizontal, 8)
            .frame(minHeight: 28)
            .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM).fill(palette.groupBg))
            .overlay(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM)
                .strokeBorder(controller.draftError != nil ? palette.danger : palette.sepStrong, lineWidth: 0.5))
            .focused(focus, equals: .control("sheet.text"))
            .onSubmit { submit() }
            .accessibilityLabel(Text(verbatim: "事项"))
            if let error = controller.draftError { FieldError(text: error) }
            FieldLabel(text: "交给谁", required: false).padding(.top, 4)
            Group {
                switch QuickRecordTarget.layout(for: targets.count) {
                case .segmented:
                    Picker(selection: $controller.quickRecordTarget) {
                        ForEach(targets) { target in Text(verbatim: target.label).tag(target.kind) }
                    } label: { EmptyView() }
                    .pickerStyle(.segmented)
                    .labelsHidden()
                case .chips:
                    ChipFlow(spacing: 8) {
                        ForEach(targets) { target in
                            let selected = controller.quickRecordTarget == target.kind
                            PopoverControl(focusKey: .control("quick.\(target.id)"), focus: focus, accessibilityLabel: target.label,
                                           cornerRadius: 12) {
                                controller.quickRecordTarget = target.kind
                            } label: { state in
                                Text(verbatim: target.label)
                                    .font(.system(size: PopoverMetrics.textSM, weight: selected ? .semibold : .medium))
                                    .foregroundStyle(selected ? palette.fg : palette.fg2)
                                    .padding(.horizontal, 10)
                                    .frame(height: 24)
                                    .background(Capsule().fill(selected ? palette.accentTint : (state.hovered ? palette.hover : palette.groupBg)))
                                    .overlay(Capsule().strokeBorder(selected ? palette.accent : palette.sepStrong, lineWidth: selected ? 1 : 0.5))
                            }
                            .accessibilityAddTraits(selected ? .isSelected : [])
                        }
                    }
                }
            }
            .accessibilityElement(children: .contain)
            .accessibilityLabel(Text(verbatim: "交给谁"))
            HStack(spacing: 8) {
                Spacer()
                PopoverButton(title: "取消", focusKey: .control("sheet.cancel"), focus: focus) { controller.dismissSheet() }
                PopoverButton(title: "记录", kind: .primary, focusKey: .control("sheet.submit"), focus: focus) { submit() }
                    .disabled(controller.sheetBusy)
            }
            .padding(.top, 4)
        }
        .onAppear { focus.wrappedValue = .control("sheet.text") }
    }

    private func submit() {
        Task {
            await controller.submitQuickRecord()
            if controller.draftError != nil { focus.wrappedValue = .control("sheet.text") }
        }
    }
}

/// 「指派给…」 (§11.5).
struct AssignSheet: View {
    let controller: PopoverController
    let itemID: ItemID
    let focus: FocusState<PopoverFocus?>.Binding
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        let choices = controller.assignChoices(itemID)
        PopoverSheetContainer(title: "指派给…", focus: focus, close: controller.dismissSheet) {
            VStack(spacing: 0) {
                if choices.isEmpty {
                    Text(verbatim: "暂无可领取的智能体")
                        .font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted).padding(.vertical, 8)
                }
                ForEach(Array(choices.enumerated()), id: \.element.id) { index, choice in
                    if index > 0 { Rectangle().fill(palette.sep).frame(height: 0.5) }
                    PopoverControl(focusKey: .control("assign.\(choice.clientID)"), focus: focus,
                                   accessibilityLabel: "\(choice.name)，\(choice.online ? "在线" : "离线")\(choice.notRouted ? "，不在路由中" : "")",
                                   cornerRadius: 6, insetRing: true) {
                        Task { await controller.assign(itemID, to: choice.clientID) }
                    } label: { state in
                        HStack(spacing: 8) {
                            Circle().fill(choice.online ? Color(hex: 0x16A34A) : .clear)
                                .overlay(Circle().strokeBorder(choice.online ? .clear : palette.meta, lineWidth: 1.2))
                                .frame(width: 7, height: 7)
                            Text(verbatim: choice.name).foregroundStyle(palette.fg)
                            Text(verbatim: choice.online ? "在线" : "离线")
                                .font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.muted)
                            Spacer()
                            if choice.notRouted {
                                Text(verbatim: "不在路由中").font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.muted)
                            }
                        }
                        .font(.system(size: PopoverMetrics.textMD))
                        .padding(.horizontal, 8)
                        .frame(height: 34)
                        .background(state.hovered ? palette.hover : .clear)
                    }
                }
                if controller.item(itemID)?.assignee != nil {
                    Rectangle().fill(palette.sep).frame(height: 0.5)
                    SheetOption(title: "取消指派", focusKey: .control("assign.none"), focus: focus) {
                        Task { await controller.assign(itemID, to: nil) }
                    }
                }
            }
        }
        .onAppear { focus.wrappedValue = choices.first.map { .control("assign.\($0.clientID)") } ?? .control("sheet.close") }
    }
}

/// 「回复来源」 (§9.7).
struct ReplySourceSheet: View {
    let controller: PopoverController
    let itemID: ItemID
    let focus: FocusState<PopoverFocus?>.Binding
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        @Bindable var controller = controller
        let item = controller.item(itemID)
        let header = [item?.origin.channelLabel, item?.origin.senderLabel].compactMap { $0 }.joined(separator: " · ")
        PopoverSheetContainer(title: "回复来源", focus: focus, close: controller.dismissSheet) {
            VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: header).font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.muted)
                Text(verbatim: item?.title ?? "").font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.fg2)
                    .lineLimit(3)
            }
            FieldLabel(text: "回复内容", required: true)
            SheetTextEditor(text: $controller.draftText, limit: 2000, invalid: controller.draftError != nil,
                            focusKey: .control("sheet.text"), focus: focus)
                .accessibilityLabel(Text(verbatim: "回复内容，必填"))
            if let error = controller.draftError { FieldError(text: error) }
            Text(verbatim: "将以「回环」机器人的身份回复这条消息")
                .font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.muted)
            if let message = controller.replyStatus.message { FieldError(text: message) }
            HStack(spacing: 8) {
                Spacer()
                if controller.replyStatus == .unknown {
                    PopoverButton(title: "在飞书中查看", focusKey: .control("reply.open"), focus: focus) {
                        controller.openOriginal(itemID)
                    }
                    .disabled(item.map { PopoverText.originURL($0.origin) == nil } ?? true)
                    PopoverButton(title: "仍要重发", kind: .primary, focusKey: .control("reply.resend"), focus: focus) {
                        controller.requestSend(itemID)
                    }
                } else {
                    PopoverButton(title: "取消", focusKey: .control("sheet.cancel"), focus: focus) { controller.dismissSheet() }
                    PopoverButton(title: "发送", kind: .primary, focusKey: .control("sheet.submit"), focus: focus) {
                        controller.requestSend(itemID)
                    }
                    .disabled(controller.replyStatus == .sending)
                }
            }
            .padding(.top, 4)
        }
        .onAppear { focus.wrappedValue = .control("sheet.text") }
    }
}

/// 「成果预览」 (§11.5, §17.5): the latest submission, its files, Quick Look for `preview` files only.
/// Reachable from every state that has a submission (§11.4) and from the archive (§11.6); opening a
/// file changes nothing about the item.
struct ArtifactsSheet: View {
    struct Presentation {
        let submission: Submission?
        let readOnly: Bool
        let acceptedLatest: Bool
        let reviewing: Bool
    }

    /// 最近 3 轮来自 `ItemView.submissions`；选中更早轮次时只读，验收只对当前轮次开放。
    static func presentation(item: ItemView?, submissions: [Submission], selectedRound: Int?) -> Presentation {
        let submission = submissions.first { $0.round == selectedRound } ?? submissions.first
        let readOnly = submission.map { sub in item.map { sub.round < $0.round } ?? false } ?? false
        let acceptedLatest = item?.state == .done && item?.closeReason == .accepted && submission?.round == item?.round
        return Presentation(submission: submission, readOnly: readOnly, acceptedLatest: acceptedLatest,
                            reviewing: item?.state == .awaitingReview && !readOnly)
    }

    let controller: PopoverController
    let itemID: ItemID
    let focus: FocusState<PopoverFocus?>.Binding
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        let item = controller.knownItem(itemID)
        let submissions = item?.submissions ?? []
        let presentation = ArtifactsSheet.presentation(item: item, submissions: submissions, selectedRound: controller.selectedSubmissionRound)
        let submission = presentation.submission
        let readOnly = presentation.readOnly
        let acceptedLatest = presentation.acceptedLatest
        let reviewing = presentation.reviewing
        let agent = (item?.holder ?? item?.executor)?.displayName ?? "智能体"
        PopoverSheetContainer(title: "成果预览", focus: focus, close: controller.dismissSheet) {
            ScrollView {
                VStack(alignment: .leading, spacing: 8) {
                    if let brief = item?.research {
                        VStack(alignment: .leading, spacing: 4) {
                            Text(verbatim: "来源").font(.system(size: PopoverMetrics.textXS, weight: .semibold)).foregroundStyle(palette.muted)
                            ForEach(brief.sources, id: \.key) { source in
                                HStack(spacing: 6) {
                                    Text(verbatim: source.key).font(.system(size: PopoverMetrics.textXS, design: .monospaced)).foregroundStyle(palette.muted)
                                    Text(verbatim: source.title).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.fg).lineLimit(1)
                                    if let author = source.authorLabel {
                                        Text(verbatim: [author, PopoverText.relative(source.favoritedAt, now: controller.now, calendar: controller.calendar)]
                                            .compactMap { $0 }.joined(separator: " · "))
                                            .font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.muted)
                                    } else if let when = PopoverText.relative(source.favoritedAt, now: controller.now, calendar: controller.calendar) {
                                        Text(verbatim: when).font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.muted)
                                    }
                                }
                                .accessibilityElement(children: .combine)
                            }
                            Text(verbatim: "来源存在不等于内容已核验")
                                .font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.warnText)
                        }
                        .padding(8)
                        .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM).fill(palette.groupBg))
                    }
                    if submissions.count > 1 && (item?.round ?? 0) > 1 {
                        HStack(spacing: 6) {
                            Text(verbatim: "成果轮次").font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.muted)
                            ForEach(submissions.prefix(3), id: \.round) { round in
                                let selected = controller.selectedSubmissionRound == round.round
                                    || (controller.selectedSubmissionRound == nil && submissions.first?.round == round.round)
                                PopoverButton(title: "第 \(round.round) 轮", kind: selected ? .primary : .normal,
                                              focusKey: .control("artifacts.round.\(round.round)"), focus: focus) {
                                    controller.selectSubmissionRound(round.round)
                                }
                                .accessibilityLabel(Text(verbatim: "成果轮次：第 \(round.round) 轮"))
                                .accessibilityAddTraits(selected ? .isSelected : [])
                            }
                        }
                        .accessibilityElement(children: .contain)
                        .accessibilityLabel(Text(verbatim: "成果轮次"))
                    }
                    if readOnly {
                        Text(verbatim: "第 \(submission?.round ?? 0) 轮成果 · 只读")
                            .font(.system(size: PopoverMetrics.textSM, weight: .semibold)).foregroundStyle(palette.warnText)
                    } else if acceptedLatest {
                        Text(verbatim: "第 \(submission?.round ?? 0) 轮成果 · 已验收")
                            .font(.system(size: PopoverMetrics.textSM, weight: .semibold)).foregroundStyle(palette.successText)
                    }
                    if let submission {
                        if let note = Self.roundNote(submission, item: item) {
                            Text(verbatim: note)
                                .font(.system(size: PopoverMetrics.textXS))
                                .foregroundStyle(palette.muted)
                        }
                        Text(verbatim: submission.summary)
                            .font(.system(size: PopoverMetrics.textSM))
                            .foregroundStyle(palette.fg2)
                            .fixedSize(horizontal: false, vertical: true)
                            .textSelection(.enabled)
                        ForEach(submission.artifacts, id: \.id) { meta in artifactRow(meta) }
                    } else {
                        Text(verbatim: "还没有成果")
                            .font(.system(size: PopoverMetrics.textSM))
                            .foregroundStyle(palette.muted)
                    }
                    if let selected = submission?.artifacts.first(where: { $0.id == controller.selectedArtifactID }),
                       controller.artifactActions(selected).contains(.quickLook), let url = controller.artifactURL(selected) {
                        QuickLookPreview(url: url)
                            .frame(height: 180)
                            .clipShape(RoundedRectangle(cornerRadius: 8))
                    }
                }
                .padding(12)
                .frame(maxWidth: .infinity, alignment: .leading)
            }
            .frame(maxHeight: 250)
            .background(RoundedRectangle(cornerRadius: 8).fill(palette.groupBg))
            VStack(alignment: .leading, spacing: 8) {
                ChipFlow(spacing: 8) {
                    if reviewing, item?.resume != nil {
                        PopoverButton(title: "回到 \(agent) 修改", kind: .quiet, focusKey: .control("artifacts.resume"), focus: focus) {
                            controller.startResume(itemID)
                        }
                    }
                    if let submission {
                        PopoverButton(title: "保存副本", kind: .quiet, focusKey: .control("artifacts.saveCopy"), focus: focus) {
                            if let meta = submission.artifacts.first(where: { $0.id == controller.selectedArtifactID }) ?? submission.artifacts.first {
                                controller.saveCopy(of: meta)
                            }
                        }
                        if item?.research != nil {
                            PopoverButton(title: "导出引用", kind: .quiet, focusKey: .control("artifacts.exportCitations"), focus: focus) {
                                controller.exportCitations(itemID: itemID, submission: submission)
                            }
                        }
                    }
                    if reviewing {
                        PopoverButton(title: "打回修改", kind: .quiet, focusKey: .control("artifacts.reject"), focus: focus) {
                            controller.perform(.reject, on: itemID)
                        }
                    }
                }
                HStack(spacing: 8) {
                    Spacer()
                    PopoverButton(title: "关闭", focusKey: .control("sheet.cancel"), focus: focus) { controller.dismissSheet() }
                    if reviewing {
                        PopoverButton(title: "标记完成", kind: .primary, focusKey: .control("artifacts.accept"), focus: focus) {
                            Task { await controller.accept(itemID, fadeOut: false) }
                        }
                    }
                }
            }
            .padding(.top, 4)
        }
        .task(id: "\(itemID):\(controller.selectedSubmissionRound ?? 0)") {
            // Ask where each present file is before offering any button (§17.5); nothing is opened here.
            await controller.resolveArtifacts(of: controller.knownItem(itemID)?.submissions.first { $0.round == controller.selectedSubmissionRound } ?? controller.knownItem(itemID).flatMap(PopoverDetailBuilder.latestSubmission))
        }
        .onAppear { focus.wrappedValue = .control("sheet.cancel") }
    }

    /// During rework the latest submission is the previous round's; say which round the files are from.
    static func roundNote(_ submission: Submission, item: ItemView?) -> String? {
        guard let item, item.round > submission.round, item.state == .pending || item.state == .inProgress else { return nil }
        return "第 \(submission.round) 轮提交的成果，第 \(item.round) 轮尚未提交"
    }

    private func artifactRow(_ meta: ArtifactMeta) -> some View {
        let selected = controller.selectedArtifactID == meta.id
        return HStack(spacing: 6) {
            PopoverControl(focusKey: .control("artifact.\(meta.id)"), focus: focus, accessibilityLabel: meta.name, cornerRadius: 6) {
                controller.selectArtifact(meta)
            } label: { _ in
                ArtifactLine(meta: meta)
                    .padding(.horizontal, 4)
                    .padding(.vertical, 2)
                    .background(RoundedRectangle(cornerRadius: 6).fill(selected ? palette.selection : .clear))
            }
            Spacer(minLength: 4)
            switch controller.artifactAccess[meta.id] {
            case .unavailable(let reason):
                // Missing on disk, unattached or unreadable (§11.4, §17.5): say so, offer nothing.
                Text(verbatim: reason)
                    .font(.system(size: PopoverMetrics.textXS))
                    .foregroundStyle(palette.dangerText)
                    .fixedSize(horizontal: false, vertical: true)
            case .ready, .resolving, nil:
                ForEach(controller.artifactActions(meta).filter { $0 != .quickLook }, id: \.label) { action in
                    PopoverButton(title: action.label, kind: .quiet, focusKey: .control("artifact.\(meta.id).\(action.label)"),
                                  focus: focus) { controller.perform(action, on: meta) }
                }
            }
        }
    }
}

/// Embedded Quick Look (Quartz `QLPreviewView`) for `open_policy=preview` files only (§17.5).
struct QuickLookPreview: NSViewRepresentable {
    let url: URL

    func makeNSView(context: Context) -> QLPreviewView {
        let view = QLPreviewView(frame: .zero, style: .compact) ?? QLPreviewView()
        view.shouldCloseWithWindow = false
        view.previewItem = url as NSURL
        return view
    }

    func updateNSView(_ view: QLPreviewView, context: Context) {
        if (view.previewItem as? NSURL) as URL? != url { view.previewItem = url as NSURL }
    }

    static func dismantleNSView(_ view: QLPreviewView, coordinator: ()) { view.close() }
}

// MARK: - Form pieces

struct FieldLabel: View {
    let text: String
    let required: Bool
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        HStack(spacing: 2) {
            Text(verbatim: text).font(.system(size: PopoverMetrics.textSM, weight: .semibold)).foregroundStyle(palette.fg)
            if required {
                Text(verbatim: "*").font(.system(size: PopoverMetrics.textSM, weight: .semibold)).foregroundStyle(palette.dangerText)
                    .accessibilityHidden(true)
            }
        }
    }
}

struct FieldError: View {
    let text: String
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 4) {
            Image(systemName: "exclamationmark.circle").font(.system(size: 10))
            Text(verbatim: text).fixedSize(horizontal: false, vertical: true)
        }
        .font(.system(size: PopoverMetrics.textXS))
        .foregroundStyle(palette.dangerText)
        .accessibilityElement(children: .combine)
    }
}

struct SheetTextEditor: View {
    @Binding var text: String
    let limit: Int
    let invalid: Bool
    var maxHeight: CGFloat = 120
    let focusKey: PopoverFocus
    let focus: FocusState<PopoverFocus?>.Binding
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        TextEditor(text: Binding(get: { text }, set: { text = PopoverText.clamp($0, to: limit) }))
            .font(.system(size: PopoverMetrics.textMD))
            .foregroundStyle(palette.fg)
            .scrollContentBackground(.hidden)
            .padding(4)
            .frame(minHeight: 72, maxHeight: maxHeight)
            .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM).fill(palette.groupBg))
            .overlay(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM)
                .strokeBorder(invalid ? palette.danger : palette.sepStrong, lineWidth: 0.5))
            .focused(focus, equals: focusKey)
    }
}

/// Wrapping row of chips (§9.2 「超过 4 个时改为可换行的胶囊按钮组」).
struct ChipFlow: Layout {
    var spacing: CGFloat = 8

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let width = proposal.width ?? 340
        var x: CGFloat = 0, y: CGFloat = 0, rowHeight: CGFloat = 0
        for view in subviews {
            let size = view.sizeThatFits(.unspecified)
            if x > 0, x + size.width > width { x = 0; y += rowHeight + spacing; rowHeight = 0 }
            x += size.width + spacing
            rowHeight = max(rowHeight, size.height)
        }
        return CGSize(width: width, height: y + rowHeight)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        var x = bounds.minX, y = bounds.minY, rowHeight: CGFloat = 0
        for view in subviews {
            let size = view.sizeThatFits(.unspecified)
            if x > bounds.minX, x + size.width > bounds.maxX { x = bounds.minX; y += rowHeight + spacing; rowHeight = 0 }
            view.place(at: CGPoint(x: x, y: y), proposal: ProposedViewSize(size))
            x += size.width + spacing
            rowHeight = max(rowHeight, size.height)
        }
    }
}

// MARK: - Confirmation dialogs and toast

/// §8.3 「回到 X」 confirmation and §9.6 approve / reject confirmations.
struct PopoverConfirmView: View {
    let controller: PopoverController
    let confirm: PopoverConfirm
    let focus: FocusState<PopoverFocus?>.Binding
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        @Bindable var controller = controller
        VStack(alignment: .leading, spacing: 10) {
            switch confirm {
            case .resume(let id, let command):
                let agent = controller.item(id).flatMap { ($0.holder ?? $0.executor)?.displayName } ?? "会话"
                title("回到 \(agent)")
                ViewThatFits(in: .vertical) {
                    resumeDetails(command).fixedSize(horizontal: false, vertical: true)
                    ScrollView { resumeDetails(command) }
                }
                Toggle(isOn: $controller.resumeSkipConfirm) {
                    Text(verbatim: "以后不再询问").font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.fg)
                }
                .toggleStyle(.checkbox)
                .focused(focus, equals: .control("confirm.skip"))
                buttons(confirmTitle: "打开", danger: false) { controller.confirmResume() }
            case .answer(let id), .reply(let id):
                let recipient = controller.item(id).flatMap { ($0.holder ?? $0.executor)?.displayName } ?? "智能体"
                title(confirm == .answer(id) ? "发送给 \(recipient)？" : "以「回环」机器人身份回复来源？")
                ScrollView { Text(verbatim: controller.draftText).frame(maxWidth: .infinity, alignment: .leading) }
                    .frame(maxHeight: 120)
                buttons(confirmTitle: "发送", danger: false) { Task { await controller.confirmSend() } }
            case .approveClient(let id), .rejectClient(let id):
                let approve = { if case .approveClient = confirm { true } else { false } }()
                let item = controller.item(id)
                title(approve ? "同意接入？" : "拒绝接入？")
                Text(verbatim: item?.title ?? "").font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.fg2)
                if let identity = item?.alert?.message {
                    Text(verbatim: identity).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.fg)
                        .fixedSize(horizontal: false, vertical: true)
                }
                buttons(confirmTitle: approve ? "同意" : "拒绝", danger: !approve) {
                    Task { await controller.confirmClientDecision() }
                }
            }
        }
        .padding(16)
        .frame(width: 320, alignment: .leading)
        // 原型 `.confirm .box` 的 `--sheet-bg`。
        .background { GlassSurfaceBackground(style: .sheet).clipShape(RoundedRectangle(cornerRadius: PopoverMetrics.radiusMD)) }
        .overlay(RoundedRectangle(cornerRadius: PopoverMetrics.radiusMD).strokeBorder(Color.white.opacity(0.16), lineWidth: 0.5))
        .shadow(color: .black.opacity(0.5), radius: 20, y: 8)
        .accessibilityElement(children: .contain)
        .accessibilityAddTraits(.isModal)
        .onAppear { focus.wrappedValue = .control("confirm.cancel") }
    }

    private func title(_ text: String) -> some View {
        Text(verbatim: text).font(.system(size: PopoverMetrics.textMD, weight: .semibold)).foregroundStyle(palette.fg)
            .accessibilityAddTraits(.isHeader)
    }

    private func resumeDetails(_ command: ResumeCommand) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            if let directory = command.directory { labeled("目录", directory) }
            labeled(command.directory == nil ? "链接" : "命令", command.commandLine)
        }
    }

    private func labeled(_ label: String, _ value: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(verbatim: label).font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.muted)
            Text(verbatim: value)
                .font(.system(size: PopoverMetrics.textSM, design: .monospaced))
                .foregroundStyle(palette.fg)
                .textSelection(.enabled)
                .fixedSize(horizontal: false, vertical: true)
                .padding(6)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(RoundedRectangle(cornerRadius: 6).fill(palette.groupBg))
        }
    }

    private func buttons(confirmTitle: String, danger: Bool, confirm: @escaping () -> Void) -> some View {
        HStack(spacing: 8) {
            Spacer()
            PopoverButton(title: "取消", focusKey: .control("confirm.cancel"), focus: focus) { controller.dismissConfirm() }
            PopoverButton(title: confirmTitle, kind: danger ? .danger : .primary, focusKey: .control("confirm.ok"), focus: focus,
                          action: confirm)
        }
    }
}

/// §11.8 toast with optional 「撤销」 / 「查看」.
struct PopoverToastView: View {
    let controller: PopoverController
    let toast: PopoverToast
    let focus: FocusState<PopoverFocus?>.Binding
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        HStack(spacing: 8) {
            Text(verbatim: toast.text).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(.white).lineLimit(2)
            switch toast.action {
            case .none:
                EmptyView()
            case .undo(let token):
                toastButton("撤销") { Task { await controller.undo(token) } }
                    .disabled(controller.isStale)
            case .view(let id):
                toastButton("查看") { controller.view(id) }
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 8)
        .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusMD).fill(palette.toastBg))
        .shadow(color: .black.opacity(0.35), radius: 10, y: 4)
        .accessibilityElement(children: .contain)
    }

    private func toastButton(_ title: String, action: @escaping () -> Void) -> some View {
        PopoverControl(focusKey: .control("toast.\(title)"), focus: focus, accessibilityLabel: title, cornerRadius: 4, action: action) { _ in
            Text(verbatim: title).font(.system(size: PopoverMetrics.textSM, weight: .semibold)).foregroundStyle(palette.toastLink)
                .padding(.horizontal, 4)
        }
    }
}
