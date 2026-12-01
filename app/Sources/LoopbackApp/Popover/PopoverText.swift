import Foundation
import LoopbackClient

/// Pure text helpers for the popover (SPEC §11.3, §11.4, §11.6, §4.2). No UI state.
enum PopoverText {
    // MARK: - Time (§11.3 A-04, §4.2 "界面显示本地时间")

    /// §11.3 relative time: 「刚刚」(< 1 min)、「N 分钟前」、「N 小时前」(< 24 h)、「昨天 HH:MM」、「M月D日」.
    static func relative(_ date: Date, now: Date, calendar: Calendar = .current) -> String {
        let seconds = now.timeIntervalSince(date)
        if seconds < 60 { return "刚刚" }
        if seconds < 3600 { return "\(Int(seconds / 60)) 分钟前" }
        if seconds < 86_400 { return "\(Int(seconds / 3600)) 小时前" }
        if let yesterday = calendar.date(byAdding: .day, value: -1, to: now),
           calendar.isDate(date, inSameDayAs: yesterday) {
            return "昨天 \(clock(date, calendar: calendar))"
        }
        let parts = calendar.dateComponents([.month, .day], from: date)
        return "\(parts.month ?? 0)月\(parts.day ?? 0)日"
    }

    static func relative(_ time: Time?, now: Date, calendar: Calendar = .current) -> String? {
        guard let date = time?.date else { return nil }
        return relative(date, now: now, calendar: calendar)
    }

    /// `HH:MM` in local time (§11.4 「创建」, timeline, §5.5 snooze menu).
    static func clock(_ date: Date, calendar: Calendar = .current) -> String {
        let parts = calendar.dateComponents([.hour, .minute], from: date)
        return String(format: "%02d:%02d", parts.hour ?? 0, parts.minute ?? 0)
    }

    static func clock(_ time: Time?, calendar: Calendar = .current) -> String {
        guard let date = time?.date else { return "--:--" }
        return clock(date, calendar: calendar)
    }

    /// §11.6 completion time, e.g. 「今天 09:40」「昨天 18:05」「11月28日 09:40」.
    static func dayAndClock(_ date: Date, now: Date, calendar: Calendar = .current) -> String {
        if calendar.isDate(date, inSameDayAs: now) { return "今天 \(clock(date, calendar: calendar))" }
        if let yesterday = calendar.date(byAdding: .day, value: -1, to: now),
           calendar.isDate(date, inSameDayAs: yesterday) {
            return "昨天 \(clock(date, calendar: calendar))"
        }
        let parts = calendar.dateComponents([.month, .day], from: date)
        return "\(parts.month ?? 0)月\(parts.day ?? 0)日 \(clock(date, calendar: calendar))"
    }

    // MARK: - Titles and labels

    /// §11.6 / §11.8 short title: drops suffixes such as 「，等待验收」 (prototype `shortT`).
    static func shortTitle(_ title: String) -> String {
        var result = title
        if let range = result.range(of: "，等待") { result = String(result[..<range.lowerBound]) }
        if let range = result.range(of: "需要你") { result = String(result[..<range.lowerBound]) }
        let trimmed = result.trimmingCharacters(in: .whitespaces)
        return trimmed.isEmpty ? title : trimmed
    }

    /// §11.3 「渠道」: the first segment of `origin.channel_label`, e.g. 「飞书」.
    static func channel(_ origin: Origin) -> String {
        let label = origin.channelLabel
        guard let range = label.range(of: " · ") else { return label }
        return String(label[..<range.lowerBound])
    }

    /// §11.4 file size next to an artifact name.
    static func fileSize(_ bytes: Int) -> String {
        if bytes < 1024 { return "\(bytes) B" }
        let kb = Double(bytes) / 1024
        if kb < 1024 { return String(format: "%.1f KB", kb) }
        return String(format: "%.1f MB", kb / 1024)
    }

    // MARK: - Untrusted text and length limits (§17.6, §4.2)

    /// Counts Unicode code points, the unit of every length limit in SPEC §4.2.
    static func length(_ text: String) -> Int { text.unicodeScalars.count }

    /// Truncates to at most `limit` code points (input fields enforce §6.5.4 maxima).
    static func clamp(_ text: String, to limit: Int) -> String {
        guard length(text) > limit else { return text }
        var scalars = String.UnicodeScalarView()
        scalars.append(contentsOf: text.unicodeScalars.prefix(limit))
        return String(scalars)
    }

    static func isBlank(_ text: String) -> Bool {
        text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    /// §17.6: only `origin.url` may be opened, and only with a §4.2 whitelisted scheme.
    static func originURL(_ origin: Origin) -> URL? {
        guard let raw = origin.url, let url = URL(string: raw), let scheme = url.scheme?.lowercased() else { return nil }
        return ["https", "http", "lark", "feishu"].contains(scheme) ? url : nil
    }
}
