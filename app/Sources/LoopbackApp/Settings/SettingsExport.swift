import Foundation
import LoopbackClient

// 导出（SPEC §13.4）：App 用 `data.export` 分片取 JSON 文本，自己写入用户选择的文件。

enum SettingsExportError: Error, Equatable {
    /// 分片拼起来不是一份合法的导出文档。
    case invalidDocument
    /// 分片超过上限仍没结束（服务端或网络异常），避免无限循环。
    case tooManyPages
}

enum SettingsExportAssembler {
    static let maxPages = 10_000

    /// 从第一片（cursor 为 nil）开始，按 `next` 继续取，直到 `next` 为 nil；拼接结果必须是一份导出文档。
    static func assemble(page: @Sendable (String?) async throws -> DataExportResult) async throws -> String {
        var text = ""
        var cursor: String?
        var count = 0
        while true {
            let result = try await page(cursor)
            text += result.chunk
            count += 1
            guard let next = result.next else { break }
            guard count < maxPages else { throw SettingsExportError.tooManyPages }
            cursor = next
        }
        guard isValidDocument(text) else { throw SettingsExportError.invalidDocument }
        return text
    }

    /// `{"format":"loopback-export","version":2|3,…}`（§13.4 / AM-041）：只看顶层是对象、`format` 与 `version` 正确，不解析全文结构。
    /// 完整的 JSON 解析本身就证明了分片按顺序拼全了。
    static let expectedFormat = "loopback-export"
    static let expectedVersions: Set<Int> = [2, 3]

    static func isValidDocument(_ text: String) -> Bool {
        guard let data = text.data(using: .utf8),
              let object = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else { return false }
        guard object["format"] as? String == expectedFormat else { return false }
        guard let raw = object["version"], !(raw is String), let version = raw as? NSNumber else { return false }
        return version.doubleValue == Double(version.intValue) && expectedVersions.contains(version.intValue)
    }
}

/// 写文件：UTF-8，原子写入，由 App 而不是服务写用户选择的路径。
enum SettingsExportFile {
    static func write(_ text: String, to url: URL) throws {
        try text.write(to: url, atomically: true, encoding: .utf8)
    }
}
