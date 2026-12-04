#!/usr/bin/env python3
"""静态核对图标资源、尺寸、来源指纹与生产引用；不打开 App 或 GUI。"""
from pathlib import Path
import hashlib
import plistlib
import struct
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
FAILURES = []


def check(name, ok, detail=""):
    print(f"[{'PASS' if ok else 'FAIL'}] {name}" + (f" | {detail}" if detail else ""))
    if not ok:
        FAILURES.append(name)


def png_size(path):
    data = path.read_bytes()
    if data[:8] != b"\x89PNG\r\n\x1a\n" or data[12:16] != b"IHDR":
        return None
    return struct.unpack(">II", data[16:24])


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def bitmap_sha(path, output):
    # sips 的 PNG/iCCP 编码可随调用环境变化；BMP 摘要用于比较实际解码像素。
    proc = subprocess.run(["sips", "-s", "format", "bmp", str(path), "--out", str(output)], capture_output=True)
    return sha(output) if proc.returncode == 0 and output.is_file() else "render-failed"


master = ROOT / "app/Resources/AppIcon.png"
check("AppIcon master exists", master.is_file())
if master.is_file():
    check("AppIcon master is 1024x1024", png_size(master) == (1024, 1024), str(png_size(master)))
    check("AppIcon master SHA-256 matches approved B", sha(master) == "90902294ad75ea07a9435cbe0860a8757efcfb47a1ee60974e625788348a88f3")

expected = {
    "icon_16x16.png": 16,
    "icon_16x16@2x.png": 32,
    "icon_32x32.png": 32,
    "icon_32x32@2x.png": 64,
    "icon_128x128.png": 128,
    "icon_128x128@2x.png": 256,
    "icon_256x256.png": 256,
    "icon_256x256@2x.png": 512,
    "icon_512x512.png": 512,
    "icon_512x512@2x.png": 1024,
}
iconset = ROOT / "app/Resources/AppIcon.iconset"
check("AppIcon iconset has exactly 10 PNGs", {p.name for p in iconset.glob("*.png")} == set(expected))
for name, size in expected.items():
    path = iconset / name
    check(f"iconset {name}", path.is_file() and png_size(path) == (size, size), str(png_size(path) if path.is_file() else None))

if master.is_file():
    # 用同一主图重新派生到临时目录，再逐张比较，防止 iconset 与主稿或 B 方向脱节。
    with tempfile.TemporaryDirectory() as tmp:
        proc = subprocess.run([str(ROOT / "scripts/render-app-icon.sh"), str(master), tmp], capture_output=True)
        output = (proc.stderr or proc.stdout).decode("utf-8", errors="replace").strip()
        check("iconset can be regenerated", proc.returncode == 0 and not proc.stderr, output)
        if proc.returncode == 0:
            for name in expected:
                left = bitmap_sha(iconset / name, Path(tmp) / (name + ".committed.bmp"))
                right = bitmap_sha(Path(tmp) / name, Path(tmp) / (name + ".generated.bmp"))
                check(f"iconset derives from master {name}", left == right and left != "render-failed")

feishu = ROOT / "app/Sources/LoopbackApp/Resources/Brand/Feishu.png"
check("Feishu official PNG exists", feishu.is_file())
if feishu.is_file():
    check("Feishu source remains 700x700", png_size(feishu) == (700, 700), str(png_size(feishu)))
    digest = sha(feishu)
    check("Feishu source SHA-256 matches docs", digest == "a99925e6db13b5a72c64dde7ec4d9b63b8af6d84ec2e5fd2e7c975d00a519c3c", digest)

with (ROOT / "app/Resources/Info.plist").open("rb") as handle:
    plist = plistlib.load(handle)
check("CFBundleIconFile=AppIcon", plist.get("CFBundleIconFile") == "AppIcon")
check("LSUIElement remains true", plist.get("LSUIElement") is True)

package = (ROOT / "app/Package.swift").read_text(encoding="utf-8")
check("SwiftPM copies Brand resources", '.copy("Resources/Brand")' in package)
icon_source = (ROOT / "app/Sources/LoopbackApp/Settings/SettingsConnectorIcon.swift").read_text(encoding="utf-8")
check("Brand image loads from Bundle.module", "Bundle.module" in icon_source and 'subdirectory: "Brand"' in icon_source)
check("Dynamic letter icons remain", "struct SettingsLetterIcon" in icon_source and "item.letter" in icon_source)
connectors = (ROOT / "app/Sources/LoopbackApp/Settings/SettingsConnectorsView.swift").read_text(encoding="utf-8")
route = (ROOT / "app/Sources/LoopbackApp/Settings/SettingsRouteGraphView.swift").read_text(encoding="utf-8")
check("Gallery and Feishu detail use B icons", "SettingsConnectorItemIcon(item: item)" in connectors and "SettingsFeishuIcon()" in connectors)
check("Feishu route uses brand icon", "source.type == .feishu" in route and "SettingsFeishuIcon()" in route)
shell = (ROOT / "app/Sources/LoopbackApp/Shell/ShellIcon.swift").read_text(encoding="utf-8")
check("Menu bar icon stays independent", "BrandResources" not in shell and "AppIcon" not in shell and "image.isTemplate = true" in shell)
build = (ROOT / "scripts/build-app.sh").read_text(encoding="utf-8")
check("Build emits AppIcon.icns and resource bundle", "iconutil --convert icns" in build and "Loopback_LoopbackApp.bundle" in build)
svg = (ROOT / "app/Resources/AppIcon.svg").read_text(encoding="utf-8")
check("Editable B source is production-marked", "approved direction B" in svg and "REVIEW ONLY" not in svg)
check("Editable B SVG SHA-256", sha(ROOT / "app/Resources/AppIcon.svg") == "6254ad28beaa884ea39a19b37c7ccc9a875ebc911f8ded010be3b6d141938116")
assets_doc = (ROOT / "docs/ASSETS.md").read_text(encoding="utf-8")
check("Official source and personal-use boundary documented", "https://www.larksuite.com/" in assets_doc and "个人自用、非商业" in assets_doc and "9b87226605154fb7b8141a9c94de22e9" in assets_doc)

print(f"SUMMARY fail={len(FAILURES)}")
if FAILURES:
    sys.exit(1)
