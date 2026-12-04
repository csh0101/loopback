#!/bin/bash
# 从已评审的 1024px 主图生成 macOS iconset。主图由 render-app-icon-master.js 从 AppIcon.svg 渲染，
# 这样阴影由 Chromium 完整绘制；日常构建只使用已入库的 PNG，不依赖浏览器。
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
MASTER=${1:-"$ROOT/app/Resources/AppIcon.png"}
OUT=${2:-"$ROOT/app/Resources/AppIcon.iconset"}
[ -f "$MASTER" ] || { echo "缺少 App 图标主图：$MASTER" >&2; exit 1; }
TMP=$(mktemp -d "${TMPDIR:-/tmp}/loopback-app-icon.XXXXXX")
trap 'rm -rf "$TMP"' EXIT
SPECS=(
  "icon_16x16.png 16"
  "icon_16x16@2x.png 32"
  "icon_32x32.png 32"
  "icon_32x32@2x.png 64"
  "icon_128x128.png 128"
  "icon_128x128@2x.png 256"
  "icon_256x256.png 256"
  "icon_256x256@2x.png 512"
  "icon_512x512.png 512"
  "icon_512x512@2x.png 1024"
)
for spec in "${SPECS[@]}"; do
  read -r name pixels <<< "$spec"
  sips -s format png -z "$pixels" "$pixels" "$MASTER" --out "$TMP/$name" >/dev/null
  actual=$(sips -g pixelWidth -g pixelHeight "$TMP/$name" | awk '/pixelWidth/{w=$2}/pixelHeight/{h=$2}END{print w "x" h}')
  [ "$actual" = "${pixels}x${pixels}" ] || { echo "$name 尺寸错误：$actual" >&2; exit 1; }
done
mkdir -p "$OUT"
for spec in "${SPECS[@]}"; do
  read -r name _ <<< "$spec"
  cp "$TMP/$name" "$OUT/$name"
done
echo "已生成 ${OUT}（10 个 PNG）"
