import AppKit
import CryptoKit
import Foundation

// 只读取得 LaunchServices/NSWorkspace 为指定 .app 返回的图标，不启动目标 App。
// 用法：swift scripts/capture-app-icon.swift <Loopback.app> <输出目录> <标签>
let args = CommandLine.arguments
guard args.count == 4 else {
    fputs("usage: capture-app-icon.swift <app-path> <output-dir> <label>\n", stderr)
    exit(2)
}
let appURL = URL(fileURLWithPath: args[1]).standardizedFileURL
let outURL = URL(fileURLWithPath: args[2], isDirectory: true)
let label = args[3]
try FileManager.default.createDirectory(at: outURL, withIntermediateDirectories: true)
let image = NSWorkspace.shared.icon(forFile: appURL.path)

func rendered(_ size: Int) throws -> NSBitmapImageRep {
    guard let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: size, pixelsHigh: size,
                                     bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
                                     colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0),
          let context = NSGraphicsContext(bitmapImageRep: rep) else {
        throw NSError(domain: "IconCapture", code: 1, userInfo: [NSLocalizedDescriptionKey: "bitmap/context creation failed"])
    }
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = context
    context.imageInterpolation = .high
    context.cgContext.clear(CGRect(x: 0, y: 0, width: size, height: size))
    image.draw(in: NSRect(x: 0, y: 0, width: size, height: size),
               from: .zero, operation: .sourceOver, fraction: 1, respectFlipped: true, hints: nil)
    context.flushGraphics()
    NSGraphicsContext.restoreGraphicsState()
    return rep
}

var files: [[String: Any]] = []
for size in [16, 32, 64, 128, 256, 512] {
    let rep = try rendered(size)
    guard let data = rep.representation(using: .png, properties: [:]) else { exit(1) }
    let file = "\(label)-\(size).png"
    try data.write(to: outURL.appendingPathComponent(file))
    let digest = SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
    files.append(["file": file, "width": size, "height": size, "sha256": digest])
}
let info = Bundle(url: appURL)?.infoDictionary
let metadata: [String: Any] = [
    "appPath": appURL.path,
    "method": "NSWorkspace.shared.icon(forFile:) + NSImage.draw（只读，不启动目标 App）",
    "CFBundleIconFile": info?["CFBundleIconFile"] as? String ?? NSNull(),
    "LSUIElement": info?["LSUIElement"] as? Bool ?? NSNull(),
    "representationPixelSizes": image.representations.map { [$0.pixelsWide, $0.pixelsHigh] },
    "files": files,
]
let data = try JSONSerialization.data(withJSONObject: metadata, options: [.prettyPrinted, .sortedKeys])
try data.write(to: outURL.appendingPathComponent("\(label)-metadata.json"))
print("captured \(files.count) sizes from \(appURL.path)")
