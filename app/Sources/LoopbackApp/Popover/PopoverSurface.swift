import SwiftUI

/// 原型里 Popover 与设置窗口的底（`.pop` / `.win` 的 `--pop-bg`，index.html:128）和面板、确认框的底
/// （`.sheet` / `.confirm .box` 的 `--sheet-bg`，index.html:129）。两者都是「一层半透明底色 + 几层椭圆径向渐变」，
/// 这里把 CSS 的数值按原样搬过来：Popover、面板、确认框、设置窗口共用这一份，不在各自的包里再画背景。
struct GlassSurfaceStyle: Equatable {
    /// CSS `radial-gradient(Rx% Ry% at X% Y%, <color>, transparent T%)` 的一层。
    struct Glow: Equatable {
        var color: Color
        /// 椭圆中心（`at X% Y%`）。
        var center: UnitPoint
        /// 椭圆的水平、竖直半径，按宽、高的比例（`Rx% Ry%`）。
        var radiusX: CGFloat
        var radiusY: CGFloat
        /// 颜色到此处完全透明（stop 位置 `T%`，按半径的比例）。
        var fade: CGFloat
    }

    /// 元素自己有没有 `backdrop-filter`：原型只有 `.pop` / `.win` 有，糊的是窗口后面的桌面。
    enum Backdrop: Equatable { case none, window }

    var backdrop: Backdrop
    var baseColor: Color
    var baseOpacity: Double
    /// 从下往上叠的渐变层。CSS 的 `background-image` 列表先写的在上层，这里按叠放顺序倒过来写。
    var glows: [Glow]

    var base: Color { baseColor.opacity(baseOpacity) }

    /// `--pop-bg`：底色 rgba(18,18,26,0.66)；蓝在左上，橙、红在右下。
    static let popover = GlassSurfaceStyle(
        backdrop: .window,
        baseColor: Color(red: 18 / 255, green: 18 / 255, blue: 26 / 255),
        baseOpacity: 0.66,
        glows: [
            Glow(color: Color(red: 255 / 255, green: 70 / 255, blue: 110 / 255).opacity(0.38),
                 center: .bottomTrailing, radiusX: 0.95, radiusY: 0.65, fade: 0.72),
            Glow(color: Color(red: 255 / 255, green: 150 / 255, blue: 40 / 255).opacity(0.28),
                 center: .bottomTrailing, radiusX: 1.10, radiusY: 0.70, fade: 0.60),
            Glow(color: Color(red: 92 / 255, green: 120 / 255, blue: 255 / 255).opacity(0.28),
                 center: .topLeading, radiusX: 1.20, radiusY: 0.70, fade: 0.60),
        ])

    /// `--sheet-bg`：底色 rgba(28,28,40,0.94)；蓝在左上，红在右下。面板和确认框底下是已经糊过的 Popover / 设置窗口，
    /// 原型的 `backdrop-filter: blur(30px)` 透过 0.94 的底色几乎看不出来，所以不再单独加材质。
    static let sheet = GlassSurfaceStyle(
        backdrop: .none,
        baseColor: Color(red: 28 / 255, green: 28 / 255, blue: 40 / 255),
        baseOpacity: 0.94,
        glows: [
            Glow(color: Color(red: 255 / 255, green: 70 / 255, blue: 110 / 255).opacity(0.26),
                 center: .bottomTrailing, radiusX: 0.95, radiusY: 0.65, fade: 0.72),
            Glow(color: Color(red: 92 / 255, green: 120 / 255, blue: 255 / 255).opacity(0.20),
                 center: .topLeading, radiusX: 1.20, radiusY: 0.80, fade: 0.60),
        ])

    /// §11.11「增强对比度」：底色提到几乎不透明、去掉彩色，文字下面是一块均匀的深色，对比度只会比原型高。
    func increasedContrast() -> GlassSurfaceStyle {
        GlassSurfaceStyle(backdrop: backdrop, baseColor: baseColor, baseOpacity: min(1, baseOpacity + 0.3), glows: [])
    }

    /// 按当前「增强对比度」设置选出实际要画的样式。
    func resolved(_ contrast: ColorSchemeContrast) -> GlassSurfaceStyle {
        contrast == .increased ? increasedContrast() : self
    }
}

/// 把 `GlassSurfaceStyle` 画出来：底色，再从下往上叠每层椭圆渐变；`backdrop == .window` 时最底下放一层系统材质
/// （原型 `.pop` / `.win` 的 `backdrop-filter: saturate(200%) blur(48px)`）。「增强对比度」从环境里读。
struct GlassSurfaceBackground: View {
    let style: GlassSurfaceStyle
    @Environment(\.colorSchemeContrast) private var contrast

    var body: some View {
        GlassSurfaceLayers(style: style.resolved(contrast))
    }
}

/// 只负责画：已经按无障碍设置选好的样式，不再读环境。
struct GlassSurfaceLayers: View {
    let style: GlassSurfaceStyle

    var body: some View {
        GeometryReader { geo in
            let width = max(1, geo.size.width), height = max(1, geo.size.height)
            ZStack {
                style.base
                // CSS 的椭圆 `Rx% Ry%`：SwiftUI 只有圆形 RadialGradient，用一个半径为 `radius` 的圆按
                // (Rx·W/radius, Ry·H/radius) 缩放得到，stop 位置不变。`radius` 取两条半轴里较短的那条，两个缩放比都 ≥ 1，
                // 缩放后源矩形盖住整个框；框里能看到的只有圆自己到 transparent stop 的过渡，源矩形的边不会截出硬边。
                // （缩放比小于 1 时源矩形缩小，确认框、短面板和拉宽的设置窗口里会截出一条横线，见 PopoverSurfaceTests。）
                ForEach(Array(style.glows.enumerated()), id: \.offset) { _, glow in
                    let radiusX = glow.radiusX * width, radiusY = glow.radiusY * height
                    let radius = max(1, min(radiusX, radiusY))
                    Rectangle()
                        .fill(RadialGradient(stops: [.init(color: glow.color, location: 0),
                                                   .init(color: glow.color.opacity(0), location: glow.fade)],
                                             center: glow.center, startRadius: 0, endRadius: radius))
                        .scaleEffect(x: radiusX / radius, y: radiusY / radius, anchor: glow.center)
                }
            }
        }
        .background {
            if style.backdrop == .window {
                Rectangle().fill(.ultraThinMaterial)
            }
        }
    }
}
