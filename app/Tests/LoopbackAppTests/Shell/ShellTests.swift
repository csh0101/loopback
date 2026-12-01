import Foundation
import Testing
import LoopbackClient
@testable import LoopbackApp

@Suite("P17 外壳")
struct ShellTests {
    @Test("A-11 未运行、禁用、版本不匹配、降级和恢复动作")
    func banners() {
        let cases: [(ConnectionState, String, String, ShellBannerAction)] = [
            (.notRunning, "本地任务服务未运行", "启动服务", .startService),
            (.serviceDisabled, "回环后台服务被系统设置禁用了", "打开登录项设置", .openLoginItems),
            (.versionMismatch(serverVersion: "9"), "服务版本不匹配，请重启回环服务", "重启服务", .reinstallService),
            (.degraded(reason: nil), "数据文件无法打开", "在访达中显示备份", .revealBackup)
        ]
        for (connection, title, button, action) in cases {
            let banner = ShellBannerPresentation.banner(connection: connection)
            #expect(banner?.title == title)
            #expect(banner?.primary == ShellBannerButton(title: button, action: action))
        }
        #expect(ShellBannerPresentation.banner(connection: .notRunning, startFailure: true)?.secondary?.title == "查看日志")
        #expect(ShellBannerPresentation.banner(connection: .connected) == nil)
        #expect(ShellBannerPresentation.banner(connection: .notRunning, lastError: "无法验证身份，请重启回环")?.title == "无法验证身份，请重启回环")
    }

    @Test("A-11 暂停领取与来源告警打开各自的设置分区")
    func warnings() {
        let then = Date()
        let source = SourceHealth(displayName: "飞书", status: .disconnected, disconnectedSince: then)
        #expect(StatusBarPresentation.warnings(serviceAccepting: nil, sources: [source], now: then.addingTimeInterval(120)).isEmpty)
        let alerts = StatusBarPresentation.warnings(serviceAccepting: false, sources: [source], now: then.addingTimeInterval(121))
        #expect(alerts.map(\.label) == ["本地任务服务已暂停领取", "飞书连接异常"])
        #expect(alerts.map(\.settingsTarget) == [.agents, .connectors])
    }

    @Test("A-02 菜单栏数字、动态效果和无障碍名称")
    func badge() {
        func state(_ n: Int, _ connected: Bool = true, _ reduced: Bool = false) -> StatusItemState {
            StatusItemPresentation.state(needCount: n, isConnected: connected, previousNeedCount: 0, reduceMotion: reduced)
        }
        #expect(state(0).accessibilityLabel == "回环，没有需要你处理的事项")
        #expect(state(2).accessibilityLabel == "回环，2 件事项需要你处理")
        #expect(state(2).badgeText == "2")
        #expect(state(2).bumpsBadge)
        #expect(!state(2, true, true).bumpsBadge)
        #expect(state(2, false).showsWarning)
        #expect(state(2, false).badgeText == nil)
    }

    @Test("P17-01 安装、升级、单实例与禁用检测")
    func installation() {
        func decision(_ daemon: String?, _ cli: String?) -> ServiceInstallDecision {
            ServiceInstallation.decide(bundledVersion: "2", state: .init(hasDaemon: daemon != nil, hasCLI: cli != nil,
                daemonVersion: daemon, cliVersion: cli))
        }
        #expect(decision("2", nil) == .install(.missingBinaries))
        #expect(decision("2", "1") == .install(.versionMismatch(installed: "1")))
        #expect(decision("2", "2") == .upToDate)
        #expect(ServiceInstallation.isDisabled(printDisabledOutput: #""dev.loopback.loopbackd" => disabled"#))
        #expect(!ServiceInstallation.isDisabled(printDisabledOutput: #""dev.loopback.loopbackd" => enabled"#))
        let other = RunningInstance(pid: 2, bundleIdentifier: "app")
        #expect(SingleInstance.otherInstance(currentPID: 1, bundleIdentifier: "app", running: [other]) == other)
        #expect(SingleInstance.otherInstance(currentPID: 2, bundleIdentifier: "app", running: [other]) == nil)
    }
}

private struct DisabledRunner: ShellProcessRunner {
    func run(executable: String, arguments: [String]) -> ShellCommandResult {
        #expect(executable == "/bin/launchctl")
        switch arguments.first {
        case "bootstrap": return .init(exitCode: 5)
        case "print-disabled": return .init(exitCode: 0, standardOutput: #""dev.loopback.loopbackd" => disabled"#)
        default:
            Issue.record("禁用后仍然尝试启动")
            return .init(exitCode: 1)
        }
    }
}

extension ShellTests {
    @Test("P17-02 bootstrap 被拒后检查准确标签，并停止启动操作")
    func disabled() {
        let installer = ServiceInstaller(context: .init(dataDir: "/test/data", homeDirectory: "/test/home",
            userID: 42, bundledVersion: "2"), files: LiveShellFileSystem(), runner: DisabledRunner())
        #expect(installer.startService() == .disabledInLoginItems)
    }

    @Test("P17-03 LaunchAgent 的路径、启动与崩溃恢复参数")
    func plist() throws {
        let xml = ServiceInstallation.launchAgentPlist(programPath: "/a & b/loopbackd", stderrPath: "/a & b/log")
        let plist = try #require(PropertyListSerialization.propertyList(from: Data(xml.utf8), format: nil) as? [String: Any])
        #expect(plist["Label"] as? String == "dev.loopback.loopbackd")
        #expect(plist["ProgramArguments"] as? [String] == ["/a & b/loopbackd"])
        #expect(plist["StandardErrorPath"] as? String == "/a & b/log")
        #expect(plist["KeepAlive"] as? [String: Bool] == ["SuccessfulExit": false])
        #expect(plist["RunAtLoad"] as? Bool == true)
        #expect(plist["ThrottleInterval"] as? Int == 10)
    }
}
