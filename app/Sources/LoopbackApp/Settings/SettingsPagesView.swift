import SwiftUI

// 「生成规则」「通知」「数据与隐私」分区（SPEC §9.5.1、§11.9、§12.1、§12.2、§13.4）。

struct SettingsRulesPageView: View {
    @Bindable var controller: SettingsController

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                SettingsGroup {
                    VStack(spacing: 0) {
                        let items = controller.rulesItems
                        ForEach(Array(items.enumerated()), id: \.element.id) { index, item in
                            SettingsSwitchRow(item) { on in controller.toggle(item, to: on) }
                            if index < items.count - 1 { SettingsRowDivider() }
                        }
                        if let error = controller.settingsError { SettingsFieldError(text: error).padding(.bottom, 8) }
                    }
                }
            }
            .padding(20)
            .frame(maxWidth: .infinity, alignment: .topLeading)
        }
    }
}

struct SettingsNotificationsPageView: View {
    @Bindable var controller: SettingsController
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        let page = controller.notificationsPage
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                if controller.notificationAuthorization == .requestFailed { requestFailedBanner }
                else if controller.notificationAuthorization == .denied { systemOffBanner }
                SettingsSectionHeader(title: SettingsNotificationsPage.eventsTitle)
                SettingsGroup {
                    VStack(spacing: 0) {
                        ForEach(Array(page.events.enumerated()), id: \.element.id) { index, item in
                            SettingsSwitchRow(item) { on in controller.toggle(item, to: on) }
                            if index < page.events.count - 1 { SettingsRowDivider() }
                        }
                    }
                }
                SettingsSectionHeader(title: SettingsNotificationsPage.scheduleTitle)
                SettingsGroup {
                    VStack(spacing: 0) {
                        ForEach(Array(page.schedule.enumerated()), id: \.element.id) { index, item in
                            SettingsSwitchRow(item, toggle: { on in controller.toggle(item, to: on) }) {
                                switch item.control {
                                case .none:
                                    EmptyView()
                                case .dndTimes(let from, let to):
                                    dndTimes(from: from, to: to)
                                case .digestFrequency(let frequency):
                                    digestPicker(frequency)
                                }
                            }
                            if index < page.schedule.count - 1 { SettingsRowDivider() }
                        }
                        if let error = controller.settingsError { SettingsFieldError(text: error).padding(.bottom, 8) }
                    }
                }
            }
            .padding(20)
            .frame(maxWidth: .infinity, alignment: .topLeading)
        }
    }

    /// §12.1：系统通知被拒绝时顶部显示「系统通知已关闭」和「打开系统设置」。
    private var systemOffBanner: some View {
        HStack(spacing: 10) {
            Image(systemName: "bell.slash").font(.system(size: 14)).foregroundStyle(palette.warnText).accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: SettingsNotificationsPage.systemOffTitle).font(.system(size: PopoverMetrics.textMD)).foregroundStyle(palette.fg)
                SettingsCaption(text: "应用内的提示条照常显示，系统通知需要你在系统设置里允许。")
            }
            Spacer()
            SettingsButton(SettingsNotificationsPage.systemOffButton) { controller.hooks.openNotificationSettings() }
        }
        .padding(12)
        .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusMD).fill(palette.warnDot.opacity(0.12)))
        .overlay(RoundedRectangle(cornerRadius: PopoverMetrics.radiusMD).strokeBorder(palette.warnDot.opacity(0.5), lineWidth: 0.5))
    }

    private var requestFailedBanner: some View {
        HStack(spacing: 10) {
            Image(systemName: "exclamationmark.triangle").foregroundStyle(palette.warnText).accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: SettingsNotificationsPage.requestFailedTitle).font(.system(size: PopoverMetrics.textMD)).foregroundStyle(palette.fg)
                SettingsCaption(text: SettingsNotificationsPage.requestFailedSubtitle)
            }
            Spacer()
        }
        .padding(12)
        .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusMD).fill(palette.warnDot.opacity(0.12)))
    }

    private func dndTimes(from: String, to: String) -> some View {
        HStack(spacing: 6) {
            DatePicker("", selection: Binding(get: { SettingsClock.date(from: from, calendar: controller.calendar) },
                                              set: { controller.setDNDFrom($0) }), displayedComponents: .hourAndMinute)
                .labelsHidden()
                .accessibilityLabel(Text(verbatim: SettingsAccessibility.dndStart))
            Text(verbatim: "至").font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted)
            DatePicker("", selection: Binding(get: { SettingsClock.date(from: to, calendar: controller.calendar) },
                                              set: { controller.setDNDTo($0) }), displayedComponents: .hourAndMinute)
                .labelsHidden()
                .accessibilityLabel(Text(verbatim: SettingsAccessibility.dndEnd))
        }
        .fixedSize()
    }

    private func digestPicker(_ frequency: String) -> some View {
        Picker("", selection: Binding(get: { SettingsDigestFrequency(rawValue: frequency) ?? .daily18 },
                                      set: { controller.setDigestFrequency($0) })) {
            ForEach(SettingsDigestFrequency.allCases) { option in Text(verbatim: option.title).tag(option) }
        }
        .labelsHidden()
        .frame(width: 120)
        .accessibilityLabel(Text(verbatim: SettingsAccessibility.digestFrequency))
    }
}

struct SettingsPrivacyPageView: View {
    @Bindable var controller: SettingsController

    var body: some View {
        let page = controller.privacyPage
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                SettingsGroup {
                    VStack(spacing: 0) {
                        SettingsSwitchRow(page.storeSummary) { on in controller.toggle(page.storeSummary, to: on) }
                        SettingsRowDivider()
                        SettingsRow(SettingsPrivacyPage.retentionTitle, subtitle: SettingsPrivacyPage.retentionSubtitle) {
                            Picker("", selection: Binding(get: { SettingsRetention(rawValue: page.retention) ?? .thirtyDays },
                                                          set: { controller.setRetention($0) })) {
                                ForEach(SettingsRetention.allCases) { option in Text(verbatim: option.title).tag(option) }
                            }
                            .labelsHidden()
                            .frame(width: 120)
                            .accessibilityLabel(Text(verbatim: SettingsAccessibility.retention))
                        }
                        if let error = controller.settingsError { SettingsFieldError(text: error).padding(.bottom, 8) }
                    }
                }
                SettingsSectionHeader(title: SettingsPrivacyPage.exportTitle)
                SettingsGroup {
                    VStack(spacing: 0) {
                        SettingsRow("导出数据", subtitle: "保存为 JSON，不含成果文件、token、密钥和配对码") {
                            SettingsButton(SettingsPrivacyPage.exportButton, busy: controller.exporting) { controller.askExport() }
                        }
                        SettingsRowDivider()
                        SettingsRow("清除全部数据", subtitle: "删除全部事项、已闭环记录、成果文件和数据备份") {
                            SettingsButton(SettingsPrivacyPage.clearButton, kind: .danger) { controller.askClear() }
                        }
                    }
                }
            }
            .padding(20)
            .frame(maxWidth: .infinity, alignment: .topLeading)
        }
    }
}
