#!/bin/sh
set -eu
cd "$(dirname "$0")"
python3 prepare-nsh-base.py
mkdir -p .nsh
fixture_dir=$(mktemp -d)
fixture_pid=
cleanup() {
  if [ -n "$fixture_pid" ]; then kill -INT "$fixture_pid" 2>/dev/null || true; wait "$fixture_pid" || true; fi
  rm -f .nsh/relay.json .nsh/relay.test.ts
  rm -rf "$fixture_dir"
}
trap cleanup EXIT HUP INT TERM
go build -o "$fixture_dir/relay" ./fixture
"$fixture_dir/relay" -output "$PWD/.nsh/relay.json" &
fixture_pid=$!
i=0
while [ ! -f .nsh/relay.json ]; do
  kill -0 "$fixture_pid"
  i=$((i + 1))
  [ "$i" -lt 100 ] || exit 1
  sleep 0.1
done
cp relay.check.ts .nsh/relay.test.ts
nsh test .nsh/relay.test.ts "$@"
