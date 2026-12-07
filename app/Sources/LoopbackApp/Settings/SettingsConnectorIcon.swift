import AppKit
import SwiftUI

/// 随 SwiftPM 资源包分发的品牌图形。使用普通 PNG 而不是 asset catalog，保持 CLT-only 构建可用。
enum BrandResources {
    static let feishuURL = Bundle.module.url(forResource: "Feishu", withExtension: "png", subdirectory: "Brand")
    @MainActor static let feishuImage: NSImage? = feishuURL.flatMap { NSImage(contentsOf: $0) }

    /// 只按协议里的规范化 `name` 取图，不读取 `display_name`。
    static func agentImage(named clientName: String) -> NSImage? {
        guard let resource = AgentBrandIconResource.named(clientName) else { return nil }
        let url = Bundle.module.url(forResource: resource.fileName, withExtension: "png", subdirectory: "Brand")
        return url.flatMap { NSImage(contentsOf: $0) }
    }
}

/// 已接入智能体的正式图标资源。来源、哈希与使用边界见 `Resources/Brand/AgentAssets.json` 和 docs/ASSETS.md。
enum AgentBrandIconResource: String, CaseIterable {
    case cindy
    case claudeCode = "claude-code"
    case codex
    case dsh

    var fileName: String {
        switch self {
        case .cindy: return "Cindy"
        case .claudeCode: return "ClaudeCode"
        case .codex: return "Codex"
        case .dsh: return "Dsh"
        }
    }

    static func named(_ clientName: String) -> AgentBrandIconResource? {
        self.init(rawValue: clientName)
    }
}

enum SettingsIconMetrics {
    static let size: CGFloat = 28
    static func cornerRadius(for size: CGFloat) -> CGFloat { size * 8 / 28 }
    static func fontSize(letter: String, size: CGFloat) -> CGFloat {
        size * (letter.count > 1 ? 10.5 / 28 : 12 / 28)
    }
}

/// 候选 B 的浅色卡片。标识与连接状态分离，卡片不改变现有布局尺寸。
private struct SettingsIconCard: View {
    var size: CGFloat = SettingsIconMetrics.size
    var dimmed = false

    var body: some View {
        RoundedRectangle(cornerRadius: SettingsIconMetrics.cornerRadius(for: size), style: .continuous)
            .fill(LinearGradient(
                colors: dimmed
                    ? [Color(hex: 0xD4D7DE), Color(hex: 0xB9BEC8)]
                    : [Color(hex: 0xFFFFFF), Color(hex: 0xE8EDF5)],
                startPoint: .topLeading, endPoint: .bottomTrailing
            ))
            .overlay {
                RoundedRectangle(cornerRadius: SettingsIconMetrics.cornerRadius(for: size), style: .continuous)
                    .strokeBorder(Color(hex: 0x17243B).opacity(dimmed ? 0.08 : 0.12), lineWidth: max(0.5, size / 56))
            }
            .shadow(color: .black.opacity(dimmed ? 0.04 : 0.12), radius: max(0.5, size / 56), y: max(0.5, size / 56))
    }
}

/// 动态智能体／来源字母。28pt 是生产尺寸；size 参数供真实图标矩阵检查缩放，不改变调用方默认布局。
struct SettingsLetterIcon: View {
    let letter: String
    var dimmed = false
    var size: CGFloat = SettingsIconMetrics.size

    var body: some View {
        Text(verbatim: letter)
            .font(.system(size: SettingsIconMetrics.fontSize(letter: letter, size: size), weight: .semibold))
            .foregroundStyle(Color(hex: dimmed ? 0x5E6470 : 0x17243B))
            .frame(width: size, height: size)
            .background(SettingsIconCard(size: size, dimmed: dimmed))
            .accessibilityHidden(true)
    }
}

/// 智能体品牌图标。仅规范化 client name 命中资源表时显示品牌图；未知智能体仍用动态字母。
struct SettingsAgentBrandIcon: View {
    let clientName: String
    let fallbackLetter: String
    var dimmed = false
    var size: CGFloat = SettingsIconMetrics.size

    var body: some View {
        if let image = BrandResources.agentImage(named: clientName) {
            Image(nsImage: image)
                .resizable()
                .scaledToFit()
                .padding(size * 0.11)
                .grayscale(dimmed ? 1 : 0)
                .opacity(dimmed ? 0.62 : 1)
                .frame(width: size, height: size)
                .background(SettingsIconCard(size: size, dimmed: dimmed))
                .accessibilityHidden(true)
        } else {
            SettingsLetterIcon(letter: fallbackLetter, dimmed: dimmed, size: size)
        }
    }
}

/// 飞书官方品牌图形，源文件与使用边界见 docs/ASSETS.md。加载失败时仍显示可访问名称旁边的字母卡。
struct SettingsFeishuIcon: View {
    var dimmed = false
    var size: CGFloat = SettingsIconMetrics.size

    var body: some View {
        if let image = BrandResources.feishuImage {
            Image(nsImage: image)
                .resizable()
                .scaledToFit()
                .padding(size * 0.11)
                .grayscale(dimmed ? 1 : 0)
                .opacity(dimmed ? 0.62 : 1)
                .frame(width: size, height: size)
                .background(SettingsIconCard(size: size, dimmed: dimmed))
                .accessibilityHidden(true)
        } else {
            SettingsLetterIcon(letter: "飞", dimmed: dimmed, size: size)
        }
    }
}

/// 画廊按连接器身份选择品牌图形；来源和未知智能体继续使用动态字母。
struct SettingsConnectorItemIcon: View {
    let item: SettingsConnectorItem

    var body: some View {
        if item.id == .feishu {
            SettingsFeishuIcon()
        } else if let clientName = item.clientName {
            SettingsAgentBrandIcon(clientName: clientName, fallbackLetter: item.letter, dimmed: item.dimmed)
        } else {
            SettingsLetterIcon(letter: item.letter, dimmed: item.dimmed)
        }
    }
}
