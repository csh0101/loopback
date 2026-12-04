#!/usr/bin/env python3
"""核对 B 图标真实证据的文件尺寸与 harness 状态，不判断像素级美观。"""
from pathlib import Path
import hashlib
import json
import struct
import sys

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
    "cindy": "6c3bd6ccb99b3b13ebe4fdc1a76635a8f737a3b1f2bb369aba5a7acbeb84037a",
    "claude-code": "c7b5642f810adfba78781592d9dec18d7eb376c7ebf403c4d882fb9d39f65408",
    "codex": "20e104394082ee2d501a2bd118ec36b8ae8bcf75c8ab5dee51c3a361e34f6837",
    "dsh": "12064ff340e65872715cb18e56cfa9d3afe294fed98c81807d39e230a030d972",
}
actual_agent_hashes = manifest.get("agentIconSHA256", {})
check("Agent icon mapping covers exactly four normalized clients", set(actual_agent_hashes) == set(expected_agent_hashes) and manifest.get("agentIconMapping") == "ClientView.name")
for client_name, expected_hash in expected_agent_hashes.items():
    check(f"{client_name} runtime resource fingerprint", actual_agent_hashes.get(client_name) == expected_hash, f"actual={actual_agent_hashes.get(client_name)} expected={expected_hash}")
for scene in scenes:
    path = OUT / f"{scene}.png"
    record = records.get(scene, {})
    scale = float(record.get("scale", manifest.get("screenScale", 1)))
    expected = (int(760 * scale), int(520 * scale))
    check(f"{scene} native pixels", png_size(path) == expected, f"actual={png_size(path)} expected={expected}")
    check(f"{scene} point size", record.get("pointWidth") == 760 and record.get("pointHeight") == 520)
    check_hash(f"{scene} PNG hash", path, record.get("sha256"))

for name in ["dark", "light"]:
    record = records.get(f"icon-matrix-{name}", {})
    scale = float(record.get("scale", manifest.get("screenScale", 1)))
    native = OUT / f"icon-matrix-{name}-window.png"
    check(f"matrix {name} native window", png_size(native) == (int(760 * scale), int(640 * scale)))
    check_hash(f"matrix {name} native hash", native, record.get("sha256"))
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

print(f"SUMMARY pass={PASSES} fail={len(FAILURES)}")
if FAILURES:
    sys.exit(1)
