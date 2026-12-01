import AppKit
import Foundation
import Testing
@testable import LoopbackApp

private let packageRoot = URL(fileURLWithPath: #filePath)  // app/Tests/LoopbackAppTests/Accessibility/AccessibilityAuditTests.swift
    .deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
    .deletingLastPathComponent()

private func readSources() throws -> String {
    let sources = packageRoot.appendingPathComponent("app/Sources/LoopbackApp")
    let files = FileManager.default.enumerator(at: sources, includingPropertiesForKeys: nil)?.allObjects as? [URL] ?? []
    return try files.filter { $0.pathExtension == "swift" }.map { try String(contentsOf: $0, encoding: .utf8) }.joined(separator: "\n")
}

@Suite("Accessibility CR-4 核对")
@MainActor
struct AccessibilityAuditTests {
    @Test("原型 index.html 的每个 aria-label 都在附录 D 对照表里")
    func prototypeCoverage() throws {
        let html = try String(contentsOf: packageRoot.appendingPathComponent("index.html"), encoding: .utf8)
        let labels = AccessibilityAudit.prototypeLabels(in: html)
        #expect(labels.count >= 25)
        #expect(labels.contains("${state.pinned ? '取消固定' : '固定窗口'}"))
        #expect(labels.contains("管理 ${esc(c.name)}"))
        #expect(labels.contains("返回回环"))
        let findings = AccessibilityAudit.run(owners: [], sources: "", prototypeLabels: labels)
        #expect(findings.isEmpty, "未登记的原型标签：\(findings.map(\.detail))")
        #expect(Set(AccessibilityLabelCatalog.all.map(\.id)).count == AccessibilityLabelCatalog.all.count)
    }

    @Test("P17、P18、P20 的 VoiceOver 标签在源码里都在；与附录 D 不一致的地方都登记了原因")
    func sourceAudit() throws {
        let sources = try readSources()
        #expect(sources.contains("enum AccessibilityAudit"))
        let findings = AccessibilityAudit.run(owners: [.shell, .popover, .notifications], sources: sources)
        #expect(findings.isEmpty, "\(findings.map(\.detail))")
        let all = AccessibilityAudit.run(owners: [.shell, .popover, .notifications, .settings], sources: sources)
        #expect(all.allSatisfy { $0.requirementID.hasPrefix("settings.") || $0.requirementID.hasPrefix("notify.") || $0.requirementID.hasPrefix("route.") })
    }

    @Test("核对逻辑：源码缺片段、未登记的文案差异、原型新标签都会被报出来")
    func auditDetects() {
        let requirements: [AccessibilityLabelRequirement] = [
            .init("a", .toolbar, .popover, prototype: "甲", spec: "甲", app: "甲", marker: " accessibilityLabel(\"甲\") "),
            .init("b", .toolbar, .popover, prototype: "乙", spec: "乙", app: "乙", marker: "missing-marker"),
            .init("c", .toolbar, .popover, prototype: "丙", spec: "<标题>进度", app: "<标题>进度"),
            .init("d", .toolbar, .popover, prototype: "丁", spec: "查看已闭环事项", app: "已闭环事项", discrepancy: "少了「查看」"),
            .init("e", .toolbar, .popover, prototype: "戊", spec: "固定窗口 / 取消固定", app: "取消固定 / 固定窗口"),
        ]
        let findings = AccessibilityAudit.run(requirements: requirements, owners: [.popover], sources: "x accessibilityLabel(\"甲\") y",
                                              prototypeLabels: ["甲", "乙", "新标签"])
        #expect(findings.map(\.severity) == [.missingLabel, .unlistedDiscrepancy, .unmappedPrototypeLabel])
        #expect(findings.map(\.requirementID) == ["b", "e", ""])
    }

    @Test("浮层的 VoiceOver 标签来自按钮文字（撤销/查看），出现时播报文案；焦点环与按钮特征由 P18 的 PopoverControl 提供")
    func overlayLabels() throws {
        #expect(NotificationToastOverlayView.buttonTitle(for: .undo(token: "t")) == "撤销")
        #expect(NotificationToastOverlayView.buttonTitle(for: .view("task_1")) == "查看")
        #expect(NotificationToastOverlayView.buttonTitle(for: .none) == nil)
        // 离屏走 SwiftUI 的无障碍树在 CLT 的 swift test 下拿不到节点（没有辅助功能客户端），
        // 真正的 VoiceOver 核对留到第 5 波 RI；这里只核对机制：按钮走 PopoverControl，标签与附录 D 一致。
        let sources = try readSources()
        #expect(sources.contains(#"PopoverControl(focusKey: .control("toast.\(title)"), focus: $focus, accessibilityLabel: title"#))
        #expect(AccessibilityLabelCatalog.requirement(id: "overlay.undo")?.app == "撤销")
        #expect(AccessibilityLabelCatalog.requirement(id: "overlay.view")?.app == "查看")
        // 偏好读取走 NSWorkspace，可以注入固定值供测试。
        #expect(AccessibilityPreferences.reducedMotion.reduceMotion())
        #expect(!AccessibilityPreferences.reducedMotion.increaseContrast())
        #expect(AccessibilityPreferences.increasedContrast.increaseContrast())
        #expect(AccessibilityPreferences.live.reduceMotion() == NSWorkspace.shared.accessibilityDisplayShouldReduceMotion)
    }
}
