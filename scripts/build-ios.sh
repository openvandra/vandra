#!/bin/sh
# build-ios.sh builds bin/Vandra-iOS-Simulator.app, the iOS shell for the
# Simulator, with the web client bundled as its web folder. It is not part of
# make check.
set -eu
cd "$(dirname "$0")/.."

export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
build=.build/ios
app=bin/Vandra-iOS-Simulator.app

make web
# The project signs Simulator builds to run locally: the identifier that
# grants is what lets WebKit keep the device key in IndexedDB.
xcodebuild -project apps/ios/Vandra.xcodeproj -scheme Vandra \
  -configuration Debug -destination 'generic/platform=iOS Simulator' \
  -derivedDataPath "$build" build

rm -rf "$app"
mkdir -p bin
cp -R "$build/Build/Products/Debug-iphonesimulator/Vandra.app" "$app"
codesign --verify --strict "$app"
echo "built $app"
