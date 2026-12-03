import AppKit
import SwiftUI
import Testing
@testable import LoopbackApp

// 原型 `--pop-bg` / `--sheet-bg`（index.html:128-129）搬进 `GlassSurfaceStyle` 后的回归：数值照搬 CSS，
// 画出来左上偏蓝、右下偏红橙、中间是底色；「增强对比度」下去掉彩色、底色提到几乎不透明。

private func rgba(_ color: Color) -> (r: Double, g: Double, b: Double, a: Double) {
    let c = NSColor(color).usingColorSpace(.sRGB)!
    return (Double(c.redComponent) * 255, Double(c.greenComponent) * 255, Double(c.blueComponent) * 255, Double(c.alphaComponent))
}

private func near(_ a: Double, _ b: Double, _ tolerance: Double = 0.6) -> Bool { abs(a - b) <= tolerance }

/// 把 `GlassSurfaceBackground` 画到原型桌面色（`--desk-bg` #141b27）上，返回按「y 从上往下」取样的函数。
/// 直接读像素缓冲，不经 NSColor（`colorAt` 会把纯红读成 G=38，颜色管理在这条路上不可靠）。
/// `scale` 是渲染倍率（2 模拟 Retina），返回的取样函数按渲染出的像素坐标（左上角为原点）。
@MainActor
private func rendered(_ view: some View, size: CGSize, scale: Int = 1) throws -> (Int, Int) -> [Double] {
    let renderer = ImageRenderer(content: view.frame(width: size.width, height: size.height))
    renderer.scale = Double(scale)
    let image = try #require(renderer.cgImage)
    let width = Int(size.width) * scale, height = Int(size.height) * scale
    let bytesPerRow = width * 4
    let context = try #require(CGContext(data: nil, width: width, height: height, bitsPerComponent: 8, bytesPerRow: bytesPerRow,
                                         space: CGColorSpace(name: CGColorSpace.sRGB)!,
                                         bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue))
    context.setFillColor(CGColor(srgbRed: 20 / 255, green: 27 / 255, blue: 39 / 255, alpha: 1))
    context.fill(CGRect(x: 0, y: 0, width: width, height: height))
    context.scaleBy(x: CGFloat(scale), y: CGFloat(scale))
    context.draw(image, in: CGRect(x: 0, y: 0, width: Int(size.width), height: Int(size.height)))
    context.setBlendMode(.copy)
    // 拷出来：缓冲随 CGContext 释放，闭包里不能只留指针。
    let pixels = Array(UnsafeRawBufferPointer(start: try #require(context.data), count: bytesPerRow * height))
    return { x, y in
        // CGBitmapContext 的内存第 0 行就是最上面一行，与屏幕坐标（y 向下）一致。
        let offset = y * bytesPerRow + x * 4
        return [Double(pixels[offset]), Double(pixels[offset + 1]), Double(pixels[offset + 2])]
    }
}

@Suite("磨砂背景 token 与像素")
struct PopoverSurfaceTests {
    @Test("--pop-bg：底色、三层椭圆渐变的颜色、中心、半径和 stop 与原型一致，叠放顺序对")
    func popoverTokens() {
        let pop = GlassSurfaceStyle.popover
        #expect(pop.backdrop == .window)
        let base = rgba(pop.base)
        #expect(near(base.r, 18) && near(base.g, 18) && near(base.b, 26) && near(base.a * 255, 0.66 * 255, 1))
        #expect(pop.glows.count == 3)
        let red = rgba(pop.glows[0].color), orange = rgba(pop.glows[1].color), blue = rgba(pop.glows[2].color)
        #expect(near(red.r, 255) && near(red.g, 70) && near(red.b, 110) && near(red.a * 255, 0.38 * 255, 1))
        #expect(near(orange.r, 255) && near(orange.g, 150) && near(orange.b, 40) && near(orange.a * 255, 0.28 * 255, 1))
        #expect(near(blue.r, 92) && near(blue.g, 120) && near(blue.b, 255) && near(blue.a * 255, 0.28 * 255, 1))
        #expect(pop.glows[0].center == .bottomTrailing && pop.glows[0].radiusX == 0.95 && pop.glows[0].radiusY == 0.65 && pop.glows[0].fade == 0.72)
        #expect(pop.glows[1].center == .bottomTrailing && pop.glows[1].radiusX == 1.10 && pop.glows[1].radiusY == 0.70 && pop.glows[1].fade == 0.60)
        #expect(pop.glows[2].center == .topLeading && pop.glows[2].radiusX == 1.20 && pop.glows[2].radiusY == 0.70 && pop.glows[2].fade == 0.60)
    }

    @Test("--sheet-bg：底色与两层渐变与原型一致，不加 backdrop")
    func sheetTokens() {
        let sheet = GlassSurfaceStyle.sheet
        #expect(sheet.backdrop == .none)
        let base = rgba(sheet.base)
        #expect(near(base.r, 28) && near(base.g, 28) && near(base.b, 40) && near(base.a * 255, 0.94 * 255, 1))
        #expect(sheet.glows.count == 2)
        let red = rgba(sheet.glows[0].color), blue = rgba(sheet.glows[1].color)
        #expect(near(red.r, 255) && near(red.g, 70) && near(red.b, 110) && near(red.a * 255, 0.26 * 255, 1))
        #expect(sheet.glows[0].center == .bottomTrailing && sheet.glows[0].radiusX == 0.95 && sheet.glows[0].radiusY == 0.65 && sheet.glows[0].fade == 0.72)
        #expect(near(blue.r, 92) && near(blue.g, 120) && near(blue.b, 255) && near(blue.a * 255, 0.20 * 255, 1))
        #expect(sheet.glows[1].center == .topLeading && sheet.glows[1].radiusX == 1.20 && sheet.glows[1].radiusY == 0.80 && sheet.glows[1].fade == 0.60)
    }

    @Test("增强对比度：去掉彩色层，底色提到几乎不透明，底色本身不变；标准设置下原样返回")
    func increasedContrast() {
        for style in [GlassSurfaceStyle.popover, .sheet] {
            let flat = style.resolved(.increased)
            #expect(flat.glows.isEmpty)
            #expect(flat.baseColor == style.baseColor && flat.backdrop == style.backdrop)
            #expect(flat.baseOpacity == min(1, style.baseOpacity + 0.3))
            #expect(style.resolved(.standard) == style)
        }
        #expect(GlassSurfaceStyle.popover.increasedContrast().baseOpacity == 0.96)
        #expect(GlassSurfaceStyle.sheet.increasedContrast().baseOpacity == 1)
        let tint = rgba(SettingsWindowStyle.sidebarTint)
        #expect(near(tint.r, 255) && near(tint.g, 255) && near(tint.b, 255) && near(tint.a * 100, 4, 0.5))
    }

    @Test("画出来：Popover 尺寸下左上偏蓝、右下偏红橙、中间是底色")
    @MainActor func popoverPixels() throws {
        let pop = GlassSurfaceStyle.popover
        let pixel = try rendered(GlassSurfaceLayers(style: withoutBackdrop(pop)), size: CGSize(width: 372, height: 424))
        let topLeft = pixel(1, 1), bottomRight = pixel(370, 422), center = pixel(186, 212)
        // 左上：底色 rgba(18,18,26,.66) 上再叠 rgba(92,120,255,.28)，蓝明显高于红。
        #expect(topLeft[2] - topLeft[0] > 40, "左上 \(topLeft)")
        // 右下：橙 rgba(255,150,40,.28) 与红 rgba(255,70,110,.38) 叠在底色上，红明显高于蓝。
        #expect(bottomRight[0] - bottomRight[2] > 60, "右下 \(bottomRight)")
        // 中间离三个角都超过 stop，只剩底色：0.66 × (18,18,26) + 0.34 × 桌面 (20,27,39) ≈ (18.7, 21.1, 30.4)。
        #expect(center.allSatisfy { $0 >= 12 && $0 <= 38 }, "中间 \(center)")
        #expect(abs(center[2] - center[0]) < 20, "中间不该带色 \(center)")
        #expect(abs(center[0] - 18.7) < 6 && abs(center[1] - 21.1) < 6 && abs(center[2] - 30.4) < 6, "中间 \(center)")
    }

    @Test("画出来：面板尺寸下同样左上偏蓝、右下偏红")
    @MainActor func sheetPixels() throws {
        let sheet = GlassSurfaceStyle.sheet
        let pixel = try rendered(GlassSurfaceLayers(style: sheet), size: CGSize(width: 372, height: 200))
        let topLeft = pixel(1, 1), bottomRight = pixel(370, 198), center = pixel(186, 100)
        #expect(topLeft[2] - topLeft[0] > 30, "左上 \(topLeft)")
        // 右下只有红 rgba(255,70,110,.26)：0.26 × 红 + 0.74 × 底色叠桌面 (27.5, 28, 39.9) ≈ (87, 39, 58)，红比蓝高约 29。
        #expect(bottomRight[0] - bottomRight[2] > 20, "右下 \(bottomRight)")
        #expect(abs(center[0] - 27.9) < 6 && abs(center[1] - 27.9) < 6 && abs(center[2] - 39.8) < 6, "中间 \(center)")
    }

    @Test("画出来：增强对比度下四个角与中间一样是均匀底色")
    @MainActor func increasedContrastPixels() throws {
        let pop = GlassSurfaceStyle.popover.resolved(.increased)
        let pixel = try rendered(GlassSurfaceLayers(style: withoutBackdrop(pop)), size: CGSize(width: 372, height: 424))
        let center = pixel(186, 212)
        for corner in [pixel(1, 1), pixel(370, 422), pixel(1, 422), pixel(370, 1)] {
            #expect(abs(corner[0] - center[0]) < 8 && abs(corner[2] - center[2]) < 8, "角 \(corner) 中间 \(center)")
        }
        // 0.96 × (18,18,26) + 0.04 × 桌面 ≈ (18.1, 18.4, 26.5)。
        #expect(abs(center[0] - 18.1) < 6 && abs(center[1] - 18.4) < 6 && abs(center[2] - 26.5) < 6, "中间 \(center)")
    }

    @Test("画出来：四条边上相邻像素连续，椭圆渐变盖住整个框，不在渐变还没透明的地方截断")
    @MainActor func edgesAreContinuous() throws {
        // 确认框（320×140）、短面板（372×200）、拉宽的设置窗口（1200×508）、Popover（372×424）。椭圆是用圆形渐变缩放出来的，
        // 竖直方向的缩放比小于 1 时，源矩形缩小后盖不住整个框；边缘处若渐变还没到透明 stop，就会截出一条硬边。
        let sizes = [CGSize(width: 320, height: 140), CGSize(width: 372, height: 200), CGSize(width: 1200, height: 508), CGSize(width: 372, height: 424)]
        for style in [GlassSurfaceStyle.popover, .sheet] {
            for size in sizes {
                let pixel = try rendered(GlassSurfaceLayers(style: withoutBackdrop(style)), size: size)
                let w = Int(size.width), h = Int(size.height)
                var worst = 0.0
                var worstAt = ""
                func compare(_ a: [Double], _ b: [Double], at: String) {
                    let jump = zip(a, b).map { abs($0 - $1) }.max()!
                    if jump > worst { worst = jump; worstAt = at }
                }
                // 左右两列逐行、上下两行逐列：渐变本身每像素最多变两三个色阶，截断的硬边一跳就是十几个。
                for x in [1, w - 2] {
                    for y in 1..<h { compare(pixel(x, y - 1), pixel(x, y), at: "x=\(x) y=\(y)") }
                }
                for y in [1, h - 2] {
                    for x in 1..<w { compare(pixel(x - 1, y), pixel(x, y), at: "x=\(x) y=\(y)") }
                }
                #expect(worst <= 6, "\(size) 最大跳变 \(worst) @ \(worstAt)")
            }
        }
    }

    @Test("画出来：2 倍（Retina）下逐像素平滑，角上取色与 1 倍一致")
    @MainActor func smoothAt2x() throws {
        // 这台 Mac mini 是 1 倍屏，真实窗口截不到 Retina；用 ImageRenderer 按 2 倍渲染，沿对角线与四条边逐像素比较。
        let size = CGSize(width: 372, height: 424)
        for style in [GlassSurfaceStyle.popover, .sheet] {
            let hi = try rendered(GlassSurfaceLayers(style: withoutBackdrop(style)), size: size, scale: 2)
            let w = Int(size.width) * 2, h = Int(size.height) * 2
            var worst = 0.0
            var worstAt = ""
            func compare(_ a: [Double], _ b: [Double], at: String) {
                let jump = zip(a, b).map { abs($0 - $1) }.max()!
                if jump > worst { worst = jump; worstAt = at }
            }
            // 两条对角线：渐变变化最快的地方。
            for i in 1..<min(w, h) {
                compare(hi(i - 1, i - 1), hi(i, i), at: "diag tl (\(i),\(i))")
                compare(hi(w - i, h - i), hi(w - i - 1, h - i - 1), at: "diag br (\(w - i),\(h - i))")
            }
            for x in 1..<w { compare(hi(x - 1, 2), hi(x, 2), at: "top (\(x),2)"); compare(hi(x - 1, h - 3), hi(x, h - 3), at: "bottom (\(x),\(h - 3))") }
            for y in 1..<h { compare(hi(2, y - 1), hi(2, y), at: "left (2,\(y))"); compare(hi(w - 3, y - 1), hi(w - 3, y), at: "right (\(w - 3),\(y))") }
            #expect(worst <= 6, "\(style.backdrop) 2 倍下最大跳变 \(worst) @ \(worstAt)")
            // 同一位置在 1 倍与 2 倍下的取色应当一致（角上、中间）。
            let lo = try rendered(GlassSurfaceLayers(style: withoutBackdrop(style)), size: size)
            for (x, y) in [(12, 12), (186, 212), (360, 412)] {
                let a = lo(x, y), b = hi(x * 2 + 1, y * 2 + 1)
                #expect(zip(a, b).map { abs($0 - $1) }.max()! <= 3, "1 倍 \(a) 与 2 倍 \(b) 在 (\(x),\(y)) 不一致")
            }
        }
    }

    /// 像素测试只验渐变和底色的算法：材质由系统在窗口合成时才画，离屏的 ImageRenderer 只会把它画成一块平灰，
    /// 所以这里去掉材质；材质本身由真实窗口截图对照。
    private func withoutBackdrop(_ style: GlassSurfaceStyle) -> GlassSurfaceStyle {
        GlassSurfaceStyle(backdrop: .none, baseColor: style.baseColor, baseOpacity: style.baseOpacity, glows: style.glows)
    }
}
