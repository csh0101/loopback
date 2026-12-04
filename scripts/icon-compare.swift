#!/usr/bin/env swift
// 图标证据的派生工具：从真实截图裁一块、最近邻放大、把几张同尺寸图拼成前后对比。
// 只做像素搬运（最近邻，不插值、不改色），输出仍然是“截图的裁切”，不是新的渲染。
//
//   icon-compare crop-nn <in.png> <out.png> <x> <y> <w> <h> <scale>     左上角原点裁切，最近邻放大 scale 倍
//   icon-compare scan <in.png> <x> <y> <dx> <dy> <n>                     沿线采样 n 个像素（找图标边缘用），输出 x,y,hex
//   icon-compare stack <out.png> <title> <footer> <label>=<png> [...]     同宽图纵向叠加（前 / 后）
//   icon-compare side  <out.png> <title> <footer> <label>=<png> [...]     同高图横向并排
import AppKit

enum CompareError: Error { case badImage, badContext, badCrop, badWrite }

struct Bitmap {
    let width: Int
    let height: Int
    let ctx: CGContext

    init(url: URL) throws {
        guard let src = CGImageSourceCreateWithURL(url as CFURL, nil),
              let cg = CGImageSourceCreateImageAtIndex(src, 0, nil) else { throw CompareError.badImage }
        width = cg.width
        height = cg.height
        ctx = try Bitmap.makeContext(width: cg.width, height: cg.height)
        ctx.draw(cg, in: CGRect(x: 0, y: 0, width: cg.width, height: cg.height))
    }

    init(width: Int, height: Int, fill: (UInt8, UInt8, UInt8, UInt8)) throws {
        self.width = width
        self.height = height
        ctx = try Bitmap.makeContext(width: width, height: height)
        ctx.setFillColor(red: CGFloat(fill.0) / 255, green: CGFloat(fill.1) / 255, blue: CGFloat(fill.2) / 255, alpha: CGFloat(fill.3) / 255)
        ctx.fill(CGRect(x: 0, y: 0, width: width, height: height))
    }

    static func makeContext(width: Int, height: Int) throws -> CGContext {
        let space = CGColorSpace(name: CGColorSpace.sRGB)!
        let info = CGImageAlphaInfo.premultipliedLast.rawValue
        guard let c = CGContext(data: nil, width: width, height: height, bitsPerComponent: 8, bytesPerRow: width * 4, space: space, bitmapInfo: info) else {
            throw CompareError.badContext
        }
        return c
    }

    /// 裁切 + 最近邻放大。CGImage 的坐标以左上角为原点，和截图一致。
    func cropped(_ x: Int, _ y: Int, _ w: Int, _ h: Int, scale: Int) throws -> CGImage {
        guard let cg = ctx.makeImage(), let sub = cg.cropping(to: CGRect(x: x, y: y, width: w, height: h)) else { throw CompareError.badCrop }
        let outW: Int = w * scale
        let outH: Int = h * scale
        let out = try Bitmap.makeContext(width: outW, height: outH)
        out.interpolationQuality = .none
        out.draw(sub, in: CGRect(x: 0, y: 0, width: outW, height: outH))
        guard let img = out.makeImage() else { throw CompareError.badCrop }
        return img
    }

    /// x,y 以左上角为原点。draw(_:) 把图片正着画进上下文，缓冲第 0 行就是图片最上一行（makeImage 也按这个顺序输出）。
    func pixel(_ x: Int, _ y: Int) -> (Int, Int, Int, Int) {
        var p = [UInt8](repeating: 0, count: 4)
        let row = y
        if let data = ctx.data {
            let offset: Int = (row * width + x) * 4
            p.withUnsafeMutableBytes { buf in buf.baseAddress!.copyMemory(from: data.advanced(by: offset), byteCount: 4) }
        }
        return (Int(p[0]), Int(p[1]), Int(p[2]), Int(p[3]))
    }

    static func write(_ img: CGImage, _ url: URL) throws {
        guard let dest = CGImageDestinationCreateWithURL(url as CFURL, "public.png" as CFString, 1, nil) else { throw CompareError.badWrite }
        CGImageDestinationAddImage(dest, img, nil)
        guard CGImageDestinationFinalize(dest) else { throw CompareError.badWrite }
        print("wrote \(url.path) \(img.width)x\(img.height)")
    }
}

func text(_ s: String, size: CGFloat, weight: NSFont.Weight, color: NSColor) -> NSAttributedString {
    NSAttributedString(string: s, attributes: [.font: NSFont.systemFont(ofSize: size, weight: weight), .foregroundColor: color])
}

/// 按字符贪心折行（中文没有空格），每行宽度不超过 maxWidth；先按原字号，一行都放不下再整体缩字号。
func wrapLines(_ s: String, size: CGFloat, weight: NSFont.Weight, color: NSColor, maxWidth: CGFloat) -> [NSAttributedString] {
    var fontSize = size
    func width(_ t: String) -> CGFloat {
        CTLineGetTypographicBounds(CTLineCreateWithAttributedString(text(t, size: fontSize, weight: weight, color: color)), nil, nil, nil)
    }
    while fontSize > 11 && width("字") > maxWidth { fontSize -= 1 }
    var lines: [NSAttributedString] = []
    var current = ""
    for ch in s {
        let candidate = current + String(ch)
        if width(candidate) > maxWidth, !current.isEmpty {
            lines.append(text(current, size: fontSize, weight: weight, color: color))
            current = String(ch)
        } else {
            current = candidate
        }
    }
    if !current.isEmpty { lines.append(text(current, size: fontSize, weight: weight, color: color)) }
    return lines
}
let lineHeight: CGFloat = 22

/// top 是离画布顶部的像素数；CGContext 原点在左下，所以 y 要换算。
@discardableResult
func draw(_ ctx: CGContext, _ lines: [NSAttributedString], _ x: CGFloat, _ top: CGFloat, canvasH: Int) -> Int {
    var y = Int(top)
    for line in lines {
        let b = CTLineGetBoundsWithOptions(CTLineCreateWithAttributedString(line), [.useOpticalBounds])
        ctx.textPosition = CGPoint(x: x, y: CGFloat(canvasH) - CGFloat(y) - b.height)
        CTLineDraw(CTLineCreateWithAttributedString(line), ctx)
        y += Int(lineHeight)
    }
    return y
}

func loadImage(_ path: String) throws -> CGImage {
    guard let src = CGImageSourceCreateWithURL(URL(fileURLWithPath: path) as CFURL, nil),
          let cg = CGImageSourceCreateImageAtIndex(src, 0, nil) else { throw CompareError.badImage }
    return cg
}

let args = CommandLine.arguments
guard args.count > 2 else { print("usage: icon-compare crop-nn|scan|stack|side ..."); exit(2) }
let background: (UInt8, UInt8, UInt8, UInt8) = (24, 27, 31, 255)
let labelColor = NSColor(white: 0.85, alpha: 1)
let footerColor = NSColor(white: 0.65, alpha: 1)

switch args[1] {
case "crop-nn":
    guard args.count == 9 else { print("usage: icon-compare crop-nn <in.png> <out.png> <x> <y> <w> <h> <scale>"); exit(2) }
    let b = try Bitmap(url: URL(fileURLWithPath: args[2]))
    let x = Int(args[4])!, y = Int(args[5])!, w = Int(args[6])!, h = Int(args[7])!, scale = Int(args[8])!
    try Bitmap.write(try b.cropped(x, y, w, h, scale: scale), URL(fileURLWithPath: args[3]))

case "scan":
    guard args.count == 8 else { print("usage: icon-compare scan <in.png> <x> <y> <dx> <dy> <n>"); exit(2) }
    let b = try Bitmap(url: URL(fileURLWithPath: args[2]))
    let x = Int(args[3])!, y = Int(args[4])!, dx = Int(args[5])!, dy = Int(args[6])!, n = Int(args[7])!
    for i in 0..<n {
        let p = b.pixel(x + dx * i, y + dy * i)
        let hex = String(format: "#%02x%02x%02x", p.0, p.1, p.2)
        print("\(x + dx * i),\(y + dy * i) \(hex) a=\(p.3)")
    }

case "stack", "side":
    guard args.count >= 6 else { print("usage: icon-compare stack|side <out.png> <title> <footer> <label>=<png> [...]"); exit(2) }
    let outPath = args[2], title = args[3], footer = args[4]
    var items: [(String, CGImage)] = []
    for pair in args[5...] {
        let kv = pair.split(separator: "=", maxSplits: 1).map(String.init)
        items.append((kv[0], try loadImage(kv[1])))
    }
    let pad = 24, gap = 20, topMargin = 14
    let vertical = args[1] == "stack"
    let sumHeights: Int = items.reduce(0) { $0 + $1.1.height }
    let sumWidths: Int = items.reduce(0) { $0 + $1.1.width }
    let maxW: Int = items.map { $0.1.width }.max()!
    let maxH: Int = items.map { $0.1.height }.max()!
    let W: Int = vertical ? maxW + pad * 2 : sumWidths + pad * 2 + gap * (items.count - 1)
    let textW = CGFloat(W - pad * 2)
    let titleLines = title.isEmpty ? [] : wrapLines(title, size: 20, weight: .semibold, color: .white, maxWidth: textW)
    let footerLines = footer.isEmpty ? [] : wrapLines(footer, size: 13, weight: .regular, color: footerColor, maxWidth: textW)
    // 每张图的标签：stack 时按画布宽折行，side 时按该图宽度折行。
    let labelLines: [[NSAttributedString]] = items.map { item in
        let w = vertical ? textW : CGFloat(item.1.width)
        return wrapLines(item.0, size: 15, weight: .medium, color: labelColor, maxWidth: w)
    }
    let labelHeights = labelLines.map { $0.count * Int(lineHeight) + 8 }
    let tH = titleLines.isEmpty ? 0 : titleLines.count * Int(lineHeight) + 8
    let fH = footerLines.isEmpty ? 0 : footerLines.count * Int(lineHeight) + 16
    let H: Int
    if vertical {
        H = topMargin + tH + sumHeights + labelHeights.reduce(0, +) + gap * (items.count - 1) + fH + pad
    } else {
        H = topMargin + tH + labelHeights.max()! + maxH + fH + pad
    }
    let canvas = try Bitmap(width: W, height: H, fill: background)
    var y = draw(canvas.ctx, titleLines, CGFloat(pad), CGFloat(topMargin), canvasH: H)
    if vertical {
        for (i, item) in items.enumerated() {
            y = draw(canvas.ctx, labelLines[i], CGFloat(pad), CGFloat(y), canvasH: H)
            let rect = CGRect(x: pad, y: H - y - item.1.height, width: item.1.width, height: item.1.height)
            canvas.ctx.draw(item.1, in: rect)
            y += item.1.height + gap
        }
    } else {
        let imageTop = y + labelHeights.max()!
        var left = pad
        for (i, item) in items.enumerated() {
            _ = draw(canvas.ctx, labelLines[i], CGFloat(left), CGFloat(y), canvasH: H)
            let rect = CGRect(x: left, y: H - imageTop - item.1.height, width: item.1.width, height: item.1.height)
            canvas.ctx.draw(item.1, in: rect)
            left += item.1.width + gap
        }
    }
    if !footerLines.isEmpty { _ = draw(canvas.ctx, footerLines, CGFloat(pad), CGFloat(H - fH), canvasH: H) }
    try Bitmap.write(canvas.ctx.makeImage()!, URL(fileURLWithPath: outPath))

default:
    print("usage: icon-compare crop-nn|scan|stack|side ..."); exit(2)
}
