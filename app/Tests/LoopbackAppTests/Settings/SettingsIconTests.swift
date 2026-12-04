import AppKit
import Testing
@testable import LoopbackApp

@Suite("Agent 品牌图标资源与尺寸")
@MainActor
struct SettingsIconTests {
    @Test("飞书官方 PNG 经 SwiftPM Bundle.module 加载")
    func feishuResourceLoads() throws {
        let url = try #require(BrandResources.feishuURL)
        #expect(url.lastPathComponent == "Feishu.png")
        #expect(url.path.contains("Brand"))
        let image = try #require(BrandResources.feishuImage)
        #expect(image.representations.contains { $0.pixelsWide == 700 && $0.pixelsHigh == 700 })
    }

    @Test("Cindy、Claude Code、Codex、Dsh 按规范化 client name 加载正式 PNG")
    func agentResourcesLoadByNormalizedClientName() throws {
        let expected: [(String, String, Int)] = [
            ("cindy", "Cindy.png", 1024),
            ("claude-code", "ClaudeCode.png", 338),
            ("codex", "Codex.png", 180),
            ("dsh", "Dsh.png", 1024),
        ]
        for (clientName, fileName, pixels) in expected {
            let image = try #require(BrandResources.agentImage(named: clientName), "缺少 \(fileName)")
            #expect(image.representations.contains { $0.pixelsWide == pixels && $0.pixelsHigh == pixels })
        }
        #expect(AgentBrandIconResource.named("Cindy") == nil)
        #expect(BrandResources.agentImage(named: "unknown-agent") == nil)
    }

    @Test("Cindy 官方高清头像保持 1024×1024 与 1542691 原字节")
    func cindyOfficialAvatarBytes() throws {
        let url = try #require(Bundle.module.url(forResource: "Cindy", withExtension: "png", subdirectory: "Brand"))
        let data = try Data(contentsOf: url)
        #expect(data.count == 1542691)
        let image = try #require(NSImage(data: data))
        #expect(image.representations.contains { $0.pixelsWide == 1024 && $0.pixelsHigh == 1024 })
    }

    @Test("28pt 默认尺寸与未知智能体回退字母的小字号")
    func metrics() {
        #expect(SettingsIconMetrics.size == 28)
        #expect(SettingsIconMetrics.cornerRadius(for: 28) == 8)
        #expect(SettingsIconMetrics.fontSize(letter: "C", size: 28) == 12)
        #expect(SettingsIconMetrics.fontSize(letter: "Cx", size: 28) == 10.5)
        #expect(SettingsIconMetrics.fontSize(letter: "飞", size: 16) == CGFloat(16) * 12 / 28)
    }
}
