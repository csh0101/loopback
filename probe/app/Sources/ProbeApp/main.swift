import AppKit
import SwiftUI
import UserNotifications
import ServiceManagement
import ProbeLib

// 平台探针：结果写到 $PROBE_OUT（默认 /tmp/loopback-probe/app-results.txt）
let outPath = ProcessInfo.processInfo.environment["PROBE_OUT"] ?? "/tmp/loopback-probe/app-results.txt"
func record(_ s: String) {
  let line = "\(ISO8601DateFormatter().string(from: Date())) \(s)\n"
  if let h = FileHandle(forWritingAtPath: outPath) { h.seekToEndOfFile(); h.write(line.data(using: .utf8)!); h.closeFile() }
  else { try? line.write(toFile: outPath, atomically: true, encoding: .utf8) }
}

final class Delegate: NSObject, NSApplicationDelegate {
  var item: NSStatusItem?
  func applicationDidFinishLaunching(_ n: Notification) {
    record("bundle_id=\(Bundle.main.bundleIdentifier ?? "nil") path=\(Bundle.main.bundlePath)")
    item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
    item?.button?.title = "回环探针"
    record("status_item_created=\(item?.button != nil)")
    // SwiftUI 能否在 CLT 构建的 App 中使用
    let host = NSHostingView(rootView: Text("probe"))
    record("swiftui_hosting_ok=\(host.fittingSize.width > 0)")

    let center = UNUserNotificationCenter.current()
    center.getNotificationSettings { s in record("notif_status_before=\(s.authorizationStatus.rawValue)") }
    center.requestAuthorization(options: [.alert, .sound]) { granted, err in
      record("notif_request granted=\(granted) error=\(err.map { "\($0)" } ?? "nil")")
      center.getNotificationSettings { s in record("notif_status_after=\(s.authorizationStatus.rawValue)") }
    }

    let svc = SMAppService.mainApp
    record("smapp_status_before=\(svc.status.rawValue)")
    if ProcessInfo.processInfo.environment["PROBE_SMAPP"] == "1" {
      do { try svc.register(); record("smapp_register=ok status=\(svc.status.rawValue)") }
      catch { record("smapp_register=error \(error)") }
      do { try svc.unregister(); record("smapp_unregister=ok status=\(svc.status.rawValue)") }
      catch { record("smapp_unregister=error \(error)") }
    }
    DispatchQueue.main.asyncAfter(deadline: .now() + 20) { record("exit"); NSApp.terminate(nil) }
  }
}
let app = NSApplication.shared
let delegate = Delegate()
app.delegate = delegate
app.setActivationPolicy(.accessory)
app.run()
