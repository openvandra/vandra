#!/bin/sh
# Bridges agents across machines: mac-a (Codex) and linux-b (Claude Code
# and an endpoint provider) share a Network, other-c (Claude Code) has its
# own. Real Claude Code and Codex answer through each other against fake
# model APIs, with throwaway homes and synthetic keys; a device and a
# browser drive the bridges, and every refusal is checked with the
# allowance next to it. Requires pnpm, Go and Docker; no account is used.
set -eu
cd "$(dirname "$0")/.."

image=vandra-bridges-test
browser_image=vandra-lan-test
work=$(mktemp -d /tmp/vandra-bridge.XXXXXX)
models=vandra-bridge-models-$$
a=vandra-bridge-a-$$
b=vandra-bridge-b-$$
c=vandra-bridge-c-$$
device=vandra-bridge-device-$$
browser=vandra-bridge-browser-$$
network=vandra-bridge-net-$$
# Keep this /24 apart from the LAN, Nodes, Relay and Share tests.
subnet=$(( $$ % 254 + 1 ))
shots="$work/shots"
# Synthetic keys, never a real one.
provider_key=sk-bridge-provider-0000000000000000
openai_key=sk-bridge-openai-only-00000000000000
own_key=sk-ant-bridge-own-000000000000000000
runner=""

fail() { echo "Bridge test: $*" >&2; exit 1; }
cleanup() {
  status=$?
  trap - EXIT
  if [ "$status" -ne 0 ]; then
    docker logs "$models" 2>&1 | tail -40 >&2 || true
    for container in "$a" "$b" "$c"; do
      echo "Bridge test failed; $container log follows" >&2
      docker exec "$container" tail -60 /tmp/vandra.log >&2 2>/dev/null || true
      docker exec "$container" tail -20 /tmp/node.out >&2 2>/dev/null || true
    done
    for output in "$work"/*.log; do
      [ -f "$output" ] || continue
      echo "$output:" >&2
      tail -60 "$output" >&2
    done
  fi
  docker rm -f "$browser" "$device" "$c" "$b" "$a" "$models" >/dev/null 2>&1 || true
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

# said picks what a helper said after "bridge: <word> ".
said() { sed -n "s/^bridge: $1 //p" | head -1; }

invite() {
  docker exec "$1" vandra pair --dir /tmp/vandra | awk -v subnet="$subnet" '
    $1 ~ ("^http://172[.]27[.]" subnet "[.][0-9]+:7985/#/networks/") {print $1; exit}
  '
}

start_node() {
  container=$1
  shift
  docker exec -d "$container" sh -c '
    vandra node --dir /tmp/vandra --listen 127.0.0.1:7985 --lan --log /tmp/vandra.log "$@" >>/tmp/node.out 2>&1
    echo "$?" >/tmp/vandra.status
  ' sh "$@"
  poll 20 "Node $container did not start" node_ready "$container"
}
node_ready() { docker exec "$1" vandra nodes --dir /tmp/vandra >/dev/null 2>&1; }

# Report exit status atomically so a failed pairing cannot look pending.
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
approve_on() {
  poll 20 "$case_name did not report a pairing code" code_ready
  docker exec "$1" vandra pair allow --dir /tmp/vandra "$code" >/dev/null
  poll 30 "$case_name did not finish after approval" command_done
  wait "$runner"
  runner=""
  [ "$(cat "$work/$case_name.status")" -eq 0 ] || fail "$case_name failed"
}
browser_file_ready() {
  [ ! -f "$work/$case_name.status" ] || fail "browser exited before reporting $1"
  [ -s "$work/io/browser.$1" ]
}

# device runs the device helper with the given BRIDGE_* settings, dialing
# BRIDGE_TO at its address on the bridge.
device() {
  to=$(printf '%s\n' "$@" | sed -n 's/^BRIDGE_TO=//p')
  case "$to" in mac-a) ip=$a_ip ;; linux-b) ip=$b_ip ;; other-c) ip=$c_ip ;; *) ip= ;; esac
  docker exec -e BRIDGE_URL="ws://$ip:7985/ws" "$@" "$device" bridge.test -test.run '^TestBridgeDevice$' 2>&1
}
# requester runs an agent, or a bare request, on a Node through a bridge.
requester() {
  docker exec -e BRIDGE_DIR=/tmp/vandra -e BRIDGE_AGENT="$2" -e BRIDGE_ID="$3" -e BRIDGE_MODEL="${4:-}" "$1" \
    bridge.test -test.run '^TestBridgeAgent$' -test.timeout 5m 2>&1
}
model_requests() { docker logs "$models" 2>/dev/null | grep -c '^bridge: model ' || true; }
ip_of() { docker inspect -f "{{(index .NetworkSettings.Networks \"$network\").IPAddress}}" "$1"; }

# bridge asks Node $1, as the device of $2, for a bridge to $4 on Node $3
# with that Node's provider $5.
bridge_on() {
  device -e BRIDGE_STATE="/io/$2.json" -e BRIDGE_DO=bridge -e BRIDGE_TO="$1" \
    -e BRIDGE_NODE="$3" -e BRIDGE_ENGINE="$4" -e BRIDGE_PROVIDER="${5:-}" | tee -a "$work/device.log"
}
bridge_id() {
  id=$(bridge_on "$@" | said provider)
  [ -n "$id" ] || fail "no bridge from $1 to $4 on $3 ${5:-}"
  echo "$id"
}
# answer runs agent $2 on container $1 through bridge $3 and checks it ends
# with $4, asking for model $5 if given.
answer() {
  got=$(requester "$1" "$2" "$3" "${5:-}" | tee -a "$work/agents.log" | said answer)
  [ "$got" = "$4" ] || fail "$2 on $1 ended with \"$got\", not \"$4\""
}
# refused checks that a bare request to bridge $2 on container $1 is
# refused with $3 and that no model was asked.
refused() {
  before=$(model_requests)
  got=$(requester "$1" post "$2" | tee -a "$work/agents.log" | said status)
  [ "$got" = "$3" ] || fail "$4: status $got, not $3"
  [ "$(model_requests)" = "$before" ] || fail "$4: a model was asked"
}
engines_of() {
  device -e BRIDGE_STATE=/io/a.json -e BRIDGE_DO=engines -e BRIDGE_TO="$1" \
    -e BRIDGE_SECRETS="$provider_key,$openai_key,$own_key${2:+,$2}" | tee -a "$work/device.log"
}

echo "builds the embedded web client and static Linux binaries"
mkdir -p "$shots"
rm -f "$shots"/*.png
make web >/dev/null 2>&1 || fail "web build failed"
arch=$(docker version --format '{{.Server.Arch}}')
case "$arch" in amd64|arm64) ;; *) fail "unsupported Docker server architecture: $arch" ;; esac
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -tags webui -o "$work/vandra" ./cmd/vandra
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$work/pair-dial" ./test/pair-dial
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c -tags bridgedocker -o "$work/bridge.test" ./internal/app
docker build -q -t "$image" test/bridge >/dev/null
docker build -q -t "$browser_image" test/lan >/dev/null

echo "starts the fake models, mac-a and linux-b in Network A, other-c in Network C"
docker network create --internal --subnet "172.27.$subnet.0/24" "$network" >/dev/null
mkdir "$work/io"
bins="-v $work/vandra:/usr/local/bin/vandra:ro -v $work/pair-dial:/usr/local/bin/pair-dial:ro -v $work/bridge.test:/usr/local/bin/bridge.test:ro"
quiet="-e CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 -e DISABLE_AUTOUPDATER=1 -e DISABLE_TELEMETRY=1 -e DISABLE_ERROR_REPORTING=1"
# shellcheck disable=SC2086
docker run -d --rm --init --name "$models" --hostname models --network "$network" --network-alias models $bins \
  -e BRIDGE_MODELS=:8080 -e BRIDGE_PROVIDER_KEY="$provider_key" \
  "$image" bridge.test -test.run '^TestBridgeModels$' -test.timeout 0 >/dev/null
# shellcheck disable=SC2086
docker run -d --rm --init --name "$a" --hostname mac-a --network "$network" $bins $quiet \
  -e CODEX_HOME=/root/.codex "$image" sleep infinity >/dev/null
docker exec "$a" sh -c 'mkdir -p /root/.codex && printf "%s\n" \
  "model = \"fake-model\"" "model_provider = \"fake\"" "[model_providers.fake]" "name = \"Fake\"" \
  "base_url = \"http://models:8080/codex/v1\"" "wire_api = \"responses\"" >/root/.codex/config.toml'
for name in b c; do
  host=linux-b
  [ "$name" = b ] || host=other-c
  # shellcheck disable=SC2086
  docker run -d --rm --init --name "vandra-bridge-$name-$$" --hostname "$host" --network "$network" $bins $quiet \
    -e ANTHROPIC_BASE_URL=http://models:8080/own -e ANTHROPIC_API_KEY="$own_key" \
    -e ANTHROPIC_MODEL=claude-fake -e ANTHROPIC_SMALL_FAST_MODEL=claude-fake \
    "$image" sleep infinity >/dev/null
done
# shellcheck disable=SC2086
docker run -d --rm --init --name "$device" --hostname device --network "$network" $bins -v "$work/io:/io" \
  "$image" sleep infinity >/dev/null
models_ready() { docker logs "$models" 2>/dev/null | grep -q '^bridge: models ready'; }
poll 20 "the fake models did not start" models_ready
a_ip=$(ip_of "$a")
b_ip=$(ip_of "$b")
c_ip=$(ip_of "$c")

start_node "$a" --agents codex --network-name "Network A"
link=$(invite "$a")
[ -n "$link" ] || fail "no invite on mac-a"
start_command join-b docker exec "$b" vandra join --dir /tmp/vandra --name linux-b "$link"
approve_on "$a"
start_node "$b" --agents claude
start_node "$c" --agents claude --network-name "Network C"
both_online() {
  docker exec "$a" vandra nodes --dir /tmp/vandra | grep -q 'linux-b.*online' &&
    docker exec "$b" vandra nodes --dir /tmp/vandra | grep -q 'mac-a.*online'
}
poll 30 "mac-a and linux-b did not see each other online" both_online

echo "pairs a device with mac-a and another with other-c"
start_command pair-a docker exec "$device" pair-dial -state /io/a.json "$(invite "$a")"
approve_on "$a"
start_command pair-c docker exec "$device" pair-dial -state /io/c.json "$(invite "$c")"
approve_on "$c"
nodes=$(device -e BRIDGE_STATE=/io/a.json -e BRIDGE_DO=nodes)
a_node=$(printf '%s\n' "$nodes" | awk '$2 == "node" && $3 == "mac-a" {print $4}')
b_node=$(printf '%s\n' "$nodes" | awk '$2 == "node" && $3 == "linux-b" {print $4}')
c_node=$(device -e BRIDGE_STATE=/io/c.json -e BRIDGE_DO=nodes | awk '$2 == "node" && $3 == "other-c" {print $4}')
[ "${#a_node}" -eq 32 ] && [ "${#b_node}" -eq 32 ] && [ "${#c_node}" -eq 32 ] || fail "missing Node ids: $nodes"

# linux-b's endpoint provider, and one with only an OpenAI URL, which
# Claude Code cannot use.
endpoint=$(echo "$provider_key" | docker exec -i "$b" vandra providers add --dir /tmp/vandra \
  --url http://models:8080/provider --dialects anthropic.messages --models bridge-model "Fake endpoint")
openai_only=$(echo "$openai_key" | docker exec -i "$b" vandra providers add --dir /tmp/vandra \
  --url http://models:8080/codex/v1 --dialects openai.responses --models other-model "OpenAI only")
[ -n "$endpoint" ] && [ -n "$openai_only" ] || fail "linux-b did not add its providers"

echo "1. mac-a's device lists linux-b's engines, models and usable providers, without secrets"
engines=$(engines_of linux-b | said engines)
[ -n "$engines" ] || fail "no engines from linux-b"
printf '%s' "$engines" | docker exec -i "$device" node -e '
  const [endpoint, openaiOnly] = process.argv.slice(1);
  const got = JSON.parse(require("fs").readFileSync(0, "utf8"));
  const assert = require("assert/strict");
  assert.equal(got.engines.length, 1);
  const [claude] = got.engines;
  assert.equal(claude.agent, "claude");
  assert.ok(claude.models.length > 0, "no models of its own");
  assert.deepEqual(claude.providers.map((p) => [p.id, p.name, p.models.join()]), [[endpoint, "Fake endpoint", "bridge-model"]]);
  assert.ok(!JSON.stringify(got).includes(openaiOnly), "lists a provider Claude Code cannot use");
' "$endpoint" "$openai_only" || fail "linux-b's engines are not as expected: $engines"

echo "2. mac-a's Codex is answered by linux-b's Claude Code with its own sign-in"
own=$(bridge_id mac-a a "$b_node" claude)
answer "$a" codex "$own" "done own via $b_ip on mac-a" claude-fake
[ "$(bridge_id mac-a a "$b_node" claude)" = "$own" ] || fail "bridging the same agent again made another bridge"

echo "3. mac-a's Codex is answered by linux-b's Claude Code with linux-b's endpoint"
via_endpoint=$(bridge_id mac-a a "$b_node" claude "$endpoint")
[ "$via_endpoint" != "$own" ] || fail "the endpoint shares the own sign-in's bridge"
answer "$a" codex "$via_endpoint" "done provider via $b_ip on mac-a" bridge-model

echo "4. linux-b's Claude Code is answered by mac-a's Codex"
to_codex=$(bridge_id linux-b a "$a_node" codex)
# A bridge runs only a model its engine lists, so ask for the first.
codex_model=$(engines_of mac-a | said engines | docker exec -i "$device" node -e '
  const got = JSON.parse(require("fs").readFileSync(0, "utf8"));
  const codex = got.engines.find((e) => e.agent === "codex");
  process.stdout.write(codex?.models.find((m) => m.id)?.id ?? "");
')
[ -n "$codex_model" ] || fail "mac-a lists no model of its Codex"
answer "$b" claude "$to_codex" "done codex via $a_ip on linux-b" "$codex_model"

echo "4b. every borrower uses both remote lender engines"
answer "$a" claude "$own" "done own via $b_ip on mac-a" claude-fake
answer "$a" pi "$own" "done own via $b_ip on mac-a" claude-fake
answer "$b" codex "$to_codex" "done codex via $a_ip on linux-b" "$codex_model"
answer "$b" pi "$to_codex" "done codex via $a_ip on linux-b" "$codex_model"

echo "5. linux-b's Claude Code is answered by its own Claude Code with its endpoint"
here=$(bridge_id linux-b a "$b_node" claude "$endpoint")
answer "$b" claude "$here" "done provider via $b_ip on linux-b" bridge-model

echo "6. refuses what no engine answers and callers outside the Network"
# A key is kept as <id>.<version>, the version its row names.
bridge_key=$(docker exec "$b" sh -c 'cat /tmp/vandra/secrets/"$1".*' sh "$to_codex")
engines=$(engines_of linux-b "$bridge_key" | said engines)
case "$engines" in *"$to_codex"*) fail "linux-b lists its bridge as an engine's provider" ;; esac
onward=$(bridge_id mac-a a "$b_node" claude "$to_codex")
refused "$a" "$onward" 403 "a bridge on to linux-b's bridge"
unusable=$(bridge_id mac-a a "$b_node" claude "$openai_only")
refused "$a" "$unusable" 403 "a provider Claude Code cannot use"
nobody=$(bridge_id mac-a a "$b_node" codex)
refused "$a" "$nobody" 403 "an agent linux-b does not run"
answer "$a" codex "$own" "done own via $b_ip on mac-a" claude-fake
bridge_on mac-a a "$c_node" claude | grep -q '^bridge: error .*no Node .* in this Network' ||
  fail "mac-a bridged to other-c"
bridge_on other-c c "$b_node" claude | grep -q '^bridge: error .*no Node .* in this Network' ||
  fail "other-c bridged to linux-b"
for do in engines bridge turn; do
  device -e BRIDGE_STATE=/io/c.json -e BRIDGE_ROSTER=/io/a.json -e BRIDGE_DO="$do" -e BRIDGE_TO=linux-b \
    -e BRIDGE_NODE="$b_node" -e BRIDGE_ENGINE=claude | tee -a "$work/device.log" |
    grep -q '^bridge: error linux-b does not admit this device' ||
    fail "other-c's device reached linux-b for $do"
  device -e BRIDGE_STATE=/io/a.json -e BRIDGE_DO="$do" -e BRIDGE_TO=other-c -e BRIDGE_ROSTER=/io/c.json \
    -e BRIDGE_NODE="$c_node" -e BRIDGE_ENGINE=claude | tee -a "$work/device.log" |
    grep -q '^bridge: error other-c does not admit this device' ||
    fail "mac-a's device reached other-c for $do"
done
device -e BRIDGE_STATE=/io/a.json -e BRIDGE_DO=turn -e BRIDGE_TO=linux-b | tee -a "$work/device.log" |
  grep -q '^bridge: error .*forbidden' || fail "a device, not a Node, opened linux-b's bridge channel"

echo "7. a browser on mac-a bridges a conversation to linux-b's Claude Code"
start_command browser docker run --rm --init --name "$browser" --network "$network" \
  -v "$work/io:/io" -v "$shots:/shots" --ipc=host "$browser_image" node bridge.mjs "$(invite "$a")"
poll 60 "browser did not report its pairing code" browser_file_ready code
docker exec "$a" vandra pair allow --dir /tmp/vandra "$(cat "$work/io/browser.code")" >/dev/null
echo allow >"$work/io/browser.answer.tmp"
mv "$work/io/browser.answer.tmp" "$work/io/browser.answer"
poll 150 "browser did not finish" command_done
wait "$runner"
runner=""
[ "$(cat "$work/$case_name.status")" -eq 0 ] || fail "browser assertions failed"
grep -q "hello from own via $b_ip" "$work/browser.log" || fail "the browser's answer did not come through linux-b"
cat "$work/browser.log"

echo "8. refuses linux-b once removed from mac-a's Network"
b_key=$(docker exec "$a" vandra nodes --dir /tmp/vandra | awk '$2 == "linux-b" {print $1}')
before=$(model_requests)
start_command revoked requester "$a" revoked "$own"
poll 10 "the caller did not load its bridge key" grep -q '^bridge: ready$' "$work/revoked.log"
docker exec "$a" vandra nodes remove --dir /tmp/vandra "$b_key" >/dev/null
b_gone() {
  table=$(docker exec "$a" vandra nodes --dir /tmp/vandra) || return 1
  ! printf '%s\n' "$table" | grep -q 'linux-b' && docker exec "$b" grep -qx 0 /tmp/vandra.status 2>/dev/null
}
poll 15 "linux-b stayed in the roster or did not stop cleanly" b_gone
bridge_on mac-a a "$b_node" claude | grep -q '^bridge: error .*no Node .* in this Network' ||
  fail "mac-a bridged to a removed Node"
poll 20 "the existing bridge caller did not finish" command_done
wait "$runner"
runner=""
[ "$(cat "$work/revoked.status")" -eq 0 ] || fail "request after removal failed"
grep -qx 'bridge: status 401' "$work/revoked.log" || fail "the old bridge key was not rejected"
[ "$(model_requests)" = "$before" ] || fail "a model was asked after removal"

echo "Bridge tests passed"
