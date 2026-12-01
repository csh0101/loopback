import Foundation

/// 安装所需的上下文（SPEC §3.6）。
struct ServiceInstallerContext: Sendable {
    /// `<data_dir>`：不随 App 移动而改变（§3.6）。
    var dataDir: String
    var homeDirectory: String
    var environment: [String: String] = [:]
    var userID: uid_t
    /// App 内置的版本（`AppInfo.version`），用来判断是否需要升级。
    var bundledVersion: String
    /// `Loopback.app/Contents/Resources/bin`；从临时目录跑（开发）时为 nil，此时不安装。
    var bundledBinaryDirectory: String?

    init(
        dataDir: String,
        homeDirectory: String,
        userID: uid_t,
        bundledVersion: String,
        environment: [String: String] = [:],
        bundledBinaryDirectory: String? = nil
    ) {
        self.dataDir = dataDir
        self.homeDirectory = homeDirectory
        self.environment = environment
        self.userID = userID
        self.bundledVersion = bundledVersion
        self.bundledBinaryDirectory = bundledBinaryDirectory
    }
}

/// `startService` 的结果（§16 F6、§3.6）。
enum ServiceStartOutcome: Equatable, Sendable {
    case started
    /// 后台服务被用户在“登录项”里禁用（§3.6、§16 F23）：MUST NOT 反复重试。
    case disabledInLoginItems
    case failed(reason: String)
}

/// 安装过程中的错误。
enum ServiceInstallError: Error, Equatable, Sendable {
    /// 开发运行时没有 `Contents/Resources/bin`，无从安装。
    case couldNotStopService
    case bundledBinariesUnavailable
    case copyFailed(source: String, destination: String)
}

/// SPEC §3.6 的安装、升级、启动与被禁用检测。
///
/// 所有系统调用都经 `files` 与 `runner`，测试用替身；这里可以安全地单测。
struct ServiceInstaller: Sendable {
    var context: ServiceInstallerContext
    var files: any ShellFileSystem
    var runner: any ShellProcessRunner

    init(context: ServiceInstallerContext, files: any ShellFileSystem, runner: any ShellProcessRunner) {
        self.context = context
        self.files = files
        self.runner = runner
    }

    /// 去掉最后一段的父目录（不解析符号链接）。
    static func directory(of path: String) -> String {
        (path as NSString).deletingLastPathComponent
    }

    /// `<data_dir>/bin/` 下的现状（§3.6 的判定输入）。
    func installedState() -> ServiceInstallState {
        let daemon = ServiceInstallation.daemonPath(dataDir: context.dataDir)
        let cli = ServiceInstallation.cliPath(dataDir: context.dataDir)
        let hasDaemon = files.fileExists(atPath: daemon)
        let hasCLI = files.fileExists(atPath: cli)
        return ServiceInstallState(
            hasDaemon: hasDaemon,
            hasCLI: hasCLI,
            daemonVersion: hasDaemon ? matchingVersion(daemon, name: "loopbackd") : nil,
            cliVersion: hasCLI ? matchingVersion(cli, name: "loopbackctl") : nil
        )
    }

    // Compare signed bundle contents without executing an existing installation.
    private func matchingVersion(_ path: String, name: String) -> String? {
        guard let dir = context.bundledBinaryDirectory, files.matchesBundledFile(path, bundled: dir + "/" + name)
        else { return nil }
        return context.bundledVersion
    }

    /// §3.6：缺少二进制或版本不一致时安装。返回实际执行的决策（`upToDate` 表示没动）。
    @discardableResult
    func installIfNeeded(force: Bool = false) throws -> ServiceInstallDecision {
        try prepareDirectories()
        let decision = ServiceInstallation.decide(
            bundledVersion: context.bundledVersion,
            state: installedState()
        )
        switch decision {
        case .upToDate:
            if force { try install() } else { try writeLaunchAgent() }
            return decision
        case .install:
            try install()
            return decision
        }
    }

    /// §3.6 的第 1–3 步。服务启动后再创建 CLI 链接。
    private func install() throws {
        guard let bundled = context.bundledBinaryDirectory else {
            throw ServiceInstallError.bundledBinariesUnavailable
        }
        try stopService()

        let pairs = [
            (bundled + "/loopbackd", ServiceInstallation.daemonPath(dataDir: context.dataDir)),
            (bundled + "/loopbackctl", ServiceInstallation.cliPath(dataDir: context.dataDir)),
        ]
        for (source, destination) in pairs {
            do {
                try files.copyItem(fromPath: source, toPath: destination)
            } catch {
                throw ServiceInstallError.copyFailed(source: source, destination: destination)
            }
        }

        try writeLaunchAgent()
    }

    private func prepareDirectories() throws {
        try files.validatePrivateDirectory(context.dataDir)
        try files.validatePrivateDirectory(ServiceInstallation.binaryDirectory(dataDir: context.dataDir))
        let log = ServiceInstallation.stderrLogPath(dataDir: context.dataDir)
        try files.validatePrivateDirectory(Self.directory(of: log))
        try files.validateLogDestination(log)
    }

    func activate(userRequested: Bool, force: Bool = false) -> ServiceStartOutcome {
        if isDisabledInLoginItems() { return .disabledInLoginItems }
        do {
            _ = try installIfNeeded(force: force)
            if userRequested || !isLoaded() {
                let outcome = startService()
                guard outcome == .started else { return outcome }
            }
            try ensureLink()
            return .started
        } catch { return .failed(reason: error.localizedDescription) }
    }

    private func ensureLink() throws {

        let linkPath = ServiceInstallation.cliSymlinkPath(homeDirectory: context.homeDirectory)
        let linkDirectory = Self.directory(of: linkPath)
        try files.createDirectory(atPath: linkDirectory)
        // 目标已经是正确的符号链接时不动它（§3.6 只要求“建一个符号链接”）。
        if files.readSymbolicLink(atPath: linkPath)
            != ServiceInstallation.cliPath(dataDir: context.dataDir) {
            if files.readSymbolicLink(atPath: linkPath) != nil { try files.removeItemIfExists(atPath: linkPath) }
            try files.createSymbolicLink(
                atPath: linkPath,
                destination: ServiceInstallation.cliPath(dataDir: context.dataDir)
            )
        }
    }

    /// §3.6 第 3 步：写入 LaunchAgent plist。
    func writeLaunchAgent() throws {
        let plistPath = ServiceInstallation.launchAgentPath(homeDirectory: context.homeDirectory)
        let directory = Self.directory(of: plistPath)
        try files.createDirectory(atPath: directory)
        let contents = ServiceInstallation.launchAgentPlist(
            programPath: ServiceInstallation.daemonPath(dataDir: context.dataDir),
            stderrPath: ServiceInstallation.stderrLogPath(dataDir: context.dataDir), environment: context.environment
        )
        if files.readFile(atPath: plistPath) != contents {
            if isLoaded() { try stopService() }
            try files.writeFile(contents, toPath: plistPath)
        }
    }

    /// §3.6 第 1 步：「先停掉旧服务」，服务不存在时忽略报错。
    func stopService() throws {
        let result = runner.run(executable: "/bin/launchctl", arguments: [
            "bootout", "\(ServiceInstallation.guiDomain(userID: context.userID))/\(ServiceInstallation.label)",
        ])
        guard !result.succeeded else { return }
        let probe = printService()
        // launchctl reports "Could not find service" as 113, or ESRCH for an absent process.
        guard probe.exitCode == 113 || probe.exitCode == ESRCH else { throw ServiceInstallError.couldNotStopService }
    }

    /// §16 F6：「启动服务」执行 `launchctl bootstrap`（必要时）和 `kickstart`。
    ///
    /// 被禁用时（§3.6）不再重试，直接返回 `.disabledInLoginItems`。
    func isLoaded() -> Bool {
        printService().succeeded
    }

    private func printService() -> ShellCommandResult {
        runner.run(executable: "/bin/launchctl", arguments: ["print", "\(ServiceInstallation.guiDomain(userID: context.userID))/\(ServiceInstallation.label)"])
    }

    func startService() -> ServiceStartOutcome {
        let plistPath = ServiceInstallation.launchAgentPath(homeDirectory: context.homeDirectory)
        let domain = ServiceInstallation.guiDomain(userID: context.userID)
        if !isLoaded() {
            let bootstrap = runner.run(executable: "/bin/launchctl", arguments: ["bootstrap", domain, plistPath])
            if !bootstrap.succeeded {
                if isDisabledInLoginItems() { return .disabledInLoginItems }
                // Another process may have bootstrapped the job since our first check.
                if !isLoaded() { return .failed(reason: bootstrap.failureReason) }
            }
        }
        let kick = runner.run(executable: "/bin/launchctl", arguments: [
            "kickstart", "\(domain)/\(ServiceInstallation.label)",
        ])
        return kick.succeeded ? .started : .failed(reason: kick.failureReason)
    }

    /// §3.6：`launchctl print-disabled gui/<uid>` 中出现 `"dev.loopback.loopbackd" => disabled`。
    func isDisabledInLoginItems() -> Bool {
        let output = runner.run(executable: "/bin/launchctl", arguments: [
            "print-disabled", ServiceInstallation.guiDomain(userID: context.userID),
        ])
        guard output.succeeded else { return false }
        return ServiceInstallation.isDisabled(printDisabledOutput: output.standardOutput)
    }
}
