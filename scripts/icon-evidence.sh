#!/bin/bash
# 生成 B 图标的真实 harness、App 和 design/current 证据。只打开测试进程自己的窗口；
# 不安装/替换 Loopback.app，不启动或重启当前 App/daemon。
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
OUT=${1:-"$ROOT/artifacts/icon-brand-b/evidence"}
BUILD="$ROOT/dist/icon-brand-b/.build"
PLUGIN=/Library/Developer/CommandLineTools/usr/lib/swift/host/plugins/testing/libTestingMacros.dylib
COMMIT=$(git -C "$ROOT" rev-parse HEAD)
SOURCE_TREE=$(git -C "$ROOT" write-tree)
SOURCE_DIRTY=$(git -C "$ROOT" status --porcelain -- app design/current scripts docs SPEC.md)
SOURCE_DIRTY_FLAG=0; [ -z "$SOURCE_DIRTY" ] || SOURCE_DIRTY_FLAG=1
# git write-tree 只覆盖已跟踪文件；未跟踪的品牌 PNG 不在里面。对 git status --porcelain 列出的每个文件
# （含未跟踪）再算内容哈希，合成 worktree 指纹，让未提交状态下的证据也能追溯到确切内容。
SOURCE_WORKTREE_FP=$( (printf '%s\n' "$SOURCE_DIRTY"; printf '%s\n' "$SOURCE_DIRTY" | awk '{print $2}' | while read -r f; do [ -f "$ROOT/$f" ] && shasum -a 256 "$ROOT/$f"; done) | shasum -a 256 | cut -c1-64)
DESIGN_HASH=$(cd "$ROOT/design/current" && find . -type f \( -name '*.html' -o -name '*.css' -o -name '*.js' -o -name '*.json' \) | sort | xargs shasum -a 256 | shasum -a 256 | cut -c1-16)
FEISHU_SHA=$(shasum -a 256 "$ROOT/app/Sources/LoopbackApp/Resources/Brand/Feishu.png" | awk '{print $1}')
APP_ICON_SHA=$(shasum -a 256 "$ROOT/app/Resources/AppIcon.png" | awk '{print $1}')
# 只清掉本脚本自己生成的东西（场景 PNG、manifest、app-icon/、html/）；crops/、crosscheck/、cindy-before-after/
# 是人工派生的对照材料，不在这里重生成，留着，免得整目录 rm -rf 把它们一并删掉。
mkdir -p "$OUT"
rm -f "$OUT"/*.png "$OUT/manifest.json"
[ "${SKIP_APP_BUILD:-0}" = 1 ] || rm -rf "$OUT/app-icon"
[ "${SKIP_HTML:-0}" = 1 ] || rm -rf "$OUT/html"

if [ "${SKIP_BUILD:-0}" != 1 ]; then
  (cd "$ROOT/app" && swift build --build-tests --build-path "$BUILD" \
    -Xswiftc -load-plugin-library -Xswiftc "$PLUGIN")
fi
(cd "$ROOT/app" && LOOPBACK_ICON_SNAPSHOT_DIR="$OUT" LOOPBACK_UI_COMMIT="$COMMIT" \
  LOOPBACK_SOURCE_TREE="$SOURCE_TREE" LOOPBACK_SOURCE_DIRTY="$SOURCE_DIRTY_FLAG" LOOPBACK_DESIGN_HASH="$DESIGN_HASH" \
  LOOPBACK_FEISHU_SHA="$FEISHU_SHA" LOOPBACK_APP_ICON_SHA="$APP_ICON_SHA" LOOPBACK_SOURCE_WORKTREE_FP="$SOURCE_WORKTREE_FP" \
  LOOPBACK_CINDY_SMALL_SIZE_REVIEW="DONE 2026-12-04 Worker B: artifacts/icon-brand-b/visual-observations.json + cindy-before-after/" \
  swift test --skip-build --build-path "$BUILD" --filter IconSnapshotHarness)

if [ "${SKIP_APP_BUILD:-0}" != 1 ]; then
  "$ROOT/scripts/build-app.sh" --no-install
fi
swift "$ROOT/scripts/capture-app-icon.swift" "$ROOT/dist/Loopback.app" "$OUT/app-icon" app-icon

if [ "${SKIP_HTML:-0}" != 1 ]; then
  "$ROOT/scripts/prototype-shots.sh" --out "$OUT/html" --commit "$COMMIT" \
    --scenes settings-connectors,settings-agents,settings-agents-routing --sources current
fi
python3 "$ROOT/scripts/check-icon-evidence.py" "$OUT"
echo "B icon evidence: $OUT"
