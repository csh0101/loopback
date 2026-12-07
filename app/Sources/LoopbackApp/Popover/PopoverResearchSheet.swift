import LoopbackClient
import SwiftUI

/// AM-041 / SPEC §5.5: lightweight research launch sheet. The draft is never prefilled;
/// the candidate version is captured when the sheet opens and does not silently advance.
struct ResearchLaunchSheet: View {
    let controller: PopoverController
    let candidateID: String
    let focus: FocusState<PopoverFocus?>.Binding
    @State private var advanced = false
    @State private var sourcesExpanded = false
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        @Bindable var controller = controller
        PopoverSheetContainer(title: "发起研究", focus: focus, close: controller.dismissSheet) {
            if controller.researchLaunchLoading {
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text(verbatim: "正在读取候选…").font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted)
                }
            } else if let detail = controller.researchLaunchCandidate {
                ScrollView {
                    VStack(alignment: .leading, spacing: 8) {
                        candidateBlock(detail)
                        if controller.researchLaunchHasUpdate {
                            HStack(spacing: 8) {
                                Text(verbatim: "候选有更新").font(.system(size: PopoverMetrics.textSM, weight: .semibold)).foregroundStyle(palette.warnText)
                                Spacer()
                                PopoverButton(title: "查看更新", kind: .quiet, focusKey: .control("research.refresh"), focus: focus) {
                                    Task { await controller.refreshResearchLaunch() }
                                }
                            }
                            .padding(.vertical, 4)
                        }
                        FieldLabel(text: "研究问题", required: true)
                        SheetTextEditor(text: $controller.researchQuestion, limit: 120,
                                        invalid: controller.researchLaunchError != nil, maxHeight: 88,
                                        focusKey: .control("research.question"), focus: focus)
                            .accessibilityLabel(Text(verbatim: "研究问题，必填"))
                        FieldLabel(text: "要做的决策", required: true)
                        TextField(text: Binding(get: { controller.researchDecision },
                                                set: { controller.researchDecision = PopoverText.clamp($0, to: 80) })) {
                            Text(verbatim: "这次研究要支持哪个决定")
                        }
                        .textFieldStyle(.plain)
                        .font(.system(size: PopoverMetrics.textMD))
                        .foregroundStyle(palette.fg)
                        .padding(.horizontal, 8)
                        .frame(minHeight: 28)
                        .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM).fill(palette.groupBg))
                        .overlay(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM)
                            .strokeBorder(controller.researchLaunchError != nil ? palette.danger : palette.sepStrong, lineWidth: 0.5))
                        .focused(focus, equals: .control("research.decision"))
                        .accessibilityLabel(Text(verbatim: "要做的决策，必填"))
                        executionBlock(detail: detail)
                    }
                }
                .frame(height: 285)
                if let error = controller.researchLaunchError {
                    FieldError(text: error)
                    if controller.researchLaunchExistingItemID != nil {
                        PopoverButton(title: "打开已有任务", kind: .quiet, focusKey: .control("research.openExistingItem"), focus: focus) {
                            controller.openResearchExistingItem()
                        }
                    }
                }
                Text(verbatim: "创建后异步执行，Agent 提交后仍需你验收")
                    .font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.muted)
                HStack(spacing: 8) {
                    Spacer()
                    PopoverButton(title: "取消", focusKey: .control("research.cancel"), focus: focus) { controller.dismissSheet() }
                    PopoverButton(title: controller.researchLaunchOverLimit
                                  ? "确认创建（只取最早 \(detail.favorites.count) 条）" : "创建研究任务",
                                  kind: .primary, focusKey: .control("research.submit"), focus: focus) {
                        Task { await controller.submitResearchLaunch() }
                    }
                    .disabled(controller.researchLaunchBusy || controller.researchLaunchAgentChoices.isEmpty)
                }
                .padding(.top, 4)
            } else if let error = controller.researchLaunchError {
                FieldError(text: error)
                HStack {
                    Spacer()
                    PopoverButton(title: "关闭", focusKey: .control("research.close"), focus: focus) { controller.dismissSheet() }
                }
            }
        }
        .onAppear { focus.wrappedValue = .control("research.question") }
    }

    private func candidateBlock(_ detail: ResearchCandidateDetail) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(verbatim: "当前候选组").font(.system(size: PopoverMetrics.textXS, weight: .semibold)).foregroundStyle(palette.muted)
            Text(verbatim: detail.title).font(.system(size: PopoverMetrics.textMD, weight: .semibold)).foregroundStyle(palette.fg)
                .lineLimit(2)
            Text(verbatim: "\(detail.favoriteCount) 条 Folo 收藏 · \(detail.duplicateCount == 0 ? "无重复链接" : "已合并 \(detail.duplicateCount) 个重复链接")")
                .font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.muted)
            DisclosureGroup("查看收藏来源", isExpanded: $sourcesExpanded) {
                ForEach(detail.favorites, id: \.key) { source in
                    HStack(alignment: .firstTextBaseline, spacing: 6) {
                        Text(verbatim: source.key).font(.system(size: PopoverMetrics.textXS, design: .monospaced)).foregroundStyle(palette.muted)
                        Text(verbatim: source.title).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.fg).lineLimit(1)
                        Spacer(minLength: 4)
                        if let author = source.authorLabel {
                            Text(verbatim: [author, PopoverText.relative(source.favoritedAt, now: controller.now, calendar: controller.calendar)]
                                .compactMap { $0 }.joined(separator: " · "))
                                .font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.muted)
                        } else if let when = PopoverText.relative(source.favoritedAt, now: controller.now, calendar: controller.calendar) {
                            Text(verbatim: when).font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.muted)
                        }
                    }
                    .accessibilityElement(children: .combine)
                    .accessibilityLabel(Text(verbatim: "\(source.key)，\(source.title)"))
                }
            }
            .accessibilityLabel(Text(verbatim: "查看收藏来源"))
            if controller.researchLaunchOverLimit {
                Text(verbatim: "共 \(detail.favoriteCount) 条，只取最早 \(detail.favorites.count) 条，另有 \(detail.sourcesOmitted) 条不纳入")
                    .font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.warnText)
                    .fixedSize(horizontal: false, vertical: true)
            }
            Text(verbatim: "将按当前上限选择来源并随任务冻结，之后的收藏不会加入")
                .font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.muted)
                .fixedSize(horizontal: false, vertical: true)
        }
        .padding(8)
        .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusSM).fill(palette.groupBg))
    }

    private func executionBlock(detail: ResearchCandidateDetail) -> some View {
        @Bindable var controller = controller
        let agents = controller.researchLaunchAgentChoices
        let recommended = agents.first { $0.id == controller.recommendedResearchAgentID }
        return VStack(alignment: .leading, spacing: 6) {
            Text(verbatim: "执行配置").font(.system(size: PopoverMetrics.textSM, weight: .semibold)).foregroundStyle(palette.fg)
            if let recommended {
                HStack(spacing: 8) {
                    Text(verbatim: recommended.letter)
                        .font(.system(size: PopoverMetrics.textXS, weight: .semibold)).foregroundStyle(palette.accentText)
                        .frame(width: 20, height: 20)
                        .background(Circle().fill(palette.selection))
                    Text(verbatim: recommended.displayName).font(.system(size: PopoverMetrics.textMD)).foregroundStyle(palette.fg)
                    Text(verbatim: "推荐").font(.system(size: PopoverMetrics.textXS)).foregroundStyle(palette.accentText)
                    Circle().fill(recommended.online == true ? Color(hex: 0x16A34A) : .clear)
                        .overlay(Circle().strokeBorder(recommended.online == true ? .clear : palette.meta, lineWidth: 1.2))
                        .frame(width: 7, height: 7)
                }
                .accessibilityElement(children: .combine)
                .accessibilityLabel(Text(verbatim: "执行 Agent：\(recommended.displayName)，推荐"))
            } else {
                Text(verbatim: "还没有已接入的智能体，请先在设置里同意接入")
                    .font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.warnText)
                    .fixedSize(horizontal: false, vertical: true)
                PopoverButton(title: "打开设置", kind: .quiet, focusKey: .control("research.openAgentSettings"), focus: focus) {
                    controller.openResearchAgentSettings()
                }
            }
            HStack(spacing: 6) {
                Text(verbatim: "Research Skill").font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted)
                Spacer()
                Text(verbatim: researchSkillDeepMemo).font(.system(size: PopoverMetrics.textSM, design: .monospaced)).foregroundStyle(palette.fg2)
            }
            DisclosureGroup("高级选项", isExpanded: $advanced) {
                if !agents.isEmpty {
                    Picker("执行 Agent", selection: $controller.researchAgentID) {
                        Text(verbatim: "选择智能体").tag(String?.none)
                        ForEach(agents, id: \.id) { agent in
                            Text(verbatim: agent.displayName + (agent.id == controller.recommendedResearchAgentID ? " · 推荐" : "")
                                    + (agent.online == true ? " · 在线" : " · 离线"))
                                .tag(String?.some(agent.id))
                        }
                    }
                    .accessibilityLabel(Text(verbatim: "执行 Agent"))
                }
                HStack(spacing: 6) {
                    Text(verbatim: "交付格式").font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted)
                    Spacer()
                    Text(verbatim: "决策备忘录").font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.fg2)
                }
                Toggle("引用 Folo 之外的公开来源", isOn: $controller.researchExternalSources)
                    .accessibilityLabel(Text(verbatim: "引用 Folo 之外的公开来源"))
            }
            .accessibilityLabel(Text(verbatim: "高级选项"))
        }
        .padding(.top, 4)
    }
}
