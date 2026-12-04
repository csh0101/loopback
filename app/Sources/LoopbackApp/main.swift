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

// 构建验收专用：在 NSApplicationMain 之前检查最终 bundle，退出后不创建窗口、不连接 daemon。
if CommandLine.arguments.contains("--verify-icon-resources") {
    guard let brand = BrandResources.feishuURL,
          BrandResources.feishuImage != nil,
          AgentBrandIconResource.allCases.allSatisfy({ BrandResources.agentImage(named: $0.rawValue) != nil }),
          let appIcon = Bundle.main.url(forResource: "AppIcon", withExtension: "icns") else {
        fputs("icon resources unavailable\n", stderr)
        exit(1)
    }
    print("icon resources ok: \(brand.lastPathComponent), \(AgentBrandIconResource.allCases.map(\.fileName).joined(separator: ", ")), \(appIcon.lastPathComponent)")
    exit(0)
}

// §3.6 / §11.1. P17 selects its NSApplication subclass through NSPrincipalClass
// in its Info.plist. AppKit retains that principal application for the run loop.
_ = NSApplicationMain(CommandLine.argc, CommandLine.unsafeArgv)
