import Foundation

/// 外壳用到的文件系统操作。放在协议后面：生产实现碰真实文件，测试一律用替身。
///
/// P17 的边界要求：测试和开发中都不真的安装 LaunchAgent、不往 `~/Applications`、`~/.local/bin`
/// 写东西。`ServiceInstaller` 只依赖这个协议，测试注入的内存实现不会触碰真实系统。
protocol ShellFileSystem: Sendable {
    func validatePrivateDirectory(_ path: String) throws
    func validateLogDestination(_ path: String) throws
    func matchesBundledFile(_ path: String, bundled: String) -> Bool
    func fileExists(atPath path: String) -> Bool
    func createDirectory(atPath path: String) throws
    func removeItemIfExists(atPath path: String) throws
    func copyItem(fromPath: String, toPath: String) throws
    func writeFile(_ contents: String, toPath path: String) throws
    func readFile(atPath path: String) -> String?
    func readSymbolicLink(atPath path: String) -> String?
    func createSymbolicLink(atPath path: String, destination: String) throws
}

/// `FileManager` 的实现。只在真实运行时使用。
struct LiveShellFileSystem: ShellFileSystem {
    private var manager: FileManager { .default }

    func validatePrivateDirectory(_ path: String) throws {
        try createDirectory(atPath: path)
        var info = stat()
        guard lstat(path, &info) == 0, info.st_uid == geteuid(),
              info.st_mode & S_IFMT == S_IFDIR, info.st_mode & 0o777 == 0o700 else {
            throw CocoaError(.fileWriteNoPermission)
        }
    }

    func validateLogDestination(_ path: String) throws {
        var info = stat()
        if lstat(path, &info) != 0 {
            if errno == ENOENT { return }
            throw CocoaError(.fileReadNoPermission)
        }
        guard info.st_mode & S_IFMT == S_IFREG, info.st_uid == geteuid(), info.st_nlink == 1,
              info.st_mode & 0o022 == 0 else { throw CocoaError(.fileWriteNoPermission) }
    }

    func matchesBundledFile(_ path: String, bundled: String) -> Bool {
        var info = stat()
        return lstat(path, &info) == 0 && info.st_mode & S_IFMT == S_IFREG &&
            info.st_uid == geteuid() && info.st_mode & 0o022 == 0 && manager.isExecutableFile(atPath: path) && manager.contentsEqual(atPath: path, andPath: bundled)
    }

    func fileExists(atPath path: String) -> Bool {
        manager.fileExists(atPath: path)
    }

    func createDirectory(atPath path: String) throws {
        try manager.createDirectory(atPath: path, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
    }

    func removeItemIfExists(atPath path: String) throws {
        do {
            try manager.removeItem(atPath: path)
        } catch CocoaError.fileNoSuchFile {
            return
        } catch let error as NSError where error.domain == NSCocoaErrorDomain && error.code == NSFileNoSuchFileError {
            return
        }
    }

    func copyItem(fromPath: String, toPath: String) throws {
        let temp = (toPath as NSString).deletingLastPathComponent + "/" + UUID().uuidString
        try manager.copyItem(atPath: fromPath, toPath: temp)
        defer { try? manager.removeItem(atPath: temp) }
        guard rename(temp, toPath) == 0 else { throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO) }
    }

    func writeFile(_ contents: String, toPath path: String) throws {
        try Data(contents.utf8).write(to: URL(fileURLWithPath: path), options: .atomic)
    }

    func readFile(atPath path: String) -> String? {
        var info = stat()
        guard lstat(path, &info) == 0, info.st_mode & S_IFMT == S_IFREG,
              info.st_uid == geteuid(), info.st_mode & 0o022 == 0, let data = manager.contents(atPath: path) else { return nil }
        return String(decoding: data, as: UTF8.self)
    }

    func readSymbolicLink(atPath path: String) -> String? {
        try? manager.destinationOfSymbolicLink(atPath: path)
    }

    func createSymbolicLink(atPath path: String, destination: String) throws {
        try manager.createSymbolicLink(atPath: path, withDestinationPath: destination)
    }
}

/// 一条命令的结果。
struct ShellCommandResult: Equatable, Sendable {
    var exitCode: Int32
    var standardOutput: String
    var standardError: String

    init(exitCode: Int32, standardOutput: String = "", standardError: String = "") {
        self.exitCode = exitCode
        self.standardOutput = standardOutput
        self.standardError = standardError
    }

    var succeeded: Bool { exitCode == 0 }

    /// 失败时可用于界面的简短原因（优先 stderr）。
    var failureReason: String {
        let text = standardError.trimmingCharacters(in: .whitespacesAndNewlines)
        if !text.isEmpty { return text }
        let out = standardOutput.trimmingCharacters(in: .whitespacesAndNewlines)
        if !out.isEmpty { return out }
        return "exit \(exitCode)"
    }
}

/// 执行外部命令（`launchctl`、`open`）。测试用的替身只记录调用并返回预设结果。
protocol ShellProcessRunner: Sendable {
    func run(executable: String, arguments: [String]) -> ShellCommandResult
}

/// 用 `Process` 执行命令。同步等待，调用方负责放到后台任务里跑。
struct LiveShellProcessRunner: ShellProcessRunner {
    func run(executable: String, arguments: [String]) -> ShellCommandResult {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: executable)
        process.arguments = arguments
        let out = Pipe()
        process.standardOutput = out
        process.standardError = out
        do {
            try process.run()
        } catch {
            return ShellCommandResult(exitCode: -1, standardError: error.localizedDescription)
        }
        let outData = out.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        return ShellCommandResult(
            exitCode: process.terminationStatus,
            standardOutput: String(decoding: outData, as: UTF8.self)
        )
    }
}

import ServiceManagement

/// §3.6. Register once on first installed launch so later choices in Login Items persist.
@MainActor
protocol ShellLoginItems {
    func registerOnFirstLaunch()
    func openSettings()
}

struct SystemLoginItems: ShellLoginItems {
    func registerOnFirstLaunch() {
        let key = "mainAppLoginItemRegistered"
        guard !UserDefaults.standard.bool(forKey: key) else { return }
        do {
            if SMAppService.mainApp.status == .notRegistered { try SMAppService.mainApp.register() }
            UserDefaults.standard.set(true, forKey: key)
        } catch { NSLog("回环开机启动注册失败：%@", error.localizedDescription) }
    }
    func openSettings() { SMAppService.openSystemSettingsLoginItems() }
}
