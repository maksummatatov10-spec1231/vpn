#!/usr/bin/env bash
set -Eeuo pipefail
if [[ ${ORBIT_ANDROID_LIVE:-} == 1 ]]; then
  bash .github/scripts/android-live-profiles.sh
else
  env -u ORBIT_ANDROID_PROFILE_1 -u ORBIT_ANDROID_PROFILE_2 -u ORBIT_ANDROID_PROFILE_3 bash .github/scripts/android-smoke.sh
fi
