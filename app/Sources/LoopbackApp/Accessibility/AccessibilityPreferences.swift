import AppKit
import SwiftUI

/// §11.11 的系统偏好读取：减少动态效果、增强对比度。生产实现读 `NSWorkspace`；测试注入固定值。
struct AccessibilityPreferences: Sendable {
    var reduceMotion: @MainActor @Sendable () -> Bool
    var increaseContrast: @MainActor @Sendable () -> Bool

    @MainActor static var live: AccessibilityPreferences {
        AccessibilityPreferences(
            reduceMotion: { NSWorkspace.shared.accessibilityDisplayShouldReduceMotion },
            increaseContrast: { NSWorkspace.shared.accessibilityDisplayShouldIncreaseContrast }
        )
    }

    static let standard = AccessibilityPreferences(reduceMotion: { false }, increaseContrast: { false })
    static let reducedMotion = AccessibilityPreferences(reduceMotion: { true }, increaseContrast: { false })
    static let increasedContrast = AccessibilityPreferences(reduceMotion: { false }, increaseContrast: { true })
}

/// 向 VoiceOver 播报一条提示（提示条浮层出现时，对应原型的 `role="status" aria-live="polite"`）。
/// 生产实现发 `announcementRequested`；测试用替身记录文案。
enum AccessibilityAnnouncer {
    static func makeLive() -> @MainActor @Sendable (String) -> Void {
        { text in
            NSAccessibility.post(element: NSApp as Any, notification: .announcementRequested,
                                 userInfo: [.announcement: text, .priority: NSAccessibilityPriorityLevel.high.rawValue])
        }
    }
}
