#!/bin/sh
# Exercises owner Nodes, device credentials and roster sync on private bridges,
# and dictation that a Node forwards to the one that reaches the engine.
# Requires pnpm, Go and Docker; no agent account is used.
set -eu
cd "$(dirname "$0")/.."

image=vandra-lan-test
work=$(mktemp -d /tmp/vandra-nodes.XXXXXX)
a=vandra-nodes-a-$$
b=vandra-nodes-b-$$
c=vandra-nodes-c-$$
device=vandra-nodes-device-$$
browser=vandra-nodes-browser-$$
asr=vandra-nodes-asr-$$
net1=vandra-nodes-net1-$$
net2=vandra-nodes-net2-$$
net3=vandra-nodes-net3-$$
# Keep these /24s separate from the LAN test's 172.28 subnets.
subnet=$(( $$ % 254 + 1 ))
subnet2=$(( subnet % 254 + 1 ))
subnet3=$(( subnet2 % 254 + 1 ))
runner=""

fail() { echo "Nodes test: $*" >&2; exit 1; }
cleanup() {
  status=$?
  trap - EXIT
  if [ "$status" -ne 0 ]; then
    for container in "$a" "$b" "$c"; do
      echo "Nodes test failed; $container log follows" >&2
      docker exec "$container" tail -80 /tmp/vandra.log >&2 2>/dev/null || true
      docker exec "$container" tail -30 /tmp/node.out >&2 2>/dev/null || docker logs "$container" >&2 2>/dev/null || true
      docker exec "$container" vandra nodes --dir /tmp/vandra >&2 2>/dev/null || true
      docker exec "$container" vandra devices --dir /tmp/vandra >&2 2>/dev/null || true
    done
    docker logs "$asr" >&2 2>/dev/null || true
    for output in "$work"/*.log; do
      [ -f "$output" ] || continue
      echo "$output:" >&2
      cat "$output" >&2
    done
  fi
  docker rm -f "$asr" "$browser" "$device" "$c" "$b" "$a" >/dev/null 2>&1 || true
  if [ -n "$runner" ]; then wait "$runner" 2>/dev/null || true; fi
  docker network rm "$net3" "$net2" "$net1" >/dev/null 2>&1 || true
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
  docker exec "$a" vandra pair --dir /tmp/vandra | awk -v subnet="$1" '
    $1 ~ ("^http://172[.]29[.]" subnet "[.][0-9]+:7985/#/networks/") {print $1; exit}
  '
}

start_node() {
  docker exec -d "$1" sh -c '
    vandra node --dir /tmp/vandra --listen 127.0.0.1:7985 --lan --agents fake --log /tmp/vandra.log >>/tmp/node.out 2>&1 &
    pid=$!
    echo "$pid" >/tmp/vandra.pid
    wait "$pid"
    status=$?
    echo "$status" >/tmp/vandra.status
    rm /tmp/vandra.pid
    exit "$status"
  '
  poll 12 "Node $1 did not start" node_ready "$1"
}
node_ready() { docker exec "$1" vandra nodes --dir /tmp/vandra >/dev/null 2>&1; }
node_stopped() { docker exec "$1" test ! -e /tmp/vandra.pid; }
stop_node() {
  docker exec "$1" sh -c 'kill -TERM "$(cat /tmp/vandra.pid)"'
  poll 10 "Node $1 did not stop" node_stopped "$1"
}

# Every asynchronous command reports its exit status atomically, so a failed
# join or pairing cannot look like a pending approval until the timeout.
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
code_ready() {
  code=$(awk '/^Code: [0-9]+[.]/ {gsub(/[.]/, "", $2); print $2; exit} /^code [0-9]+$/ {print $2; exit}' "$work/$case_name.log")
  [ -n "$code" ] && return 0
  [ ! -f "$work/$case_name.status" ] || fail "$case_name exited before reporting a code"
  return 1
}
command_done() { [ -f "$work/$case_name.status" ]; }
approve() {
  poll 10 "$case_name did not report a pairing code" code_ready
  docker exec "$a" vandra pair allow --dir /tmp/vandra "$code" >/dev/null
  poll 15 "$case_name did not finish after approval" command_done
  wait "$runner"
  runner=""
  [ "$(cat "$work/$case_name.status")" -eq 0 ] || fail "$case_name failed"
}
join_node() {
  link=$(invite "$3")
  [ -n "$link" ] || fail "no invite for $2"
  start_command "join-$2" docker exec "$1" vandra join --dir /tmp/vandra --name "$2" "$link"
  approve
  grep -q '^Joined[.]' "$work/$case_name.log" || fail "$2 did not confirm joining"
  start_node "$1"
}
pair_device() {
  link=$(invite "$subnet")
  [ -n "$link" ] || fail "no invite for $1"
  start_command "pair-$1" docker exec "$device" pair-dial -state "/io/$1.json" "$link"
  approve
  grep -q '^paired ' "$work/$case_name.log" || fail "$1 did not confirm pairing"
}

browser_file_ready() {
  [ ! -f "$work/$case_name.status" ] || fail "browser exited before reporting $1"
  [ -s "$work/io/browser.$1" ]
}

browser_session() {
  docker exec "$1" node --input-type=module -e '
    import assert from "node:assert/strict";
    import { readFile, readdir } from "node:fs/promises";
    const [id, prompt, owner] = process.argv.slice(1);
    const dir = "/tmp/vandra/agents/fake/transcripts";
    const files = await readdir(dir);
    if (owner === "yes") {
      const text = await readFile(`${dir}/${id}.jsonl`, "utf8");
      const lines = text.trim().split("\n").map((line) => JSON.parse(line));
      assert.ok(lines.some((line) => line.role === "user" && line.text === prompt));
      assert.ok(lines.some((line) => line.role === "agent" && line.text === `You said: ${prompt}`));
    } else {
      assert.ok(!files.includes(`${id}.jsonl`), "session transcript exists on another Node");
      for (const file of files) {
        const text = await readFile(`${dir}/${file}`, "utf8");
        assert.ok(!text.includes(prompt), "prompt exists on another Node");
      }
    }
  ' "$session" "$prompt" "$2"
}

pair_browser() {
  link=$(invite "$subnet")
  [ -n "$link" ] || fail "no LAN invite for browser"
  start_command browser docker run --rm --init --name "$browser" --network "$net1" \
    -v "$work/io:/io" --ipc=host "$image" node nodes.mjs "$link"
  poll 30 "browser did not report a pairing code" browser_file_ready code
  code=$(cat "$work/io/browser.code")
  docker exec "$a" vandra pair allow --dir /tmp/vandra "$code" >/dev/null
  echo allow >"$work/io/browser.answer.tmp"
  mv "$work/io/browser.answer.tmp" "$work/io/browser.answer"
  poll 95 "browser did not report its device key after checking C's session" browser_file_ready key
  session=$(cat "$work/io/browser.session")
  prompt=$(cat "$work/io/browser.prompt")
  browser_session "$c" yes || fail "C did not keep the browser session's prompt and reply"
  browser_session "$a" no || fail "A kept the browser session or prompt"
  browser_session "$b" no || fail "B kept the browser session or prompt"
  echo "browser session and transcript belong only to C"
  key=$(cat "$work/io/browser.key")
  docker exec "$b" vandra devices revoke --dir /tmp/vandra "$key" >/dev/null
  poll 20 "browser did not show its removal after revocation on B" command_done
  wait "$runner"
  runner=""
  [ "$(cat "$work/$case_name.status")" -eq 0 ] || fail "browser assertions failed"
  cat "$work/$case_name.log"
}

published() {
  docker exec "$a" vandra nodes --dir /tmp/vandra | awk '
    $2 == "node-b" && $3 ~ /^ws:/ {b = 1}
    $2 == "node-c" && $3 ~ /^ws:/ {c = 1}
    END {exit !(b && c)}
  '
}
all_online() {
  for container in "$a" "$b" "$c"; do
    table=$(docker exec "$container" vandra nodes --dir /tmp/vandra) || return 1
    printf '%s\n' "$table" | sed 's/ · [0-9]* ms$//' | awk '
      NR > 1 {names[$2]++; count++; if ($NF == "online") online++}
      END {exit !(count == 3 && names["node-a"] == 1 && names["node-b"] == 1 && names["node-c"] == 1 && online == 2)}
    ' || return 1
  done
}
has_device() {
  table=$(docker exec "$1" vandra devices --dir /tmp/vandra) || return 1
  printf '%s\n' "$table" | sed 's/ · [0-9]* ms$//' | awk -v key="$2" '$1 == key && $2 == "device" {found++} END {exit found != 1}'
}
no_device() {
  table=$(docker exec "$1" vandra devices --dir /tmp/vandra) || return 1
  printf '%s\n' "$table" | sed 's/ · [0-9]* ms$//' | awk -v key="$2" '$1 == key {found++} END {exit found != 0}'
}
device_synced() { has_device "$b" "$key1" && has_device "$c" "$key1"; }
device_revoked() {
  for container in "$a" "$b" "$c"; do
    no_device "$container" "$key1" || return 1
  done
  if docker exec "$device" pair-dial -state /io/first.json dial node-a >"$work/revoked.log" 2>&1; then
    return 1
  fi
  grep -q 'no endpoint admits device at node-a' "$work/revoked.log"
}
caught_up() {
  table=$(docker exec "$c" vandra nodes --dir /tmp/vandra) || return 1
  printf '%s\n' "$table" | sed 's/ · [0-9]* ms$//' | awk '$2 == "node-a" && $NF == "online" {found++} END {exit found != 1}' || return 1
  no_device "$c" "$key1" && no_device "$c" "$key2"
}
removed() {
  for container in "$a" "$b"; do
    table=$(docker exec "$container" vandra nodes --dir /tmp/vandra) || return 1
    printf '%s\n' "$table" | sed 's/ · [0-9]* ms$//' | awk '
      NR > 1 {count++; if ($2 == "node-c") removed++; if ($NF == "online") online++}
      END {exit !(count == 2 && removed == 0 && online == 1)}
    ' || return 1
  done
  # Losing ownership shuts C down, including its control socket.
  node_stopped "$c" && docker exec "$c" grep -qx 0 /tmp/vandra.status
}

dictated() {
  docker exec "$device" pair-dial -state /io/voice.json dictate node-a >"$work/dictate.log" 2>&1 &&
    grep -qx 'dictated: words from the fake engine' "$work/dictate.log"
}

welcome() {
  docker exec "$device" pair-dial -state /io/first.json "$@" >"$work/welcome.log" 2>&1 || fail "$* failed"
  grep -qx 'welcome 1' "$work/welcome.log" || fail "$* did not complete state Info"
}

echo "builds the embedded web client and static Linux test binaries"
make web >/dev/null 2>&1 || fail "web build failed"
arch=$(docker version --format '{{.Server.Arch}}')
case "$arch" in amd64|arm64) ;; *) fail "unsupported Docker server architecture: $arch" ;; esac
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -tags webui -o "$work/vandra" ./cmd/vandra
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$work/pair-dial" ./test/pair-dial
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$work/fake-asr" ./test/fake-asr
docker build -q -t "$image" test/lan >/dev/null

echo "1. starts A and joins B and C to its Network"
# A and B span both bridges; C only sees net2; the device only sees net1.
# Internal bridges do not route to each other, so C is out of its reach.
docker network create --internal --subnet "172.29.$subnet.0/24" "$net1" >/dev/null
docker network create --internal --subnet "172.29.$subnet2.0/24" "$net2" >/dev/null
for suffix in a b c; do
  network=$net1
  [ "$suffix" != c ] || network=$net2
  docker run -d --rm --init --name "vandra-nodes-$suffix-$$" --hostname "node-$suffix" --network "$network" \
    -v "$work/vandra:/usr/local/bin/vandra:ro" "$image" sleep infinity >/dev/null
done
docker network connect "$net2" "$a"
docker network connect "$net2" "$b"
mkdir "$work/io"
docker run -d --rm --init --name "$device" --hostname device --network "$net1" \
  -v "$work/pair-dial:/usr/local/bin/pair-dial:ro" -v "$work/io:/io" "$image" sleep infinity >/dev/null
start_node "$a"
join_node "$b" node-b "$subnet"
join_node "$c" node-c "$subnet2"

echo "2. sees all three Nodes and their peer connections"
poll 15 "Nodes did not all see two online peers" all_online
c_key=$(docker exec "$a" vandra nodes --dir /tmp/vandra | awk '$2 == "node-c" {print $1}')
[ "${#c_key}" -eq 12 ] || fail "missing C signing key"

echo "3. pairs one device with A, dials B and syncs its grant to B and C"
# A Node publishes its endpoints a few seconds after it starts; the device
# learns them when it pairs.
poll 30 "B and C did not publish their endpoints" published
pair_device first
key1=$(docker exec "$device" pair-dial -state /io/first.json key | cut -c1-12)
[ "${#key1}" -eq 12 ] || fail "missing first device key"
welcome dial node-b
poll 10 "device grant did not reach B and C" device_synced

echo "4. refuses a direct dial to C across bridges"
if docker exec "$device" pair-dial -state /io/first.json dial node-c >"$work/direct-c.log" 2>&1; then
  fail "device reached C directly across bridges"
fi
grep -q 'no endpoint admits device at node-c' "$work/direct-c.log" || fail "direct C dial failed before trying its endpoints"
# keywire selects forwarding automatically; it exposes no forced-via dial.
# Establish the successful A path before testing its refusal after revocation.
welcome dial node-a

echo "5. revokes on B, removes the device everywhere and refuses redial to A"
docker exec "$b" vandra devices revoke --dir /tmp/vandra "$key1" >/dev/null
poll 10 "device revocation did not reach every Node or A still admitted it" device_revoked

echo "6. catches C up after an offline grant and an offline revocation"
stop_node "$c"
pair_device second
key2=$(docker exec "$device" pair-dial -state /io/second.json key | cut -c1-12)
[ "${#key2}" -eq 12 ] || fail "missing second device key"
start_node "$c"
poll 15 "C did not learn the offline grant" has_device "$c" "$key2"
stop_node "$c"
docker exec "$a" vandra devices revoke --dir /tmp/vandra "$key2" >/dev/null
start_node "$c"
poll 15 "C did not learn the offline revocation while connected to A" caught_up

echo "7. pairs a browser, uses C through forwarding and revokes the browser on B"
pair_browser

echo "8. dictates through A with an engine only C reaches"
# The engine's first address leads nowhere; its second resolves only on
# a bridge that C alone is on, so A forwards the take to C.
docker network create --internal --subnet "172.29.$subnet3.0/24" "$net3" >/dev/null
docker run -d --rm --init --name "$asr" --network "$net3" --network-alias asr \
  -v "$work/fake-asr:/usr/local/bin/fake-asr:ro" "$image" fake-asr >/dev/null
docker network connect "$net3" "$c"
pair_device voice
docker exec "$device" pair-dial -state /io/voice.json voice node-a \
  "ws://172.29.$subnet.250:9001/stream" ws://asr:9001/stream >/dev/null || fail "voice setting was refused"
poll 40 "dictation through A did not come back from C's engine" dictated
docker logs "$asr" 2>&1 | grep -q 'made out a take of 32000 bytes' || fail "the engine did not hear the take"

echo "9. removes C from A and B and drops C's peer connections"
docker exec "$a" vandra nodes remove --dir /tmp/vandra "$c_key" >/dev/null
poll 15 "C remained in the roster or did not stop cleanly after removal" removed

echo "Nodes tests passed"
