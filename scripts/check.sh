#!/bin/bash
# 一键检查（SPEC §20.1、PACKAGES.json meta.rules）：任一步失败即以非 0 退出。
# 完整输出写到 /tmp/loopback-check.log（可用 LOOPBACK_CHECK_LOG 覆盖）。
#   1. gofmt -l 为空
#   2. go vet ./...
#   3. go test -race ./...（跳过 TestFull_ 前缀的完整规模测试）
#   4. scripts/layering.sh（§3.5 分层约束）
#   5. app/ 下 swift build
#   6. app/ 下编译测试目标并 swift test（swift-testing；含金样例 P-10S）
set -euo pipefail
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
    echo "FAIL: ${name}（完整输出见 ${LOG}）" | tee -a "$LOG"
    echo "---- 最后 40 行 ----"; tail -n 40 "$LOG"
    exit 1
  fi
}

gofmt_clean() {
  local out
  out=$(cd "$ROOT/server" && gofmt -l .) || return 1
  if [ -n "$out" ]; then echo "gofmt 需要格式化：" ; echo "$out"; return 1; fi
}

# 只有 Command Line Tools 的 swift-testing 有一个工具链缺陷：编译测试目标时偶发
# “plugin for module 'TestingMacros' not found”（同一份代码时好时坏，约一半概率）。
# 因此先单独编译测试目标，只在遇到这条错误时重试（最多 6 次），再用 --skip-build 运行测试。
# 其他编译错误不重试，测试失败也不重试。
swift_build_tests() {
  local tmp; tmp=$(mktemp)
  for i in 1 2 3 4 5 6; do
    if (cd "$ROOT/app" && swift build --build-tests) >"$tmp" 2>&1; then
      cat "$tmp"; rm -f "$tmp"; return 0
    fi
    cat "$tmp"
    if ! grep -q "plugin for module 'TestingMacros' not found" "$tmp"; then rm -f "$tmp"; return 1; fi
    echo "第 $i 次编译测试目标遇到 TestingMacros 插件缺陷，重试"
  done
  rm -f "$tmp"; return 1
}

step "gofmt -l" gofmt_clean
step "go vet ./..." bash -c "cd '$ROOT/server' && go vet ./..."
step "go test -race ./...（不含 TestFull_）" bash -c "cd '$ROOT/server' && go test -race -count=1 -skip '^TestFull_' ./..."
step "scripts/layering.sh" "$ROOT/scripts/layering.sh"
step "icon resources" python3 "$ROOT/scripts/check-icon-resources.py"
step "swift build" bash -c "cd '$ROOT/app' && swift build"
step "swift build --build-tests" swift_build_tests
step "swift test" bash -c "cd '$ROOT/app' && swift test --skip-build"
echo "check: all passed" | tee -a "$LOG"
