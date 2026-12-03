#!/bin/bash
# 用 ego-browser（Chromium）把 HTML 来源按 scenes.json 的 12 个场景逐个截下来，作为真实 App 截图的对照。
#
#   scripts/prototype-shots.sh [--out DIR] [--commit SHA] [--scenes a,b,c] [--sources current,prototype]
#
# 来源：
#   current   = design/current/index.html?scene=<id>（Worker A 的当前设计快照；生产尺寸 372×424 / 760×520）
#   prototype = 旧 index.html（SPEC §3.5 要求不动；只作历史对照，设置窗口 720×520；只能渲染它演示数据里有的状态，
#               其余场景记 NOT_RUN，不改名假装完成）
#
# 每张图用 CDP `Page.captureScreenshot` 按 `.popover-surface` / `.settings-surface`（旧原型按 `#pop` / `#win`）
# 的元素框裁切，scale=1，不经任何缩放；元数据写 <out>/html-scenes.json（场景、来源、URL、选择器、像素尺寸、状态）。
# 不连服务、不读真实数据；只读 HTML 文件。
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
COMMIT=$(git -C "$ROOT" rev-parse --short HEAD)
OUT=""; SCENES=""; SOURCES="current,prototype"
while [ $# -gt 0 ]; do
  case "$1" in
    --out) OUT="$2"; shift 2;;
    --commit) COMMIT="$2"; shift 2;;
    --scenes) SCENES="$2"; shift 2;;
    --sources) SOURCES="$2"; shift 2;;
    *) echo "unknown arg $1" >&2; exit 2;;
  esac
done
OUT=${OUT:-"$ROOT/dist/design-current-v1/evidence/$COMMIT/html"}
mkdir -p "$OUT/current" "$OUT/prototype"
LOG="$OUT/prototype-shots.log"
ALL="popover-list,popover-detail-awaiting-review,popover-sheet-snooze,settings-connectors,settings-agents,settings-notifications,popover-list-executor-offline,popover-detail-rework,popover-detail-third-party-unassigned,popover-detail-artifact-missing,popover-list-connection-not-running,settings-agents-routing"
SCENES=${SCENES:-$ALL}

# design/current 的内容指纹（Worker A 未提交，不能用 commit 标识，用文件哈希）。
CUR_DIR="$ROOT/design/current"
CUR_HASH=$( [ -d "$CUR_DIR" ] && (cd "$CUR_DIR" && find . -type f \( -name '*.html' -o -name '*.css' -o -name '*.js' -o -name '*.json' \) | sort | xargs shasum -a 256 | shasum -a 256 | cut -c1-16) || echo "missing" )

# 旧原型能渲染的状态：只有它演示数据里有的；7–11 在旧原型里不存在。
PROTOTYPE_OK="popover-list popover-detail-awaiting-review popover-sheet-snooze settings-connectors settings-agents settings-notifications settings-agents-routing"

echo "# prototype-shots $(date -u +%Y-%m-%dT%H:%M:%SZ) commit=$COMMIT design-current-hash=$CUR_HASH sources=$SOURCES scenes=$SCENES" > "$LOG"

# ego-browser nodejs 只接受 stdin 一个脚本源，不传参数、不继承 shell 环境：参数写进 mktemp 出来的 JSON（0600），
# 再把脚本写到另一个 mktemp 文件、把 @@PARAMS@@ 换成该路径后从 stdin 喂进去；两个临时文件在退出时删除（含失败退出）。
PARAMS=$(mktemp "${TMPDIR:-/tmp}/loopback-prototype-shots-params.XXXXXX")
JS=$(mktemp "${TMPDIR:-/tmp}/loopback-prototype-shots-js.XXXXXX")
trap 'rm -f "$PARAMS" "$JS"' EXIT
printf '{"ROOT":"%s","OUT":"%s","COMMIT":"%s","CUR_HASH":"%s","SCENES":"%s","SOURCES":"%s","PROTOTYPE_OK":"%s"}\n' \
  "$ROOT" "$OUT" "$COMMIT" "$CUR_HASH" "$SCENES" "$SOURCES" "$PROTOTYPE_OK" > "$PARAMS"
chmod 600 "$PARAMS" "$JS"
PARAMS_JSON=$(python3 -c 'import json,sys; print(json.dumps(sys.argv[1]))' "$PARAMS")

cat > "$JS" <<'EOF'
const fs = await import("node:fs/promises");
const path = await import("node:path");
const { ROOT, OUT, COMMIT, CUR_HASH, SCENES, SOURCES, PROTOTYPE_OK } = JSON.parse(await fs.readFile(@@PARAMS@@, "utf8"));
const sceneIds = SCENES.split(",").filter(Boolean);
const sources = SOURCES.split(",").filter(Boolean);
const prototypeOK = new Set(PROTOTYPE_OK.split(" "));
const results = [];

const task = await taskSpace("loopback design-current html shots");
let page = (await task.pages())[0] ?? (await task.newPage());
console.log(JSON.stringify({ taskSpaceId: task.spaceId, page: page.label }));

async function shoot(url, selector, file, prep) {
  await page.goto(url, { timeout: 20000 });
  await page.cdp("Emulation.setDeviceMetricsOverride", { width: 1400, height: 1000, deviceScaleFactor: 1, mobile: false });
  await page.waitForSelector(selector, { state: "visible", timeout: 10000 }).catch(() => {});
  // 去掉旧原型桌面右上角的浅色圆形，并关掉 CSS 动画/过渡（纯 DOM 改动，不碰页面脚本）：
  // 详情页的 push 动画在非前台合成里不走帧，截出来是半透明的中间态；关掉动画后元素停在基础样式（opacity 1）。
  await page.evaluate(() => { if (!document.getElementById("__shot_css")) { const st = document.createElement("style"); st.id = "__shot_css"; st.textContent = "body::before{display:none !important} *, *::before, *::after { animation: none !important; transition: none !important; }"; document.head.appendChild(st); } });
  if (prep && prep.steps) for (const [op, arg] of prep.steps) {
    if (op === "click") await page.click(arg);
    else if (op === "hover") await page.hover(arg);
    else if (op === "wait") await page.waitForTimeout(arg);
  }
  await page.waitForTimeout(500);
  const rect = await page.evaluate((sel) => {
    const el = document.querySelector(sel);
    if (!el) return null;
    const r = el.getBoundingClientRect();
    return { x: r.x, y: r.y, width: r.width, height: r.height, dpr: window.devicePixelRatio };
  }, selector);
  if (!rect) throw new Error(`selector not found: ${selector}`);
  const shot = await page.cdp("Page.captureScreenshot", {
    format: "png", captureBeyondViewport: true,
    clip: { x: rect.x, y: rect.y, width: rect.width, height: rect.height, scale: 1 },
  });
  const buf = Buffer.from(shot.data, "base64");
  await fs.writeFile(file, buf);
  return { ...rect, bytes: buf.length };
}

for (const scene of sceneIds) {
  for (const source of sources) {
    const rec = { scene, source, commit: COMMIT, status: "NOT_RUN", note: "" };
    const target = scene.startsWith("settings-") ? "settings" : "popover";
    try {
      if (source === "current") {
        if (CUR_HASH === "missing") { rec.note = "design/current 不存在"; results.push(rec); continue; }
        const file = path.join(OUT, "current", `${scene}.${target}.png`);
        const url = "file://" + path.join(ROOT, "design/current/index.html") + "?scene=" + scene;
        const r = await shoot(url, target === "settings" ? ".settings-surface" : ".popover-surface", file);
        Object.assign(rec, { status: "PASS", url, selector: target === "settings" ? ".settings-surface" : ".popover-surface",
          file: path.relative(OUT, file), width: r.width, height: r.height, dpr: r.dpr, bytes: r.bytes, designCurrentHash: CUR_HASH });
      } else {
        if (!prototypeOK.has(scene)) { rec.note = "旧原型没有这个状态（演示数据/渲染分支不存在），只作历史对照，不伪造"; results.push(rec); continue; }
        const file = path.join(OUT, "prototype", `${scene}.${target}.png`);
        const url = "file://" + path.join(ROOT, "index.html");
        // 旧原型把 state/render 包在 IIFE 里（index.html:638 `(() => { 'use strict'; … })()`），从页面外碰不到；
        // 只能用真实点击走它自己的事件处理：行 → 详情，「稍后」→ 面板，齿轮 → 设置窗口，侧栏 → 分区。不改 index.html 文件。
        const row = '.lrow[data-row="i1"] .lhit[data-act="open"]'; // i1 = 需要你 · 等待验收
        const gear = '#btnSettings', tab = (t) => `#winSide [data-tab="${t}"]`;
        const steps = {
          "popover-list": [],
          "popover-detail-awaiting-review": [["click", row]],
          "popover-sheet-snooze": [["click", row], ["wait", 350], ["click", '.btn[data-act="snooze"][data-id="i1"]']],
          "settings-connectors": [["click", gear], ["wait", 350], ["click", tab("conn")]],
          "settings-agents": [["click", gear], ["wait", 350], ["click", tab("agents")]],
          "settings-notifications": [["click", gear], ["wait", 350], ["click", tab("notif")]],
          "settings-agents-routing": [["click", gear], ["wait", 350], ["click", tab("agents")], ["wait", 450], ["click", '.achip[data-act="agentSel"][data-key="cindy"]'], ["wait", 350]],
        }[scene] ?? [];
        const prep = { steps };
        const r = await shoot(url, target === "settings" ? "#win" : "#pop", file, prep);
        if (scene === "settings-agents-routing") { await page.waitForTimeout(400); } // drawWires 的第二次延时 260ms
        Object.assign(rec, { status: "PASS", url, selector: target === "settings" ? "#win" : "#pop",
          file: path.relative(OUT, file), width: r.width, height: r.height, dpr: r.dpr, bytes: r.bytes,
          note: "历史对照：旧原型，设置 720×520；演示数据与规格有差异（附录 D）" });
      }
    } catch (e) {
      rec.status = "FAIL"; rec.note = String(e && e.message || e).slice(0, 300);
    }
    results.push(rec);
    console.log(JSON.stringify(rec));
  }
}

await fs.writeFile(path.join(OUT, "html-scenes.json"), JSON.stringify({
  schema: "loopback-design-current/html-scenes/1", commit: COMMIT, designCurrentHash: CUR_HASH,
  browser: "ego-browser (Chromium) via CDP Page.captureScreenshot clip scale=1",
  finishedAt: new Date().toISOString(), scenes: results,
}, null, 2));
await task.finish({ keep: [] });
const pass = results.filter(r => r.status === "PASS").length, nr = results.filter(r => r.status === "NOT_RUN").length, fl = results.filter(r => r.status === "FAIL").length;
console.log(`# html shots: PASS=${pass} NOT_RUN=${nr} FAIL=${fl}`);
EOF
sed -i '' "s|@@PARAMS@@|$PARAMS_JSON|" "$JS"
ego-browser nodejs < "$JS" 2>&1 | tee -a "$LOG"
