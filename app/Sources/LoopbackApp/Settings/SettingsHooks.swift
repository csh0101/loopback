import AppKit
import Foundation
import UniformTypeIdentifiers
import UserNotifications

// 设置窗口碰到的系统调用（剪贴板、保存面板、写文件、读 Skill 原文、系统通知设置），集中成可替换的闭包，
// 测试里全部换成假的，不会真的弹面板、写用户目录或改系统设置。

@MainActor
struct SettingsHooks {
    /// 复制到剪贴板。
    var copyText: @MainActor (String) -> Void = { _ in }
    /// 执行提示条上的动作（AM-031：经 AppEnvironment.toastAction，由 P18 执行）。
    var toastAction: @MainActor (AppToast.Action) async -> Void = { _ in }
    /// 保存面板：传入默认文件名，返回用户选的地址（取消时 nil）。
    var presentSavePanel: @MainActor (String) -> URL? = { _ in nil }
    /// 把导出文本写到用户选的文件。
    var writeFile: @MainActor (String, URL) throws -> Void = { _, _ in }
    /// §8.1：Skill 完整原文。
    var skillText: @MainActor () throws -> String = { "" }
    /// §12.1：打开系统设置的通知页。
    var openNotificationSettings: @MainActor () -> Void = {}
    /// §12.1：读取系统通知授权状态（只读，不请求）。
    var loadNotificationAuthorization: @MainActor () async -> SettingsNotificationAuthorization = { .unknown }
}

enum SettingsSkillError: Error, Equatable {
    case notFound(String)
    case failed(status: Int32)
    case invalid
}

/// §8.1：Skill 原文编译时内嵌在 `loopbackctl` 里（`skill print`），App 从随包的 CLI 读。
enum SettingsSkillSource {
    static let skillName = "回环任务"

    static func bundledCLIURL(bundle: Bundle = .main) -> URL? {
        bundle.resourceURL?.appendingPathComponent("bin/loopbackctl")
    }

    static func installedCLIPath() -> String {
        FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".local/bin/loopbackctl").path
    }

    /// 逐字节输出内嵌的 SKILL.md（C-07）；只在本机执行随包或已安装的 CLI，不连服务。
    static func read(cliPath: String) throws -> String {
        guard FileManager.default.isExecutableFile(atPath: cliPath) else { throw SettingsSkillError.notFound(cliPath) }
        let process = Process()
        process.executableURL = URL(fileURLWithPath: cliPath)
        process.arguments = ["skill", "print"]
        let output = Pipe()
        process.standardOutput = output
        process.standardError = FileHandle.nullDevice
        try process.run()
        let data = output.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        guard process.terminationStatus == 0 else { throw SettingsSkillError.failed(status: process.terminationStatus) }
        let text = String(decoding: data, as: UTF8.self)
        guard text.contains("name: loopback-tasks") else { throw SettingsSkillError.invalid }
        return text
    }

    /// 随包的 CLI 优先，其次 `~/.local/bin/loopbackctl`。
    static func readFromBundleOrHome(bundle: Bundle = .main) throws -> String {
        if let url = bundledCLIURL(bundle: bundle), FileManager.default.isExecutableFile(atPath: url.path) {
            return try read(cliPath: url.path)
        }
        return try read(cliPath: installedCLIPath())
    }
}

@MainActor
enum SettingsLiveHooks {
    /// 生产接线：剪贴板、保存面板、写文件、Skill 原文、系统通知状态。
    static func make(env: AppEnvironment) -> SettingsHooks {
        SettingsHooks(
            copyText: { text in
                NSPasteboard.general.clearContents()
                NSPasteboard.general.setString(text, forType: .string)
            },
            toastAction: { action in await env.toastAction(action) },
            presentSavePanel: { defaultName in
                let panel = NSSavePanel()
                panel.nameFieldStringValue = defaultName
                panel.allowedContentTypes = [UTType.json]
                panel.canCreateDirectories = true
                panel.prompt = "导出"
                return panel.runModal() == .OK ? panel.url : nil
            },
            writeFile: { text, url in try SettingsExportFile.write(text, to: url) },
            skillText: { try SettingsSkillSource.readFromBundleOrHome() },
            openNotificationSettings: {
                if let url = URL(string: "x-apple.systempreferences:com.apple.Notifications-Settings.extension") {
                    NSWorkspace.shared.open(url)
                }
            },
            loadNotificationAuthorization: {
                let settings = await UNUserNotificationCenter.current().notificationSettings()
                switch settings.authorizationStatus {
                case .authorized, .provisional, .ephemeral: return SettingsNotificationAuthorization.authorized
                case .denied: return SettingsNotificationAuthorization.denied
                case .notDetermined: return SettingsNotificationAuthorization.unknown
                @unknown default: return SettingsNotificationAuthorization.unknown
                }
            }
        )
    }
}
