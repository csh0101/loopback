import AppKit
import Foundation
import LoopbackClient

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
        id.range(of: #"^[A-Za-z0-9._:-]{1,128}$"#, options: .regularExpression) != nil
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

    /// O-4 is still open: the Cindy link format is decided by Cindy. Until then this placeholder scheme
    /// is used (amendment request P18-3).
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
    func openWithDefaultApp(_ file: URL)
    func revealInFinder(_ file: URL)
}

@MainActor
final class LiveArtifactSystem: ArtifactSystem {
    func openWithDefaultApp(_ file: URL) {
        // §17.5: only for `preview` files (UTI whitelist, no exec bit); never for executables.
        guard !FileManager.default.isExecutableFile(atPath: file.path) else {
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
    static func skipResumeConfirm(_ template: ResumeTemplate) -> String {
        "loopback.popover.resume.skipConfirm.\(template.rawValue)"
    }
}
