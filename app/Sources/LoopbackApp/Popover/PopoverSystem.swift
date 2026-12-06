import AppKit
import Foundation
import LoopbackClient
import UniformTypeIdentifiers

// MARK: - 「回到 X」 (SPEC §8.3, App side)

/// What the confirmation dialog shows and what will run (A-07). Built only from the three templates;
/// no text from the item is ever executed.
struct ResumeCommand: Equatable {
    enum Action: Equatable {
        /// `.command` file contents run by Terminal (claude-code, codex).
        case terminal(script: String)
        /// Cindy session link (O-4).
        case openURL(URL)
    }

    let template: ResumeTemplate
    /// The full command line (or link) shown in the dialog.
    let commandLine: String
    /// The working directory shown in the dialog (nil for Cindy).
    let directory: String?
    let action: Action
}

enum ResumeCommandBuilder {
    enum Failure: Error, Equatable { case invalidSessionID, invalidDirectory }

    /// §8.3 `session_id` pattern.
    static func isValidSessionID(_ id: String) -> Bool {
        (1...128).contains(id.utf8.count) && id.utf8.allSatisfy {
            (65...90).contains($0) || (97...122).contains($0) || (48...57).contains($0)
                || [45, 46, 58, 95].contains($0)
        }
    }

    /// §8.3 `cwd`: an existing absolute directory without control characters.
    static func isValidDirectory(_ path: String, exists: (String) -> Bool) -> Bool {
        guard path.hasPrefix("/"),
              !path.unicodeScalars.contains(where: { $0.properties.generalCategory == .control }) else { return false }
        return exists(path)
    }

    /// POSIX single-quote escaping: `'` becomes `'\''`.
    static func shellQuote(_ value: String) -> String {
        "'" + value.replacingOccurrences(of: "'", with: #"'\''"#) + "'"
    }

    /// The link format of Cindy Desktop’s “Copy session link” action.
    static func cindyURL(sessionID: String) -> URL? {
        URL(string: "cindy://session/\(sessionID)")
    }

    static func build(_ resume: Resume, directoryExists: (String) -> Bool) -> Result<ResumeCommand, Failure> {
        guard isValidSessionID(resume.sessionID) else { return .failure(.invalidSessionID) }
        switch resume.template {
        case .cindy:
            guard let url = cindyURL(sessionID: resume.sessionID) else { return .failure(.invalidSessionID) }
            return .success(ResumeCommand(template: .cindy, commandLine: url.absoluteString, directory: nil, action: .openURL(url)))
        case .claudeCode, .codex:
            guard !resume.sessionID.hasPrefix("-") else { return .failure(.invalidSessionID) }
            guard let cwd = resume.cwd, isValidDirectory(cwd, exists: directoryExists) else { return .failure(.invalidDirectory) }
            let tool = resume.template == .claudeCode
                ? "claude --resume \(shellQuote(resume.sessionID))"
                : "codex resume \(shellQuote(resume.sessionID))"
            let line = "cd -- \(shellQuote(cwd)) && exec \(tool)"
            return .success(ResumeCommand(template: resume.template, commandLine: line, directory: cwd,
                                          action: .terminal(script: "#!/bin/sh\n\(line)\n")))
        }
    }
}

/// System calls behind 「回到 X」, injectable so tests never open Terminal (§8.3).
@MainActor
protocol ResumeSystem: AnyObject {
    func directoryExists(_ path: String) -> Bool
    /// Writes a 0700 `.command` file in a temporary directory and returns it.
    func writeCommandFile(_ contents: String) throws -> URL
    /// `open -a Terminal <file>`.
    func openInTerminal(_ file: URL) throws
    /// Deletes the file after `seconds` (§8.3: 60 s).
    func scheduleRemoval(_ file: URL, after seconds: TimeInterval)
    func open(_ url: URL)
}

@MainActor
final class LiveResumeSystem: ResumeSystem {
    func directoryExists(_ path: String) -> Bool {
        var isDirectory: ObjCBool = false
        return FileManager.default.fileExists(atPath: path, isDirectory: &isDirectory) && isDirectory.boolValue
    }

    func writeCommandFile(_ contents: String) throws -> URL {
        let url = FileManager.default.temporaryDirectory
            .appendingPathComponent("loopback-resume-\(UUID().uuidString).command")
        let created = FileManager.default.createFile(
            atPath: url.path, contents: Data(contents.utf8), attributes: [.posixPermissions: 0o700])
        guard created else { throw CocoaError(.fileWriteUnknown) }
        return url
    }

    func openInTerminal(_ file: URL) throws {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/usr/bin/open")
        process.arguments = ["-a", "Terminal", file.path]
        try process.run()
    }

    func scheduleRemoval(_ file: URL, after seconds: TimeInterval) {
        Task { @MainActor in
            try? await Task.sleep(for: .seconds(seconds))
            try? FileManager.default.removeItem(at: file)
        }
    }

    func open(_ url: URL) { NSWorkspace.shared.open(url) }
}

// MARK: - Artifacts (SPEC §17.5, AM-011)

/// What the 「成果预览」 sheet offers for one file (A-08).
enum ArtifactAction: Equatable {
    case quickLook
    case openWithDefaultApp
    case revealInFinder

    var label: String {
        switch self {
        case .quickLook: "预览"
        case .openWithDefaultApp: "用默认应用打开"
        case .revealInFinder: "在访达中显示"
        }
    }
}

/// Where one file of a submission is for the 「成果预览」 sheet (§11.5, §17.5). The buttons a row
/// shows follow from this, so the entry never promises more than what can actually be opened.
enum ArtifactAccess: Equatable {
    /// `items.artifact_path` is in flight.
    case resolving
    /// The service gave an absolute path and the file is readable here.
    case ready(url: URL, openPolicy: OpenPolicy)
    /// The service has no path (NOT_FOUND: missing, unattached or unreadable), answered with an error,
    /// or the local file cannot be read. The text is shown next to the file name.
    case unavailable(String)
}

enum ArtifactPolicy {
    /// Extensions that are never previewed or opened, whatever the service says (§17.5, AM-011).
    static let revealOnlyExtensions: Set<String> = [
        "terminal", "command", "tool", "webloc", "inetloc", "fileloc", "workflow", "app", "pkg", "mpkg", "dmg",
        "mobileconfig", "jar", "zip", "html", "htm", "xhtml", "svg", "svgz", "sh", "bash", "zsh", "csh", "ksh",
        "py", "rb", "pl", "php", "js", "mjs", "applescript", "scpt", "scptd", "osascript",
    ]

    /// The stricter of the service's `open_policy` values and the local extension check.
    static func effectivePolicy(_ meta: ArtifactMeta, resolved: OpenPolicy? = nil) -> OpenPolicy {
        if meta.openPolicy == .revealOnly || resolved == .revealOnly { return .revealOnly }
        if let type = UTType(meta.uti), [.script, .svg, .html].contains(where: { type.conforms(to: $0) }) {
            return .revealOnly
        }
        let allowed: [UTType] = [.plainText, .json, .image, .pdf, .movie, .audio]
        guard meta.uti == "net.daringfireball.markdown" ||
                UTType(meta.uti).map({ type in allowed.contains(where: { type.conforms(to: $0) }) }) == true
        else { return .revealOnly }
        let ext = (meta.name as NSString).pathExtension.lowercased()
        return revealOnlyExtensions.contains(ext) ? .revealOnly : .preview
    }

    /// `preview`: Quick Look and the default app; `reveal_only`: only 「在访达中显示」. Missing files: nothing.
    static func actions(for meta: ArtifactMeta, resolved: OpenPolicy? = nil) -> [ArtifactAction] {
        if meta.missing { return [] }
        switch effectivePolicy(meta, resolved: resolved) {
        case .preview: return [.quickLook, .openWithDefaultApp]
        case .revealOnly: return [.revealInFinder]
        }
    }
}

/// NSWorkspace calls behind the artifact buttons, injectable for tests. Nothing here ever executes a file.
@MainActor
protocol ArtifactSystem: AnyObject {
    /// The local file exists, is a regular file and this user can read it (§17.5: never pretend a
    /// missing or unreadable file could be opened).
    func isReadable(_ file: URL) -> Bool
    func requiresReveal(_ file: URL) -> Bool
    func openWithDefaultApp(_ file: URL)
    func revealInFinder(_ file: URL)
}

extension ArtifactSystem {
    /// AM-041: ask for a destination, copy the artifact with 0600 permissions, and keep quarantine.
    func copyArtifact(_ source: URL, defaultName: String) throws -> URL? {
        guard let destination = savePanel(defaultName: defaultName) else { return nil }
        try ArtifactFileActions.copy(source, to: destination)
        return destination
    }

    /// AM-041: write the citations export as 0600 UTF-8 JSON; no service mutation is involved.
    func writeCitationsExport(_ data: Data, defaultName: String) throws -> URL? {
        guard let destination = savePanel(defaultName: defaultName) else { return nil }
        try ArtifactFileActions.write(data, to: destination)
        return destination
    }

    func readCitations(at url: URL) throws -> Data { try Data(contentsOf: url) }

    private func savePanel(defaultName: String) -> URL? {
        let panel = NSSavePanel()
        panel.nameFieldStringValue = defaultName
        panel.canCreateDirectories = true
        return panel.runModal() == .OK ? panel.url : nil
    }
}

/// 纯文件操作，供保存面板与测试共用；不触碰服务状态。
enum ArtifactFileActions {
    static func copy(_ source: URL, to destination: URL) throws {
        try FileManager.default.copyItem(at: source, to: destination)
        try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: destination.path)
    }

    static func write(_ data: Data, to destination: URL) throws {
        try data.write(to: destination, options: .atomic)
        try FileManager.default.setAttributes([.posixPermissions: 0o600], ofItemAtPath: destination.path)
    }
}

/// `loopback-citations-export` v1 的纯文档构造器：不读文件、不弹面板、不发 RPC。
enum ResearchCitationsExport {
    enum Failure: Error { case invalidCitations }

    struct Output: Equatable {
        let data: Data
        let defaultName: String
        let citationsPresent: Bool
    }

    static func make(itemID: ItemID, brief: ResearchBriefView, round: Int, citationsData: Data?, exportedAt: Time) throws -> Output {
        var citations: Any = []
        if let citationsData {
            let parsed = try JSONSerialization.jsonObject(with: citationsData)
            guard let list = parsed as? [Any] else { throw Failure.invalidCitations }
            citations = list
        }
        let sources: [[String: Any]] = brief.sources.map { source in
            var entry: [String: Any] = ["key": source.key, "title": source.title, "favorited_at": source.favoritedAt.rawValue]
            if let url = source.url { entry["url"] = url }
            if let author = source.authorLabel { entry["author_label"] = author }
            if let published = source.publishedAt { entry["published_at"] = published.rawValue }
            return entry
        }
        let document: [String: Any] = [
            "format": "loopback-citations-export", "version": 1, "item_id": itemID, "round": round,
            "exported_at": exportedAt.rawValue, "sources": sources, "citations": citations,
            "citations_file_present": citationsData != nil,
        ]
        let data = try JSONSerialization.data(withJSONObject: document, options: [.sortedKeys, .prettyPrinted])
        return Output(data: data, defaultName: "回环-引用-\(itemID)-r\(round).json", citationsPresent: citationsData != nil)
    }
}

@MainActor
final class LiveArtifactSystem: ArtifactSystem {
    func isReadable(_ file: URL) -> Bool {
        guard let attributes = try? FileManager.default.attributesOfItem(atPath: file.path),
              attributes[.type] as? FileAttributeType == .typeRegular else { return false }
        return FileManager.default.isReadableFile(atPath: file.path)
    }

    func requiresReveal(_ file: URL) -> Bool {
        guard !ArtifactPolicy.revealOnlyExtensions.contains(file.pathExtension.lowercased()),
              let attributes = try? FileManager.default.attributesOfItem(atPath: file.path),
              attributes[.type] as? FileAttributeType == .typeRegular,
              let mode = attributes[.posixPermissions] as? NSNumber else { return true }
        return mode.intValue & 0o111 != 0
    }

    func openWithDefaultApp(_ file: URL) {
        // §17.5: only for `preview` files (UTI whitelist, no exec bit); never for executables.
        guard !requiresReveal(file) else {
            NSWorkspace.shared.activateFileViewerSelecting([file])
            return
        }
        NSWorkspace.shared.open(file)
    }

    func revealInFinder(_ file: URL) { NSWorkspace.shared.activateFileViewerSelecting([file]) }
}

// MARK: - Local preferences

/// App-local preferences of the popover: the 「稍后处理」 fold state (§11.2) and 「以后不再询问」 per
/// resume template (§8.3).
@MainActor
protocol PopoverPreferenceStore: AnyObject {
    func bool(forKey key: String) -> Bool?
    func set(_ value: Bool, forKey key: String)
}

@MainActor
final class UserDefaultsPreferenceStore: PopoverPreferenceStore {
    private let defaults: UserDefaults
    init(defaults: UserDefaults = .standard) { self.defaults = defaults }

    func bool(forKey key: String) -> Bool? { defaults.object(forKey: key) as? Bool }
    func set(_ value: Bool, forKey key: String) { defaults.set(value, forKey: key) }
}

enum PopoverPreferenceKey {
    static let laterCollapsed = "loopback.popover.laterCollapsed"
    static let researchCandidatesCollapsed = "loopback.popover.researchCandidatesCollapsed"
    static func skipResumeConfirm(_ template: ResumeTemplate) -> String {
        "loopback.popover.resume.skipConfirm.\(template.rawValue)"
    }
}
