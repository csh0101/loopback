import AppKit
import Testing
@testable import LoopbackApp

@Suite("B 图标资源与尺寸")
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

    @Test("28pt 默认尺寸与动态字母的小字号")
    func metrics() {
        #expect(SettingsIconMetrics.size == 28)
        #expect(SettingsIconMetrics.cornerRadius(for: 28) == 8)
        #expect(SettingsIconMetrics.fontSize(letter: "C", size: 28) == 12)
        #expect(SettingsIconMetrics.fontSize(letter: "Cx", size: 28) == 10.5)
        #expect(SettingsIconMetrics.fontSize(letter: "飞", size: 16) == CGFloat(16) * 12 / 28)
    }
}
