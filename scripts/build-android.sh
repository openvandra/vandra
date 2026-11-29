#!/bin/sh
# build-android.sh builds bin/Vandra.apk, the Android shell, with the web
# client bundled as its web folder, after the shell's unit tests. It is not
# part of make check. VANDRA_VERSION and VANDRA_BUILT stamp the build.
#
# With the release key, the PKCS12 keystore VANDRA_ANDROID_KEYSTORE (default
# ~/.config/vandra-signing/android-release.p12) whose password is the
# generic password vandra-android-key-password in the login keychain, it is
# a release build signed with that key, which every update must share.
# Without it, a debug build signed with this machine's debug key.
set -eu
cd "$(dirname "$0")/.."

export JAVA_HOME="${JAVA_HOME:-/opt/homebrew/opt/openjdk@21}"
export ANDROID_HOME="${ANDROID_HOME:-$HOME/Library/Android/sdk}"
assets=apps/android/app/src/main/assets/web
apk=bin/Vandra.apk

make web
rm -rf "$assets"
mkdir -p "$(dirname "$assets")"
cp -R internal/webui/dist "$assets"

version="${VANDRA_VERSION:-$(git rev-parse --short=8 HEAD)}"
built="${VANDRA_BUILT:-$(git log -1 --format=%ct)}"
keystore="${VANDRA_ANDROID_KEYSTORE:-$HOME/.config/vandra-signing/android-release.p12}"
mkdir -p bin
if [ -f "$keystore" ] && security find-generic-password -s vandra-android-key-password >/dev/null 2>&1; then
  (cd apps/android && ./gradlew --quiet testDebugUnitTest assembleRelease \
    -PvandraVersion="$version" -PvandraBuilt="$built")
  apksigner="$(ls -d "$ANDROID_HOME"/build-tools/*/ | tail -1)apksigner"
  # The password reaches apksigner in its environment, never as an argument.
  KS_PASS="$(security find-generic-password -s vandra-android-key-password -w)" \
    "$apksigner" sign --ks "$keystore" --ks-pass env:KS_PASS \
    --v1-signing-enabled false --v2-signing-enabled true --v3-signing-enabled true \
    --out "$apk" apps/android/app/build/outputs/apk/release/app-release-unsigned.apk
  "$apksigner" verify "$apk"
  rm -f "$apk.idsig"
  echo "built $apk, signed with the release key"
else
  (cd apps/android && ./gradlew --quiet testDebugUnitTest assembleDebug \
    -PvandraVersion="$version" -PvandraBuilt="$built")
  cp apps/android/app/build/outputs/apk/debug/app-debug.apk "$apk"
  echo "built $apk, signed with this machine's debug key"
fi
