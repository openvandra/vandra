#!/bin/sh
# package-macos.sh packs bin/Vandra.app, as make macos built it, into
# bin/Vandra.dmg: the app beside a link to /Applications, laid out on the
# background in apps/macos/dmg by dmgbuild, which uvx fetches. It signs the
# image as build-macos.sh signs the app: with VANDRA_SIGN_IDENTITY, found
# with VANDRA_SIGN_KEYCHAIN, or ad hoc. With VANDRA_NOTARY_PROFILE, a
# notarytool keychain profile, it has Apple notarize the app and then the
# image, staples each its ticket and checks the app in the image opens: the
# app must have been built with the same profile set. It also zips the app,
# as signed and stapled, into bin/Vandra.app.zip for updates in place.
set -eu
cd "$(dirname "$0")/.."

app=bin/Vandra.app
dmg=bin/Vandra.dmg
identity="${VANDRA_SIGN_IDENTITY:--}"
if [ ! -d "$app" ]; then
  echo "package-macos: no $app; run make macos first" >&2
  exit 1
fi
codesign --verify --deep --strict "$app"
profile="${VANDRA_NOTARY_PROFILE:-}"
notarize() {
  xcrun notarytool submit "$1" --keychain-profile "$profile" --wait --timeout 30m
}

stage="$(mktemp -d "${TMPDIR:-/tmp}/vandra-dmg.XXXXXX")"
trap 'rm -rf "$stage"' EXIT
# A copy: the running app follows bin/Vandra.app and restarts as it changes.
cp -R "$app" "$stage/"
if [ -n "$profile" ]; then
  # The app on its own first, so that it opens offline once copied out.
  zip="$(mktemp -d "${TMPDIR:-/tmp}/vandra-zip.XXXXXX")"
  ditto -c -k --keepParent "$stage/Vandra.app" "$zip/Vandra.zip"
  status=0
  notarize "$zip/Vandra.zip" || status=$?
  rm -rf "$zip"
  [ "$status" -eq 0 ]
  xcrun stapler staple "$stage/Vandra.app"
fi
# The same app zipped, as a Node installs it in place of the old one.
rm -f bin/Vandra.app.zip
ditto -c -k --keepParent "$stage/Vandra.app" bin/Vandra.app.zip
rm -f "$dmg"
uvx --from dmgbuild==2.0.0 dmgbuild -s scripts/dmg-settings.py \
  -D app="$stage/Vandra.app" -D background=apps/macos/dmg/background.png \
  Vandra "$dmg" >/dev/null

keychain=""
if [ -n "${VANDRA_SIGN_KEYCHAIN:-}" ]; then
  keychain="$HOME/Library/Keychains/$VANDRA_SIGN_KEYCHAIN.keychain-db"
  # Its password, from the login keychain, reaches security(1) on stdin.
  pass="$(security find-generic-password -s "$VANDRA_SIGN_KEYCHAIN" -w)"
  printf 'unlock-keychain -p "%s" "%s"\n' "$pass" "$keychain" | security -i >/dev/null 2>&1
  unset pass
fi
timestamp=--timestamp=none
if [ -n "$profile" ]; then timestamp=--timestamp; fi
codesign --force "$timestamp" ${keychain:+--keychain "$keychain"} --sign "$identity" "$dmg"
codesign --verify --strict "$dmg"
if [ -n "$profile" ]; then
  notarize "$dmg"
  xcrun stapler staple "$dmg"
  xcrun stapler validate "$dmg"
  mount="$(mktemp -d "${TMPDIR:-/tmp}/vandra-dmg-mount.XXXXXX")"
  diskutil image attach --readOnly --nobrowse --mountPoint "$mount" "$dmg" >/dev/null
  status=0
  spctl --assess --type execute "$mount/Vandra.app" || status=$?
  diskutil eject "$mount" >/dev/null
  rmdir "$mount" 2>/dev/null || true
  [ "$status" -eq 0 ]
fi
echo "built $dmg and bin/Vandra.app.zip"
