#!/bin/sh
set -eu
cd "$(dirname "$0")"
python3 prepare-nsh-base.py
mkdir -p .nsh/helper
go build -trimpath -o .nsh/helper/vandra ../../cmd/vandra
nsh package --target macos
python3 prepare-nsh-base.py --built .
app=".nsh/out/Vandra NSH.app"
test -d "$app"
mkdir -p "$app/Contents/Helpers"
cp .nsh/helper/vandra "$app/Contents/Helpers/vandra"
codesign --force --sign - "$app/Contents/Helpers/vandra"
codesign --force --sign - --preserve-metadata=entitlements "$app"
codesign --verify --deep --strict "$app"
