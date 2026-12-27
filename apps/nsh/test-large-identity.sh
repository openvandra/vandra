#!/bin/sh
set -eu
cd "$(dirname "$0")"
python3 prepare-nsh-base.py
fixture_dir=$(mktemp -d "${TMPDIR:-.}/vandra-identity.XXXXXX")
fixture_pid=
cleanup() {
  if [ -n "$fixture_pid" ]; then kill -INT "$fixture_pid" 2>/dev/null || true; wait "$fixture_pid" || true; fi
  rm -rf "$fixture_dir"
  rm -f .nsh/large-identity.json .nsh/large-identity.test.ts
}
trap cleanup EXIT HUP INT TERM
go build -o "$fixture_dir/node" ../../test/nsh-identity
"$fixture_dir/node" -output "$PWD/.nsh/large-identity.json" &
fixture_pid=$!
i=0
while [ ! -f .nsh/large-identity.json ]; do
  kill -0 "$fixture_pid"
  i=$((i+1)); if [ "$i" -gt 100 ]; then exit 1; fi
  sleep .1
done
cat > .nsh/large-identity.test.ts <<'TEST'
import { test, open, expect } from "nsh/test";
test("large admitted rosters survive native storage and failed-save retry", async () => {
 const app=await open("../LargeIdentityProbe.tsx", {network:"live"});
 await app.waitUntil(()=>!!app.storage()["large-identity"], {timeout:60000});
 expect(app.storage()["large-identity"]).toBe("pass");
});
TEST
nsh test .nsh/large-identity.test.ts
