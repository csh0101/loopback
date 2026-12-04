#!/bin/bash
# 渲染 AppIcon.svg → AppIcon.png。ego-browser 的 nodejs 不继承 cwd/env，所以只注入已解析的仓库根目录。
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
command -v ego-browser >/dev/null || { echo "需要 ego-browser；日常 build-app.sh 不需要它" >&2; exit 1; }
JS=$(mktemp "${TMPDIR:-/tmp}/loopback-render-app-icon.XXXXXX.js")
trap 'rm -f "$JS"' EXIT
ROOT_JSON=$(python3 -c 'import json,sys; print(json.dumps(sys.argv[1]))' "$ROOT")
sed "s|@@ROOT@@|$ROOT_JSON|" "$ROOT/scripts/render-app-icon-master.js" > "$JS"
ego-browser nodejs < "$JS"
