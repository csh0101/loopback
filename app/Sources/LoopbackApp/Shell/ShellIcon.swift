import AppKit

/// 菜单栏用的图标（§11.1）。
///
/// 图标是回环符号，用单色模板图；连不上服务时换成带小警告标记的版本。
/// 直接在代码里画，避免 App bundle 还需要额外的资源文件（`scripts/build-app.sh` 只组装 plist 与二进制）。
enum ShellIcon {
    /// 常规的回环符号。
    static func loopbackTemplate(size: CGFloat = 18) -> NSImage {
        draw(size: size, withWarning: false)
    }

    /// 连不上服务时叠加的小警告标记（§11.1）。
    static func warningTemplate(size: CGFloat = 18) -> NSImage {
        draw(size: size, withWarning: true)
    }

    private static func draw(size: CGFloat, withWarning: Bool) -> NSImage {
        let image = NSImage(size: NSSize(width: size, height: size), flipped: false) { rect in
            NSColor.black.setStroke()
            NSColor.black.setFill()

            // 回环符号：一段留缺口的圆环，缺口处一个箭头，表示“绕回来”。
            let center = NSPoint(x: rect.midX, y: rect.midY)
            let radius = size * 0.33
            let lineWidth = max(1.2, size * 0.085)
            let gapStart: CGFloat = 40
            let gapEnd: CGFloat = 320

            let ring = NSBezierPath()
            ring.appendArc(
                withCenter: center,
                radius: radius,
                startAngle: gapStart,
                endAngle: gapEnd,
                clockwise: false
            )
            ring.lineWidth = lineWidth
            ring.lineCapStyle = .round
            ring.stroke()

            // 缺口一端的箭头。
            let tip = NSPoint(
                x: center.x + radius * cos(gapStart * .pi / 180),
                y: center.y + radius * sin(gapStart * .pi / 180)
            )
            let head = NSBezierPath()
            head.move(to: NSPoint(x: tip.x + radius * 0.42, y: tip.y + radius * 0.42))
            head.line(to: NSPoint(x: tip.x + radius * 0.02, y: tip.y + radius * 0.30))
            head.line(to: NSPoint(x: tip.x + radius * 0.48, y: tip.y - radius * 0.12))
            head.lineWidth = lineWidth
            head.lineCapStyle = .round
            head.lineJoinStyle = .round
            head.stroke()

            if withWarning {
                // §11.1：连不上服务时叠加一个小警告标记。
                let dotRadius = size * 0.17
                let dotCenter = NSPoint(x: rect.maxX - dotRadius - 0.4, y: rect.minY + dotRadius + 0.4)
                let dot = NSBezierPath(ovalIn: NSRect(
                    x: dotCenter.x - dotRadius,
                    y: dotCenter.y - dotRadius,
                    width: dotRadius * 2,
                    height: dotRadius * 2
                ))
                dot.fill()
            }
            return true
        }
        // 单色模板（§11.1）。
        image.isTemplate = true
        return image
    }
}
