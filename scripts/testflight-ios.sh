#!/bin/sh
# testflight-ios.sh archives the iOS shell, signed by the team
# VANDRA_IOS_TEAM names, and uploads it to App Store Connect for TestFlight.
# Xcode signs in with the App Store Connect API key VANDRA_ASC_KEY names,
# with VANDRA_ASC_ISSUER, from ~/.appstoreconnect/private_keys; without
# one, with the account Xcode is signed in to. It makes the certificates
# and profiles. VERSION names the version, as for scripts/release.sh; the
# build number is the commit's time, as the other apps' builds count. It is
# not part of make check.
set -eu
cd "$(dirname "$0")/.."

: "${VANDRA_IOS_TEAM:?name the team: VANDRA_IOS_TEAM=<team id>}"
: "${VERSION:?name the version: VERSION=<version>, such as 0.2.0}"
set --
if [ -n "${VANDRA_ASC_KEY:-}" ]; then
  : "${VANDRA_ASC_ISSUER:?name its issuer: VANDRA_ASC_ISSUER=<issuer id>}"
  set -- -authenticationKeyPath "$HOME/.appstoreconnect/private_keys/AuthKey_$VANDRA_ASC_KEY.p8" \
    -authenticationKeyID "$VANDRA_ASC_KEY" -authenticationKeyIssuerID "$VANDRA_ASC_ISSUER"
fi
export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
version="$VERSION"
number=$(git log -1 --format=%ct)
build=.build/ios-testflight
archive="$build/Vandra.xcarchive"

make web
rm -rf "$build"
mkdir -p "$build"
xcodebuild -project apps/ios/Vandra.xcodeproj -scheme Vandra \
  -configuration Release -destination 'generic/platform=iOS' \
  -archivePath "$archive" -allowProvisioningUpdates "$@" \
  DEVELOPMENT_TEAM="$VANDRA_IOS_TEAM" CODE_SIGN_STYLE=Automatic \
  archive

plist="$archive/Products/Applications/Vandra.app/Info.plist"
test -d "$archive/Products/Applications/Vandra.app/web" || { echo "no web client in the archive" >&2; exit 1; }
# The archive is signed already: set the version before export re-signs it.
plutil -replace CFBundleShortVersionString -string "$version" "$plist"
plutil -replace CFBundleVersion -string "$number" "$plist"
# Export reads the version from the archive's own record of the app.
plutil -replace ApplicationProperties.CFBundleShortVersionString -string "$version" "$archive/Info.plist"
plutil -replace ApplicationProperties.CFBundleVersion -string "$number" "$archive/Info.plist"

cat >"$build/export.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>method</key><string>app-store-connect</string>
  <key>destination</key><string>upload</string>
  <key>teamID</key><string>$VANDRA_IOS_TEAM</string>
  <key>signingStyle</key><string>automatic</string>
</dict>
</plist>
EOF
# Export copies with the system rsync; another one first in PATH breaks it.
PATH=/usr/bin:/bin:/usr/sbin:/sbin xcodebuild -exportArchive -archivePath "$archive" \
  -exportOptionsPlist "$build/export.plist" -exportPath "$build/export" \
  -allowProvisioningUpdates "$@"
echo "uploaded Vandra $version ($number)"
