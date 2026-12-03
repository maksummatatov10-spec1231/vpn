#!/usr/bin/env bash
set -Eeuo pipefail
mkdir -p client/build/emulator
report() {
  local line=$1
  echo "::error::Android smoke stopped at line $line"
  adb exec-out screencap -p > client/build/emulator/OrbitVPN-Pixel6-failure.png || true
  adb shell dumpsys activity activities | grep -E 'mResumedActivity|topResumedActivity' | head -3 | while read -r info; do echo "::notice::$info"; done || true
  adb logcat -d -s AndroidRuntime Flutter flutter | tail -25 | while read -r info; do echo "::notice::$info"; done || true
}
trap 'report "$LINENO"' ERR
adb install -r OrbitVPN-Android.apk
adb shell wm size 780x1688
adb shell wm density 320
adb shell input keyevent 82
adb shell am start -W -n com.orbitvpn.client/.MainActivity
for attempt in {1..12}; do
  if adb shell dumpsys activity activities | grep -E 'mResumedActivity|topResumedActivity' | grep -q 'com.orbitvpn.client/.MainActivity'; then break; fi
  sleep 2
done
adb shell dumpsys activity activities | grep -E 'mResumedActivity|topResumedActivity' | grep 'com.orbitvpn.client/.MainActivity'
sleep 3
adb exec-out screencap -p > client/build/emulator/OrbitVPN-Pixel6.png
adb shell uiautomator dump /sdcard/orbit-ui.xml >/dev/null 2>&1 && adb pull /sdcard/orbit-ui.xml "$RUNNER_TEMP/orbit-ui.xml" || true
adb shell pidof com.orbitvpn.client >/dev/null
python3 - <<'PY'
from pathlib import Path
from struct import unpack
p = Path('client/build/emulator/OrbitVPN-Pixel6.png').read_bytes()
assert p[:8] == b'\x89PNG\r\n\x1a\n' and len(p) > 15000
assert unpack('>II', p[16:24]) == (780, 1688)
PY
