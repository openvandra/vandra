#!/bin/sh
# build-macos.sh builds bin/Vandra.app for this Mac: the native shell with the vandra
# binary, web client embedded, as its helper. It signs with the identity in
# VANDRA_SIGN_IDENTITY, or ad hoc for use on this Mac only; an identity
# kept apart by scripts/setup-macos-signing.sh is found with
# VANDRA_SIGN_KEYCHAIN=vandra-codesign. With VANDRA_NOTARY_PROFILE set, for
# an app to notarize, it signs with a secure timestamp. With
# VANDRA_AUTOMATION=1 it builds bin/VandraTest.app instead, which
# scripts/test-macos.sh can drive.
set -eu
cd "$(dirname "$0")/.."

export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
identity="${VANDRA_SIGN_IDENTITY:--}"
make vandra
if [ "${VANDRA_AUTOMATION:-}" != 1 ]; then
  VANDRA_DESKTOP_HELPER="$PWD/bin/vandra" sh apps/nsh/package-macos.sh
  stage=$(mktemp -d bin/.desktop.XXXXXX)
  trap 'rm -rf "$stage"' EXIT
  ditto apps/nsh/.nsh/out/Vandra.app "$stage/Vandra.app"
  app="$stage/Vandra.app"
else
  app=bin/VandraTest.app
  build=.build/automation
  (cd apps/macos && swift build -c release --scratch-path "$build" -Xswiftc -DAUTOMATION)
  shell="$(cd apps/macos && swift build -c release --scratch-path "$build" --show-bin-path)/Vandra"

  rm -rf "$app"
  mkdir -p "$app/Contents/MacOS" "$app/Contents/Helpers" "$app/Contents/Resources"
  cp apps/macos/Info.plist "$app/Contents/Info.plist"
  # A release names its version (VERSION, as make passes it) and counts its
  # builds by the commit's time, as the Node's own stamp does.
  if [ -n "${VERSION:-}" ]; then
    plutil -replace CFBundleShortVersionString -string "$VERSION" "$app/Contents/Info.plist"
  fi
  plutil -replace CFBundleVersion -string "${BUILT:-$(git log -1 --format=%ct)}" "$app/Contents/Info.plist"
  plutil -replace CFBundleIdentifier -string dev.vandra.app.test "$app/Contents/Info.plist"
  plutil -replace CFBundleName -string VandraTest "$app/Contents/Info.plist"
  cp "$shell" "$app/Contents/MacOS/Vandra"
  # Its debug symbols name the source and object files by the paths of the
  # machine that built it.
  strip -S "$app/Contents/MacOS/Vandra"
  cp bin/vandra "$app/Contents/Helpers/vandra"
  cp apps/macos/Resources/* "$app/Contents/Resources/"
  # Its own copy of the web client, for the first launch before a Node runs.
  cp -R internal/webui/dist "$app/Contents/Resources/web"

fi

keychain=""
if [ -n "${VANDRA_SIGN_KEYCHAIN:-}" ]; then
  keychain="$HOME/Library/Keychains/$VANDRA_SIGN_KEYCHAIN.keychain-db"
  # Its password, from the login keychain, reaches security(1) on stdin.
  pass="$(security find-generic-password -s "$VANDRA_SIGN_KEYCHAIN" -w)"
  printf 'unlock-keychain -p "%s" "%s"\n' "$pass" "$keychain" | security -i >/dev/null 2>&1
  unset pass
fi
# Notarization takes only a signature with a secure timestamp, which asks
# Apple's server; a build for this Mac does without.
timestamp=--timestamp=none
if [ -n "${VANDRA_NOTARY_PROFILE:-}" ]; then timestamp=--timestamp; fi
sign() {
  codesign --force --options runtime "$timestamp" ${keychain:+--keychain "$keychain"} --sign "$identity" "$@"
}

# The helper first: signing the app seals what it contains. The app may
# use the microphone and camera, which a page of the Node's network is
# given.
# Its identifier named: codesign would make one up from its hash, so the
# permissions macOS gave it (as to the Documents folder) would not carry
# over to the next build.
sign --identifier dev.vandra.node "$app/Contents/Helpers/vandra"
if [ "${VANDRA_AUTOMATION:-}" = 1 ]; then
  sign --entitlements apps/macos/Vandra.entitlements "$app"
else
  sign --preserve-metadata=entitlements "$app"
fi
codesign --verify --deep --strict "$app"
if [ "${VANDRA_AUTOMATION:-}" != 1 ]; then
  if [ -d bin/Vandra.app ]; then
    signing_team() {
      codesign -dv "$1" 2>&1 | sed -n 's/^TeamIdentifier=\([A-Z0-9]\{10\}\)$/\1/p'
    }
    previous_team=$(signing_team bin/Vandra.app)
    previous_identifier=$(plutil -extract CFBundleIdentifier raw bin/Vandra.app/Contents/Info.plist 2>/dev/null || true)
    if [ "$previous_identifier" = dev.vandra.app ] || [ -z "$previous_team" ] || [ "$previous_team" != "$(signing_team "$app")" ]; then
      echo 'If Vandra is running, quit and reopen bin/Vandra.app after this build. The previous desktop shell cannot monitor NSH upgrades.' >&2
    fi
  fi
  # Publish the verified bundle in one operation, even while the old app watches it.
  python3 - "$app" <<'PYTHON'
import ctypes
import os
import sys

source = os.fsencode(sys.argv[1])
target = b"bin/Vandra.app"
if os.path.exists(target):
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.renamex_np(source, target, 2):  # RENAME_SWAP
        raise OSError(ctypes.get_errno(), "Cannot swap the desktop bundle")
else:
    os.rename(source, target)
PYTHON
  app=bin/Vandra.app
fi
# The bundle is replaced in place, so Launch Services keeps showing the old
# icon until it registers the bundle again.
/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister -f "$app"
echo "built $app"
