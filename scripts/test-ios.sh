#!/bin/sh
# Pairs the iOS shell over LAN HTTP and captures its workspace without the
# native navigation bar. Requires Xcode, Go, pnpm and python3; no agent account
# is used. It is not part of make check.
set -eu
cd "$(dirname "$0")/.."

export DEVELOPER_DIR="${DEVELOPER_DIR:-/Applications/Xcode.app/Contents/Developer}"
work=$(mktemp -d /tmp/vandra-ios.XXXXXX)
node=""
runner=""
udid=""

fail() { echo "iOS test: $*" >&2; exit 1; }
cleanup() {
  status=$?
  trap - EXIT
  if [ "$status" -ne 0 ]; then
    echo "iOS test failed; Node and xcodebuild log tails follow" >&2
    for log in "$work/node.log" "$work/node-console.log" "$work/xcodebuild.log"; do
      if [ -f "$log" ]; then tail -80 "$log" >&2; fi
    done
  fi
  if [ -n "$runner" ]; then
    kill "$runner" 2>/dev/null || true
    wait "$runner" 2>/dev/null || true
  fi
  if [ -n "$node" ]; then
    kill "$node" 2>/dev/null || true
    wait "$node" 2>/dev/null || true
  fi
  if [ -n "$udid" ]; then
    xcrun simctl shutdown "$udid" >/dev/null 2>&1 || true
    xcrun simctl delete "$udid" >/dev/null 2>&1 || true
  fi
  rm -rf "$work"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

echo "builds the embedded web client and host Node"
make web >/dev/null 2>&1 || fail "web build failed"
go build -tags webui -o "$work/vandra" ./cmd/vandra

"$work/vandra" node --dir "$work/node" --listen 127.0.0.1:7999 --lan \
  --agents fake --log "$work/node.log" >"$work/node-console.log" 2>&1 &
node=$!
i=0
until links=$("$work/vandra" pair --dir "$work/node" 2>/dev/null); do
  kill -0 "$node" 2>/dev/null || fail "Node exited before it was ready"
  i=$((i + 1))
  [ "$i" -le 60 ] || fail "Node did not start within 30 seconds"
  sleep 0.5
done
link=$(printf '%s\n' "$links" | awk '
  $1 ~ /^http:\/\/[0-9]+[.][0-9]+[.][0-9]+[.][0-9]+:7999\/#\/networks\// &&
  $1 !~ /^http:\/\/127[.]/ { print $1; exit }
')
[ -n "$link" ] || fail "Node printed no non-loopback IPv4 LAN invite on port 7999"

echo "creates a fresh iPhone Simulator"
xcrun simctl list -j runtimes >"$work/runtimes.json"
python3 -I - "$work" <<'PY'
import json
import pathlib
import sys

work = pathlib.Path(sys.argv[1])
runtimes = json.loads((work / "runtimes.json").read_text())["runtimes"]
ios = [r for r in runtimes if r["identifier"].startswith("com.apple.CoreSimulator.SimRuntime.iOS-") and r.get("isAvailable")]
if not ios:
    sys.exit("iOS test: no available iOS runtime; install one in Xcode")
runtime = max(ios, key=lambda r: tuple(int(n) for n in r["version"].split(".")))
phones = [d for d in runtime.get("supportedDeviceTypes", []) if d.get("productFamily") == "iPhone"]
if not phones:
    sys.exit("iOS test: the iOS runtime supports no iPhone")
# The runtime lists device types oldest first.
(work / "device").write_text(phones[-1]["identifier"])
(work / "runtime").write_text(runtime["identifier"])
PY
udid=$(xcrun simctl create "vandra-ios-test-$$" "$(cat "$work/device")" "$(cat "$work/runtime")")
xcrun simctl boot "$udid"

echo "pairs by pasted link and approves the displayed code"
TEST_RUNNER_VANDRA_INVITE="$link" xcodebuild test \
  -project apps/ios/Vandra.xcodeproj -scheme Vandra -destination "id=$udid" \
  -derivedDataPath .build/ios-test \
  -only-testing:VandraUITests/PairingTests/testPairsByPastedLink \
  -resultBundlePath "$work/result.xcresult" >"$work/xcodebuild.log" 2>&1 &
runner=$!
i=0
while :; do
  code=$(awk '
    { for (i = 1; i < NF; i++) if ($i == "VANDRA_PAIRING_CODE" && $(i+1) ~ /^[0-9][0-9][0-9][0-9][0-9][0-9]$/) { print $(i+1); exit } }
  ' "$work/xcodebuild.log")
  [ -z "$code" ] || break
  kill -0 "$runner" 2>/dev/null || fail "xcodebuild exited before displaying a pairing code"
  i=$((i + 1))
  [ "$i" -le 300 ] || fail "no pairing code within 300 seconds"
  sleep 1
done
"$work/vandra" pair allow --dir "$work/node" "$code"
if wait "$runner"; then
  runner=""
else
  runner=""
  fail "pairing UI test failed"
fi

if [ -n "${VANDRA_IOS_SCREENSHOT:-}" ]; then
  xcrun xcresulttool export attachments --path "$work/result.xcresult" \
    --output-path "$work/attachments"
  python3 -I - "$work/attachments" "$VANDRA_IOS_SCREENSHOT" <<'PY'
import json
import pathlib
import shutil
import sys

directory = pathlib.Path(sys.argv[1])
manifest = json.loads((directory / "manifest.json").read_text())
for test in manifest:
    for attachment in test["attachments"]:
        name = attachment["suggestedHumanReadableName"]
        if name == "workspace" or name.startswith(("workspace.", "workspace_")):
            shutil.copyfile(directory / attachment["exportedFileName"], sys.argv[2])
            sys.exit(0)
sys.exit("iOS test: workspace attachment missing from result bundle")
PY
fi

echo "iOS pairing test passed"
