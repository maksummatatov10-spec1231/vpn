#!/usr/bin/env bash
set -Eeuo pipefail
mkdir -p client/build/emulator
report() {
  local line=$1
  echo "::error::Android smoke stopped at line $line"
  adb exec-out screencap -p > client/build/emulator/OrbitVPN-Pixel6-failure.png || true
  adb shell dumpsys activity activities | grep -E 'mResumedActivity|topResumedActivity' | head -3 | while read -r info; do echo "::notice::$info"; done || true
  adb logcat -d -b crash > "$RUNNER_TEMP/orbit-crash.txt" || true
  python3 - <<'PYCRASH'
from os import environ
from pathlib import Path
text=Path(environ['RUNNER_TEMP'],'orbit-crash.txt').read_text()
if text: print('::error::'+text[:3700].replace('%','%25').replace('\n','%0A'))
PYCRASH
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

tile='com.orbitvpn.client/.OrbitTileService'
adb shell cmd statusbar add-tile "$tile"
for attempt in {1..10}; do
  tiles=$(adb shell settings get secure sysui_qs_tiles)
  if [[ "$tiles" == *OrbitTileService* ]]; then break; fi
  sleep 1
done
[[ "$tiles" == *OrbitTileService* ]]
# Move the added tile to the first page on the clean test device.
original=${tiles//,custom($tile)/}
original=${original#custom($tile),}
adb shell "settings put secure sysui_qs_tiles 'custom($tile),$original'"
adb shell input keyevent 3
adb shell cmd statusbar expand-settings
sleep 2
adb exec-out screencap -p > client/build/emulator/OrbitVPN-QuickSettings.png
adb shell cmd statusbar click-tile "$tile"
for attempt in {1..12}; do
  if adb shell dumpsys activity activities | grep -E 'mResumedActivity|topResumedActivity' | grep -q 'com.orbitvpn.client/.MainActivity'; then break; fi
  sleep 1
done
adb shell dumpsys activity activities | grep -E 'mResumedActivity|topResumedActivity' | grep 'com.orbitvpn.client/.MainActivity'

# An unminified test build exercises the same native Xray and private process.
adb install -r -d client/build/app/outputs/apk/debug/app-debug.apk
probe_test=$(find client/build/app/outputs/apk -type f -name '*androidTest.apk' -print -quit)
[[ -n "$probe_test" ]]
adb install -r "$probe_test"
adb shell cmd appops set com.orbitvpn.client ACTIVATE_VPN allow
adb shell am instrument -w -r -e class com.orbitvpn.client.ProbeTest \
  com.orbitvpn.client.test/androidx.test.runner.AndroidJUnitRunner | tee "$RUNNER_TEMP/orbit-probe-device.log"
python3 - <<'PYTEST'
from pathlib import Path
from os import environ
text=Path(environ['RUNNER_TEMP'],'orbit-probe-device.log').read_text()
if 'OK (7 tests)' not in text:
    print('::error::'+text[-3800:].replace('%','%25').replace('\n','%0A'))
    raise SystemExit(1)
PYTEST
