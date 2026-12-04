#!/bin/bash
# 构建 Loopback.app（SPEC §3.6）：编译 Go 二进制与 Swift release 版本，组装 bundle，ad-hoc 签名，输出到 dist/。
#   scripts/build-app.sh --no-install   只构建到 dist/Loopback.app
#   scripts/build-app.sh                构建后安装到 ~/Applications 并用 lsregister 登记（AM-001）
# 环境变量：LOOPBACK_VERSION（默认 0.1.0）、LOOPBACK_BUILD（默认 git 提交数）。
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
INSTALL=1
for a in "$@"; do
  case $a in
    --no-install) INSTALL=0 ;;
    *) echo "用法：$0 [--no-install]" >&2; exit 2 ;;
  esac
done
export GOTOOLCHAIN=local
VERSION=${LOOPBACK_VERSION:-0.1.0}
BUILD=${LOOPBACK_BUILD:-$(git -C "$ROOT" rev-list --count HEAD 2>/dev/null || echo 1)}
DIST=$ROOT/dist
APP=$DIST/Loopback.app
LSREGISTER=/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister

python3 "$ROOT/scripts/check-icon-resources.py"

echo "==> Go 二进制（${VERSION}）"
mkdir -p "$DIST/bin"
(cd "$ROOT/server" && GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -trimpath \
  -ldflags "-s -w -X main.Version=$VERSION" -o "$DIST/bin/" ./cmd/loopbackd ./cmd/loopbackctl)

echo "==> Swift release"
(cd "$ROOT/app" && swift build -c release --product LoopbackApp)
SWIFT_BUILD_DIR=$(cd "$ROOT/app" && swift build -c release --show-bin-path)
SWIFT_BIN="$SWIFT_BUILD_DIR/LoopbackApp"
SWIFT_RESOURCE_BUNDLE="$SWIFT_BUILD_DIR/Loopback_LoopbackApp.bundle"
[ -x "$SWIFT_BIN" ] || { echo "缺少 Swift 可执行文件：$SWIFT_BIN" >&2; exit 1; }
[ -f "$SWIFT_RESOURCE_BUNDLE/Contents/Resources/Brand/Feishu.png" ] || [ -f "$SWIFT_RESOURCE_BUNDLE/Brand/Feishu.png" ] || {
  echo "缺少 SwiftPM 品牌资源包：$SWIFT_RESOURCE_BUNDLE" >&2; exit 1;
}

echo "==> 组装 $APP"
rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources/bin"
cp "$SWIFT_BIN" "$APP/Contents/MacOS/Loopback"
cp "$DIST/bin/loopbackd" "$DIST/bin/loopbackctl" "$APP/Contents/Resources/bin/"
ditto "$SWIFT_RESOURCE_BUNDLE" "$APP/Contents/Resources/Loopback_LoopbackApp.bundle"
iconutil --convert icns "$ROOT/app/Resources/AppIcon.iconset" --output "$APP/Contents/Resources/AppIcon.icns"
PLIST=$APP/Contents/Info.plist
if [ -f "$ROOT/app/Resources/Info.plist" ]; then
  cp "$ROOT/app/Resources/Info.plist" "$PLIST" # 由 P17 维护
else
  cat > "$PLIST" <<PL
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>dev.loopback.app</string>
<key>CFBundleName</key><string>回环</string>
<key>CFBundleDisplayName</key><string>回环</string>
<key>CFBundleExecutable</key><string>Loopback</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleIconFile</key><string>AppIcon</string>
<key>CFBundleShortVersionString</key><string>0</string>
<key>CFBundleVersion</key><string>0</string>
<key>LSUIElement</key><true/>
<key>LSMinimumSystemVersion</key><string>14.0</string>
</dict></plist>
PL
fi
# §3.6 必需键：统一由脚本写入，保证与构建版本一致。
plutil -replace CFBundleIdentifier -string dev.loopback.app "$PLIST"
plutil -replace CFBundleName -string "回环" "$PLIST"
plutil -replace CFBundleExecutable -string Loopback "$PLIST"
plutil -replace CFBundleIconFile -string AppIcon "$PLIST"
plutil -replace CFBundleShortVersionString -string "$VERSION" "$PLIST"
plutil -replace CFBundleVersion -string "$BUILD" "$PLIST"
plutil -replace LSUIElement -bool true "$PLIST"
plutil -replace LSMinimumSystemVersion -string 14.0 "$PLIST"
plutil -lint "$PLIST"

echo "==> ad-hoc 签名"
codesign --force -s - "$APP/Contents/Resources/bin/loopbackd"
codesign --force -s - "$APP/Contents/Resources/bin/loopbackctl"
codesign --force -s - "$APP"
codesign --verify --deep --strict "$APP"
"$APP/Contents/MacOS/Loopback" --verify-icon-resources
"$APP/Contents/Resources/bin/loopbackd" --version
echo "已构建：$APP"

if [ $INSTALL -eq 0 ]; then
  exit 0
fi

echo "==> 安装到 ~/Applications 并登记（AM-001）"
mkdir -p "$HOME/Applications"
DEST=$HOME/Applications/Loopback.app
rm -rf "$DEST"
ditto "$APP" "$DEST"
"$LSREGISTER" -f "$DEST"
echo "已安装：$DEST"
