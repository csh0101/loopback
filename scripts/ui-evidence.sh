#!/bin/bash
# 真实 App 截图 + HTML 来源截图 → 证据矩阵（第一批 12 个场景，ID 与 IMPLEMENTATION_PLAN / design/current/scenes.json 同名）。
#
#   scripts/ui-evidence.sh [--out DIR] [--commit SHA] [--scenes a,b] [--skip-build] [--skip-html] [--cua|--cua-all] [--session NAME]
#
# 产物（默认 dist/design-current-v1/evidence/<短 commit>/）：
#   app/app-raw/<scene>.<target>.png  harness 自己用 CGWindowListCreateImage 截的窗口原样（Popover 398×450 含箭头与 13pt 边距；设置 760×552 含标题栏），1:1
#   app/<scene>.<target>.png         harness 用 CGImage.cropping 裁出的内容区：Popover 372×424、设置 760×520（排除标题栏）；
#                                     app/<scene>.settings.window.png = 整窗 760×552（含标题栏，看材质和红绿灯）
#   app-cua/<scene>.<target>.png     （--cua 默认 3 个场景、--cua-all 全部）cua-driver get_window_state 的窗口截图，
#                                     max_image_dimension=0，用来和自截互证：历史上的 0.95 倍缩放是默认 max_image_dimension 造成的
#   html/current/<scene>.<target>.png        design/current（Worker A）按场景渲染，372×424 / 760×520
#   html/prototype/<scene>.<target>.png      旧 index.html 历史对照，372×424 / 720×520；旧原型没有的状态记 NOT_RUN
#   app/harness-scenes.json, app/scenes.jsonl, html/html-scenes.json   每场景元数据（来源、commit、窗口、尺寸、缩放、方法、动作）
#   manifest.json, coverage.md, ui-evidence.log
#
# 只读生产代码；不改 index.html、design/、协议、数据库。Swift 构建目录隔离在 dist/design-current-v1/.build，不碰 app/.build。
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
SHORT=$(git -C "$ROOT" rev-parse --short HEAD)
FULL=$(git -C "$ROOT" rev-parse HEAD)
OUT=""; SCENES=""; SKIP_BUILD=0; SKIP_HTML=0; CUA=0; SESSION="lb-design-$SHORT"
CUA_SCENES="popover-list,popover-detail-awaiting-review,settings-agents"
COMPARE_ONLY=0
while [ $# -gt 0 ]; do
  case "$1" in
    --out) OUT="$2"; shift 2;;
    --commit) FULL="$2"; SHORT=$(git -C "$ROOT" rev-parse --short "$2" 2>/dev/null || echo "$2"); shift 2;;
    --scenes) SCENES="$2"; shift 2;;
    --skip-build) SKIP_BUILD=1; shift;;
    --compare-only) SKIP_BUILD=1; SKIP_HTML=1; CUA=0; COMPARE_ONLY=1; shift;;
    --skip-html) SKIP_HTML=1; shift;;
    --cua) CUA=1; shift;;
    --cua-all) CUA=1; CUA_SCENES=""; shift;;
    --session) SESSION="$2"; shift 2;;
    *) echo "unknown arg $1" >&2; exit 2;;
  esac
done
OUT=${OUT:-"$ROOT/dist/design-current-v1/evidence/$SHORT"}
BUILD="$ROOT/dist/design-current-v1/.build"
LOG="$OUT/ui-evidence.log"
mkdir -p "$OUT/logs"
exec > >(tee -a "$LOG") 2>&1
echo "# ui-evidence $(date -u +%Y-%m-%dT%H:%M:%SZ) commit=$FULL out=$OUT host=$(hostname) macos=$(sw_vers -productVersion 2>/dev/null)"
echo "# display: $(system_profiler SPDisplaysDataType 2>/dev/null | grep -E 'Resolution' | head -1 | sed 's/^ *//')"

ALL="popover-list,popover-detail-awaiting-review,popover-sheet-snooze,settings-connectors,settings-agents,settings-notifications,popover-list-executor-offline,popover-detail-rework,popover-detail-third-party-unassigned,popover-detail-artifact-missing,popover-list-connection-not-running,settings-agents-routing"
SCENES=${SCENES:-$ALL}
PLUGIN=/Library/Developer/CommandLineTools/usr/lib/swift/host/plugins/testing/libTestingMacros.dylib

# ---- 1. 构建全部测试目标（隔离目录；-load-plugin-library 直载 TestingMacros，绕开 CLT 的间歇性
#         "plugin for module 'TestingMacros' not found"：swift-driver 有时不把 plugins/testing/libTestingMacros.dylib 放进 -load-resolved-plugin；
#         直载后 6/6 成功，不用再靠 check.sh 那种盲重试。只建一个 target 不够，swift test 会去加载全部 .xctest） ----
if [ $SKIP_BUILD -eq 0 ]; then
  t0=$(date +%s)
  echo "==> swift build --build-tests (build-path=$BUILD; -load-plugin-library TestingMacros)"
  ok=0
  for i in 1 2 3 4 5 6; do
    if (cd "$ROOT/app" && swift build --build-tests --build-path "$BUILD" -Xswiftc -load-plugin-library -Xswiftc "$PLUGIN" > "$OUT/logs/swift-build-$i.log" 2>&1); then ok=1; break; fi
    if grep -q "plugin for module 'TestingMacros' not found" "$OUT/logs/swift-build-$i.log"; then
      echo "    attempt $i: TestingMacros 插件未找到（CLT 已知缺陷），重试"; rm -rf "$BUILD/out/Intermediates.noindex/SwiftExplicitPrecompiledModules"; continue
    fi
    echo "    attempt $i: 真实编译错误，停止"; sed 's/\x1b\[[0-9;]*m//g' "$OUT/logs/swift-build-$i.log" | grep -E "error:" | grep -v "^   |\|^  \|^\[" | sort -u | head -10; exit 1
  done
  [ $ok = 1 ] || { echo "FAIL: 6 次都没能编译测试目标"; exit 1; }
  echo "ok: build $(( $(date +%s) - t0 ))s"
fi

# ---- 2. harness 自截（主证据） ----
if [ $COMPARE_ONLY -eq 1 ]; then echo "==> compare-only：跳过 build / harness / cua / html，只做对照图和 manifest"; fi
if [ $COMPARE_ONLY -eq 0 ]; then
echo "==> UISnapshotHarness self-capture (scenes=$SCENES)"
rm -rf "$OUT/app" "$OUT/app-cua"; mkdir -p "$OUT/app"
t0=$(date +%s)
(cd "$ROOT/app" && LOOPBACK_UI_SNAPSHOT_DIR="$OUT/app" LOOPBACK_UI_COMMIT="$FULL" LOOPBACK_UI_SCENES="$SCENES" \
   LOOPBACK_UI_SELFCAPTURE=1 LOOPBACK_UI_AUTO_ADVANCE=1 LOOPBACK_UI_SNAPSHOT_TIMEOUT=180 \
   swift test --skip-build --build-path "$BUILD" --filter UISnapshotHarness > "$OUT/app/harness-run.log" 2>&1) || { echo "FAIL: harness"; tail -20 "$OUT/app/harness-run.log"; exit 1; }
echo "ok: harness $(( $(date +%s) - t0 ))s  $(grep -E 'passed after' "$OUT/app/harness-run.log" | tail -1)"

# 内容区 PNG（372×424 / 760×520）由 harness 自己用 CGImage.cropping 写出（app/<scene>.<target>.png），原样窗口图在 app-raw/。
# 这里只补设置窗口的整窗副本（760×552，含标题栏），供看材质和红绿灯。
for f in "$OUT"/app/app-raw/*.settings.png; do [ -f "$f" ] && cp "$f" "$OUT/app/$(basename "$f" .settings.png).settings.window.png"; done
echo "ok: content pngs $(ls "$OUT"/app/*.popover.png "$OUT"/app/*.settings.png 2>/dev/null | grep -v window | wc -l | tr -d ' ')"

# ---- 3. （可选）cua-driver 互证：harness 走文件协议（独立的 snapshot 目录，避免和自截那轮的 state.txt/windows.json 串台），
#         每个场景用独立 session 截目标窗口；只接受 pid 与本轮 harness 一致的 windows.json ----
if [ $CUA -eq 1 ]; then
  CUA_SCENES=${CUA_SCENES:-$SCENES}
  echo "==> cua-driver cross-capture (session=$SESSION, scenes=$CUA_SCENES)"
  HD="$OUT/app-cua/.harness"; rm -rf "$OUT/app-cua"; mkdir -p "$HD"
  CUA_BIN=${CUA_BIN:-$HOME/.local/bin/cua-driver}
  "$CUA_BIN" start_session "{\"session\":\"$SESSION\"}" >/dev/null
  # 无论中途怎么退出，都结束自己的 session（不停止共用 daemon）。
  trap '"$CUA_BIN" end_session "{\"session\":\"$SESSION\"}" >/dev/null 2>&1 || true' EXIT
  (cd "$ROOT/app" && LOOPBACK_UI_SNAPSHOT_DIR="$HD" LOOPBACK_UI_COMMIT="$FULL" LOOPBACK_UI_SCENES="$CUA_SCENES" \
     LOOPBACK_UI_SNAPSHOT_TIMEOUT=300 swift test --skip-build --build-path "$BUILD" --filter UISnapshotHarness > "$OUT/logs/harness-cua-run.log" 2>&1) &
  HPID=$!
  CUAPY="$OUT/logs/.cua-capture.py"
  cat > "$CUAPY" <<'PYX'
import json, subprocess, sys, os
out, hd, st, session, binp = sys.argv[1:6]
w = json.load(open(f"{hd}/windows.json"))
if w.get("scene") != st: sys.exit(2)           # windows.json 还没跟上 state.txt
tgt = w["target"]; key = "popover" if tgt == "popover" else "settings"
win = w[key]; pid = w["pid"]
dst = f"{out}/app-cua/{st}.{tgt}.png"
r = subprocess.run([binp, "get_window_state", json.dumps({"session": session, "pid": pid, "window_id": win["windowNumber"],
    "include_accessibility_tree": False, "max_image_dimension": 0, "screenshot_out_file": dst})], capture_output=True, text=True)
ok = r.returncode == 0 and os.path.exists(dst)
open(f"{out}/app-cua/{st}.{tgt}.cua.json", "w").write(json.dumps({"scene": st, "pid": pid, "window_id": win["windowNumber"], "rc": r.returncode,
    "png": os.path.exists(dst), "stderr": r.stderr[-400:], "method": "cua-driver get_window_state screenshot_out_file max_image_dimension=0"}))
sys.exit(0 if ok else 1)
PYX
  seen=""; deadline=$(( $(date +%s) + 300 ))
  while [ $(date +%s) -lt $deadline ]; do
    [ -f "$HD/state.txt" ] && [ -f "$HD/windows.json" ] || { sleep 0.2; continue; }
    st=$(cat "$HD/state.txt" 2>/dev/null || true); [ -n "$st" ] || { sleep 0.2; continue; }
    case " $seen " in *" $st "*) sleep 0.2; continue;; esac
    sleep 0.5
    if python3 "$CUAPY" "$OUT" "$HD" "$st" "$SESSION" "$CUA_BIN"; then seen="$seen $st"
    else echo "    cua capture rc!=0 for $st（可能 windows.json 还没跟上，下一轮重试）"; fi
    [ -f "$OUT/app-cua/$st".*.cua.json ] 2>/dev/null && touch "$HD/next"
  done
  wait $HPID || true
  "$CUA_BIN" end_session "{\"session\":\"$SESSION\"}" >/dev/null && echo "ok: cua session ended"; trap - EXIT
  echo "ok: cua-capture $(ls "$OUT"/app-cua/*.png 2>/dev/null | wc -l | tr -d ' ') png"
fi

# ---- 4. HTML 来源截图 ----
if [ $SKIP_HTML -eq 0 ]; then
  echo "==> prototype-shots.sh (current + prototype)"
  "$ROOT/scripts/prototype-shots.sh" --out "$OUT/html" --commit "$SHORT" --scenes "$SCENES" > "$OUT/logs/prototype-shots.stdout" 2>&1 || echo "WARN: prototype-shots 非零退出，见 $OUT/logs/prototype-shots.stdout"
  tail -1 "$OUT/html/prototype-shots.log" 2>/dev/null || true
fi

fi # COMPARE_ONLY
# ---- 5. 对照图 + 校验 + manifest + coverage（截图覆盖与视觉对齐分开；视觉对齐脚本不判定）----
echo "==> compare (App | HTML current | 旧原型) + pixel diff"
TOOLS="$ROOT/dist/design-current-v1/tools"; mkdir -p "$TOOLS" "$OUT/compare"
[ -x "$TOOLS/uifid" ] || swiftc -O "$TOOLS/uifid.swift" -o "$TOOLS/uifid" >/dev/null 2>&1 || true
[ -x "$TOOLS/imgdiff" ] || swiftc -O "$TOOLS/imgdiff.swift" -o "$TOOLS/imgdiff" >/dev/null 2>&1 || true
UIFID=""; for c in "$TOOLS/uifid" "$ROOT/../dist/ui-fidelity/tools/uifid" "/Users/d-robotics/Projects/loopback/dist/ui-fidelity/tools/uifid"; do [ -x "$c" ] && { UIFID="$c"; break; }; done
IMGP="$TOOLS/imgdiff"
if [ -z "$UIFID" ]; then echo "WARN: uifid 不可用，跳过拼图（像素差仍计算）"; fi
for tgt in popover settings; do for f in "$OUT"/app/*.$tgt.png; do [ -f "$f" ] || continue; b=$(basename "$f" .$tgt.png)
  cur="$OUT/html/current/$b.$tgt.png"; pro="$OUT/html/prototype/$b.$tgt.png"; args=()
  if [ -n "$UIFID" ]; then
    args=("自截=$f"); [ -f "$cur" ] && args+=("HTML当前=$cur")
    [ -f "$pro" ] && { psize=$(sips -g pixelWidth "$pro" | awk '/pixelWidth/{print $2}'); asize=$(sips -g pixelWidth "$f" | awk '/pixelWidth/{print $2}'); [ "$psize" = "$asize" ] && args+=("旧原型=$pro"); }
    if [ ${#args[@]} -ge 2 ]; then "$UIFID" compose "$OUT/compare/$b.png" "$b（$tgt）" "${args[@]}" >/dev/null 2>&1 || echo "    compose failed: $b"; fi
  fi
  if [ -x "$IMGP" ] && [ -f "$cur" ]; then "$IMGP" "$f" "$cur" > "$OUT/compare/$b.app-vs-current.diff.txt" 2>&1 || true; fi
done; done
# 自截 vs cua 互证图（Popover 取景不同，设置应逐像素相同）：裁 cua 原样图到内容区后并排；取样与像素差写进 txt，供 README 引用。
if [ -n "$UIFID" ] && [ -f "$OUT/app-cua/popover-list.popover.png" ] && [ -f "$OUT/app/app-raw/popover-list.popover.png" ]; then
  "$UIFID" crop "$OUT/app-cua/popover-list.popover.png" "$OUT/compare/.cua-popover-list.content.png" 13 13 372 424 >/dev/null 2>&1 \
    && "$UIFID" compose "$OUT/compare/_self-vs-cua-popover-list.png" "自截 vs cua-driver（popover-list，cua 裁 (13,13,372,424)）" "自截=$OUT/app/popover-list.popover.png" "cua=$OUT/compare/.cua-popover-list.content.png" >/dev/null 2>&1 \
    && { echo "# 自截 vs cua（popover-list）：取样 (12,12) (186,212) (360,412) (100,300)；像素差见下"; echo "## 自截 内容区"; "$UIFID" sample "$OUT/app/popover-list.popover.png" 12,12 186,212 360,412 100,300; echo "## cua 原样窗口"; "$UIFID" sample "$OUT/app-cua/popover-list.popover.png" 25,25 199,225 373,425 113,313; echo "## 自截原样 vs cua原样"; [ -x "$IMGP" ] && "$IMGP" "$OUT/app/app-raw/popover-list.popover.png" "$OUT/app-cua/popover-list.popover.png"; for s in settings-connectors settings-agents; do [ -f "$OUT/app/$s.settings.png" ] && [ -f "$OUT/app-cua/$s.settings.png" ] && { echo "## $s 内容区(760×520，cua 裁 y=32)"; [ -x "$IMGP" ] && "$IMGP" "$OUT/app/$s.settings.png" "$OUT/app-cua/$s.settings.png" 0 32 760 520; }; done; } > "$OUT/compare/_self-vs-cua.txt" 2>&1
  rm -f "$OUT/compare/.cua-popover-list.content.png"
fi
echo "ok: compare $(ls "$OUT"/compare/*.png 2>/dev/null | wc -l | tr -d ' ') 张，diff $(ls "$OUT"/compare/*.diff.txt 2>/dev/null | wc -l | tr -d ' ') 份"

echo "==> validate + manifest + coverage"
python3 - "$OUT" "$FULL" "$SHORT" "$ROOT" <<'PY'
import json, hashlib, os, sys, subprocess, datetime, re
out, full, short, root = sys.argv[1:5]
def png_size(p):
    if not os.path.exists(p): return None
    r = subprocess.run(["sips", "-g", "pixelWidth", "-g", "pixelHeight", p], capture_output=True, text=True)
    w = h = None
    for l in r.stdout.splitlines():
        if "pixelWidth" in l: w = int(l.split()[-1])
        if "pixelHeight" in l: h = int(l.split()[-1])
    return (w, h) if w and h else None
def sha(p): return hashlib.sha256(open(p, "rb").read()).hexdigest() if os.path.exists(p) else None
def read(p, default=None):
    try: return json.load(open(p, encoding="utf-8"))
    except Exception: return default
EXP = {"popover": (372, 424), "settings": (760, 520)}
EXP_PROTOTYPE = {"popover": (372, 424), "settings": (720, 520)}
hs, ht, scenes_design, states = {}, {}, {}, {}
h = read(f"{out}/app/harness-scenes.json")
if h:
    for s in h["scenes"]: hs[s["scene"]] = s
t = read(f"{out}/html/html-scenes.json")
if t:
    for s in t["scenes"]: ht[(s["scene"], s["source"])] = s
scenes_design = read(f"{root}/design/current/scenes.json") or {}
states = read(f"{root}/design/current/states/index.json") or {}
# 人工逐张看 compare/*.png 后写的布局/可读性观察（visual-observations.json）；没有就标 NOT_REVIEWED，不由脚本猜。
obs_file = f"{out}/visual-observations.json"
observations = read(obs_file) or {}
obs_scenes = observations.get("scenes") or {}
design_hash = (t or {}).get("designCurrentHash")
rows, dim_fail = [], 0
ids = [l.split('"scene":"')[1].split('"')[0] for l in open(f"{out}/app/scenes.jsonl")] if os.path.exists(f"{out}/app/scenes.jsonl") else []
if not ids and hs: ids = [s["scene"] for s in h["scenes"]]
if not ids and ht: ids = sorted({k[0] for k in ht})
all_ids = "popover-list,popover-detail-awaiting-review,popover-sheet-snooze,settings-connectors,settings-agents,settings-notifications,popover-list-executor-offline,popover-detail-rework,popover-detail-third-party-unassigned,popover-detail-artifact-missing,popover-list-connection-not-running,settings-agents-routing".split(",")
for sid in all_ids:
    if sid not in ids and sid not in hs and not any(k[0] == sid for k in ht): continue
    tgt = "settings" if sid.startswith("settings-") else "popover"
    row = {"id": sid, "target": tgt, "expected": {"w": EXP[tgt][0], "h": EXP[tgt][1]}, "spec": (hs.get(sid) or {}).get("spec")}
    # ---------- 截图覆盖：只回答“截到了吗、尺寸对吗、来源是谁” ----------
    app = f"{out}/app/{sid}.{tgt}.png"; h = hs.get(sid)
    if h and os.path.exists(app):
        sz = png_size(app); raw = h.get("selfCapture", {}); ok = sz == EXP[tgt]
        extra = {k: h[k] for k in ("agentSelected", "expanded", "scrolledToBottom", "scrolledToTop", "selectionStatus", "axTree") if k in h}
        row["capture"] = row.get("capture", {})
        row["capture"]["app"] = {"status": "PASS" if ok else "FAIL", "file": f"app/{sid}.{tgt}.png", "px": sz,
                      "raw": f"app/{raw.get('file','')}" if raw else None, "rawPx": [raw.get("width"), raw.get("height")],
                      "scale": h.get("scale"), "commit": h.get("commit"), "sha256": sha(app),
                      "method": "UISnapshotHarness（生产窗口控制器 + 合成模型）+ CGWindowListCreateImage(.optionIncludingWindow, .boundsIgnoreFraming)，CGImage.cropping 裁内容区",
                      "action": h.get("action"), "fixture": h.get("fixture"), "appFixture": h.get("appFixture"), "extra": extra}
        if not ok: dim_fail += 1
    else:
        row.setdefault("capture", {})["app"] = {"status": "NOT_RUN", "reason": "harness 没有产出该场景" if h is None else "自截失败"}
    cua = f"{out}/app-cua/{sid}.{tgt}.png"
    if os.path.exists(cua):
        row["capture"]["appCua"] = {"status": "PASS", "file": f"app-cua/{sid}.{tgt}.png", "px": png_size(cua), "sha256": sha(cua),
                                    "method": "cua-driver get_window_state screenshot_out_file, max_image_dimension=0",
                                    "note": "只做互证；NSPopover 的取景与自截不同（箭头在框内、内容下移约 17pt），Popover 以自截为准" if tgt == "popover" else "设置窗口应与自截逐像素相同"}
    for src, label in (("current", "htmlCurrent"), ("prototype", "htmlPrototype")):
        e = ht.get((sid, src))
        if not e: row["capture"][label] = {"status": "NOT_RUN", "reason": "未运行"}; continue
        p = f"{out}/html/{src}/{sid}.{tgt}.png"; exp = EXP[tgt] if src == "current" else EXP_PROTOTYPE[tgt]
        if e["status"] == "PASS" and os.path.exists(p):
            sz = png_size(p)
            row["capture"][label] = {"status": "PASS" if sz == exp else "FAIL", "file": f"html/{src}/{sid}.{tgt}.png", "px": sz, "sha256": sha(p),
                                     "designCurrentHash": e.get("designCurrentHash"), "url": e.get("url"), "note": e.get("note")}
            if sz != exp: dim_fail += 1
        else:
            row["capture"][label] = {"status": e["status"], "reason": e.get("note") or e["status"]}
    # ---------- fixture 差异登记（App 合成模型 vs design/current/states）----------
    af = (h or {}).get("appFixture") or {}
    st = (states.get("scenes") or {}).get(sid) or {}
    hitems = st.get("items") or []; hdetail = st.get("detail") or {}
    aitems = af.get("items") or []
    divergences = []
    if not af: divergences.append("App 侧 fixture 摘要未记录（本轮 harness-scenes.json 由旧版 harness 产出；重跑后由 appFixture 补齐）")
    if st:
        if af and [i.get("id") for i in hitems] != [i.get("id") for i in aitems]:
            divergences.append(f"事项 ID：App {[i['id'] for i in aitems][:6]} vs HTML {[i.get('id') for i in hitems][:6]}")
        if af and len(hitems) != len(aitems):
            divergences.append(f"列表事项数：App {len(aitems)} vs HTML {len(hitems)}")
        if isinstance(hdetail, dict) and hdetail.get("id") and af.get("detail") and hdetail.get("id") != af.get("detail"):
            divergences.append(f"详情事项：App {af.get('detail')} vs HTML {hdetail.get('id')}")
        if isinstance(hdetail, dict) and hdetail.get("statusText"):
            divergences.append(f"HTML 详情状态行文案：「{hdetail.get('statusText')}」")
    else:
        divergences.append("design/current/states 没有该场景的 fixture")
    row["fixtureDivergence"] = {"app": {"items": [i["id"] for i in aitems], "detail": af.get("detail"), "clients": [c["name"] for c in af.get("clients", [])], "sources": af.get("sources"), "routes": af.get("routes")},
                                "html": {"items": [i.get("id") for i in hitems], "detail": hdetail.get("id") if isinstance(hdetail, dict) else None},
                                "differences": divergences, "comparable": "内容不可逐项比；只能比布局与组件形态（两套独立合成数据）"}
    # ---------- 视觉对齐：脚本不判定，只登记数据 ----------
    d = f"{out}/compare/{sid}.app-vs-current.diff.txt"; cmp_png = f"{out}/compare/{sid}.png"
    row["visualAlignment"] = {
        "status": "NOT_JUDGED",
        "reason": "没有像素差阈值；compare/*.diff.txt 与像素差只是数据，像素级对齐不由脚本判定",
        "diff": open(d).read().strip() if os.path.exists(d) else None,
        "compareImage": f"compare/{sid}.png" if os.path.exists(cmp_png) else None,
    }
    ob = obs_scenes.get(sid)
    row["layoutReadability"] = ({"status": ob.get("layoutReadability", "UNKNOWN"), "observed": ob.get("observed"), "remaining": ob.get("remaining"),
                                 "reviewer": observations.get("reviewer"), "viewedAt": observations.get("viewedAt"),
                                 "observationsDesignCurrentHash": observations.get("designCurrentHash")}
                                if ob else {"status": "NOT_REVIEWED", "reason": "visual-observations.json 没有该场景；需人工逐张看 compare 图后填写"})
    if ob and observations.get("designCurrentHash") and design_hash and observations["designCurrentHash"] != design_hash:
        row["layoutReadability"]["stale"] = True
        row["layoutReadability"]["reason"] = f"观察时的 design/current 哈希 {observations['designCurrentHash']} 与本轮截图 {design_hash} 不同，需重看"
    rows.append(row)

def count(label, v): return sum(1 for r in rows if (r["capture"].get(label) or {}).get("status") == v)
srcs = ("app", "appCua", "htmlCurrent", "htmlPrototype")
capture_totals = {f"{k}.{v}": count(k, v) for k in srcs for v in ("PASS", "FAIL", "NOT_RUN")}
ax = next((r["capture"]["app"].get("extra", {}).get("axTree") for r in rows if (r["capture"].get("app") or {}).get("extra", {}).get("axTree")), None)
routing = next((r for r in rows if r["id"] == "settings-agents-routing"), {})
manifest = {
  "schema": "loopback-design-current/evidence/2", "generatedAt": datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds"),
  "commit": full, "commitShort": short, "host": subprocess.run(["hostname"], capture_output=True, text=True).stdout.strip(),
  "macos": subprocess.run(["sw_vers", "-productVersion"], capture_output=True, text=True).stdout.strip(),
  "display": {"width": 1920, "height": 1080, "scale": 1, "note": "harness 记录的 NSScreen.backingScaleFactor；本机 1 倍屏"},
  "viewports": {"popover": [372, 424], "settings": [760, 520], "settingsSidebar": 168, "prototypeSettingsHistorical": [720, 520]},
  "designCurrentHash": design_hash,
  "sources": {
    "app": "生产 ShellPopoverController / SettingsWindowController，模型为 UISnapshotFixtures 合成（金样例解码后改字段），不连服务",
    "htmlCurrent": "design/current（Worker A，未提交，按内容哈希标识），index.html?scene=<id>，CDP clip scale=1",
    "htmlPrototype": "旧 index.html 历史对照，真实点击驱动（IIFE 内 state 不可注入），720×520；旧原型没有的状态 NOT_RUN",
  },
  "captureCoverage": {"totals": capture_totals, "dimensionMismatches": dim_fail, "scenes": {r["id"]: r["capture"] for r in rows}},
  "visualAlignment": {"status": "NOT_JUDGED", "totals": {"NOT_JUDGED": len(rows)},
                      "reason": "像素差没有阈值；截图覆盖 PASS 不代表视觉对齐。本 manifest 只登记像素差数据，像素级对齐不由脚本判定。",
                      "scenes": {r["id"]: r["visualAlignment"] for r in rows}},
  "layoutReadability": {"note": "人工逐张查看 compare/<scene>.png 后记录的布局/可读性结论（FIXED/OK/FAIL/PARTIAL/NOT_REVIEWED），只回答“不重叠、不裁切、关键操作可见、状态文案对”，不是像素级一致。来源 visual-observations.json。",
                        "totals": {v: sum(1 for r in rows if r["layoutReadability"]["status"] == v) for v in ("FIXED", "OK", "PARTIAL", "FAIL", "NOT_REVIEWED")},
                        "reviewer": observations.get("reviewer"), "viewedAt": observations.get("viewedAt"),
                        "observationsDesignCurrentHash": observations.get("designCurrentHash"), "stale": bool(observations.get("designCurrentHash") and design_hash and observations["designCurrentHash"] != design_hash),
                        "scenes": {r["id"]: r["layoutReadability"] for r in rows}},
  "fixtureDivergence": {"note": "App（UISnapshotFixtures.swift）与 HTML（design/current/states/index.json）是两套独立合成数据；scenes.json 的 fixture.pointer 只指向 HTML 一侧。",
                        "scenes": {r["id"]: r["fixtureDivergence"] for r in rows}},
  "notRun": [
    {"item": "settings-agents-routing 选中态（App 侧）", "reason": "harness 进程不是 bundle App，进程内无障碍树为空，按不到智能体头像；不改生产代码", "axTree": ax},
    {"item": "旧原型 5 个状态", "reason": "executor-offline / rework / third-party-unassigned / artifact-missing / connection-not-running 在 index.html 演示数据里不存在"},
  ],
  "limitations": [
    "截图覆盖 ≠ 视觉对齐：覆盖只证明三类来源都截到且尺寸正确；视觉对齐要看 compare/*.png，由人判定，没有阈值前不写 PASS/FAIL。",
    "App 与 HTML fixture 不同（见 fixtureDivergence），对照图不能当内容一致性证据；第二批前应收敛成一份（例如 harness 直接读 states/index.json）。",
    "cua-driver 对 NSPopover 的取景与自截不同（箭头在框内、内容下移约 17pt、边角透明）；设置窗口两种方法逐像素相同。Popover 以自截为准。",
    "旧原型 720×520 只作历史对照，不能替代生产 760×520 证据。",
  ],
  "scenes": rows,
}
json.dump(manifest, open(f"{out}/manifest.json", "w"), ensure_ascii=False, indent=2)

# ---------- coverage.md：两张表分开 ----------
def cell(e):
    if not e: return "—"
    if e.get("status") == "PASS" and e.get("px"): return f"PASS {e['px'][0]}×{e['px'][1]}"
    return f"{e['status']}{((' ' + (e.get('reason') or '')[:48])) if e.get('reason') else ''}"
L = ["# 第一批 12 场景证据：截图覆盖与视觉对齐分开记", "",
     f"commit `{short}` · design/current 内容哈希 `{design_hash}` · 生成 {manifest['generatedAt']} · 视口 Popover 372×424、设置 760×520（旧原型 720×520 仅历史对照）", "",
     "## 1. 截图覆盖（三类来源是否截到、像素尺寸是否正确）", "",
     "**覆盖 PASS 只说明截到了且尺寸对，不代表视觉对齐。**", "",
     "| 场景 | 目标 | App 自截 1:1 | App cua 互证 | HTML current | HTML 旧原型 | 场景附注 |", "|---|---|---|---|---|---|---|"]
for r in rows:
    c = r["capture"]; ex = (c.get("app") or {}).get("extra") or {}
    notes = []
    if "expanded" in ex: notes.append("展开进行中行")
    if ex.get("scrolledToBottom"): notes.append("详情滚到底")
    if ex.get("selectionStatus") == "NOT_RUN" or ex.get("agentSelected") is False: notes.append("选中态 NOT_RUN（AX 树空，按不到头像）")
    if ex.get("axTree", {}).get("written"): notes.append(f"AX 树已落盘 ax-tree.txt（{ex['axTree'].get('lines')} 行）")
    elif ex.get("axTree"): notes.append(f"AX 树未落盘：{ex['axTree'].get('error')}")
    L.append(f"| `{r['id']}` | {r['target']} | {cell(c.get('app'))} | {cell(c.get('appCua'))} | {cell(c.get('htmlCurrent'))} | {cell(c.get('htmlPrototype'))} | {'；'.join(notes)} |")
t_ = capture_totals
L += ["", f"合计：App {t_['app.PASS']} PASS / {t_['app.FAIL']} FAIL / {t_['app.NOT_RUN']} NOT_RUN；cua 互证 {t_['appCua.PASS']} PASS；HTML current {t_['htmlCurrent.PASS']}/{t_['htmlCurrent.PASS']+t_['htmlCurrent.FAIL']+t_['htmlCurrent.NOT_RUN']}；旧原型 {t_['htmlPrototype.PASS']} PASS、{t_['htmlPrototype.NOT_RUN']} NOT_RUN；尺寸不符 {dim_fail}。", ""]
L += ["## 2. 视觉对齐（App 自截 vs HTML current）— 脚本不判定", "",
      "像素差没有阈值，`compare/<scene>.app-vs-current.diff.txt` 只是数据；逐场景结论由人工看 `compare/<scene>.png`（自截 | HTML 当前 | 旧原型）判定，见联合复核。R 通道差集中在右下红色光晕区，是材质与渐变位置差异。", "",
      "| 场景 | 视觉对齐 | App vs HTML 像素差（meanAbsDiff R/G/B，>24 的像素占比） | fixture 差异（App vs HTML） |", "|---|---|---|---|"]
for r in rows:
    v = r["visualAlignment"]; d = (v.get("diff") or "—").replace("  ", "，")
    fd = r["fixtureDivergence"]["differences"]
    L.append(f"| `{r['id']}` | 未判定（无阈值） | {d} | {'；'.join(fd) if fd else '—'} |")
L += ["", f"合计：未判定 {len(rows)}（没有阈值，不写 PASS/FAIL）。", "",
      "## 2b. 布局与可读性（人工逐张看 compare 图的结论，不是像素级）", "",
      f"reviewer `{observations.get('reviewer')}`，查看时间 {observations.get('viewedAt')}，观察时 design/current 哈希 `{observations.get('designCurrentHash')}`" + ("（**与本轮截图哈希不同，观察已过期，需重看**）" if (observations.get("designCurrentHash") and design_hash and observations["designCurrentHash"] != design_hash) else "") + "。FIXED = 本轮修复生效；OK = 可读；FAIL = 仍有布局缺陷；PARTIAL = 部分修复。", "",
      "| 场景 | 布局/可读性 | 看到的 | 仍不同/待修 |", "|---|---|---|---|"]
for r in rows:
    lr = r["layoutReadability"]
    if lr["status"] == "NOT_REVIEWED":
        L.append(f"| `{r['id']}` | NOT_REVIEWED | — | {lr.get('reason','')} |")
    else:
        L.append(f"| `{r['id']}` | {lr['status']} | {(lr.get('observed') or '').replace('|','／')} | {(lr.get('remaining') or '').replace('|','／')} |")
lt = {v: sum(1 for r in rows if r["layoutReadability"]["status"] == v) for v in ("FIXED", "OK", "PARTIAL", "FAIL", "NOT_REVIEWED")}
L += ["", f"合计：FIXED {lt['FIXED']}、OK {lt['OK']}、PARTIAL {lt['PARTIAL']}、FAIL {lt['FAIL']}、NOT_REVIEWED {lt['NOT_REVIEWED']}。", "",
      "## 3. 已知限制", "",
      "- 截图覆盖 ≠ 视觉对齐。覆盖只证明三类来源都截到且尺寸正确。",
      "- App 与 HTML 是两套独立合成数据（上表“fixture 差异”列），对照图只能比布局与组件形态，不能逐项比内容；`scenes.json` 的 `fixture.pointer` 只登记 HTML 一侧。",
      "- cua-driver 对 NSPopover 取景与自截不同（箭头在框内、内容下移约 17pt、边角透明），Popover 以自截为准，cua 只互证设置窗口。复算：`compare/_self-vs-cua.txt`、`compare/_self-vs-cua-popover-list.png`。",
      "- 旧原型 720×520 只作历史对照；它没有的 5 个状态 NOT_RUN。",
      "- `settings-agents-routing` 选中态 App 侧 NOT_RUN：进程内 AX 树为空（`app/ax-tree.txt`），不改生产代码。"]
open(f"{out}/coverage.md", "w", encoding="utf-8").write("\n".join(L) + "\n")

# ---------- README.md 的生成块（只替换标记之间的内容）----------
readme = f"{root}/dist/design-current-v1/README.md"
block = ["<!-- BEGIN GENERATED（由 scripts/ui-evidence.sh 生成，勿手改） -->",
         f"生成 {manifest['generatedAt']}，commit `{short}`，design/current 内容哈希 `{design_hash}`。完整矩阵见 `evidence/{short}/coverage.md`、`evidence/{short}/manifest.json`。", "",
         "| 场景 | App 自截 | cua 互证 | HTML current | 旧原型 | 像素级对齐 | 布局/可读性（人工看图） |", "|---|---|---|---|---|---|---|"]
for r in rows:
    c = r["capture"]; lr = r["layoutReadability"]
    block.append(f"| `{r['id']}` | {cell(c.get('app'))} | {cell(c.get('appCua'))} | {cell(c.get('htmlCurrent'))} | {cell(c.get('htmlPrototype'))} | 未判定（无阈值） | {lr['status']}{('（观察过期）' if lr.get('stale') else '')} |")
block += ["", f"截图覆盖合计：App {t_['app.PASS']}/{len(rows)}，HTML current {t_['htmlCurrent.PASS']}/{len(rows)}，旧原型 {t_['htmlPrototype.PASS']}/{len(rows)}（其余 NOT_RUN）；像素级对齐未判定 {len(rows)}；布局/可读性：" + "、".join(f"{k} {v}" for k, v in manifest['layoutReadability']['totals'].items() if v) + f"。逐场景观察见 `evidence/{short}/coverage.md` §2b 与 `visual-observations.json`。",
          "<!-- END GENERATED -->"]
generated = "\n".join(block)
if os.path.exists(readme):
    txt = open(readme, encoding="utf-8").read()
    if "<!-- BEGIN GENERATED" in txt and "<!-- END GENERATED -->" in txt:
        txt = re.sub(r"<!-- BEGIN GENERATED（.*?-->.*?<!-- END GENERATED -->", generated, txt, flags=re.S)
    else:
        txt = txt.rstrip() + "\n\n## 矩阵（生成）\n\n" + generated + "\n"
    open(readme, "w", encoding="utf-8").write(txt)
print(f"coverage: App {t_['app.PASS']}/{len(rows)} PASS；HTML current {t_['htmlCurrent.PASS']}/{len(rows)}；旧原型 {t_['htmlPrototype.PASS']} PASS + {t_['htmlPrototype.NOT_RUN']} NOT_RUN；尺寸不符 {dim_fail}；视觉对齐未判定 {len(rows)}")
sys.exit(1 if dim_fail else 0)
PY
echo "# done $(date -u +%Y-%m-%dT%H:%M:%SZ)"
