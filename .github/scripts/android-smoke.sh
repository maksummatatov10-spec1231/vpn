#!/usr/bin/env bash
set -euo pipefail
mkdir -p client/build/emulator
adb install -r OrbitVPN-Android.apk
adb shell wm size 780x1688
adb shell wm density 320
adb shell input keyevent 82
adb shell am start -W -n com.orbitvpn.client/.MainActivity
for attempt in {1..20}; do
  adb shell uiautomator dump /sdcard/orbit-ui.xml >/dev/null 2>&1 || true
  adb pull /sdcard/orbit-ui.xml "$RUNNER_TEMP/orbit-ui.xml" >/dev/null 2>&1 || true
  if grep -q 'ОТКЛЮЧЕНО' "$RUNNER_TEMP/orbit-ui.xml"; then break; fi
  sleep 2
done
grep -q 'ОТКЛЮЧЕНО' "$RUNNER_TEMP/orbit-ui.xml"
adb exec-out screencap -p > client/build/emulator/OrbitVPN-Pixel6.png
adb shell pidof com.orbitvpn.client >/dev/null
