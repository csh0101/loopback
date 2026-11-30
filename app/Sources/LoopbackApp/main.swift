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

MainActor.assumeIsolated {
    let app = NSApplication.shared
    app.setActivationPolicy(.accessory)
    app.run()
}
