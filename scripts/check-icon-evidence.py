#!/usr/bin/env python3
"""核对 B 图标真实证据的文件尺寸与 harness 状态，不判断像素级美观。"""
from pathlib import Path
import hashlib
import json
import struct
import sys
import zlib

if len(sys.argv) != 2:
    raise SystemExit("usage: check-icon-evidence.py <evidence-dir>")
OUT = Path(sys.argv[1]).resolve()
FAILURES = []
PASSES = 0


def check(name, ok, detail=""):
    global PASSES
    if ok:
        PASSES += 1
    else:
        FAILURES.append(name)
    print(f"[{'PASS' if ok else 'FAIL'}] {name}" + (f" | {detail}" if detail else ""))


def png_size(path):
    if not path.is_file():
        return None
    data = path.read_bytes()
    if data[:8] != b"\x89PNG\r\n\x1a\n" or data[12:16] != b"IHDR":
        return None
    return struct.unpack(">II", data[16:24])


def png_stats(path, sample_step=4):
    """8-bit RGB/RGBA 非交错 PNG 的亮度/透明度统计（纯 Python，不依赖 PIL）：(mean_luma, max_alpha, luma_range)。
    用来抓“尺寸对但内容是空白”的截图——显示器休眠时 CGWindowListCreateImage 会返回全透明图，尺寸检查看不出来。"""
    if not path.is_file():
        return None
    data = path.read_bytes()
    if data[:8] != b"\x89PNG\r\n\x1a\n":
        return None
    pos, idat, width, height, color_type = 8, bytearray(), 0, 0, None
    while pos + 8 <= len(data):
        length, kind = struct.unpack(">I4s", data[pos:pos + 8])
        chunk = data[pos + 8:pos + 8 + length]
        if kind == b"IHDR":
            width, height, depth, color_type, _, _, interlace = struct.unpack(">IIBBBBB", chunk)
            if depth != 8 or interlace != 0 or color_type not in (2, 6):
                return None
        elif kind == b"IDAT":
            idat += chunk
        elif kind == b"IEND":
            break
        pos += 12 + length
    channels = 4 if color_type == 6 else 3
    bpp = channels
    stride = width * bpp
    raw = zlib.decompress(bytes(idat))
    prev = bytearray(stride)
    lumas, alphas = [], []
    for y in range(height):
        row = bytearray(raw[y * (stride + 1) + 1:(y + 1) * (stride + 1)])
        ftype = raw[y * (stride + 1)]
        if ftype == 1:
            for i in range(bpp, stride):
                row[i] = (row[i] + row[i - bpp]) & 255
        elif ftype == 2:
            for i in range(stride):
                row[i] = (row[i] + prev[i]) & 255
        elif ftype == 3:
            for i in range(stride):
                left = row[i - bpp] if i >= bpp else 0
                row[i] = (row[i] + ((left + prev[i]) >> 1)) & 255
        elif ftype == 4:
            for i in range(stride):
                a = row[i - bpp] if i >= bpp else 0
                b = prev[i]
                c = prev[i - bpp] if i >= bpp else 0
                p = a + b - c
                pa, pb, pc = abs(p - a), abs(p - b), abs(p - c)
                pred = a if (pa <= pb and pa <= pc) else (b if pb <= pc else c)
                row[i] = (row[i] + pred) & 255
        if y % sample_step == 0:
            for x in range(0, width, sample_step):
                o = x * bpp
                lumas.append(0.299 * row[o] + 0.587 * row[o + 1] + 0.114 * row[o + 2])
                alphas.append(row[o + 3] if channels == 4 else 255)
        prev = row
    if not lumas:
        return None
    return (sum(lumas) / len(lumas), max(alphas), max(lumas) - min(lumas))


def sha256(path):
    return hashlib.sha256(path.read_bytes()).hexdigest() if path.is_file() else "missing"


def check_hash(name, path, expected):
    actual = sha256(path)
    check(name, bool(expected) and actual == expected, f"actual={actual} expected={expected}")


scenes = [
    "gallery-connected", "gallery-offline", "gallery-error", "gallery-unconfigured", "gallery-disabled", "gallery-stale",
    "feishu-detail", "feishu-detail-error", "agent-detail-offline", "route-selected", "route-unselected", "route-offline",
]
manifest_path = OUT / "manifest.json"
check("harness manifest exists", manifest_path.is_file())
manifest = json.loads(manifest_path.read_text(encoding="utf-8")) if manifest_path.is_file() else {}
records = {r.get("scene"): r for r in manifest.get("scenes", [])}
check("production icon size is 28pt", manifest.get("productionIconSize") == 28)
check("harness did not launch app or contact daemon", manifest.get("appLaunched") is False and manifest.get("daemonContacted") is False)
check("source tree recorded", len(manifest.get("sourceTree", "")) == 40)
# 证据要能追溯到确切源码：要么工作区干净（sourceTree 即可复现），要么记录了含未跟踪文件的 worktree 指纹。
fingerprint = str(manifest.get("sourceWorktreeFingerprint", ""))
if manifest.get("sourceDirty") is False:
    check("evidence source is clean", True)
else:
    check("evidence source is dirty but worktree fingerprint recorded", len(fingerprint) == 64 and all(c in "0123456789abcdef" for c in fingerprint), f"fingerprint={fingerprint[:16]}…")
    print(f"[WARN] evidence was captured in a dirty (pre-commit) worktree: manifest.sourceDirty=true, sourceTree {manifest.get('sourceTree')} excludes untracked files; trace via sourceWorktreeFingerprint. This flag is recorded in the evidence and does not clear after commit.")
check("Feishu source fingerprint", manifest.get("feishuSHA256") == "a99925e6db13b5a72c64dde7ec4d9b63b8af6d84ec2e5fd2e7c975d00a519c3c")
check("App icon source fingerprint", manifest.get("appIconSHA256") == "90902294ad75ea07a9435cbe0860a8757efcfb47a1ee60974e625788348a88f3")
expected_agent_hashes = {
    "cindy": "bd2ba6074d010fc0682ebbd3a812a5d914a062401fd7e7423e518d5c15637989",
    "claude-code": "c7b5642f810adfba78781592d9dec18d7eb376c7ebf403c4d882fb9d39f65408",
    "codex": "20e104394082ee2d501a2bd118ec36b8ae8bcf75c8ab5dee51c3a361e34f6837",
    "dsh": "12064ff340e65872715cb18e56cfa9d3afe294fed98c81807d39e230a030d972",
}
actual_agent_hashes = manifest.get("agentIconSHA256", {})
check("Agent icon mapping covers exactly four normalized clients", set(actual_agent_hashes) == set(expected_agent_hashes) and manifest.get("agentIconMapping") == "ClientView.name")
for client_name, expected_hash in expected_agent_hashes.items():
    check(f"{client_name} runtime resource fingerprint", actual_agent_hashes.get(client_name) == expected_hash, f"actual={actual_agent_hashes.get(client_name)} expected={expected_hash}")
check("Cindy official source and user-reference boundaries recorded", manifest.get("cindyAvatarSourcePixels") == 1024 and manifest.get("cindyAvatarSourceBytes") == 1542691 and manifest.get("cindyUserReferenceSHA256") == "c749f73fadba8a0022c9cb67ea5f14197790b25c833c3ca319d457d1484b76c6" and str(manifest.get("cindySmallSizeReview", "")).startswith("DONE"))
observations_path = OUT.parent / "visual-observations.json"
observations = json.loads(observations_path.read_text(encoding="utf-8")) if observations_path.is_file() else {}
check("small-size review recorded in visual-observations.json (16pt and 28pt compared)", "cindy-before-after/cindy-16pt-dark-window-x8.png" in observations.get("images", {}) and "cindy-before-after/cindy-28pt-dark-window-x8.png" in observations.get("images", {}) and observations.get("evidenceFinishedAt") == manifest.get("finishedAt"))
for scene in scenes:
    path = OUT / f"{scene}.png"
    record = records.get(scene, {})
    scale = float(record.get("scale", manifest.get("screenScale", 1)))
    expected = (int(760 * scale), int(520 * scale))
    check(f"{scene} native pixels", png_size(path) == expected, f"actual={png_size(path)} expected={expected}")
    check(f"{scene} point size", record.get("pointWidth") == 760 and record.get("pointHeight") == 520)
    check_hash(f"{scene} PNG hash", path, record.get("sha256"))
    stats = png_stats(path)
    check(f"{scene} capture has content (not blank)", stats is not None and stats[1] > 0 and stats[2] > 40, f"meanLuma={stats[0]:.1f} maxAlpha={stats[1]} lumaRange={stats[2]:.0f}" if stats else "unreadable")

for name in ["dark", "light"]:
    record = records.get(f"icon-matrix-{name}", {})
    scale = float(record.get("scale", manifest.get("screenScale", 1)))
    native = OUT / f"icon-matrix-{name}-window.png"
    check(f"matrix {name} native window", png_size(native) == (int(760 * scale), int(640 * scale)))
    check_hash(f"matrix {name} native hash", native, record.get("sha256"))
    stats = png_stats(native)
    check(f"matrix {name} native capture has content (not blank)", stats is not None and stats[1] > 0 and stats[2] > 40, f"meanLuma={stats[0]:.1f} maxAlpha={stats[1]} lumaRange={stats[2]:.0f}" if stats else "unreadable")
    one = OUT / f"icon-matrix-{name}-1x.png"
    two = OUT / f"icon-matrix-{name}-2x.png"
    check(f"matrix {name} native point size", png_size(native) == (int(record.get("pointWidth", 0) * scale), int(record.get("pointHeight", 0) * scale)))
    # 640 高才能完整容纳 28pt 状态行（正常／离线／选中／禁用／错误）；500 时状态行会被裁掉。
    check(f"matrix {name} frame tall enough for 28pt state row", record.get("pointHeight") == 640 and record.get("pointWidth") == 760)
    check(f"matrix {name} 1x", png_size(one) == (760, 640))
    check(f"matrix {name} 2x", png_size(two) == (1520, 1280))
    check(f"matrix {name} 1x recorded size", record.get("width1x") == 760 and record.get("height1x") == 640)
    check(f"matrix {name} 2x recorded size", record.get("width2x") == 1520 and record.get("height2x") == 1280)
    check_hash(f"matrix {name} 1x hash", one, record.get("sha2561x"))
    check_hash(f"matrix {name} 2x hash", two, record.get("sha2562x"))
    check(f"matrix {name} method boundary", "layer.render" in record.get("method1x", "") and "layer.render" in record.get("method2x", ""))

cindy = "cli_01JDQ8Z6V7W3X4Y5Z6A7B8C9D0"
codex = "cli_01JDQ8Z6V7W3X4Y5Z6A7B8C9E1"
check("route selected is actually selected", records.get("route-selected", {}).get("selectedAgentID") == cindy
      and cindy in str(records.get("route-selected", {}).get("selectedEndpoint")))
check("route unselected is clear", records.get("route-unselected", {}).get("selectedAgentID") is None
      and records.get("route-unselected", {}).get("selectedEndpoint") is None)
check("route offline uses offline Codex", records.get("route-offline", {}).get("selectedAgentID") == codex
      and records.get("route-offline", {}).get("codexOnline") is False)
check("gallery offline dims agent icons", set(records.get("gallery-offline", {}).get("galleryDimmed", [])) >= {"Cindy", "Codex"})
check("gallery error fixture", records.get("gallery-error", {}).get("feishuStatus") == "error")
check("gallery unconfigured fixture", records.get("gallery-unconfigured", {}).get("feishuStatus") == "unconfigured")
check("gallery stale is stale", records.get("gallery-stale", {}).get("stale") is True)
check("disabled scene scrolled to rows", records.get("gallery-disabled", {}).get("scroll") == "bottom")
for scene in scenes:
    if scene != "gallery-disabled":
        check(f"{scene} starts at top (no inherited scroll)", records.get(scene, {}).get("scroll") == "top")
for scene in ["feishu-detail", "feishu-detail-error"]:
    check(f"{scene} opened and at top", records.get(scene, {}).get("detail") == "feishu" and records.get(scene, {}).get("scroll") == "top")
check("offline agent detail opened", records.get("agent-detail-offline", {}).get("detail") == "agent:" + cindy
      and records.get("agent-detail-offline", {}).get("cindyOnline") is False)

app_metadata_path = OUT / "app-icon/app-icon-metadata.json"
app = json.loads(app_metadata_path.read_text(encoding="utf-8")) if app_metadata_path.is_file() else {}
check("NSWorkspace metadata has AppIcon", app.get("CFBundleIconFile") == "AppIcon")
check("App remains LSUIElement", app.get("LSUIElement") is True)
for size in [16, 32, 64, 128, 256, 512]:
    path = OUT / f"app-icon/app-icon-{size}.png"
    check(f"App icon {size}px", png_size(path) == (size, size))
    entry = next((f for f in app.get("files", []) if f.get("file") == f"app-icon-{size}.png"), {})
    check_hash(f"App icon {size}px SHA-256", path, entry.get("sha256"))

html_manifest_path = OUT / "html/html-scenes.json"
html_manifest = json.loads(html_manifest_path.read_text(encoding="utf-8")) if html_manifest_path.is_file() else {}
check("HTML and App harness share design hash", html_manifest.get("designCurrentHash") == manifest.get("designCurrentHash"))
for scene in ["settings-connectors", "settings-agents", "settings-agents-routing"]:
    path = OUT / f"html/current/{scene}.settings.png"
    check(f"current HTML {scene}", png_size(path) == (760, 520))

# Cindy 前后对比：用旧 mark-dark 跑出来的“前”必须真的是旧图，并且和生产组件截图同尺寸。
BA = OUT.parent / "cindy-before-after"
before_manifest_path = BA / "before-e004e21-mark-dark/manifest.json"
before_manifest = json.loads(before_manifest_path.read_text(encoding="utf-8")) if before_manifest_path.is_file() else {}
check("before/after comparison dir with README", (BA / "README.md").is_file())
check("before run used e004e21 mark-dark Cindy.png", before_manifest.get("agentIconSHA256", {}).get("cindy") == "6c3bd6ccb99b3b13ebe4fdc1a76635a8f737a3b1f2bb369aba5a7acbeb84037a")
check("before run did not launch app or contact daemon", before_manifest.get("appLaunched") is False and before_manifest.get("daemonContacted") is False)
before_records = {r.get("scene"): r for r in before_manifest.get("scenes", [])}
check("before run covers the same 14 harness entries", set(before_records) == set(records))
for scene in scenes:
    path = BA / f"before-e004e21-mark-dark/{scene}.png"
    check(f"before {scene} same 760x520 as after", png_size(path) == (760, 520) and before_records.get(scene, {}).get("pointWidth") == 760)
for name in ["cindy-row-dark-window-x4.png", "cindy-row-light-window-x4.png", "cindy-row-dark-offscreen-2x-x2.png", "cindy-16pt-dark-window-x8.png", "cindy-28pt-dark-window-x8.png", "cindy-state-row-x3.png"]:
    check(f"comparison image {name}", (BA / name).is_file() and png_size(BA / name) is not None)

# cua 交叉验证：按 pid 截 harness 自己的窗口，不是真实 App。
XC = OUT / "crosscheck"
cua = json.loads((XC / "cua-get_window_state.json").read_text(encoding="utf-8")) if (XC / "cua-get_window_state.json").is_file() else {}
def _find(o, key):
    if isinstance(o, dict):
        for k, v in o.items():
            if k == key:
                return v
            r = _find(v, key)
            if r is not None:
                return r
    elif isinstance(o, list):
        for v in o:
            r = _find(v, key)
            if r is not None:
                return r
    return None
check("crosscheck captured the harness process, not Loopback.app", _find(cua, "app_name") == "swiftpm-testing-helper" and _find(cua, "pid") not in (None, 95947), f"app_name={_find(cua, 'app_name')} pid={_find(cua, 'pid')}")
check("crosscheck screenshot is 760x552 @1x", _find(cua, "screenshot_width") == 760 and _find(cua, "screenshot_height") == 552 and _find(cua, "screenshot_scale") == 1.0)
check("crosscheck files present", (XC / "route-selected.cua-window.png").is_file() and (XC / "pixel-compare.txt").is_file())
compare_text = (XC / "pixel-compare.txt").read_text(encoding="utf-8") if (XC / "pixel-compare.txt").is_file() else ""
check("crosscheck cua vs evidence route-selected is pixel-identical", "cua vs 正式证据" in compare_text and "meanAbsDiff R=0.00 G=0.00 B=0.00" in compare_text.split("cua vs 正式证据", 1)[-1].splitlines()[0])

print(f"SUMMARY pass={PASSES} fail={len(FAILURES)}")
if FAILURES:
    sys.exit(1)
