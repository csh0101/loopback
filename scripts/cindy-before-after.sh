#!/bin/bash
# Cindy 前后对比：同一生产组件（SettingsAgentBrandIcon / SettingsConnectorIcon，28pt 调用不变），只换 Brand/Cindy.png。
# “前”= e004e21 的 mark-dark（512×512，SHA 6c3bd6cc…），“后”= 官方 1024×1024 RGBA（SHA bd2ba607…）。
# 两边都是 IconSnapshotHarness 的真实窗口截图（窗口服务器 1x），这里只做裁切 + 最近邻放大 + 拼图，不重新渲染。
#
# 用法：scripts/cindy-before-after.sh <before-dir> [after-dir] [out-dir]
#   before-dir  用旧 Cindy.png 构建后跑 IconSnapshotHarness 的输出目录（manifest.agentIconSHA256.cindy 必须是 6c3bd6cc…）
#   after-dir   默认 artifacts/icon-brand-b/evidence（manifest.agentIconSHA256.cindy 必须是 bd2ba607…）
#   out-dir     默认 artifacts/icon-brand-b/cindy-before-after
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
BEFORE=${1:?before dir}
AFTER=${2:-"$ROOT/artifacts/icon-brand-b/evidence"}
OUT=${3:-"$ROOT/artifacts/icon-brand-b/cindy-before-after"}
CROPS="$ROOT/artifacts/icon-brand-b/evidence/crops"
TOOL=${ICON_COMPARE:-"$ROOT/dist/icon-brand-b/worker-b/tools/icon-compare"}
[ -x "$TOOL" ] || { swiftc -O -target arm64-apple-macos14.0 "$ROOT/scripts/icon-compare.swift" -o "$TOOL"; }
mkdir -p "$OUT" "$CROPS" "$OUT/before-e004e21-mark-dark"

# 两边的来源必须对得上，否则拼出来的不是“前后”。
cindy_sha() { python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["agentIconSHA256"]["cindy"])' "$1/manifest.json"; }
BEFORE_SHA=$(cindy_sha "$BEFORE"); AFTER_SHA=$(cindy_sha "$AFTER")
[ "$BEFORE_SHA" = "6c3bd6ccb99b3b13ebe4fdc1a76635a8f737a3b1f2bb369aba5a7acbeb84037a" ] || { echo "before dir cindy sha = $BEFORE_SHA, expected mark-dark"; exit 1; }
[ "$AFTER_SHA" = "bd2ba6074d010fc0682ebbd3a812a5d914a062401fd7e7423e518d5c15637989" ] || { echo "after dir cindy sha = $AFTER_SHA, expected official 1024"; exit 1; }
# 把“前”的 14 张原图和 manifest 留一份，对比图才能追溯（before 目录本身在 dist/，不进仓库）。
cp "$BEFORE"/*.png "$BEFORE/manifest.json" "$OUT/before-e004e21-mark-dark/"

L_BEFORE="前 · e004e21 mark-dark，512×512 PNG，SHA 6c3bd6cc…（同一生产组件，只换 Cindy.png）"
L_AFTER="后 · 官方 1024×1024 RGBA，1,542,691 bytes，SHA bd2ba607…（makecindy/cindy@8457cd2）"
F_WINDOW="来源：IconSnapshotHarness 真实窗口截图（CGWindowListCreateImage，本机 1 倍屏，非 Retina）；最近邻放大，未插值未改色。生产调用 28pt，其余尺寸为缩放检查。"
F_OFFSCREEN="来源：NSHostingView.layer.render(in:) 离屏 2x（不是 2 倍屏截图）；最近邻放大。"

row() { # <png> <out> <x> <y> <w> <h> <scale>
  "$TOOL" crop-nn "$1" "$2" "$3" "$4" "$5" "$6" "$7" >/dev/null
}
# 矩阵几何（760×640，1x）：Cindy 行图标 48pt 在 x 532..579、y 174..221；列中心 155.5/235.5/315.5/395.5/475.5/555.5；状态行图标 28pt 在 y 525..552。
ROW_X=24; ROW_Y=170; ROW_W=576; ROW_H=70
STATE_X=20; STATE_Y=516; STATE_W=325; STATE_H=62
col_x() { python3 -c 'import sys; s=float(sys.argv[1]); c=float(sys.argv[2]); print(int(round(c - s/2 + 1e-9)))' "$1" "$2"; }
icon_y() { echo $((198 - $1 / 2)); }
W=$OUT/_work; rm -rf "$W"; mkdir -p "$W"

for variant in dark-window light-window; do
  row "$BEFORE/icon-matrix-$variant.png" "$W/row-before-$variant.png" $ROW_X $ROW_Y $ROW_W $ROW_H 4
  row "$AFTER/icon-matrix-$variant.png" "$W/row-after-$variant.png" $ROW_X $ROW_Y $ROW_W $ROW_H 4
  "$TOOL" stack "$OUT/cindy-row-$variant-x4.png" "Cindy 行 · 16/20/24/28/32/48pt · 真实窗口 1x · ${variant%-window} 背景 · 前 / 后" "$F_WINDOW" \
    "$L_BEFORE=$W/row-before-$variant.png" "$L_AFTER=$W/row-after-$variant.png" >/dev/null
done
# 离屏 2x 的坐标整体 ×2。
row "$BEFORE/icon-matrix-dark-2x.png" "$W/row-before-2x.png" $((ROW_X*2)) $((ROW_Y*2)) $((ROW_W*2)) $((ROW_H*2)) 2
row "$AFTER/icon-matrix-dark-2x.png" "$W/row-after-2x.png" $((ROW_X*2)) $((ROW_Y*2)) $((ROW_W*2)) $((ROW_H*2)) 2
"$TOOL" stack "$OUT/cindy-row-dark-offscreen-2x-x2.png" "Cindy 行 · 离屏 2x（图标组件 layer.render，非 Retina 截图）· 前 / 后" "$F_OFFSCREEN" \
  "$L_BEFORE=$W/row-before-2x.png" "$L_AFTER=$W/row-after-2x.png" >/dev/null

# 16pt 与 28pt 单独 ×8（真实窗口 1x，深色）：左前右后，各一张。
for s in 16 28; do
  x=$(col_x "$s" 155.5); [ "$s" = 28 ] && x=$(col_x "$s" 395.5); y=$(icon_y "$s"); pad=4
  row "$BEFORE/icon-matrix-dark-window.png" "$W/icon-$s-before.png" $((x-pad)) $((y-pad)) $((s+2*pad)) $((s+2*pad)) 8
  row "$AFTER/icon-matrix-dark-window.png" "$W/icon-$s-after.png" $((x-pad)) $((y-pad)) $((s+2*pad)) $((s+2*pad)) 8
  note="缩放检查尺寸，生产不用"; [ "$s" = 28 ] && note="生产调用尺寸"
  "$TOOL" side "$OUT/cindy-${s}pt-dark-window-x8.png" "Cindy ${s}pt（${note}）· 真实窗口 1x · 深色背景 · 最近邻 ×8 · 左前右后" "$F_WINDOW" \
    "$L_BEFORE=$W/icon-$s-before.png" "$L_AFTER=$W/icon-$s-after.png" >/dev/null
done

# 28pt 状态行：正常 / 离线 / 选中 / 禁用 / 错误。
row "$BEFORE/icon-matrix-dark-window.png" "$W/state-before.png" $STATE_X $STATE_Y $STATE_W $STATE_H 3
row "$AFTER/icon-matrix-dark-window.png" "$W/state-after.png" $STATE_X $STATE_Y $STATE_W $STATE_H 3
"$TOOL" stack "$OUT/cindy-state-row-x3.png" "Cindy 28pt 状态行 · 真实窗口 1x · 正常 / 离线 / 选中 / 禁用 / 错误 · 前 / 后" "$F_WINDOW 离线=去色+降透明；选中=外层底板；错误由文字和按钮表达，图标本身不变。" \
  "$L_BEFORE=$W/state-before.png" "$L_AFTER=$W/state-after.png" >/dev/null

# 场景：同一 harness 场景的前 / 后整窗（760×520），每张图两组。
scene_pair() { # <out> <title> <scene-a> <scene-b>
  for sc in "$3" "$4"; do
    "$TOOL" side "$W/pair-$sc.png" "" "" "前 $sc=$BEFORE/$sc.png" "后 $sc=$AFTER/$sc.png" >/dev/null
  done
  "$TOOL" stack "$OUT/$1" "$2 · 真实窗口 1x · 左前右后" "$F_WINDOW" "$3=$W/pair-$3.png" "$4=$W/pair-$4.png" >/dev/null
}
scene_pair scenes-gallery-connected-offline.png "场景 · 智能体列表（Cindy 在线 / 离线）" gallery-connected gallery-offline
scene_pair scenes-gallery-stale-disabled.png "场景 · 智能体列表（stale / disabled）" gallery-stale gallery-disabled
scene_pair scenes-gallery-error-agent-detail-offline.png "场景 · 连接错误 / Cindy 详情离线" gallery-error agent-detail-offline
scene_pair scenes-route-selected-unselected.png "场景 · 路由（选中 Cindy / 未选中）" route-selected route-unselected
scene_pair scenes-route-offline-feishu-detail-error.png "场景 · 路由（Codex 选中，Cindy 离线）/ 飞书详情错误" route-offline feishu-detail-error

# crops/：审阅用的放大裁切（不是独立证据）。
row "$AFTER/icon-matrix-dark-window.png" "$CROPS/real-1x-16pt-column-x8.png" 140 108 32 352 8
row "$AFTER/icon-matrix-dark-window.png" "$CROPS/real-1x-28pt-column-x6.png" 380 108 32 352 6
row "$AFTER/icon-matrix-dark-window.png" "$CROPS/real-1x-state-row-x3.png" $STATE_X $STATE_Y $STATE_W $STATE_H 3
row "$AFTER/app-icon/app-icon-32.png" "$W/app-icon-32-x4.png" 0 0 32 32 4
row "$AFTER/app-icon/app-icon-64.png" "$W/app-icon-64-x4.png" 0 0 64 64 4
"$TOOL" side "$CROPS/app-icon-32-64-x4-nearest.png" "" "" "32pt×4=$W/app-icon-32-x4.png" "64pt×4=$W/app-icon-64-x4.png" >/dev/null
sips -z 128 128 "$AFTER/app-icon/app-icon-16.png" --out "$CROPS/app-icon-16-x8-sips.png" >/dev/null
rm -rf "$W"
cat > "$CROPS/README.txt" <<'EOF'
# crops/ 说明：从 evidence/ 的真实窗口 1x 截图裁出并放大（文件名含 x8/x6/x4/x3），用于逐张审阅时看像素结构；x8/x6/x4/x3 = 最近邻放大（保留像素），sips = sips 双三次放大（仅 app-icon-16）。它们不是独立证据，尺寸与哈希以 manifest.json 为准。
EOF
cat > "$OUT/README.md" <<EOF
# Cindy 前后对比（Worker B，$(date +%Y-%m-%d)）

同一生产组件、同一份代码，只换 \`app/Sources/LoopbackApp/Resources/Brand/Cindy.png\`，两边都用 \`IconSnapshotHarness\` 截真实窗口：

| | 来源 | 尺寸 / 编码 | SHA-256 |
|---|---|---|---|
| 前 | e004e21 的 mark-dark（旧 Cindy.png） | 512×512 | \`$BEFORE_SHA\` |
| 后 | makecindy/cindy\@8457cd23 \`apps/desktop/resources/icon-master-1024.png\` | 1024×1024 RGBA，1,542,691 bytes | \`$AFTER_SHA\` |

- \`before-e004e21-mark-dark/\`：用旧 PNG 构建（xctest 内 bundle 的 Cindy.png 哈希核对为 6c3bd6cc…）后跑 harness 的 14 张原图和 manifest；构建后又换回新 PNG 并核对哈希。
- \`cindy-row-*-x4.png\`：矩阵 Cindy 行 16/20/24/28/32/48pt；\`cindy-16pt-dark-window-x8.png\` / \`cindy-28pt-dark-window-x8.png\`：16pt 和生产 28pt 的 ×8 最近邻放大；\`cindy-state-row-x3.png\`：28pt 正常 / 离线 / 选中 / 禁用 / 错误。
- \`scenes-*.png\`：harness 场景整窗（左前右后）。
- 所有 \`*-window*\` 图来自 CGWindowListCreateImage 的真实窗口截图，本机 1 倍屏；\`offscreen-2x\` 来自 layer.render 离屏 2x，不是 Retina 截图。放大都是最近邻，没有插值或改色。
- 重新生成：\`scripts/icon-compare.swift\`（裁切 / 拼图工具）和本目录由 \`scripts/cindy-before-after.sh <before-dir>\` 生成。
EOF
echo "wrote $OUT"
ls -la "$OUT" | sed 's/^/  /'
