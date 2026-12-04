#!/usr/bin/env python3
"""Static validation for design/current.

This entry does not open a GUI, take screenshots, run swift build or call OpenDesign.
It checks the design source, token/source references, scene semantics, HTML/JS and the
change-package format. Use --bundle to emit one self-contained OpenDesign HTML file.
"""
from __future__ import annotations

import argparse
import base64
import hashlib
import json
import re
import struct
import subprocess
import sys
import tempfile
from html.parser import HTMLParser
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
DESIGN = ROOT / "design" / "current"
EXPECTED_COMMIT = "09d01b80f07af761d22490224c2311bb1764502c"
EXPECTED_SCENES = [
    "popover-list",
    "popover-detail-awaiting-review",
    "popover-sheet-snooze",
    "settings-connectors",
    "settings-agents",
    "settings-notifications",
    "popover-list-executor-offline",
    "popover-detail-rework",
    "popover-detail-third-party-unassigned",
    "popover-detail-artifact-missing",
    "popover-list-connection-not-running",
    "settings-agents-routing",
]
VIEWPORTS = {
    "popover": {"width": 372, "height": 424},
    "settings": {"width": 760, "height": 520, "sidebarWidth": 168},
}
PASSES = []
FAILURES = []
NOT_RUN = []


def record(name, ok, detail=""):
    (PASSES if ok else FAILURES).append(name)
    print(f"[{'PASS' if ok else 'FAIL'}] {name}" + (f" | {detail}" if detail else ""))


def skip(name, reason):
    NOT_RUN.append(name)
    print(f"[NOT_RUN] {name} | {reason}")


def load_json(path: Path):
    return json.loads(path.read_text(encoding="utf-8"))


def normalized(value):
    return re.sub(r"\s+", " ", str(value)).strip()


def source_contains(source):
    path = ROOT / source["path"]
    if not path.is_file():
        return False, f"missing source {source['path']}"
    lines = path.read_text(encoding="utf-8").splitlines()
    line = source["line"]
    if line < 1 or line > len(lines):
        return False, f"line out of range {source['path']}:{line}"
    return source["contains"] in lines[line - 1], f"{source['path']}:{line}"


def validate_tokens(head):
    tokens = load_json(DESIGN / "tokens.json")
    record("tokens schema", tokens.get("schema") == "loopback.design.tokens/1")
    record("tokens source commit", tokens.get("sourceCommit") == EXPECTED_COMMIT)
    record("tokens production viewports", tokens.get("productionViewports") == VIEWPORTS)
    entries = tokens.get("tokens", {})
    record("token count", len(entries) >= 70, f"{len(entries)} tokens")
    bad = []
    for name, entry in entries.items():
        if "value" not in entry or "css" not in entry or not entry.get("sources"):
            bad.append(f"{name}: missing value/css/sources")
            continue
        for source in entry["sources"]:
            ok, detail = source_contains(source)
            if not ok:
                bad.append(f"{name}: {detail} does not contain {source['contains']!r}")
    record("token source literals", not bad, "; ".join(bad[:8]))

    css = (DESIGN / "tokens.css").read_text(encoding="utf-8")
    declarations = dict(re.findall(r"(--design-[\w-]+)\s*:\s*([^;]+);", css))
    mismatches = []
    for name, entry in entries.items():
        actual = declarations.get(entry["css"])
        if actual is None:
            mismatches.append(f"{name}: missing {entry['css']}")
        elif normalized(actual) != normalized(entry["value"]):
            mismatches.append(f"{name}: {entry['css']} differs")
    record("tokens JSON/CSS values", not mismatches, "; ".join(mismatches[:8]))
    extra = sorted(set(declarations) - {e["css"] for e in entries.values()})
    record("tokens CSS has no undeclared values", not extra, ", ".join(extra[:8]))

    components = (DESIGN / "components.css").read_text(encoding="utf-8")
    used = set(re.findall(r"var\((--design-[\w-]+)\)", components))
    missing = sorted(used - set(declarations))
    record("components.css token references", not missing, ", ".join(missing[:8]))
    scrubbed = re.sub(r"rgba\(255,\s*255,\s*255,\s*var\(--design-opacity-[\w-]+\)\)", "TOKEN_WHITE", components)
    raw_colors = re.findall(r"#[0-9A-Fa-f]{3,8}\b|rgba?\((?!\s*255\s*,\s*255\s*,\s*255)[^)]*\)", scrubbed, re.I)
    record("components.css has no raw colors", not raw_colors, ", ".join(raw_colors[:8]))


def validate_states_and_scenes():
    states = load_json(DESIGN / "states" / "index.json")
    scenes = load_json(DESIGN / "scenes.json")
    record("states schema", states.get("schema") == "loopback.design.states/1")
    record("states source commit", states.get("sourceCommit") == EXPECTED_COMMIT)
    record("scene IDs exact and ordered", [s["id"] for s in scenes["scenes"]] == EXPECTED_SCENES)
    record("all 12 scenes required", all(s.get("required") is True for s in scenes["scenes"]))
    record("scenes production viewports", scenes.get("productionViewports") == VIEWPORTS)
    record("states contain exact scene set", set(states["scenes"]) == set(EXPECTED_SCENES))

    expected_js = ("// Generated from index.json by the design snapshot tooling.\n"
                   "globalThis.DESIGN_STATES = " + json.dumps(states, ensure_ascii=False, indent=2) + ";\n"
                   'if (typeof module === "object" && module.exports) module.exports = globalThis.DESIGN_STATES;\n')
    record("states JS matches JSON", (DESIGN / "states" / "index.js").read_text(encoding="utf-8") == expected_js)

    failures = []
    for scene in scenes["scenes"]:
        sid = scene["id"]
        if not scene.get("spec_ref", "").startswith("SPEC.md"):
            failures.append(f"{sid}: bad spec_ref")
        if not scene.get("swiftui_sources"):
            failures.append(f"{sid}: no swiftui_sources")
        for path in scene.get("swiftui_sources", []):
            if not (ROOT / path).is_file():
                failures.append(f"{sid}: missing SwiftUI source {path}")
        fixture = scene.get("fixture", {})
        if fixture.get("file") != "states/index.json":
            failures.append(f"{sid}: bad fixture file")
        pointer = fixture.get("pointer", "")
        if pointer != f"/scenes/{sid}" or sid not in states["scenes"]:
            failures.append(f"{sid}: bad fixture pointer")
        viewport = scene.get("viewport", {})
        expected = VIEWPORTS[viewport.get("id", "")]
        if viewport != dict(expected, id=viewport.get("id")):
            failures.append(f"{sid}: viewport {viewport}")
        screenshot = scene.get("screenshot", {})
        if screenshot.get("owner") != "Worker B" or screenshot.get("status") != "CAPTURED_PRE_FIX":
            failures.append(f"{sid}: screenshot must be Worker B CAPTURED_PRE_FIX")
        coverage = scene.get("coverage", {})
        if coverage.get("design") != "defined" or not str(coverage.get("evidence", "")).startswith("CAPTURED_PRE_FIX"):
            failures.append(f"{sid}: bad coverage")
        if not scene.get("htmlMarkers"):
            failures.append(f"{sid}: no htmlMarkers")
        if not scene.get("appFixture", {}).get("file") or scene["appFixture"].get("contentAligned") is not False:
            failures.append(f"{sid}: missing independent App fixture boundary")
        if sid in {"popover-detail-rework", "popover-detail-third-party-unassigned"} and scene.get("htmlScroll") != "bottom":
            failures.append(f"{sid}: must scroll detail to bottom")
    record("scene definitions and sources", not failures, "; ".join(failures[:8]))

    fixtures = states["scenes"]
    review = fixtures["popover-detail-awaiting-review"]["detail"]
    record("awaiting review fixture", review["state"] == "awaiting_review" and review["primary"]["action"] == "accept" and review["secondary"]["action"] == "reject")
    snooze = fixtures["popover-sheet-snooze"]
    record("snooze current options", [o["title"] for o in snooze["snooze"]["options"]] == ["10 分钟后", "1 小时后", "明天"] and "今晚" not in snooze["snooze"]["options"][0]["label"])
    connectors = fixtures["settings-connectors"]["gallery"]
    record("connectors fixture", len(connectors["connected"]) == 6 and len(connectors["comingSoon"]) == 5)
    expected_clients = {"cindy", "claude-code", "codex", "dsh"}
    record("connectors include all four normalized Agent clients", {item.get("clientName") for item in connectors["connected"] if item.get("clientName")} == expected_clients)
    agents = fixtures["settings-agents"]
    record("pending approval fixture", agents["pendingApprovals"] and agents["pendingApprovals"][0]["name"] == "ci-bot")
    notifications = fixtures["settings-notifications"]
    record("notifications fixture", notifications["notificationAuthorization"] == "authorized" and any(not e["enabled"] for e in notifications["events"]))
    offline = fixtures["popover-list-executor-offline"]["items"][0]
    record("executor offline fixture", offline["state"] == "in_progress" and offline["holderOffline"] and offline["expanded"])
    rework = fixtures["popover-detail-rework"]["detail"]
    record("rework fixture", rework["state"] == "pending" and rework["fields"][6]["value"] == 2 and rework["fields"][7]["value"] == "补上回滚步骤" and rework["statusText"] == "等待 Cindy 返工（第 2 轮）")
    third = fixtures["popover-detail-third-party-unassigned"]["detail"]
    record("third-party unassigned fixture", third["originTrust"] == "third_party" and third["assignee"] is None and third["routes"] == [] and third["eligibilityLabel"] == "等待你指派" and third["statusText"] == "等待你指派")
    missing = fixtures["popover-detail-artifact-missing"]["detail"]
    record("missing artifact fixture", missing["fields"][2]["artifacts"][0]["missing"] and missing["inlineActions"][0]["disabled"])
    not_running = fixtures["popover-list-connection-not-running"]
    record("not running fixture", not_running["connection"]["state"] == "notRunning" and not_running["stale"] and not_running["items"])
    routing = fixtures["settings-agents-routing"]
    record("routing fixture", len(routing["routes"]) >= 2 and routing["selectedEndpoint"] and routing["testHighlight"]["active"])
    record("routing includes all four normalized Agent clients", {agent["clientName"] for agent in routing["routeAgents"]} == expected_clients)

    manifest = load_json(DESIGN / "manifest.json")
    record("manifest schema", manifest.get("schema") == "loopback.design.manifest/1")
    record("manifest source commit", manifest.get("sourceCommit") == EXPECTED_COMMIT)
    record("manifest scenes exact", manifest.get("scenes") == EXPECTED_SCENES)
    record("manifest production viewports", manifest.get("productionViewports") == VIEWPORTS)
    record("manifest evidence separation", manifest["evidence"]["status"] == "AVAILABLE_PRE_FIX" and manifest["coverage"]["evidenceScenes"] == 12 and manifest["evidence"]["visualAlignment"] == "FAIL")
    bad_components = []
    component_ids = []
    for component in manifest["components"]:
        component_ids.append(component["id"])
        for path in component.get("sources", []):
            if not (ROOT / path).is_file():
                bad_components.append(f"{component['id']}: missing {path}")
        for sid in component.get("scenes", []):
            if sid not in EXPECTED_SCENES:
                bad_components.append(f"{component['id']}: unknown scene {sid}")
    record("manifest components and scene mappings", not bad_components and len(component_ids) == len(set(component_ids)), "; ".join(bad_components[:8]))
    record("manifest fixture boundary", manifest["fixtureBoundary"]["contentAligned"] is False and manifest["fixtureBoundary"]["app"]["owner"] == "Worker B" and manifest["fixtureBoundary"]["html"]["owner"] == "Worker A")
    agent_icons = manifest.get("agentIcons", {})
    record("manifest Agent icon mapping and per-client status", agent_icons.get("mappingField", "").startswith("ClientView.name") and set(agent_icons.get("clients", {})) == expected_clients and all(str(value).startswith("available") for value in agent_icons.get("clients", {}).values()))
    docs = (ROOT / "docs" / "DESIGN_CURRENT.md").read_text(encoding="utf-8")
    record("docs point to current evidence entry", "dist/design-current-v1/README.md" in docs and "evidence/09d01b8/manifest.json" in docs and "全部 NOT_RUN" not in docs)
    preview_path = DESIGN / "resources/cindy-opendesign-preview.png"
    unexpected_rasters = [str(p) for p in list(DESIGN.rglob("*.png")) + list(DESIGN.rglob("*.jpg")) if p.resolve() != preview_path.resolve()]
    record("no generated evidence except marked OpenDesign preview", not unexpected_rasters and not list(DESIGN.rglob("*.log")), ", ".join(unexpected_rasters))
    record("Cindy OpenDesign preview file present", preview_path.is_file())


class DesignHTMLParser(HTMLParser):
    def __init__(self):
        super().__init__(convert_charrefs=True)
        self.ids = []
        self.resources = []
        self.inline_handlers = []

    def handle_starttag(self, tag, attrs):
        values = dict(attrs)
        if "id" in values:
            self.ids.append(values["id"])
        for key in ("src", "href"):
            if key in values:
                self.resources.append((tag, key, values[key]))
        for key, value in attrs:
            if key.lower().startswith("on"):
                self.inline_handlers.append(key)


def validate_html_and_node():
    html_path = DESIGN / "index.html"
    html = html_path.read_text(encoding="utf-8")
    parser = DesignHTMLParser()
    parser.feed(html)
    record("HTML doctype and language", html.lstrip().lower().startswith("<!doctype html>") and 'lang="zh-CN"' in html)
    record("HTML required nodes", {"scene-root", "scene-picker"}.issubset(set(parser.ids)) and "<noscript>" in html)
    record("HTML unique IDs", len(parser.ids) == len(set(parser.ids)), ",".join(parser.ids))
    record("HTML no inline event handlers", not parser.inline_handlers, ",".join(parser.inline_handlers))
    bad_resources = []
    for tag, key, value in parser.resources:
        if value.startswith(("http://", "https://", "//")):
            bad_resources.append(f"external {tag} {value}")
        elif not value.startswith("#") and not (DESIGN / value).is_file():
            bad_resources.append(f"missing {value}")
    record("HTML local and offline resources", not bad_resources, "; ".join(bad_resources))
    forbidden = ["LOOPBACK_TOKEN", "LOOPBACK_LEASE", "credentials.json", "ui.token", "App Secret", "secret_set"]
    record("HTML no secret material", not [x for x in forbidden if x in html])

    app = (DESIGN / "js" / "app.js").read_text(encoding="utf-8")
    forbidden_js = ["fetch(", "XMLHttpRequest", "WebSocket", "localStorage", "eval(", "new Function"]
    record("app.js offline and no dynamic code", not [x for x in forbidden_js if x in app])
    brand_relative = "../../app/Sources/LoopbackApp/Resources/Brand/Feishu.png"
    brand_file = ROOT / "app/Sources/LoopbackApp/Resources/Brand/Feishu.png"
    record("Feishu brand reference is local and present", brand_relative in app and brand_file.is_file())
    agent_js_path = DESIGN / "resources/agents.js"
    agent_js = agent_js_path.read_text(encoding="utf-8")
    match = re.search(r"globalThis\.DESIGN_AGENT_ICONS = (\{.*?\});\nif", agent_js, re.S)
    try:
        agent_icons = json.loads(match.group(1)) if match else {}
    except json.JSONDecodeError:
        agent_icons = {}
    bad_agents = []
    brand_dir = ROOT / "app/Sources/LoopbackApp/Resources/Brand"
    production = {entry["normalizedClientName"]: entry for entry in json.loads((brand_dir / "AgentAssets.json").read_text(encoding="utf-8"))["assets"]}
    for client_name, entry in production.items():
        asset = agent_icons.get(client_name, {})
        source = asset.get("src", "")
        decoded = base64.b64decode(source.split(",", 1)[1], validate=True) if source.startswith("data:image/png;base64,") else b""
        preview = entry.get("openDesignPreview")
        expected_sha = preview["sha256"] if preview else entry["sha256"]
        if hashlib.sha256(decoded).hexdigest() != expected_sha or asset.get("sha256") != expected_sha or asset.get("productionSha256") != entry["sha256"]:
            bad_agents.append(client_name)
        if preview:
            preview_file = ROOT / preview["file"]
            data = preview_file.read_bytes() if preview_file.is_file() else b""
            width, height = struct.unpack(">II", data[16:24]) if data.startswith(b"\x89PNG") else (0, 0)
            if (not preview_file.is_file() or hashlib.sha256(data).hexdigest() != preview["sha256"]
                    or (width, height) != (preview["width"], preview["height"]) or len(data) != preview["bytes"]
                    or preview.get("role") != "OpenDesign preview only; not the production master"
                    or preview.get("source", {}).get("url") != "https://raw.githubusercontent.com/makecindy/cindy/8457cd23932e1aa1ff59e932f00f135d82dd2018/apps/mobile/assets/icon.png"):
                bad_agents.append(client_name + ":preview")
    record("Agent data URLs use pinned production bytes or marked preview", set(agent_icons) == set(production) and not bad_agents, ", ".join(bad_agents))
    record("app.js maps normalized client names and keeps letter fallback", "globalThis.DESIGN_AGENT_ICONS[clientName]" in app and 'data-agent=' in app and 'letter.length > 1 ? "multi-letter"' in app)

    components = (DESIGN / "components.css").read_text(encoding="utf-8")
    record("content/sidebar classes do not collide", "<section class=\"settings-section\">" not in app and ".settings-block" in components and ".settings-section { display: flex" in components)
    record("icon-only text stays out of visible layout", ".icon-button" in components and "iconButton(\"toggle-pin\"" in app and "<span>" not in app.split("function iconButton")[1].split("\n  }")[0])
    record("stale list has explicit opacity rule", ".popover-surface.is-stale .popover-content" in components)
    record("sheet is blurred and close is icon-only", "backdrop-filter: blur(30px)" in components and "iconButton(\"close-sheet\", \"关闭\", \"x\")" in app)
    record("detail body scrolls below fixed actions", ".popover-content.detail-scroll { display: flex; flex-direction: column; flex: 1; min-height: 0; overflow: hidden;" in components and ".detail-body { flex: 1; min-height: 0; overflow-y: auto;" in components and "detailBody.scrollTop = detailBody.scrollHeight" in app)
    record("route wires use legal coordinates", "viewBox=\"0 0 300" not in app and "preserveAspectRatio=\"none\"" not in app and "function layoutRouteWires" in app and "getBoundingClientRect" in app and "dom-rect-pixels" in app and "data-wire-geometry=\"grid-user-units\"" in app and all("%" not in d for d in re.findall(r'\bd="([^"]*)"', app)))

    for script in ("resources/agents.js", "states/index.js", "js/app.js"):
        proc = subprocess.run(["node", "--check", str(DESIGN / script)], capture_output=True, text=True)
        record(f"node syntax {script}", proc.returncode == 0, (proc.stderr or proc.stdout).strip())

    scenes = load_json(DESIGN / "scenes.json")
    checks = {s["id"]: s["htmlMarkers"] for s in scenes["scenes"]}
    script = """
const app = require(process.argv[1]);
globalThis.DESIGN_AGENT_ICONS = require(process.argv[4]);
const checks = JSON.parse(process.argv[2]);
const expected = JSON.parse(process.argv[3]);
const problems = [];
if (JSON.stringify(Object.keys(app.SCENE_META)) !== JSON.stringify(expected)) problems.push('SCENE_META order mismatch');
for (const [id, markers] of Object.entries(checks)) {
  const html = app.renderScene(id);
  if (!html.includes(`data-scene-root="${id}"`)) problems.push(id + ': missing scene root');
  if (/undefined|NaN|\\[object Object\\]/.test(html.replace(/data:image\/[^;]+;base64,[A-Za-z0-9+/=]+/g, 'DATA_URL'))) problems.push(id + ': bad render value');
  for (const marker of markers) if (!html.includes(marker)) problems.push(id + ': missing marker ' + marker);
}
if (problems.length) { console.error(problems.join('\\n')); process.exit(1); }
for (const id of ['settings-connectors', 'settings-agents', 'settings-agents-routing']) {
  const html = app.renderScene(id);
  for (const client of ['cindy', 'claude-code', 'codex', 'dsh']) {
    if (!html.includes(`data-agent="${client}"`)) problems.push(id + ': missing brand icon ' + client);
  }
}
if (!app.renderScene('settings-connectors').includes('>CI<')) problems.push('unknown source lost dynamic letter fallback');
for (const id of ['settings-notifications', 'settings-agents', 'settings-agents-routing']) {
  const html = app.renderScene(id);
  const inputs = (html.match(/role="switch"/g) || []).length;
  const labels = (html.match(/<label class="switch">/g) || []).length;
  const tracks = (html.match(/class="switch-track"/g) || []).length;
  if (inputs !== labels || inputs !== tracks) problems.push(id + ': bare or mismatched switch control');
}
for (const id of ['popover-detail-awaiting-review', 'popover-detail-rework', 'popover-detail-third-party-unassigned', 'popover-detail-artifact-missing']) {
  const html = app.renderScene(id);
  if (!html.includes('class="detail-body"') || !html.includes('class="detail-bottom"')) problems.push(id + ': missing scroll body or fixed actions');
}
if (!app.renderScene('popover-detail-rework').includes('等待 Cindy 返工（第 2 轮）')) problems.push('rework: wrong statusText');
if (!app.renderScene('popover-detail-third-party-unassigned').includes('等待你指派')) problems.push('third-party: wrong statusText');
const routing = app.renderScene('settings-agents-routing');
if (!routing.includes('M 41.18 ') || !routing.includes('data-coordinate-mode="grid-user-units"') || routing.includes('viewBox="0 0 300')) problems.push('routing: fallback wires are not numeric user units');
for (const match of routing.matchAll(/class="route-wire[^"]*"[^>]*\bd="([^"]*)"/g)) {
  if (match[1].includes('%') || !/^[MCL0-9.,\s-]+$/.test(match[1])) problems.push('routing: non-numeric path d');
}
const snooze = app.renderScene('popover-sheet-snooze');
if (snooze.indexOf('popover-statusbar') > snooze.indexOf('sheet-scrim')) problems.push('snooze: sheet is inside the scroll content instead of above the statusbar');
if (problems.length) { console.error(problems.join('\\n')); process.exit(1); }
console.log('rendered ' + Object.keys(checks).length + ' scenes');
"""
    proc = subprocess.run(["node", "-e", script, str(DESIGN / "js" / "app.js"), json.dumps(checks, ensure_ascii=False), json.dumps(EXPECTED_SCENES), str(DESIGN / "resources/agents.js")], capture_output=True, text=True)
    record("Node renders all 12 scenes and markers", proc.returncode == 0, (proc.stderr or proc.stdout).strip())


def validate_change_package(md_path: Path, token_path=None, check_reference=True):
    text = md_path.read_text(encoding="utf-8")
    errors = []
    for heading in ("改了什么", "token 变更", "交互或文案变更", "验收标准"):
        if not re.search(rf"^##\s+{re.escape(heading)}\s*$", text, re.M):
            errors.append(f"missing section {heading}")
    if check_reference:
        match = re.match(r"(AM-\d+)\.md$", md_path.name)
        amendments = ROOT / "docs" / "contracts" / "amendments.md"
        if not match or not amendments.is_file() or match.group(1) not in amendments.read_text(encoding="utf-8"):
            errors.append("AM reference not found")
    if token_path and token_path.is_file():
        try:
            patch = load_json(token_path)
            if not isinstance(patch, list):
                errors.append("token patch is not an array")
            else:
                for operation in patch:
                    if operation.get("op") not in {"add", "remove", "replace", "move", "copy", "test"}:
                        errors.append("bad patch op")
                    if not str(operation.get("path", "")).startswith("/tokens/"):
                        errors.append("bad patch path")
                    if operation.get("op") in {"add", "replace"} and "value" not in operation:
                        errors.append("patch op has no value")
        except Exception as exc:
            errors.append(f"bad token patch JSON: {type(exc).__name__}")
    return errors


def validate_change_packages():
    real = sorted((DESIGN / "changes").glob("AM-*.md"))
    errors = []
    for path in real:
        token_path = path.with_name(path.stem + ".tokens.json")
        for error in validate_change_package(path, token_path):
            errors.append(f"{path.name}: {error}")
    record("real change packages", not errors, f"{len(real)} package(s); " + "; ".join(errors[:8]))

    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        valid = root / "AM-003.md"
        valid.write_text("## 改了什么\nA\n## token 变更\nA\n## 交互或文案变更\nA\n## 验收标准\nA\n", encoding="utf-8")
        patch = root / "AM-003.tokens.json"
        patch.write_text('[{"op":"replace","path":"/tokens/color.accent/value","value":"#0071E3"}]', encoding="utf-8")
        invalid_missing = root / "AM-004.md"
        invalid_missing.write_text("## 改了什么\nA\n## token 变更\nA\n## 验收标准\nA\n", encoding="utf-8")
        bad_patch = root / "AM-002.md"
        bad_patch.write_text("## 改了什么\nA\n## token 变更\nA\n## 交互或文案变更\nA\n## 验收标准\nA\n", encoding="utf-8")
        bad_patch_tokens = root / "AM-002.tokens.json"
        bad_patch_tokens.write_text('[{"op":"delete","path":"/notTokens/x"}]', encoding="utf-8")
        unknown = root / "AM-999.md"
        unknown.write_text("## 改了什么\nA\n## token 变更\nA\n## 交互或文案变更\nA\n## 验收标准\nA\n", encoding="utf-8")

        cases = [
            ("valid accepted", not validate_change_package(valid, patch)),
            ("missing section rejected", bool(validate_change_package(invalid_missing))),
            ("bad patch rejected", bool(validate_change_package(bad_patch, bad_patch_tokens))),
            ("unknown AM rejected", bool(validate_change_package(unknown))),
        ]
        record("change package format self-test", all(ok for _, ok in cases), ", ".join(name for name, ok in cases if not ok))


def bundle(output: Path):
    html = (DESIGN / "index.html").read_text(encoding="utf-8")
    for name in ("tokens.css", "components.css"):
        css = (DESIGN / name).read_text(encoding="utf-8")
        html = html.replace(f'<link rel="stylesheet" href="{name}">', f"<style>\n{css}\n</style>")
    for name in ("resources/agents.js", "states/index.js", "js/app.js"):
        js = (DESIGN / name).read_text(encoding="utf-8")
        html = html.replace(f'<script defer src="{name}"></script>', f"<script>\n{js}\n</script>")
    html = re.sub(r'<header class="scene-controls">.*?</header>', '<select id="scene-picker" aria-label="设计场景" hidden></select>', html, flags=re.S)
    html = re.sub(r'<p class="scene-note">.*?</p>', "", html, flags=re.S)
    # design/current 不保存 PNG 证据；Agent 数据 URL 已由资源模块内嵌，飞书在导出时内嵌。
    brand_relative = "../../app/Sources/LoopbackApp/Resources/Brand/Feishu.png"
    brand_data = base64.b64encode((ROOT / "app/Sources/LoopbackApp/Resources/Brand/Feishu.png").read_bytes()).decode("ascii")
    html = html.replace(brand_relative, "data:image/png;base64," + brand_data)
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(html, encoding="utf-8")
    size = output.stat().st_size
    record("OpenDesign bundle size", size <= 1048576, f"{output} {size} bytes")
    record("OpenDesign bundle embeds Feishu asset", "data:image/png;base64," in html and brand_relative not in html)
    agent_js = (DESIGN / "resources/agents.js").read_text(encoding="utf-8")
    agent_payload = json.loads(re.search(r"globalThis\.DESIGN_AGENT_ICONS = (\{.*?\});\nif", agent_js, re.S).group(1))
    record("OpenDesign bundle embeds all four Agent assets", all(entry["src"] in html for entry in agent_payload.values()))
    brand_dir = ROOT / "app/Sources/LoopbackApp/Resources/Brand"
    production = {entry["normalizedClientName"]: entry for entry in json.loads((brand_dir / "AgentAssets.json").read_text(encoding="utf-8"))["assets"]}
    cindy_entry = production["cindy"]
    cindy_preview = cindy_entry.get("openDesignPreview", {})
    production_cindy_data_url = "data:image/png;base64," + base64.b64encode((brand_dir / "Cindy.png").read_bytes()).decode("ascii")
    record("Cindy bundle uses marked preview, not production master", agent_payload.get("cindy", {}).get("role") == cindy_preview.get("role") and agent_payload.get("cindy", {}).get("sha256") == cindy_preview.get("sha256") and agent_payload.get("cindy", {}).get("productionSha256") == cindy_entry.get("sha256") and production_cindy_data_url not in html)
    bundle_parser = DesignHTMLParser()
    bundle_parser.feed(html)
    bad_external = [value for _, _, value in bundle_parser.resources if not value.startswith(("#", "data:image/"))]
    record("OpenDesign bundle has no external local resource", not bad_external, ", ".join(bad_external))


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--bundle", type=Path, help="write a self-contained HTML file for OpenDesign import")
    args = parser.parse_args()
    try:
        head = subprocess.run(["git", "rev-parse", "HEAD"], cwd=ROOT, capture_output=True, text=True, check=True).stdout.strip()
        # The design snapshot is recorded against the baseline commit; once it is committed, HEAD only
        # needs to contain that baseline (merge-base --is-ancestor), not equal it.
        contains = subprocess.run(["git", "merge-base", "--is-ancestor", EXPECTED_COMMIT, "HEAD"], cwd=ROOT).returncode == 0
    except Exception:
        head = ""
        contains = False
    record("worktree HEAD contains design snapshot baseline", contains, head)
    validate_tokens(head)
    validate_states_and_scenes()
    validate_html_and_node()
    validate_change_packages()
    if args.bundle:
        bundle(args.bundle)
    skip("GUI and screenshots", "Worker A is not permitted to run them; evidence belongs to Worker B")
    skip("full Swift build and shared check.sh", "deferred to the independent joint review")
    print(f"SUMMARY pass={len(PASSES)} fail={len(FAILURES)} not_run={len(NOT_RUN)}")
    print("RESULT=" + ("PASS" if not FAILURES else "FAIL"))
    return 0 if not FAILURES else 1


if __name__ == "__main__":
    sys.exit(main())
