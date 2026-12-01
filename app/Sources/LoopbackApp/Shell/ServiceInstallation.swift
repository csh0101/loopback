import Foundation

/// `<data_dir>/bin/` 下的二进制现状（§3.6 安装与升级的判定输入）。
struct ServiceInstallState: Equatable, Sendable {
    var hasDaemon: Bool
    var hasCLI: Bool
    var daemonVersion: String?
    var cliVersion: String?

    init(hasDaemon: Bool, hasCLI: Bool, daemonVersion: String? = nil, cliVersion: String? = nil) {
        self.hasDaemon = hasDaemon
        self.hasCLI = hasCLI
        self.daemonVersion = daemonVersion
        self.cliVersion = cliVersion
    }
}

/// 为什么需要安装（§3.6）。
enum ServiceInstallReason: Equatable, Sendable {
    /// `<data_dir>/bin/` 下没有二进制。
    case missingBinaries
    /// 版本与 App 内置的不一致。
    case versionMismatch(installed: String?)
}

/// 安装决策（§3.6）。
enum ServiceInstallDecision: Equatable, Sendable {
    case install(ServiceInstallReason)
    case upToDate
}

/// SPEC §3.6 的安装规则：判断、plist 内容、路径、被禁用检测。全部是纯函数，便于测试。
enum ServiceInstallation {
    /// LaunchAgent 的标签（§3.6）。
    static let label = "dev.loopback.loopbackd"

    /// §3.6：`~/Library/LaunchAgents/dev.loopback.loopbackd.plist`。
    static func launchAgentPath(homeDirectory: String) -> String {
        homeDirectory + "/Library/LaunchAgents/" + label + ".plist"
    }

    /// §3.6 第 5 步：`~/.local/bin/loopbackctl` 的符号链接。
    static func cliSymlinkPath(homeDirectory: String) -> String {
        homeDirectory + "/.local/bin/loopbackctl"
    }

    /// §3.6：`<data_dir>/bin/`。
    static func binaryDirectory(dataDir: String) -> String {
        dataDir + "/bin"
    }

    /// §3.6：`<data_dir>/logs/loopbackd.stderr.log`。
    static func stderrLogPath(dataDir: String) -> String {
        dataDir + "/logs/loopbackd.stderr.log"
    }

    /// `<data_dir>/bin/loopbackd`。
    static func daemonPath(dataDir: String) -> String {
        binaryDirectory(dataDir: dataDir) + "/loopbackd"
    }

    /// `<data_dir>/bin/loopbackctl`。
    static func cliPath(dataDir: String) -> String {
        binaryDirectory(dataDir: dataDir) + "/loopbackctl"
    }

    /// §3.6：没有二进制，或版本与 App 内置的不一致时安装。
    static func decide(bundledVersion: String, state: ServiceInstallState) -> ServiceInstallDecision {
        guard state.hasDaemon, state.hasCLI else {
            return .install(.missingBinaries)
        }
        let daemon = state.daemonVersion?.trimmingCharacters(in: .whitespacesAndNewlines)
        let cli = state.cliVersion?.trimmingCharacters(in: .whitespacesAndNewlines)
        if daemon != bundledVersion {
            return .install(.versionMismatch(installed: daemon))
        }
        if cli != bundledVersion {
            return .install(.versionMismatch(installed: cli))
        }
        return .upToDate
    }

    /// §3.6 第 3 步的 LaunchAgent 内容。键与取值逐条对应 SPEC 里的表格。
    static func launchAgentPlist(programPath: String, stderrPath: String, environment: [String: String] = [:]) -> String {
        let entries = environment.keys.sorted().map { key in
            "<key>\(xmlEscape(key))</key><string>\(xmlEscape(environment[key] ?? ""))</string>"
        }.joined()
        let variables = entries.isEmpty ? "" : "<key>EnvironmentVariables</key><dict>\(entries)</dict>"
        return """
        <?xml version="1.0" encoding="UTF-8"?>
        <!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
        <plist version="1.0">
        <dict>
        \t<key>Label</key>
        \t<string>\(xmlEscape(label))</string>
        \t<key>ProgramArguments</key>
        \t<array>
        \t\t<string>\(xmlEscape(programPath))</string>
        \t</array>
        \t\(variables)
        \t<key>RunAtLoad</key>
        \t<true/>
        \t<key>KeepAlive</key>
        \t<dict>
        \t\t<key>SuccessfulExit</key>
        \t\t<false/>
        \t</dict>
        \t<key>ThrottleInterval</key>
        \t<integer>10</integer>
        \t<key>ProcessType</key>
        \t<string>Adaptive</string>
        \t<key>StandardErrorPath</key>
        \t<string>\(xmlEscape(stderrPath))</string>
        </dict>
        </plist>

        """
    }

    /// §3.6：`launchctl print-disabled gui/<uid>` 的输出里出现 `"<label>" => disabled` 即为被禁用。
    static func isDisabled(printDisabledOutput: String, label: String = label) -> Bool {
        let marker = "\"\(label)\""
        for rawLine in printDisabledOutput.split(separator: "\n") {
            let line = rawLine.trimmingCharacters(in: .whitespaces)
            guard let range = line.range(of: marker) else { continue }
            let rest = line[range.upperBound...]
            guard let arrow = rest.range(of: "=>") else { continue }
            let value = rest[arrow.upperBound...].trimmingCharacters(in: .whitespaces)
            if value == "disabled" { return true }
        }
        return false
    }

    /// `launchd` 的域：`gui/<uid>`（§3.6）。
    static func guiDomain(userID: uid_t) -> String {
        "gui/\(userID)"
    }

    /// 服务在登录项禁用时打开的系统设置面板（§3.6「打开登录项设置」）。
    static let loginItemsSettingsURL = "x-apple.systempreferences:com.apple.LoginItems-Settings.extension"

    private static func xmlEscape(_ text: String) -> String {
        var result = text
        result = result.replacingOccurrences(of: "&", with: "&amp;")
        result = result.replacingOccurrences(of: "<", with: "&lt;")
        result = result.replacingOccurrences(of: ">", with: "&gt;")
        result = result.replacingOccurrences(of: "\"", with: "&quot;")
        result = result.replacingOccurrences(of: "'", with: "&apos;")
        return result
    }
}
