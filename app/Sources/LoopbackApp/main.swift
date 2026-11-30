import AppKit
import LoopbackClient

/// Static build information for the menu-bar app.
enum AppInfo {
    static let version = "0.1.0"
    static let versionString = "Loopback \(version) (protocol v\(protocolVersion))"
}

if CommandLine.arguments.contains("--version") {
    print(AppInfo.versionString)
    exit(0)
}

// §3.6 / §11.1. P17 selects its NSApplication subclass through NSPrincipalClass
// in its Info.plist. AppKit retains that principal application for the run loop.
_ = NSApplicationMain(CommandLine.argc, CommandLine.unsafeArgv)
