#!/bin/sh
set -eu
cd "$(dirname "$0")"
python3 prepare-nsh-base.py
mkdir -p .nsh/helper
if [ -n "${VANDRA_DESKTOP_HELPER:-}" ]; then
  cp "$VANDRA_DESKTOP_HELPER" .nsh/helper/vandra
else
  make -C ../.. vandra
  cp ../../bin/vandra .nsh/helper/vandra
fi
# Rust panic locations must not expose the build machine's home or checkout.
separator=$(printf '\037')
export CARGO_ENCODED_RUSTFLAGS="${CARGO_ENCODED_RUSTFLAGS:+$CARGO_ENCODED_RUSTFLAGS$separator}--remap-path-prefix=$HOME=/build/home${separator}--remap-path-prefix=$PWD=/build/app"
unset RUSTFLAGS
nsh package --target macos
python3 prepare-nsh-base.py --built .
app=".nsh/out/Vandra.app"
test -d "$app"
plutil -replace CFBundleShortVersionString -string "${VERSION:-0.0.0}" "$app/Contents/Info.plist"
plutil -replace CFBundleVersion -string "${BUILT:-$(git log -1 --format=%ct)}" "$app/Contents/Info.plist"
mkdir -p "$app/Contents/Helpers"
cp .nsh/helper/vandra "$app/Contents/Helpers/vandra"
codesign --force --sign - --identifier dev.vandra.node "$app/Contents/Helpers/vandra"
codesign --force --sign - --preserve-metadata=entitlements "$app"
codesign --verify --deep --strict "$app"
