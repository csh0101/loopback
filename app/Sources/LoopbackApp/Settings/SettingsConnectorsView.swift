import SwiftUI

// 「连接器」分区（SPEC §11.9）：画廊、飞书卡片、命令行来源详情、智能体详情。

struct SettingsConnectorsPage: View {
    @Bindable var controller: SettingsController
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                switch controller.connectorDetail {
                case nil: gallery
                case .feishu: SettingsFeishuCardView(controller: controller)
                case .folo: SettingsFoloCardView(controller: controller)
                case .cli: cliDetail
                case .agent: agentDetail
                }
            }
            .padding(20)
            .frame(maxWidth: .infinity, alignment: .topLeading)
        }
    }

    // MARK: - Gallery

    private var gallery: some View {
        let items = controller.gallery
        return VStack(alignment: .leading, spacing: 14) {
            HStack(alignment: .firstTextBaseline) {
                Text(verbatim: "连接应用").font(.system(size: PopoverMetrics.textLG, weight: .semibold)).foregroundStyle(palette.fg)
                    .accessibilityAddTraits(.isHeader)
                Spacer()
                Text(verbatim: items.summary).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted)
            }
            HStack(spacing: 10) {
                TextField("搜索连接器", text: $controller.connectorQuery)
                    .textFieldStyle(.roundedBorder)
                    .accessibilityLabel(Text(verbatim: SettingsAccessibility.connectorSearch))
                categoryButtons
            }
            if items.isEmpty {
                VStack(alignment: .leading, spacing: 4) {
                    Text(verbatim: SettingsConnectorGallery.emptyTitle).font(.system(size: PopoverMetrics.textMD)).foregroundStyle(palette.fg2)
                    Text(verbatim: SettingsConnectorGallery.emptyHint).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted)
                }
                .padding(.vertical, 24)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(RoundedRectangle(cornerRadius: PopoverMetrics.radiusMD).fill(palette.groupBg))
            } else {
                section("已连接", count: items.connected.count) {
                    ForEach(items.connected) { item in SettingsConnectorItemView(item: item) { controller.open(item.id) } }
                }
                section("可添加", count: items.available.count) {
                    ForEach(items.available) { item in SettingsConnectorItemView(item: item) { controller.open(item.id) } }
                }
                section("即将支持", count: items.comingSoon.count) {
                    ForEach(items.comingSoon) { item in SettingsConnectorItemView(item: item) { controller.open(item.id) } }
                }
            }
        }
    }

    private var categoryButtons: some View {
        HStack(spacing: 4) {
            ForEach(SettingsConnectorCategory.allCases) { category in
                Button(category.title) { controller.connectorCategory = category }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                    .tint(controller.connectorCategory == category ? Color(hex: 0x0071E3) : nil)
                    .accessibilityAddTraits(controller.connectorCategory == category ? [.isSelected] : [])
            }
        }
        .accessibilityElement(children: .contain)
        .accessibilityLabel(Text(verbatim: SettingsAccessibility.categories))
    }

    private func section<Items: View>(_ title: String, count: Int, @ViewBuilder items: @escaping () -> Items) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            if count > 0 {
                SettingsSectionHeader(title: title, count: count)
                SettingsGroup {
                    VStack(spacing: 0) {
                        items()
                    }
                }
            }
        }
    }
}

/// 画廊里的一项：点信息区打开卡片（VoiceOver 读「管理 <名>」），右侧按状态给「管理」「重新授权」「处理」「连接」。
struct SettingsConnectorItemView: View {
    let item: SettingsConnectorItem
    let open: () -> Void
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        HStack(spacing: 10) {
            Button(action: open) {
                HStack(spacing: 10) {
                    SettingsConnectorItemIcon(item: item)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(verbatim: item.name).font(.system(size: PopoverMetrics.textMD)).foregroundStyle(palette.fg)
                        Text(verbatim: item.line).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(statusColor)
                            .lineLimit(2)
                    }
                    Spacer(minLength: 0)
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(item.action == .unavailable)
            .accessibilityLabel(Text(verbatim: item.accessibilityLabel))
            switch item.action {
            case .manage:
                SettingsButton("管理", action: open)
            case .reauthorize, .handle:
                SettingsButton(item.action.title, kind: .warning, symbol: "exclamationmark.triangle") { open() }
            case .connect:
                SettingsButton("连接", kind: .primary, action: open)
            case .unavailable:
                SettingsCaption(text: item.action.title)
            }
        }
        .padding(.vertical, 6)
        .overlay(alignment: .bottom) { Divider().overlay(palette.sep) }
        .opacity(item.action == .unavailable ? 0.55 : 1)
    }

    private var statusColor: Color {
        switch item.status?.tone {
        case .success: palette.successText
        case .warning: palette.warnText
        case .neutral, .none: palette.muted
        }
    }
}

// MARK: - Feishu card

struct SettingsFeishuCardView: View {
    @Bindable var controller: SettingsController
    @Environment(\.popoverPalette) private var palette
    @FocusState private var secretFocused: Bool

    var body: some View {
        let card = controller.feishuCard
        VStack(alignment: .leading, spacing: 14) {
            back
            SettingsGroup {
                HStack(spacing: 10) {
                    SettingsFeishuIcon()
                    Text(verbatim: "飞书").font(.system(size: PopoverMetrics.textLG, weight: .semibold)).foregroundStyle(palette.fg)
                    Spacer()
                    SettingsStatusBadge(status: card.status, symbol: card.testing == true ? "arrow.triangle.2.circlepath" : card.paused ? "pause.fill" : nil)
                }
                .padding(.vertical, 8)
                info("机器人名", card.botName ?? "—")
                info("所属企业", card.tenantName ?? "—")
                if card.unconfigured {
                    info("绑定账号", SettingsFeishuCard.unboundText)
                    SettingsCaption(text: SettingsFeishuCard.unconfiguredText)
                } else {
                    ownerRow(card)
                }
                info("监听范围", card.scopeSummary)
                info("最近事件", card.lastEvent)
            }
            credentials(card)
            listenSettings(card)
            SettingsGroup {
                VStack(alignment: .leading, spacing: 4) {
                    ForEach(Array(card.helpLines.enumerated()), id: \.offset) { _, line in SettingsCaption(text: line) }
                }
                .padding(.vertical, 8)
            }
            if !card.unconfigured { footer(card) }
        }
    }

    private var back: some View {
        Button { controller.backToGallery() } label: {
            HStack(spacing: 4) {
                Image(systemName: "chevron.left").font(.system(size: 11, weight: .semibold))
                Text(verbatim: "连接应用").font(.system(size: PopoverMetrics.textMD))
            }
            .foregroundStyle(palette.accentText)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(Text(verbatim: "返回连接应用"))
    }

    private func info(_ label: String, _ value: String) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Text(verbatim: label).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted).frame(width: 64, alignment: .leading)
            Text(verbatim: value).font(.system(size: PopoverMetrics.textMD)).foregroundStyle(palette.fg).fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .padding(.vertical, 4)
        .accessibilityElement(children: .combine)
    }

    /// 绑定的飞书账号；没绑定时显示「还没绑定你的飞书账号」；已绑定给「解除绑定」；两边都能「显示配对码」（换绑走 §9.4.2 第 4 步的确认）；
    /// 有待确认的换绑请求时先问用户。配对码只在服务端仍标记 `pairing_active` 时显示（§9.4.2：10 分钟有效、只能用一次）。
    @ViewBuilder
    private func ownerRow(_ card: SettingsFeishuCard) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Text(verbatim: "绑定账号").font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted).frame(width: 64, alignment: .leading)
            VStack(alignment: .leading, spacing: 6) {
                Text(verbatim: card.ownerLabel ?? SettingsFeishuCard.unboundText)
                    .font(.system(size: PopoverMetrics.textMD)).foregroundStyle(card.ownerLabel == nil ? palette.warnText : palette.fg)
                HStack(spacing: 8) {
                    if controller.pairing == nil {
                        // 每次调用都生成新码并作废旧码（§6.5.4），所以已有码生效时也能重新显示。
                        SettingsButton("显示配对码", busy: controller.isBusy("feishu.pairing")) { controller.showPairingCode() }
                        if card.pairingActive { SettingsCaption(text: "已有配对码生效中（10 分钟内有效）") }
                    }
                    if card.ownerLabel != nil {
                        SettingsButton("解除绑定", busy: controller.isBusy("feishu.unbind")) { controller.unbindFeishu() }
                    }
                }
                if let pairing = controller.pairing, card.pairingActive {
                    Text(verbatim: "配对码 \(pairing.code)").font(.system(size: PopoverMetrics.textMD, weight: .semibold, design: .monospaced))
                        .foregroundStyle(palette.fg).textSelection(.enabled)
                    SettingsCaption(text: SettingsPairingCode.hint)
                }
                if let pending = card.pendingOwner {
                    Text(verbatim: pending.question).font(.system(size: PopoverMetrics.textMD)).foregroundStyle(palette.warnText)
                    HStack(spacing: 8) {
                        SettingsButton("拒绝", busy: controller.isBusy(SettingsController.pendingOwnerKey)) { controller.decidePendingOwner(accept: false) }
                        SettingsButton("确认", kind: .primary, busy: controller.isBusy(SettingsController.pendingOwnerKey)) { controller.decidePendingOwner(accept: true) }
                            .disabled(controller.isBusy(SettingsController.pendingOwnerKey))
                    }
                }
            }
            Spacer(minLength: 0)
        }
        .padding(.vertical, 4)
    }

    /// 「凭据」：App ID 输入框；App Secret 掩码输入框，只写不读，留空表示不修改。
    private func credentials(_ card: SettingsFeishuCard) -> some View {
        SettingsGroup {
            VStack(alignment: .leading, spacing: 10) {
                Text(verbatim: "凭据").font(.system(size: PopoverMetrics.textMD, weight: .semibold)).foregroundStyle(palette.fg)
                    .accessibilityAddTraits(.isHeader)
                HStack(spacing: 8) {
                    Text(verbatim: "App ID").font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted).frame(width: 64, alignment: .leading)
                    TextField("", text: $controller.feishuAppIDDraft).textFieldStyle(.roundedBorder)
                        .accessibilityLabel(Text(verbatim: "App ID"))
                }
                HStack(spacing: 8) {
                    Text(verbatim: "App Secret").font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted).frame(width: 64, alignment: .leading)
                    SecureField(card.secretSet ? "已保存，留空表示不修改" : "", text: $controller.feishuSecretDraft)
                        .textFieldStyle(.roundedBorder)
                        .focused($secretFocused)
                        .accessibilityLabel(Text(verbatim: "App Secret"))
                        .onAppear { secretFocused = !card.secretSet }
                }
                if let error = controller.feishuCredentialsError { SettingsFieldError(text: error) }
                HStack {
                    SettingsCaption(text: card.secretSet ? "Secret 只由回环服务读取，这里从不显示。" : "首次连接需要填写 App Secret。")
                    Spacer()
                    SettingsButton("保存凭据", kind: .primary, busy: controller.isBusy("feishu.configure")) { controller.saveFeishuCredentials() }
                }
            }
            .padding(.vertical, 8)
        }
    }

    /// 「监听设置」（§9.5.1）。
    private func listenSettings(_ card: SettingsFeishuCard) -> some View {
        SettingsGroup {
            VStack(alignment: .leading, spacing: 10) {
                Text(verbatim: "监听设置").font(.system(size: PopoverMetrics.textMD, weight: .semibold)).foregroundStyle(palette.fg)
                    .accessibilityAddTraits(.isHeader)
                LazyVGrid(columns: Array(repeating: GridItem(.flexible(), alignment: .leading), count: 3), alignment: .leading, spacing: 6) {
                    ForEach(card.listen) { toggle in
                        Toggle(toggle.title, isOn: Binding(get: { toggle.isOn }, set: { controller.toggle(
                            SettingsSwitchItem(key: toggle.key, title: toggle.title, subtitle: nil, isOn: toggle.isOn), to: $0) }))
                            .toggleStyle(.checkbox)
                    }
                }
                HStack(spacing: 8) {
                    Text(verbatim: "关键词（用逗号分隔）").font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted)
                    TextField("", text: $controller.keywordsDraft)
                        .textFieldStyle(.roundedBorder)
                        .disabled(!card.keywordsEnabled)
                        .onSubmit { controller.submitKeywords() }
                        .accessibilityLabel(Text(verbatim: "关键词"))
                    SettingsButton("保存", busy: controller.isBusy("settings.patch")) { controller.submitKeywords() }
                        .disabled(!card.keywordsEnabled)
                }
                if let error = controller.keywordsError { SettingsFieldError(text: error) }
                HStack(spacing: 8) {
                    Text(verbatim: "收藏表情").font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted)
                    Picker("收藏表情", selection: Binding(get: { card.favoriteEmoji }, set: { controller.setFavoriteEmoji($0) })) {
                        ForEach(SettingsEmoji.options(including: card.favoriteEmoji)) { option in
                            Text(verbatim: option.title).tag(option.type)
                        }
                    }
                    .labelsHidden()
                    .frame(width: 160)
                    .accessibilityLabel(Text(verbatim: SettingsAccessibility.favoriteEmoji))
                }
                Divider().overlay(palette.sep)
                SettingsSwitchRow(SettingsSwitchItem(key: SettingsKey.feishuDMFromOthers, title: "允许其他人私聊机器人创建事项",
                                                     subtitle: "这些事项需要你指派后才会交给智能体", isOn: card.dmFromOthers)) { on in
                    controller.toggle(SettingsSwitchItem(key: SettingsKey.feishuDMFromOthers, title: "允许其他人私聊机器人创建事项",
                                                         subtitle: nil, isOn: card.dmFromOthers), to: on)
                }
                SettingsSwitchRow(SettingsSwitchItem(key: SettingsKey.feishuIncludeBotMessages, title: "也处理机器人发的消息", subtitle: nil,
                                                     isOn: card.includeBotMessages)) { on in
                    controller.toggle(SettingsSwitchItem(key: SettingsKey.feishuIncludeBotMessages, title: "也处理机器人发的消息",
                                                         subtitle: nil, isOn: card.includeBotMessages), to: on)
                }
                if let error = controller.settingsError { SettingsFieldError(text: error) }
            }
            .padding(.vertical, 8)
        }
    }

    /// 底部：结果文字，「重新授权」（需要时才出现）、「暂停同步」/「恢复同步」、「测试连接」（测试中禁用）。
    private func footer(_ card: SettingsFeishuCard) -> some View {
        let testing = controller.isBusy("feishu.test")
        return HStack(spacing: 10) {
            if let result = card.result {
                HStack(spacing: 4) {
                    Image(systemName: result.ok ? "checkmark.circle" : "exclamationmark.triangle").font(.system(size: 11))
                    Text(verbatim: result.text).font(.system(size: PopoverMetrics.textMD)).lineLimit(2)
                }
                .foregroundStyle(result.ok ? palette.successText : palette.dangerText)
            }
            Spacer()
            if card.needsReauth {
                SettingsButton("重新授权", kind: .primary, busy: controller.isBusy("feishu.configure")) { controller.saveFeishuCredentials() }
            }
            SettingsButton(card.paused ? "恢复同步" : "暂停同步", busy: controller.isBusy("feishu.pause")) { controller.toggleFeishuPaused() }
            SettingsButton(testing ? "测试中…" : "测试连接", busy: testing) { controller.testFeishu() }
                .disabled(testing)
        }
    }
}

// MARK: - CLI source detail

extension SettingsConnectorsPage {
    private var cliDetail: some View {
        Group {
            if let detail = controller.cliDetail {
                VStack(alignment: .leading, spacing: 14) {
                    backToGallery
                    SettingsGroup {
                        HStack(spacing: 10) {
                            SettingsLetterIcon(letter: String(detail.name.prefix(1)))
                            Text(verbatim: detail.name).font(.system(size: PopoverMetrics.textLG, weight: .semibold)).foregroundStyle(palette.fg)
                            Spacer()
                            SettingsStatusBadge(status: detail.status)
                        }
                        .padding(.vertical, 8)
                        infoRow("类型", "命令行来源")
                        infoRow("最近投递", detail.lastDelivery)
                    }
                    HStack {
                        Spacer()
                        SettingsButton(detail.paused ? "恢复同步" : "暂停同步", busy: controller.isBusy(detail.sourceID)) {
                            controller.toggleCLIPaused(detail)
                        }
                        SettingsButton("移除记录", kind: .danger) { controller.askRemoveCLISource(detail) }
                    }
                }
            }
        }
    }

    private var backToGallery: some View {
        Button { controller.backToGallery() } label: {
            HStack(spacing: 4) {
                Image(systemName: "chevron.left").font(.system(size: 11, weight: .semibold))
                Text(verbatim: "连接应用").font(.system(size: PopoverMetrics.textMD))
            }
            .foregroundStyle(palette.accentText)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(Text(verbatim: "返回连接应用"))
    }

    private func infoRow(_ label: String, _ value: String) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Text(verbatim: label).font(.system(size: PopoverMetrics.textSM)).foregroundStyle(palette.muted).frame(width: 64, alignment: .leading)
            Text(verbatim: value).font(.system(size: PopoverMetrics.textMD)).foregroundStyle(palette.fg)
            Spacer(minLength: 0)
        }
        .padding(.vertical, 4)
        .accessibilityElement(children: .combine)
    }
}

// MARK: - Agent detail (connectors)

extension SettingsConnectorsPage {
    private var agentDetail: some View {
        Group {
            if let detail = controller.agentDetail {
                VStack(alignment: .leading, spacing: 14) {
                    backToGallery
                    SettingsGroup {
                        HStack(spacing: 10) {
                            SettingsAgentBrandIcon(clientName: detail.clientName,
                                                   fallbackLetter: controller.snapshot.clients[detail.clientID]?.letter ?? String(detail.name.prefix(1)),
                                                   dimmed: !detail.online)
                            Text(verbatim: detail.name).font(.system(size: PopoverMetrics.textLG, weight: .semibold)).foregroundStyle(palette.fg)
                            Spacer()
                            SettingsStatusBadge(status: detail.online ? .connected : .disconnected)
                        }
                        .padding(.vertical, 8)
                        infoRow("状态", detail.statusText)
                        infoRow("最近活动", detail.lastActivity)
                        infoRow("自登记任务", "进行中或待验收的自登记任务 \(detail.trackedOpenCount) 件")
                    }
                    if detail.clientID == controller.selectedAgentID, let code = controller.reissueCode {
                        SettingsReissueCodeView(code: code, copy: controller.copyReissueCommand)
                    }
                    HStack {
                        Spacer()
                        SettingsButton("重新发放凭据", busy: controller.isBusy(detail.clientID)) {
                            controller.selectedAgentID = detail.clientID
                            controller.reissueCredentials()
                        }
                        SettingsButton("移除记录", kind: .danger) { controller.askRemoveAgent(detail.clientID) }
                    }
                }
            }
        }
    }
}

/// 「重新发放凭据」的结果：6 位码和命令示例（§10）。
struct SettingsReissueCodeView: View {
    let code: SettingsReissueCode
    let copy: () -> Void
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        SettingsGroup {
            VStack(alignment: .leading, spacing: 6) {
                Text(verbatim: "重新发放的凭据码").font(.system(size: PopoverMetrics.textMD, weight: .semibold)).foregroundStyle(palette.fg)
                Text(verbatim: code.code).font(.system(size: PopoverMetrics.textLG, weight: .semibold, design: .monospaced)).foregroundStyle(palette.fg)
                    .textSelection(.enabled)
                SettingsCaption(text: SettingsReissueCode.hint)
                Text(verbatim: code.command).font(.system(size: PopoverMetrics.textSM, design: .monospaced)).foregroundStyle(palette.fg2)
                    .textSelection(.enabled)
                HStack {
                    Spacer()
                    SettingsButton("复制命令", symbol: "doc.on.doc", action: copy)
                }
            }
            .padding(.vertical, 8)
        }
    }
}
