#!/usr/bin/env bash
set -Eeuo pipefail
umask 077
app=com.orbitvpn.client
log=$(mktemp "$RUNNER_TEMP/orbit-live-android.XXXXXX")
clear_inputs() {
  adb shell run-as "$app" rm -f files/live-profile-{1,2,3}.json >/dev/null 2>&1 || true
  rm -f -- "$log"
}
trap clear_inputs EXIT
adb install -r client/build/app/outputs/apk/debug/app-debug.apk >/dev/null
probe_test=$(find client/build/app/outputs/apk -type f -name '*androidTest.apk' -print -quit)
adb install -r "$probe_test" >/dev/null
adb shell cmd appops set "$app" ACTIVATE_VPN allow
adb shell input keyevent 82
if [[ ${ORBIT_SOCKS_TUN:-0} == 1 ]]; then
  # Do not let a synthetic failure hide the results of the private profiles.
  timeout 60 adb shell am instrument -w -r \
    -e class 'com.orbitvpn.client.ProbeTest#androidVpnTunForwardsDnsAndAnAppRequestWithImportedDestinationSniffing' \
    -e orbit_socks_tun 1 "$app.test/androidx.test.runner.AndroidJUnitRunner" >"$log" 2>&1 || true
  if grep -q 'OK (1 test)' "$log"; then
    echo '::notice::SOCKS TUN synthetic UDP DNS and HTTP check passed.'
  else
    echo '::warning::SOCKS TUN synthetic UDP DNS and HTTP check did not pass.'
  fi
fi
adb shell run-as "$app" mkdir -p files >/dev/null
for i in 1 2 3; do
  env_name="ORBIT_ANDROID_PROFILE_$i"
  input=${!env_name:-}
  unset "$env_name"
  if [[ -z "$input" ]]; then
    printf '::error::Missing private profile %s; no Android live check was run.\n' "$i"
    exit 1
  fi
  expected=$(builtin printf '%s' "$input" | sha256sum)
  builtin printf '%s' "$input" | adb shell -T "run-as $app sh -c 'umask 077; cat > files/live-profile-$i.json'" >/dev/null 2>&1
  unset input
  actual=$(adb shell -T "run-as $app sha256sum files/live-profile-$i.json" 2>/dev/null || true)
  if [[ ${actual%% *} != "${expected%% *}" ]]; then
    printf '::error::Private Android input %s did not transfer unchanged.\n' "$i"
    exit 1
  fi
  unset expected actual
done
# Never print unfiltered instrumentation output. Read only the fixed stage
# markers from the tagged test logger.
adb logcat -c
status=0
timeout 300 adb shell am instrument -w -r -e class com.orbitvpn.client.LiveProfileTest -e orbit_socks_tun "${ORBIT_SOCKS_TUN:-0}" \
  "$app.test/androidx.test.runner.AndroidJUnitRunner" >"$log" 2>&1 || status=$?
marker='(ok(-[0-9]+ms)?|http-[0-9]+|unexpected-body|dns|tls|timeout|no-response|adapter-unavailable|startup-failed|not-active|active|not-tested)'
results=$(adb logcat -d -s OrbitLiveCheck:I -v raw | grep -E "^ORBIT_ANDROID_(CONTROL ping=$marker page=$marker|PROFILE [123] (import=(missing|size|rejected|invalid)|ping=$marker tun=$marker tunPing=$marker page=$marker))$" || true)
while IFS= read -r line; do
  [[ -z "$line" ]] || printf '::notice title=Live Android::%s\n' "$line"
done <<< "$results"
for i in 1 2 3; do
  if ! grep -Eq "^ORBIT_ANDROID_PROFILE $i ping=ok-[0-9]+ms tun=active tunPing=ok page=ok$" <<< "$results"; then
    status=1
  fi
done
if ! grep -q 'OK (1 test)' "$log"; then
  status=1
fi
exit "$status"
