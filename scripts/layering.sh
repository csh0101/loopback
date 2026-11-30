#!/bin/bash
# 分层约束检查（SPEC §3.5、CR-6）。由 scripts/check.sh 调用，也可单独运行。
#   - internal/protocol 不依赖任何其他 internal 包；
#   - internal/core 只依赖 protocol、store、config；
#   - internal/sources/* 不依赖 rpc；
#   - internal/cli（含子包）只依赖 protocol、config、skilltext；
#   - 只有 internal/store 可以直接导入 SQLite 驱动或 database/sql；
#   - internal/slice（第 0b 波临时实现）只能被 server/e2e 导入。
# 依赖按传递闭包（go list .Deps）检查，数据库与 slice 的直接导入也检查测试文件。
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT/server"
export GOTOOLCHAIN=local
MOD=$(go list -m)
fail=0
violate() { echo "layering: $1"; fail=1; }

listing=$(mktemp)
trap 'rm -f "$listing"' EXIT
go list -f '{{.ImportPath}}|{{join .Imports " "}} {{join .TestImports " "}} {{join .XTestImports " "}}|{{join .Deps " "}}' ./... > "$listing"
while IFS='|' read -r pkg imports deps; do
  rel=${pkg#"$MOD"/}
  internal_deps=()
  for d in $deps; do
    case $d in "$MOD"/internal/*) internal_deps+=("${d#"$MOD"/internal/}") ;; esac
  done
  case $rel in
    internal/protocol|internal/protocol/*)
      for d in ${internal_deps[@]+"${internal_deps[@]}"}; do violate "$rel 依赖了 internal/$d"; done ;;
    internal/core|internal/core/*)
      for d in ${internal_deps[@]+"${internal_deps[@]}"}; do
        case $d in protocol|store|config) ;; *) violate "$rel 依赖了 internal/${d}（只允许 protocol、store、config）" ;; esac
      done ;;
    internal/sources|internal/sources/*)
      for d in ${internal_deps[@]+"${internal_deps[@]}"}; do
        case $d in rpc|rpc/*) violate "$rel 依赖了 internal/$d" ;; esac
      done ;;
    internal/cli|internal/cli/*)
      for d in ${internal_deps[@]+"${internal_deps[@]}"}; do
        case $d in protocol|config|skilltext|cli|cli/*) ;; *) violate "$rel 依赖了 internal/${d}（只允许 protocol、config、skilltext）" ;; esac
      done ;;
  esac
  for i in $imports; do
    case $i in
      modernc.org/sqlite*|database/sql|database/sql/*|github.com/mattn/go-sqlite3*)
        case $rel in internal/store|internal/store/*) ;; *) violate "$rel 直接导入了 ${i}（只有 internal/store 可以打开 SQLite）" ;; esac ;;
      "$MOD"/internal/slice)
        case $rel in e2e|e2e/*) ;; *) violate "$rel 导入了 internal/slice（只给 server/e2e 使用）" ;; esac ;;
    esac
  done
done < "$listing"

if [ $fail -ne 0 ]; then
  echo "layering: FAILED"
  exit 1
fi
echo "layering: ok"
