#!/bin/zsh
# 第 0a 波平台探针（SPEC §19.12 RI-0）。用法：scripts/probe-platform.sh <step>
# step: swift | bundle | launch-app | go | keychain | launchd | cleanup
set -u
ROOT=${0:A:h:h}
P=$ROOT/probe
OUT=/tmp/loopback-probe
mkdir -p $OUT
UIDN=$(id -u)
LABEL=dev.loopback.probe
PLIST=$HOME/Library/LaunchAgents/$LABEL.plist
APP=$OUT/LoopbackProbe.app

case ${1:-} in
swift)
  cd $P/app && swift build -c debug 2>&1 | tail -3 && echo "--- swift test" && swift test 2>&1 | tail -6 ;;
bundle)
  cd $P/app && swift build -c release 2>&1 | tail -1
  rm -rf $APP && mkdir -p $APP/Contents/MacOS
  cp .build/release/ProbeApp $APP/Contents/MacOS/LoopbackProbe
  cat > $APP/Contents/Info.plist <<PL
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>dev.loopback.probe.app</string>
<key>CFBundleName</key><string>回环探针</string>
<key>CFBundleExecutable</key><string>LoopbackProbe</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>0.0.1</string>
<key>CFBundleVersion</key><string>1</string>
<key>LSUIElement</key><true/>
<key>LSMinimumSystemVersion</key><string>14.0</string>
</dict></plist>
PL
  codesign --force -s - $APP 2>&1 && codesign -dv $APP 2>&1 | grep -E 'Identifier|Signature|CDHash' ;;
launch-app)
  rm -f $OUT/app-results.txt
  PROBE_OUT=$OUT/app-results.txt PROBE_SMAPP=${PROBE_SMAPP:-0} open -W --env PROBE_OUT=$OUT/app-results.txt --env PROBE_SMAPP=${PROBE_SMAPP:-0} $APP &
  sleep ${WAIT:-8}; cat $OUT/app-results.txt 2>/dev/null ;;
go)
  cd $P/daemon && go build -o $OUT/probed-v1 . && go build -ldflags "-X main.build=v2" -o $OUT/probed-v2 . && ls -la $OUT/probed-* ;;
keychain)
  rm -f $OUT/daemon-results.txt
  PROBE_OUT=$OUT/daemon-results.txt $OUT/probed-v1 secret-set
  PROBE_OUT=$OUT/daemon-results.txt $OUT/probed-v1 secret-get
  PROBE_OUT=$OUT/daemon-results.txt $OUT/probed-v2 secret-get
  cat $OUT/daemon-results.txt ;;
launchd)
  BIN=${BIN:-$OUT/probed-v2}
  cat > $PLIST <<PL
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>$LABEL</string>
<key>ProgramArguments</key><array><string>$BIN</string><string>serve</string></array>
<key>EnvironmentVariables</key><dict><key>PROBE_OUT</key><string>$OUT/daemon-results.txt</string><key>PROBE_SOCK</key><string>$HOME/Library/Application Support/LoopbackProbe/run/loopbackd.sock</string></dict>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
<key>ThrottleInterval</key><integer>10</integer>
<key>ProcessType</key><string>Adaptive</string>
<key>StandardErrorPath</key><string>$OUT/daemon.stderr.log</string>
</dict></plist>
PL
  launchctl bootout gui/$UIDN/$LABEL 2>/dev/null
  echo "bootstrap: $(launchctl bootstrap gui/$UIDN $PLIST 2>&1; echo rc=$?)"
  sleep 2
  PID1=$(launchctl print gui/$UIDN/$LABEL 2>/dev/null | awk '/^\tpid =/{print $3}')
  echo "pid_after_bootstrap=$PID1"
  echo "kill -9 $PID1"; kill -9 $PID1 2>/dev/null; sleep 12
  PID2=$(launchctl print gui/$UIDN/$LABEL 2>/dev/null | awk '/^\tpid =/{print $3}')
  echo "pid_after_kill=$PID2 (relaunched=$([[ -n $PID2 && $PID2 != $PID1 ]] && echo yes || echo no))"
  echo "kickstart: $(launchctl kickstart -k gui/$UIDN/$LABEL 2>&1; echo rc=$?)"; sleep 2
  echo "--- disable 后再 bootstrap（模拟被禁用）"
  launchctl bootout gui/$UIDN/$LABEL 2>/dev/null; launchctl disable gui/$UIDN/$LABEL
  echo "bootstrap_when_disabled: $(launchctl bootstrap gui/$UIDN $PLIST 2>&1; echo rc=$?)"
  echo "print_disabled: $(launchctl print-disabled gui/$UIDN 2>/dev/null | grep $LABEL)"
  launchctl enable gui/$UIDN/$LABEL
  echo "bootstrap_after_enable: $(launchctl bootstrap gui/$UIDN $PLIST 2>&1; echo rc=$?)"; sleep 2
  echo "--- daemon results"; cat $OUT/daemon-results.txt ;;
cleanup)
  launchctl bootout gui/$UIDN/$LABEL 2>/dev/null; rm -f $PLIST
  PROBE_OUT=$OUT/daemon-results.txt $OUT/probed-v1 secret-del 2>/dev/null
  rm -rf "$HOME/Library/Application Support/LoopbackProbe"
  echo "cleanup done"; launchctl print gui/$UIDN/$LABEL >/dev/null 2>&1 && echo "WARN agent still loaded" || echo "agent removed" ;;
*) echo "usage: $0 swift|bundle|launch-app|go|keychain|launchd|cleanup"; exit 1 ;;
esac
