#!/bin/bash
# 一键检查（SPEC §20.1、PACKAGES.json meta.rules）：任一步失败即以非 0 退出。
# 完整输出写到 /tmp/loopback-check.log（可用 LOOPBACK_CHECK_LOG 覆盖）。
#   1. gofmt -l 为空
#   2. go vet ./...
#   3. go test -race ./...（跳过 TestFull_ 前缀的完整规模测试）
#   4. scripts/layering.sh（§3.5 分层约束）
#   5. app/ 下 swift build
#   6. app/ 下 swift test（swift-testing；含金样例 P-10S）
set -uo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
LOG=${LOOPBACK_CHECK_LOG:-/tmp/loopback-check.log}
export GOTOOLCHAIN=local
: > "$LOG"

step() {
  local name=$1; shift
  echo "==> $name" | tee -a "$LOG"
  if "$@" >>"$LOG" 2>&1; then
    echo "ok: $name" | tee -a "$LOG"
  else
    echo "FAIL: $name（完整输出见 $LOG）" | tee -a "$LOG"
    echo "---- 最后 40 行 ----"; tail -n 40 "$LOG"
    exit 1
  fi
}

gofmt_clean() {
  local out
  out=$(cd "$ROOT/server" && gofmt -l .)
  if [ -n "$out" ]; then echo "gofmt 需要格式化：" ; echo "$out"; return 1; fi
}

# swift build 偶发 “plugin for module 'TestingMacros' not found”（缓存状态问题），遇到时清掉 .build 重试一次。
swift_in_app() {
  local tmp; tmp=$(mktemp)
  if (cd "$ROOT/app" && swift "$@") >"$tmp" 2>&1; then cat "$tmp"; rm -f "$tmp"; return 0; fi
  cat "$tmp"
  if grep -q "TestingMacros" "$tmp"; then
    rm -f "$tmp"; echo "检测到 TestingMacros 插件缓存问题，清理 app/.build 后重试"
    rm -rf "$ROOT/app/.build"
    (cd "$ROOT/app" && swift "$@")
    return $?
  fi
  rm -f "$tmp"; return 1
}

step "gofmt -l" gofmt_clean
step "go vet ./..." bash -c "cd '$ROOT/server' && go vet ./..."
step "go test -race ./...（不含 TestFull_）" bash -c "cd '$ROOT/server' && go test -race -count=1 -skip '^TestFull_' ./..."
step "scripts/layering.sh" "$ROOT/scripts/layering.sh"
step "swift build" swift_in_app build
step "swift test" swift_in_app test
echo "check: all passed" | tee -a "$LOG"
