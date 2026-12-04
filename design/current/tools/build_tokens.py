#!/usr/bin/env python3
"""Build design/current tokens from the Swift values used by the client.

The values are deliberately tied to source locations. validate-design-current.py
checks both the generated CSS and the source lines, so a later Swift change
cannot silently leave the editable snapshot behind.
"""
from __future__ import annotations

import json
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
OUT = Path(__file__).resolve().parents[1]
COMMIT = "09d01b80f07af761d22490224c2311bb1764502c"

THEME = "app/Sources/LoopbackApp/Popover/PopoverTheme.swift"
SURFACE = "app/Sources/LoopbackApp/Popover/PopoverSurface.swift"
SHEETS = "app/Sources/LoopbackApp/Popover/PopoverSheetViews.swift"
ROUTE = "app/Sources/LoopbackApp/Settings/SettingsRouteGraphView.swift"
SETTINGS_THEME = "app/Sources/LoopbackApp/Settings/SettingsTheme.swift"
SETTINGS_WINDOW = "app/Sources/LoopbackApp/Shell/SettingsWindowController.swift"
CONTROLLER = "app/Sources/LoopbackApp/Popover/PopoverController.swift"
TOAST = "app/Sources/LoopbackApp/Notifications/NotificationToastOverlay.swift"
LIST = "app/Sources/LoopbackApp/Popover/PopoverListView.swift"
ROOTVIEW = "app/Sources/LoopbackApp/Popover/PopoverRootView.swift"
STATUSBAR = "app/Sources/LoopbackApp/Shell/ShellStatusBarView.swift"
ICON = "app/Sources/LoopbackApp/Settings/SettingsConnectorIcon.swift"
INDEX = "index.html"


def src(path: str, line: int, contains: str, reference: bool = False) -> dict:
    return {"path": path, "line": line, "contains": contains, "reference": reference}


def token(name: str, value: str, css: str, sources: list[dict]) -> dict:
    return {"value": value, "css": css, "sources": sources}


T = {}


def add(name: str, value: str, css: str, *sources: dict) -> None:
    T[name] = token(name, value, css, list(sources))


# Palette (PopoverPalette.standard)
add("color.fg", "#F5F5F7", "--design-color-fg", src(THEME, 5, "var fg = Color(hex: 0xF5F5F7)"))
add("color.fg2", "#D6D6DC", "--design-color-fg2", src(THEME, 6, "var fg2 = Color(hex: 0xD6D6DC)"))
add("color.muted", "#A9A9B3", "--design-color-muted", src(THEME, 7, "var muted = Color(hex: 0xA9A9B3)"))
add("color.meta", "#8E8E98", "--design-color-meta", src(THEME, 8, "var meta = Color(hex: 0x8E8E98)"))
add("color.white", "#FFFFFF", "--design-color-white", src(THEME, 9, "Color.white.opacity(0.10)"))
add("opacity.sep", "0.10", "--design-opacity-sep", src(THEME, 9, "var sep = Color.white.opacity(0.10)"))
add("opacity.sepStrong", "0.20", "--design-opacity-sep-strong", src(THEME, 10, "var sepStrong = Color.white.opacity(0.20)"))
add("opacity.hover", "0.08", "--design-opacity-hover", src(THEME, 11, "var hover = Color.white.opacity(0.08)"))
add("opacity.press", "0.14", "--design-opacity-press", src(THEME, 12, "var press = Color.white.opacity(0.14)"))
add("opacity.groupBg", "0.07", "--design-opacity-group-bg", src(THEME, 13, "var groupBg = Color.white.opacity(0.07)"))
add("opacity.stale", "0.55", "--design-opacity-stale", src(ROOTVIEW, 37, ".opacity(controller.isStale ? 0.55 : 1)"))
add("color.accent", "#0071E3", "--design-color-accent", src(THEME, 14, "var accent = Color(hex: 0x0071E3)"))
add("color.accentText", "#6CB4FF", "--design-color-accent-text", src(THEME, 15, "var accentText = Color(hex: 0x6CB4FF)"))
add("color.accentHover", "#0077ED", "--design-color-accent-hover", src(THEME, 207, "state.hovered ? Color(hex: 0x0077ED) : palette.accent"))
add("color.accentTint", "rgba(41, 151, 255, 0.2)", "--design-color-accent-tint", src(THEME, 16, "Color(red: 41 / 255, green: 151 / 255, blue: 1).opacity(0.2)"))
add("color.selection", "rgba(0, 113, 227, 0.18)", "--design-color-selection", src(THEME, 17, "var selection = Color(hex: 0x0071E3).opacity(0.18)"))
add("color.warnDot", "#FFB340", "--design-color-warn-dot", src(THEME, 18, "var warnDot = Color(hex: 0xFFB340)"))
add("color.warnText", "#FFD60A", "--design-color-warn-text", src(THEME, 19, "var warnText = Color(hex: 0xFFD60A)"))
add("color.warnTint", "rgba(255, 179, 64, 0.12)", "--design-color-warn-tint", src("app/Sources/LoopbackApp/Settings/SettingsPagesView.swift", 84, "palette.warnDot.opacity(0.12)"))
add("color.successText", "#4ADE80", "--design-color-success-text", src(THEME, 20, "var successText = Color(hex: 0x4ADE80)"))
add("color.dangerText", "#FF7B7B", "--design-color-danger-text", src(THEME, 21, "var dangerText = Color(hex: 0xFF7B7B)"))
add("color.danger", "#DC2626", "--design-color-danger", src(THEME, 22, "var danger = Color(hex: 0xDC2626)"))
add("color.toastBg", "rgba(60, 58, 84, 0.95)", "--design-color-toast-bg", src(THEME, 23, "Color(red: 60 / 255, green: 58 / 255, blue: 84 / 255).opacity(0.95)"))
add("color.toastLink", "#64B5FF", "--design-color-toast-link", src(THEME, 24, "var toastLink = Color(hex: 0x64B5FF)"))
add("color.muted.increased", "#CFCFD6", "--design-color-muted-increased", src(THEME, 31, "p.muted = Color(hex: 0xCFCFD6)"))
add("color.meta.increased", "#B8B8C2", "--design-color-meta-increased", src(THEME, 32, "p.meta = Color(hex: 0xB8B8C2)"))
add("opacity.sep.increased", "0.28", "--design-opacity-sep-increased", src(THEME, 33, "p.sep = Color.white.opacity(0.28)"))
add("opacity.sepStrong.increased", "0.45", "--design-opacity-sep-strong-increased", src(THEME, 34, "p.sepStrong = Color.white.opacity(0.45)"))
add("color.accentText.increased", "#9CCBFF", "--design-color-accent-text-increased", src(THEME, 35, "p.accentText = Color(hex: 0x9CCBFF)"))
add("color.success", "#16A34A", "--design-color-success", src(SHEETS, 409, "choice.online ? Color(hex: 0x16A34A) : .clear"))
add("color.routeFlash", "#6CB4FF", "--design-color-route-flash", src(ROUTE, 84, ".fill(Color(hex: 0x6CB4FF))"))
add("color.notificationBackground", "#1C1C28", "--design-color-notification-background", src(TOAST, 196, "Color(hex: 0x1C1C28)"))
add("color.scrim", "rgba(0, 0, 0, 0.35)", "--design-color-scrim", src(ROOTVIEW, 44, "Color.black.opacity(0.35)"))
add("color.backdrop", "#141B27", "--design-color-backdrop", src(INDEX, 89, "--desk-bg: #141b27", True))

# Direction B connector cards: brand artwork stays unchanged; dynamic letters use the same light surface.
add("color.connectorCardTop", "#FFFFFF", "--design-color-connector-card-top", src(ICON, 28, "Color(hex: 0xFFFFFF)"))
add("color.connectorCardBottom", "#E8EDF5", "--design-color-connector-card-bottom", src(ICON, 28, "Color(hex: 0xE8EDF5)"))
add("color.connectorCardDimmedTop", "#D4D7DE", "--design-color-connector-card-dimmed-top", src(ICON, 27, "Color(hex: 0xD4D7DE)"))
add("color.connectorCardDimmedBottom", "#B9BEC8", "--design-color-connector-card-dimmed-bottom", src(ICON, 27, "Color(hex: 0xB9BEC8)"))
add("color.connectorGlyph", "#17243B", "--design-color-connector-glyph", src(ICON, 48, "0x17243B"))
add("color.connectorGlyphDimmed", "#5E6470", "--design-color-connector-glyph-dimmed", src(ICON, 48, "0x5E6470"))
add("color.connectorCardBorder", "rgba(23, 36, 59, 0.12)", "--design-color-connector-card-border", src(ICON, 33, "Color(hex: 0x17243B).opacity"))

# Metrics
add("popover.width", "372px", "--design-popover-width", src(THEME, 41, "static let width: CGFloat = 372"))
add("popover.height", "424px", "--design-popover-height", src(THEME, 42, "static let preferredHeight: CGFloat = 424"))
add("popover.screenInset", "48px", "--design-popover-screen-inset", src(THEME, 54, "available - 48"))
add("text.xs", "11px", "--design-text-xs", src(THEME, 43, "static let textXS: CGFloat = 11"))
add("text.sm", "12px", "--design-text-sm", src(THEME, 44, "static let textSM: CGFloat = 12"))
add("text.md", "13px", "--design-text-md", src(THEME, 45, "static let textMD: CGFloat = 13"))
add("text.lg", "15px", "--design-text-lg", src(THEME, 46, "static let textLG: CGFloat = 15"))
add("radius.sm", "10px", "--design-radius-sm", src(THEME, 47, "static let radiusSM: CGFloat = 10"))
add("radius.md", "14px", "--design-radius-md", src(THEME, 48, "static let radiusMD: CGFloat = 14"))
add("radius.lg", "22px", "--design-radius-lg", src(THEME, 49, "static let radiusLG: CGFloat = 22"))
add("text.connectorMulti", "10.5px", "--design-text-connector-multi", src(ICON, 14, "10.5 / 28"))
add("connector.iconSize", "28px", "--design-connector-icon-size", src(ICON, 11, "static let size: CGFloat = 28"))
add("radius.connectorIcon", "8px", "--design-radius-connector-icon", src(ICON, 12, "size * 8 / 28"))
add("motion.fast", "150ms", "--design-motion-fast", src(THEME, 57, "/// §11.10 motion: 150 / 220 ms"))
add("motion.base", "220ms", "--design-motion-base", src(THEME, 57, "/// §11.10 motion: 150 / 220 ms"))
add("motion.curve", "cubic-bezier(0.28, 0, 0.22, 1)", "--design-motion-curve", src(THEME, 59, "reduce ? nil : .timingCurve(0.28, 0, 0.22, 1"))
add("control.focusRingWidth", "3px", "--design-focus-ring-width", src(THEME, 123, "lineWidth: insetRing ? 2 : 3"))
add("control.focusInsetWidth", "2px", "--design-focus-inset-width", src(THEME, 123, "lineWidth: insetRing ? 2 : 3"))
add("control.buttonHeight", "24px", "--design-button-height", src(THEME, 188, ".frame(height: 24)"))
add("control.toolbarIconSize", "28px", "--design-toolbar-icon-size", src(THEME, 155, "var size: CGFloat = 28"))
add("row.fadeDuration", "260ms", "--design-row-fade-duration", src(CONTROLLER, 100, "var rowFadeDuration: Duration = .milliseconds(260)"))
add("toolbar.height", "44px", "--design-toolbar-height", src(LIST, 34, ".frame(height: 44)"))
add("statusbar.height", "30px", "--design-statusbar-height", src(STATUSBAR, 28, ".frame(height: 30)"))
add("row.minHeight", "60px", "--design-row-min-height", src(SHEETS, 96, ".frame(minHeight: 60)"))
add("row.contentMinHeight", "42px", "--design-row-content-min-height", src(LIST, 144, ".frame(maxWidth: .infinity, minHeight: 42"))
add("settings.width", "760px", "--design-settings-width", src(SETTINGS_WINDOW, 22, "NSSize(width: 760, height: 520)"))
add("settings.height", "520px", "--design-settings-height", src(SETTINGS_WINDOW, 22, "NSSize(width: 760, height: 520)"))
add("settings.minWidth", "720px", "--design-settings-min-width", src(SETTINGS_THEME, 7, "CGSize(width: 720, height: 480)"))
add("settings.minHeight", "480px", "--design-settings-min-height", src(SETTINGS_THEME, 7, "CGSize(width: 720, height: 480)"))
add("settings.sidebarWidth", "168px", "--design-settings-sidebar-width", src(SETTINGS_THEME, 8, "static let sidebarWidth: CGFloat = 168"))
add("settings.sidebarTint", "rgba(255, 255, 255, 0.04)", "--design-settings-sidebar-tint", src(SETTINGS_THEME, 10, "Color.white.opacity(0.04)"))
add("route.rowHeight", "40px", "--design-route-row-height", src(ROUTE, 98, "private let rowHeight: CGFloat = 40"))
add("route.bend", "40px", "--design-route-bend", src(ROUTE, 15, "static let bend: CGFloat = 40"))
add("route.dropTolerance", "28px", "--design-route-drop-tolerance", src(ROUTE, 16, "static let dropTolerance: CGFloat = 28"))
add("route.hitLineWidth", "14px", "--design-route-hit-line-width", src(ROUTE, 34, "static let hitLineWidth: CGFloat = 14"))
add("route.portSize", "14px", "--design-route-port-size", src(ROUTE, 257, ".frame(width: 14, height: 14)"))
add("route.agentChipHeight", "30px", "--design-route-agent-chip-height", src(ROUTE, 223, ".frame(height: 30)"))
add("notification.width", "320px", "--design-notification-width", src(TOAST, 14, "static let width: CGFloat = 320"))
add("notification.inset", "12px", "--design-notification-inset", src(TOAST, 15, "static let inset: CGFloat = 12"))
add("notification.riseDistance", "20px", "--design-notification-rise-distance", src(TOAST, 17, "static let riseDistance: CGFloat = 20"))
add("notification.animation", "220ms", "--design-notification-animation", src(TOAST, 18, "static let animationMilliseconds: Double = 220"))

# Glass surfaces. The CSS value is the same expression as the Swift static value.
add("surface.popover",
    "radial-gradient(120% 70% at 0% 0%, rgba(92, 120, 255, 0.28), transparent 60%), radial-gradient(110% 70% at 100% 100%, rgba(255, 150, 40, 0.28), transparent 60%), radial-gradient(95% 65% at 100% 100%, rgba(255, 70, 110, 0.38), transparent 72%), rgba(18, 18, 26, 0.66)",
    "--design-surface-popover",
    src(SURFACE, 31, "static let popover = GlassSurfaceStyle("),
    src(SURFACE, 34, "baseOpacity: 0.66"),
    src(SURFACE, 36, "Glow(color: Color(red: 255 / 255, green: 70 / 255, blue: 110 / 255).opacity(0.38)"),
    src(SURFACE, 38, "Glow(color: Color(red: 255 / 255, green: 150 / 255, blue: 40 / 255).opacity(0.28)"),
    src(SURFACE, 40, "Glow(color: Color(red: 92 / 255, green: 120 / 255, blue: 255 / 255).opacity(0.28)"))
add("surface.sheet",
    "radial-gradient(120% 80% at 0% 0%, rgba(92, 120, 255, 0.20), transparent 60%), radial-gradient(95% 65% at 100% 100%, rgba(255, 70, 110, 0.26), transparent 72%), rgba(28, 28, 40, 0.94)",
    "--design-surface-sheet",
    src(SURFACE, 46, "static let sheet = GlassSurfaceStyle("),
    src(SURFACE, 49, "baseOpacity: 0.94"),
    src(SURFACE, 51, "Glow(color: Color(red: 255 / 255, green: 70 / 255, blue: 110 / 255).opacity(0.26)"),
    src(SURFACE, 53, "Glow(color: Color(red: 92 / 255, green: 120 / 255, blue: 255 / 255).opacity(0.20)"))
add("surface.popover.increased", "rgba(18, 18, 26, 0.96)", "--design-surface-popover-increased",
    src(SURFACE, 58, "func increasedContrast() -> GlassSurfaceStyle"),
    src(SURFACE, 59, "baseOpacity: min(1, baseOpacity + 0.3), glows: []"))
add("surface.sheet.increased", "rgba(28, 28, 40, 1)", "--design-surface-sheet-increased",
    src(SURFACE, 58, "func increasedContrast() -> GlassSurfaceStyle"),
    src(SURFACE, 59, "baseOpacity: min(1, baseOpacity + 0.3), glows: []"))

# Historical prototype reference only. These are not used for the production canvas.
add("prototype.settings.width", "720px", "--design-prototype-settings-width", src(INDEX, 447, "width: min(720px, calc(100vw - 16px))", True))
add("prototype.settings.height", "520px", "--design-prototype-settings-height", src(INDEX, 447, "height: min(520px, calc(100vh - 44px))", True))
add("prototype.settings.sidebarWidth", "188px", "--design-prototype-settings-sidebar-width", src(INDEX, 449, "grid-template-columns: 188px 1fr", True))

DOCUMENT = {
    "schema": "loopback.design.tokens/1",
    "sourceCommit": COMMIT,
    "productionViewports": {
        "popover": {"width": 372, "height": 424},
        "settings": {"width": 760, "height": 520, "sidebarWidth": 168},
    },
    "prototypeReference": {
        "settings": {"width": 720, "height": 520, "sidebarWidth": 188},
        "note": "Historical index.html values only; never used on the production canvas.",
    },
    "tokens": T,
}


def main() -> None:
    (OUT / "tokens.json").write_text(json.dumps(DOCUMENT, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    lines = [
        "/* Generated by design/current/tools/build_tokens.py. Do not hand-edit. */",
        ":root {",
    ]
    for item in T.values():
        lines.append(f"  {item['css']}: {item['value']};")
    lines.extend(["}", ""])
    (OUT / "tokens.css").write_text("\n".join(lines), encoding="utf-8")
    print(f"wrote {len(T)} tokens to {OUT}")


if __name__ == "__main__":
    main()
