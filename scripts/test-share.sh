#!/bin/sh
# Exercises conversation sharing between independent Networks on a private bridge.
# Requires pnpm, Go and Docker; no agent account is used.
set -eu
cd "$(dirname "$0")/.."

image=vandra-lan-test
work=$(mktemp -d /tmp/vandra-share.XXXXXX)
s=vandra-share-s-$$
g=vandra-share-g-$$
h=vandra-share-h-$$
browser=vandra-share-browser-$$
network=vandra-share-net-$$
# Keep this /24 apart from the LAN, Nodes and Relay tests.
subnet=$(( $$ % 254 + 1 ))
runner=""

fail() { echo "Share test: $*" >&2; exit 1; }
cleanup() {
  status=$?
  trap - EXIT
  if [ "$status" -ne 0 ]; then
    for container in "$s" "$g" "$h"; do
      echo "Share test failed; $container log follows" >&2
      docker exec "$container" tail -80 /tmp/vandra.log >&2 2>/dev/null || true
      docker exec "$container" tail -30 /tmp/node.out >&2 2>/dev/null || docker logs "$container" >&2 2>/dev/null || true
      docker exec "$container" vandra nodes --dir /tmp/vandra >&2 2>/dev/null || true
    done
    for output in "$work"/*.log; do
      [ -f "$output" ] || continue
      echo "$output:" >&2
      cat "$output" >&2
    done
  fi
  docker rm -f "$browser" "$h" "$g" "$s" >/dev/null 2>&1 || true
  if [ -n "$runner" ]; then wait "$runner" 2>/dev/null || true; fi
  docker network rm "$network" >/dev/null 2>&1 || true
  rm -rf "$work"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

poll() {
  seconds=$1
  description=$2
  shift 2
  deadline=$(( $(date +%s) + seconds ))
  until "$@"; do
    [ "$(date +%s)" -lt "$deadline" ] || fail "$description within $seconds seconds"
    sleep 0.2
  done
}

invite() {
  docker exec "$1" vandra pair --dir /tmp/vandra | awk -v subnet="$subnet" '
    $1 ~ ("^http://172[.]31[.]" subnet "[.][0-9]+:7985/#/networks/") {print $1; exit}
  '
}

start_node() {
  docker exec -d "$1" sh -c '
    vandra node --dir /tmp/vandra --listen 127.0.0.1:7985 --lan --agents fake --network-name "$1" --log /tmp/vandra.log >>/tmp/node.out 2>&1
  ' sh "$2"
  poll 12 "Node $1 did not start" node_ready "$1"
}
node_ready() { docker exec "$1" vandra nodes --dir /tmp/vandra >/dev/null 2>&1; }

# Report exit status atomically so a failed browser cannot look like a
# pending pairing or assertion until the timeout.
start_command() {
  case_name=$1
  shift
  : >"$work/$case_name.log"
  (
    if "$@" >"$work/$case_name.log" 2>&1; then
      echo 0 >"$work/$case_name.status.tmp"
    else
      echo "$?" >"$work/$case_name.status.tmp"
    fi
    mv "$work/$case_name.status.tmp" "$work/$case_name.status"
  ) &
  runner=$!
}
command_done() { [ -f "$work/$case_name.status" ]; }
browser_file_ready() {
  [ ! -f "$work/$case_name.status" ] || fail "browser exited before reporting $1"
  [ -s "$work/io/browser.$1" ]
}
shell_says() {
  echo allow >"$work/io/shell.$1.tmp"
  mv "$work/io/shell.$1.tmp" "$work/io/shell.$1"
}
approve_browser() {
  poll 30 "browser did not report $2 pairing code" browser_file_ready "$2.code"
  code=$(cat "$work/io/browser.$2.code")
  docker exec "$1" vandra pair allow --dir /tmp/vandra "$code" >/dev/null
  shell_says "$2.answer"
}

browser_session() {
  docker exec "$1" node --input-type=module -e '
    import assert from "node:assert/strict";
    import { readFile, readdir } from "node:fs/promises";
    import { DatabaseSync } from "node:sqlite";
    const [id, prompt, owner, share, refused] = process.argv.slice(1);
    const dir = "/tmp/vandra/agents/fake/transcripts";
    const files = await readdir(dir);
    if (owner === "yes") {
      const text = await readFile(`${dir}/${id}.jsonl`, "utf8");
      const lines = text.trim().split("\n").map((line) => JSON.parse(line));
      assert.ok(lines.some((line) => line.role === "user" && line.text === prompt));
      assert.ok(lines.some((line) => line.role === "agent" && line.text === `You said: ${prompt}`));
      if (refused) assert.ok(!text.includes(refused), "refused message reached the agent");
    } else {
      const db = new DatabaseSync("/tmp/vandra/node.db", { readOnly: true });
      try {
        const row = db.prepare("SELECT data FROM keywire_state_rows WHERE coll = ? AND id = ? AND deleted = 0").get("shared", share);
        assert.ok(row?.data.length, "guest Node did not keep the shared row");
        assert.equal(db.prepare("SELECT count(*) AS n FROM keywire_state_rows WHERE coll = ? AND id = ? AND deleted = 0").get("sessions", id).n, 0, "guest Node kept the sharer session");
      } finally {
        db.close();
      }
      assert.ok(!files.includes(`${id}.jsonl`), "sharer transcript exists on guest Node");
      for (const file of files) {
        const text = await readFile(`${dir}/${file}`, "utf8");
        assert.ok(!text.includes(prompt), "sharer prompt exists on guest Node");
      }
    }
  ' "$session" "$prompt" "$2" "$share" "${refused:-}"
}

echo "builds the embedded web client and static Linux test binary"
make web >/dev/null 2>&1 || fail "web build failed"
arch=$(docker version --format '{{.Server.Arch}}')
case "$arch" in amd64|arm64) ;; *) fail "unsupported Docker server architecture: $arch" ;; esac
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -tags webui -o "$work/vandra" ./cmd/vandra
docker build -q -t "$image" test/lan >/dev/null

echo "starts S, G and H as the first Nodes of separate Networks"
docker network create --internal --subnet "172.31.$subnet.0/24" "$network" >/dev/null
for name in s g h; do
  docker run -d --rm --init --name "vandra-share-$name-$$" --hostname "node-$name" --network "$network" \
    -v "$work/vandra:/usr/local/bin/vandra:ro" "$image" sleep infinity >/dev/null
done
start_node "$s" "Network S"
start_node "$g" "Network G"
start_node "$h" "Network H"
s_network=$(docker exec "$s" node -e 'console.log(require("/tmp/vandra/identity.json").network)')
g_network=$(docker exec "$g" node -e 'console.log(require("/tmp/vandra/identity.json").network)')
h_network=$(docker exec "$h" node -e 'console.log(require("/tmp/vandra/identity.json").network)')
[ -n "$s_network" ] && [ -n "$g_network" ] && [ -n "$h_network" ] &&
  [ "$s_network" != "$g_network" ] && [ "$s_network" != "$h_network" ] &&
  [ "$g_network" != "$h_network" ] || fail "S, G and H must have independent Networks"

s_link=$(invite "$s")
g_link=$(invite "$g")
h_link=$(invite "$h")
[ -n "$s_link" ] && [ -n "$g_link" ] && [ -n "$h_link" ] || fail "missing LAN invites"
mkdir "$work/io"
start_command browser docker run --rm --init --name "$browser" --network "$network" \
  -v "$work/io:/io" --ipc=host "$image" node share.mjs "$s_link" "$g_link" "$h_link"
approve_browser "$s" s
approve_browser "$g" g
approve_browser "$h" h

poll 75 "guest did not redeem the View link" browser_file_ready viewed
session=$(cat "$work/io/browser.session")
prompt=$(cat "$work/io/browser.prompt")
share=$(cat "$work/io/browser.share")
browser_session "$s" yes || fail "S did not keep the prompt and reply"
browser_session "$g" no || fail "G did not keep just the shared row"
echo "guest Node keeps the shared row; the conversation and transcript belong only to S"
shell_says checked

poll 100 "browser did not complete sharing and refusal assertions" command_done
wait "$runner"
runner=""
[ "$(cat "$work/$case_name.status")" -eq 0 ] || fail "browser assertions failed"
cat "$work/$case_name.log"
refused=$(cat "$work/io/browser.refused")
browser_session "$s" yes || fail "refused guest message reached S's agent"
browser_session "$g" no || fail "G kept S's conversation or transcript"

echo "Share tests passed"
