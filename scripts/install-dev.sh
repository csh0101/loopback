#!/bin/bash
# 开发安装（SPEC §3.6）：构建并安装 Loopback.app 到 ~/Applications、在 LaunchServices 登记，
# 停掉旧的后台服务，然后打开 App，由 App 按 §3.6 安装二进制、写 LaunchAgent 并 bootstrap。
# 会改动本机状态（~/Applications、LaunchAgent），只在开发机上手动运行。
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
LABEL=dev.loopback.loopbackd

"$ROOT/scripts/build-app.sh"

# 先停旧服务，服务不存在时忽略（§3.6 安装第 1 步）。App 启动时发现版本不一致会重新安装。
launchctl bootout "gui/$(id -u)/$LABEL" 2>/dev/null || true
pkill -x Loopback 2>/dev/null || true
sleep 1
open "$HOME/Applications/Loopback.app"
echo "已启动 ~/Applications/Loopback.app；请在 App 中确认后台服务状态（loopbackctl status）。"
