import SwiftUI

// 「智能体接入」分区（SPEC §11.9 第 2 条、§10、§9.6）：待批准、事件路由、本地任务服务、接入 Skill。

struct SettingsAgentsPage: View {
    @Bindable var controller: SettingsController
    let reduceMotion: Bool
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                pending
                routing
                service
                skill
            }
            .padding(20)
            .frame(maxWidth: .infinity, alignment: .topLeading)
        }
    }

    /// 「待批准」：有 `pending` 客户端时才出现。
    @ViewBuilder
    private var pending: some View {
        let rows = controller.pendingApprovals
        if !rows.isEmpty {
            SettingsSectionHeader(title: "待批准", count: rows.count)
            SettingsGroup {
                VStack(spacing: 0) {
                    ForEach(rows) { row in
                        HStack(spacing: 10) {
                            SettingsAgentBrandIcon(clientName: row.clientName, fallbackLetter: String(row.name.prefix(1)))
                            VStack(alignment: .leading, spacing: 2) {
                                Text(verbatim: row.name).font(.system(size: PopoverMetrics.textMD)).foregroundStyle(palette.fg)
                                Text(verbatim: row.metaLine).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted)
                                    .fixedSize(horizontal: false, vertical: true)
                                // 相似名提示单独一行，只有这行用警告色（§17.3）。
                                if let hint = row.similarHint {
                                    Text(verbatim: hint).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.warnText)
                                        .fixedSize(horizontal: false, vertical: true)
                                }
                            }
                            Spacer()
                            SettingsButton("拒绝") { controller.reject(row.id) }.disabled(controller.isBusy(row.id))
                            SettingsButton("同意", kind: .primary) { controller.approve(row.id) }.disabled(controller.isBusy(row.id))
                        }
                        .padding(.vertical, 8)
                        .overlay(alignment: .bottom) { Divider().overlay(palette.sep) }
                    }
                }
            }
        }
    }

    private var routing: some View {
        VStack(alignment: .leading, spacing: 8) {
            SettingsSectionHeader(title: "事件路由")
            SettingsGroup {
                SettingsRouteGraphView(controller: controller, reduceMotion: reduceMotion)
                    .padding(.vertical, 6)
            }
            if let strip = controller.selectedAgentStrip {
                SettingsAgentStripView(controller: controller, strip: strip)
            }
        }
    }

    private var service: some View {
        VStack(alignment: .leading, spacing: 8) {
            SettingsSectionHeader(title: "本地任务服务")
            let row = controller.serviceRow
            SettingsGroup {
                VStack(alignment: .leading, spacing: 0) {
                    SettingsRow(SettingsServiceRow.title, subtitle: row.subtitle) {
                        HStack(spacing: 6) {
                            Circle().fill(row.available && row.accepting ? palette.successText : palette.warnDot).frame(width: 7, height: 7)
                                .accessibilityHidden(true)
                            Text(verbatim: row.statusText).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.fg2)
                        }
                        .accessibilityElement(children: .combine)
                        Toggle(SettingsServiceRow.title, isOn: Binding(get: { row.accepting }, set: { controller.setAccepting($0) }))
                            .toggleStyle(.switch)
                            .labelsHidden()
                            .disabled(!row.available || controller.isBusy("service"))
                            .accessibilityLabel(Text(verbatim: SettingsServiceRow.title))
                    }
                }
            }
        }
    }

    private var skill: some View {
        VStack(alignment: .leading, spacing: 8) {
            SettingsSectionHeader(title: "接入 Skill")
            SettingsGroup {
                VStack(alignment: .leading, spacing: 8) {
                    HStack(alignment: .center, spacing: 10) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(verbatim: SettingsSkillRow.title).font(.system(size: PopoverMetrics.textMD)).foregroundStyle(palette.fg)
                            Text(verbatim: SettingsSkillRow.subtitle).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                        Spacer()
                        SettingsButton("复制 Skill", symbol: "doc.on.doc") { controller.copySkill() }
                    }
                    .padding(.vertical, 8)
                    Text(verbatim: SettingsSkillRow.cliPath).font(.system(size: PopoverMetrics.textSM, design: .monospaced)).foregroundStyle(palette.fg2)
                        .textSelection(.enabled)
                    SettingsCaption(text: SettingsSkillRow.trustBoundary)
                }
                .padding(.bottom, 8)
            }
        }
    }
}

/// §10「智能体详情条」。
struct SettingsAgentStripView: View {
    @Bindable var controller: SettingsController
    let strip: SettingsAgentStrip
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(alignment: .center, spacing: 10) {
                VStack(alignment: .leading, spacing: 2) {
                    Text(verbatim: strip.name).font(.system(size: PopoverMetrics.textMD, weight: .semibold)).foregroundStyle(palette.fg)
                    Text(verbatim: strip.statusLine).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted)
                        .accessibilityLabel(Text(verbatim: SettingsAccessibility.avatar(strip.name, status: strip.statusLine)))
                }
                Spacer()
                SettingsButton("查看任务") { controller.viewTasks() }
                SettingsButton("重新发放凭据", busy: controller.isBusy(strip.agentID)) { controller.reissueCredentials() }
                SettingsButton("移除记录", kind: .danger) { controller.askRemoveSelectedAgent() }
            }
            if let code = controller.reissueCode { SettingsReissueCodeView(code: code, copy: controller.copyReissueCommand) }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusMD, style: .continuous).fill(palette.accentTint.opacity(0.5)))
    }
}
