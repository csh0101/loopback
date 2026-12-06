import AppKit
import LoopbackClient
import Observation
import ServiceManagement

/// §3.6, §11 and §18.12. Owns windows, the connection and serialized service operations.
@MainActor
final class AppShell {
    private let env: AppEnvironment
    private let installer: ServiceInstaller?
    private let pathsValid: Bool
    private let loginItems: any ShellLoginItems
    private var previousConnection: ConnectionState?
    private var busy = false
    private var previousNeed: Int?
    private lazy var popover = ShellPopoverController(env: env)
    private var settings: SettingsWindowController?
    private lazy var status: StatusItemController = StatusItemController { [weak self] in
        guard let self else { return }
        self.refreshDisabledStatus()
        self.popover.toggle(from: self.status.anchorView)
    }

    init(loginItems: any ShellLoginItems = SystemLoginItems()) {
        self.loginItems = loginItems
        let environment = LoopbackPathEnvironment.current()
        let model = LoopbackModel()
        let paths: LoopbackPaths
        do {
            paths = try LoopbackPathResolver(environment: environment).resolve()
            pathsValid = true
        } catch {
            model.setConnectionState(.degraded(reason: error.message))
            paths = LoopbackPaths(dataDir: "", socketPath: "", uiTokenPath: "")
            pathsValid = false
        }
        let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? AppInfo.version
        let client = LoopbackAppClient(options: .init(paths: paths, clientVersion: version), model: model)
        env = AppEnvironment(model: model, client: client)
        let location = Bundle.main.bundleURL.deletingLastPathComponent().standardizedFileURL.path
        if pathsValid, ["/Applications", environment.homeDirectory + "/Applications"].contains(location),
           let resources = Bundle.main.resourceURL {
            installer = ServiceInstaller(context: .init(
                dataDir: paths.dataDir, homeDirectory: environment.homeDirectory, userID: environment.effectiveUserID,
                bundledVersion: version, environment: ProcessInfo.processInfo.environment.filter {
                    ["LOOPBACK_DATA_DIR", "LOOPBACK_SOCKET", "LOOPBACK_LOG_LEVEL", "LOOPBACK_FOLO_REAL", "LOOPBACK_FOLO_NPX"].contains($0.key)
                }, bundledBinaryDirectory: resources.appendingPathComponent("bin").path
            ), files: LiveShellFileSystem(), runner: LiveShellProcessRunner())
        } else {
            installer = nil
        }
        if pathsValid {
            let root = URL(fileURLWithPath: paths.dataDir)
            ShellRuntime.shared.revealBackup = { NSWorkspace.shared.activateFileViewerSelecting([root.appendingPathComponent("backups")]) }
            ShellRuntime.shared.viewLog = { NSWorkspace.shared.open(root.appendingPathComponent("logs")) }
        }
    }

    func start() {
        if installer != nil { loginItems.registerOnFirstLaunch() }
        env.openSettings = { [weak self] section, sourceID in self?.openSettings(section, sourceID: sourceID) }
        env.closeSettings = { [weak self] in self?.settings?.close() }
        env.openPopover = { [weak self] in
            guard let self else { return }
            self.popover.show(from: self.status.anchorView)
        }
        env.closePopover = { [weak self] in self?.popover.close() }
        env.startService = { [weak self] in self?.manageService(userRequested: true) }
        ShellRuntime.shared.openLoginItems = { [loginItems] in loginItems.openSettings() }
        ShellRuntime.shared.reinstallService = { [weak self] in self?.manageService(userRequested: true, force: true) }
        observe()
        // UNUserNotificationCenter 的 delegate 必须在 applicationDidFinishLaunching 返回前设置，
        // 否则通知点击冷启动可能丢失响应（§12.1、AM-032）。
        NotificationBridge.start(env: env)
        guard pathsValid else { return }
        Task {
            if installer != nil { await performServiceOperation(userRequested: false) }
            await env.client.start()
        }
    }

    private func manageService(userRequested: Bool, force: Bool = false) {
        Task { await performServiceOperation(userRequested: userRequested, force: force) }
    }

    private func performServiceOperation(userRequested: Bool, force: Bool = false) async {
        guard !busy else { return }
        guard let installer else {
            if userRequested { ShellRuntime.shared.noteStartResult(succeeded: false) }
            return
        }
        busy = true
        defer { busy = false }
        let outcome = await Task.detached {
            installer.activate(userRequested: userRequested, force: force)
        }.value
        switch outcome {
        case .disabledInLoginItems: await env.client.reportServiceDisabled(true)
        case .started:
            ShellRuntime.shared.noteStartResult(succeeded: true)
            await env.client.reportServiceDisabled(false)
            if userRequested { await env.client.restart() }
        case .failed: ShellRuntime.shared.noteStartResult(succeeded: false)
        }
    }

    func refreshDisabledStatus() {
        guard let installer, !busy else { return }
        let state = env.model.connection
        guard state == .notRunning || state == .serviceDisabled else { return }
        Task {
            let disabled = await Task.detached { installer.isDisabledInLoginItems() }.value
            guard env.model.connection == state, !busy else { return }
            if disabled { await env.client.reportServiceDisabled(true) }
            else if state == .serviceDisabled {
                await env.client.reportServiceDisabled(false)
                manageService(userRequested: true)
            }
        }
    }

    private func openSettings(_ section: SettingsSection, sourceID: String?) {
        env.settingsSourceID = sourceID
        popover.close()
        if settings == nil {
            settings = SettingsWindowController(env: env, section: section) { [weak self] in
                guard let self else { return }
                self.popover.show(from: self.status.anchorView)
            }
        }
        settings?.show(section: section)
    }

    private func observe() {
        let (need, connection, pinned, disconnected) = withObservationTracking {
            (env.model.counts.need, env.model.connection, env.isPopoverPinned, env.model.sources.filter { $0.sourceStatus == .disconnected }.map(\.id))
        } onChange: { [weak self] in Task { @MainActor in self?.observe() } }
        let connected = connection.isConnected
        if connection == .notRunning && previousConnection != connection { refreshDisabledStatus() }
        if connected { ShellRuntime.shared.noteStartResult(succeeded: true) }
        previousConnection = connection
        let previous = ShellRuntime.shared.disconnectedSince
        ShellRuntime.shared.disconnectedSince = Dictionary(uniqueKeysWithValues: disconnected.map { ($0, previous[$0] ?? Date()) })
        status.apply(StatusItemPresentation.state(needCount: need, isConnected: connected, previousNeedCount: previousNeed,
            reduceMotion: NSWorkspace.shared.accessibilityDisplayShouldReduceMotion))
        previousNeed = connected ? need : nil
        popover.applyPinned(pinned)
    }
}
