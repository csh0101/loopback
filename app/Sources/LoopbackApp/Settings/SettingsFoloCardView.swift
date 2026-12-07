import LoopbackClient
import SwiftUI

/// AM-041 / SPEC §9.4: Folo connector card. Only mock/synthetic status and pause/resume are wired;
/// real credentials and the upstream test endpoint remain unverified and are visibly unavailable.
struct SettingsFoloCard: Equatable {
    let source: SourceView?
    let status: SettingsConnectorStatus
    let lastEvent: String

    init(source: SourceView?, now: Date, calendar: Calendar) {
        self.source = source
        self.status = source == nil ? .unconfigured : SettingsConnectorStatus.from(source?.sourceStatus, testing: false)
        self.lastEvent = SettingsConnectorBuilder.lastEvent(source?.lastEventAt, now: now, calendar: calendar)
    }

    var paused: Bool { source?.sourceStatus == .paused }
    var unconfigured: Bool { source == nil || source?.sourceStatus == .unconfigured }
}

struct SettingsFoloCardView: View {
    @Bindable var controller: SettingsController
    @Environment(\.popoverPalette) private var palette

    var body: some View {
        let card = controller.foloCard
        VStack(alignment: .leading, spacing: 14) {
            back
            SettingsGroup {
                HStack(spacing: 10) {
                    SettingsConnectorItemIcon(item: SettingsConnectorItem(
                        id: .folo, name: "Folo", letter: "F", clientName: nil, kind: .messageSource,
                        status: card.status, detail: "", action: .manage))
                    Text(verbatim: "Folo").font(.system(size: PopoverMetrics.textLG, weight: .semibold)).foregroundStyle(palette.fg)
                    Spacer()
                    SettingsStatusBadge(status: card.status, symbol: card.paused ? "pause.fill" : nil)
                }
                .padding(.vertical, 8)
                info("最近同步", card.lastEvent)
                if let message = card.source?.statusMessage, !message.isEmpty {
                    info("状态说明", message)
                }
                SettingsCaption(text: "收藏只会进入研究候选，只有你发起研究才会创建任务。")
            }
            SettingsGroup {
                VStack(alignment: .leading, spacing: 10) {
                    Text(verbatim: "同步").font(.system(size: PopoverMetrics.textMD, weight: .semibold)).foregroundStyle(palette.fg)
                        .accessibilityAddTraits(.isHeader)
                    HStack(spacing: 8) {
                        SettingsButton(card.paused ? "恢复同步" : "暂停同步", busy: controller.isBusy("folo.pause")) {
                            controller.toggleFoloPaused()
                        }
                        .disabled(card.unconfigured)
                        SettingsButton("测试连接") {}.disabled(true)
                        SettingsCaption(text: "真实 Folo 接口与凭据尚未核实，测试连接暂不可用。")
                    }
                }
                .padding(.vertical, 8)
            }
            SettingsGroup {
                VStack(alignment: .leading, spacing: 6) {
                    Text(verbatim: "凭据").font(.system(size: PopoverMetrics.textMD, weight: .semibold)).foregroundStyle(palette.fg)
                        .accessibilityAddTraits(.isHeader)
                    SettingsButton("配置凭据") {}.disabled(true)
                    SettingsCaption(text: "凭据入口将在真实 Folo 鉴权方式核实后开放；当前仅使用合成 mock 数据。")
                }
                .padding(.vertical, 8)
            }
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
}
