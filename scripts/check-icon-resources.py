#!/usr/bin/env python3
"""静态核对图标资源、尺寸、来源指纹与生产引用；不打开 App 或 GUI。"""
from pathlib import Path
import hashlib
import json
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

brand = ROOT / "app/Sources/LoopbackApp/Resources/Brand"
agent_assets_path = brand / "AgentAssets.json"
check("Agent icon source manifest exists", agent_assets_path.is_file())
expected_agents = {
    "cindy": ("Cindy.png", 1024, 1024, "bd2ba6074d010fc0682ebbd3a812a5d914a062401fd7e7423e518d5c15637989"),
    "claude-code": ("ClaudeCode.png", 338, 338, "c7b5642f810adfba78781592d9dec18d7eb376c7ebf403c4d882fb9d39f65408"),
    "codex": ("Codex.png", 180, 180, "20e104394082ee2d501a2bd118ec36b8ae8bcf75c8ab5dee51c3a361e34f6837"),
    "dsh": ("Dsh.png", 1024, 1024, "12064ff340e65872715cb18e56cfa9d3afe294fed98c81807d39e230a030d972"),
}
if agent_assets_path.is_file():
    agent_assets = json.loads(agent_assets_path.read_text(encoding="utf-8"))
    entries = {entry.get("normalizedClientName"): entry for entry in agent_assets.get("assets", [])}
    check("Agent manifest maps exactly the four normalized client names", set(entries) == set(expected_agents))
    check("Agent manifest uses ClientView.name, never display_name", agent_assets.get("mappingField") == "ClientView.name (normalized protocol client name; never display_name)")
    for client_name, (file_name, width, height, expected_sha) in expected_agents.items():
        entry = entries.get(client_name, {})
        path = brand / file_name
        check(f"{client_name} official PNG exists", path.is_file())
        check(f"{client_name} source remains {width}x{height}", path.is_file() and png_size(path) == (width, height), str(png_size(path) if path.is_file() else None))
        digest = sha(path) if path.is_file() else "missing"
        check(f"{client_name} SHA-256 matches pinned source", digest == expected_sha, digest)
        check(f"{client_name} manifest file/hash/dimensions agree", entry.get("file") == file_name and entry.get("sha256") == digest and (entry.get("width"), entry.get("height")) == (width, height))
        source = entry.get("source", {})
        license_info = entry.get("license", {})
        check(f"{client_name} source and usage boundary recorded", bool(source) and bool(license_info.get("notice")))
    cindy_source = entries.get("cindy", {}).get("source", {})
    cindy_license = entries.get("cindy", {}).get("license", {})
    cindy_path = brand / "Cindy.png"
    check("Cindy official avatar source and exact byte size", cindy_source.get("kind") == "official-repository" and cindy_source.get("project") == "makecindy/cindy" and cindy_source.get("commit") == "8457cd23932e1aa1ff59e932f00f135d82dd2018" and cindy_source.get("url") == "https://raw.githubusercontent.com/makecindy/cindy/8457cd23932e1aa1ff59e932f00f135d82dd2018/apps/desktop/resources/icon-master-1024.png" and cindy_source.get("encoding") == "PNG RGBA 8-bit" and cindy_path.is_file() and cindy_path.stat().st_size == 1542691 and entries.get("cindy", {}).get("bytes") == 1542691)
    check("Cindy mark-dark Apache attribution removed", not (brand / "Cindy-LICENSE.txt").exists() and cindy_license.get("spdx") is None and cindy_license.get("file") is None and cindy_license.get("notice") == "官方仓库固定 URL/commit 的原始资源；用户 60×60 图仅作对照基准；公开分发许可未核实，旧 mark-dark 的 Apache-2.0 文本不适用" and "mark-dark.png" not in agent_assets_path.read_text(encoding="utf-8"))
    cindy_preview = entries.get("cindy", {}).get("openDesignPreview", {})
    cindy_preview_path = ROOT / cindy_preview.get("file", "design/current/resources/cindy-opendesign-preview.png")
    check("Cindy OpenDesign preview is marked non-production", cindy_preview.get("role") == "OpenDesign preview only; not the production master" and cindy_preview.get("derivation") == "No re-encoding, upscaling or third-party mirror; official alternate indexed-color PNG")
    check("Cindy OpenDesign preview official source and bytes", cindy_preview.get("source", {}).get("commit") == "8457cd23932e1aa1ff59e932f00f135d82dd2018" and cindy_preview.get("source", {}).get("url") == "https://raw.githubusercontent.com/makecindy/cindy/8457cd23932e1aa1ff59e932f00f135d82dd2018/apps/mobile/assets/icon.png" and cindy_preview_path.is_file() and cindy_preview_path.stat().st_size == 504432 and png_size(cindy_preview_path) == (1024, 1024) and sha(cindy_preview_path) == "f954fa4b955bdb828f0c18745123175d9244f5a0337091ddf51e7922f08ecc42" and cindy_preview.get("sha256") == "f954fa4b955bdb828f0c18745123175d9244f5a0337091ddf51e7922f08ecc42" and cindy_preview.get("bytes") == 504432 and cindy_preview.get("width") == 1024 and cindy_preview.get("height") == 1024)
    check("Cindy production original remains distinct from preview", cindy_path.is_file() and cindy_path.stat().st_size == 1542691 and sha(cindy_path) == "bd2ba6074d010fc0682ebbd3a812a5d914a062401fd7e7423e518d5c15637989" and sha(cindy_path) != sha(cindy_preview_path))
    check("Claude general-product scope recorded explicitly", "not a Claude Code-specific icon" in entries.get("claude-code", {}).get("source", {}).get("assetScope", "") and entries.get("claude-code", {}).get("source", {}).get("url") == "https://claude.ai/images/claude_app_icon.png")
    check("OpenAI general-product scope recorded explicitly", "not a Codex-specific icon" in entries.get("codex", {}).get("source", {}).get("assetScope", "") and entries.get("codex", {}).get("source", {}).get("url") == "https://openai.com/apple-touch-icon.png")
    dsh_source = entries.get("dsh", {}).get("source", {})
    check("Dsh icon comes from verified DeepSeek-signed installer", dsh_source.get("bundleIdentifier") == "com.deepseek.dsh" and dsh_source.get("teamIdentifier") == "NAN929V4UM" and dsh_source.get("notarized") is True and dsh_source.get("installerSHA256") == "c3a594d8990e96fb440f5bb63d72414c42c3e27b691b8056822a71ee97816028")
    check("Dsh public-download uncertainty is explicit", dsh_source.get("publicDownloadURLConfirmed") is False)
    check("Brand directory contains only approved PNG resources", {p.name for p in brand.glob("*.png")} == {"Feishu.png", *{v[0] for v in expected_agents.values()}})

with (ROOT / "app/Resources/Info.plist").open("rb") as handle:
    plist = plistlib.load(handle)
check("CFBundleIconFile=AppIcon", plist.get("CFBundleIconFile") == "AppIcon")
check("LSUIElement remains true", plist.get("LSUIElement") is True)

package = (ROOT / "app/Package.swift").read_text(encoding="utf-8")
check("SwiftPM copies Brand resources", '.copy("Resources/Brand")' in package)
icon_source = (ROOT / "app/Sources/LoopbackApp/Settings/SettingsConnectorIcon.swift").read_text(encoding="utf-8")
check("Brand image loads from Bundle.module", "Bundle.module" in icon_source and 'subdirectory: "Brand"' in icon_source)
check("Agent brand icons load by normalized client name", "struct SettingsAgentBrandIcon" in icon_source and "BrandResources.agentImage(named: clientName)" in icon_source and "enum AgentBrandIconResource" in icon_source)
check("Unknown agents keep dynamic letter fallback", "struct SettingsLetterIcon" in icon_source and "SettingsLetterIcon(letter: fallbackLetter" in icon_source)
connectors = (ROOT / "app/Sources/LoopbackApp/Settings/SettingsConnectors.swift").read_text(encoding="utf-8")
routes = (ROOT / "app/Sources/LoopbackApp/Settings/SettingsRoutes.swift").read_text(encoding="utf-8")
check("Connector models carry ClientView.name", "clientName: client.name" in connectors and "clientName: client.name" in routes)
connectors = (ROOT / "app/Sources/LoopbackApp/Settings/SettingsConnectorsView.swift").read_text(encoding="utf-8")
agents = (ROOT / "app/Sources/LoopbackApp/Settings/SettingsAgentsView.swift").read_text(encoding="utf-8")
route = (ROOT / "app/Sources/LoopbackApp/Settings/SettingsRouteGraphView.swift").read_text(encoding="utf-8")
check("Gallery, pending, detail and routes use Agent brand icons", "SettingsConnectorItemIcon(item: item)" in connectors and "SettingsAgentBrandIcon(clientName: detail.clientName" in connectors and "SettingsAgentBrandIcon(clientName: row.clientName" in agents and "SettingsAgentBrandIcon(clientName: agent.clientName" in route)
check("Feishu detail and route keep existing brand icon", "SettingsFeishuIcon()" in connectors and "SettingsFeishuIcon()" in route)
shell = (ROOT / "app/Sources/LoopbackApp/Shell/ShellIcon.swift").read_text(encoding="utf-8")
check("Menu bar icon stays independent", "BrandResources" not in shell and "AppIcon" not in shell and "image.isTemplate = true" in shell)
build = (ROOT / "scripts/build-app.sh").read_text(encoding="utf-8")
main_source = (ROOT / "app/Sources/LoopbackApp/main.swift").read_text(encoding="utf-8")
check("Build emits AppIcon.icns and resource bundle", "iconutil --convert icns" in build and "Loopback_LoopbackApp.bundle" in build)
check("Build resource verification includes every Agent icon", "AgentBrandIconResource.allCases.allSatisfy" in main_source and "BrandResources.agentImage(named: $0.rawValue) != nil" in main_source)
svg = (ROOT / "app/Resources/AppIcon.svg").read_text(encoding="utf-8")
check("Editable B source is production-marked", "approved direction B" in svg and "REVIEW ONLY" not in svg)
check("Editable B SVG SHA-256", sha(ROOT / "app/Resources/AppIcon.svg") == "6254ad28beaa884ea39a19b37c7ccc9a875ebc911f8ded010be3b6d141938116")
assets_doc = (ROOT / "docs/ASSETS.md").read_text(encoding="utf-8")
check("Official source and personal-use boundary documented", "https://www.larksuite.com/" in assets_doc and "个人自用、非商业" in assets_doc and "9b87226605154fb7b8141a9c94de22e9" in assets_doc)
check("ASSETS documents all four Agent sources and limits", all(value in assets_doc for value in ["bd2ba6074d010fc0682ebbd3a812a5d914a062401fd7e7423e518d5c15637989", "c749f73fadba8a0022c9cb67ea5f14197790b25c833c3ca319d457d1484b76c6", "https://claude.ai/images/claude_app_icon.png", "https://openai.com/apple-touch-icon.png", "NAN929V4UM", "不是 Claude Code 专属", "不是 Codex 专属", "公开下载直链未确认", "公开分发许可未核实"]))
am039 = (ROOT / "design/current/changes/AM-039.md").read_text(encoding="utf-8")
check("AM-039 withdraws dynamic letters and records per-Agent status", "动态字母方案已按用户验收意见撤回" in am039 and all(name in am039 for name in ["cindy", "claude-code", "codex", "dsh"]) and "bd2ba6074d010fc0682ebbd3a812a5d914a062401fd7e7423e518d5c15637989" in am039 and "公开分发许可未核实" in am039)

print(f"SUMMARY fail={len(FAILURES)}")
if FAILURES:
    sys.exit(1)
