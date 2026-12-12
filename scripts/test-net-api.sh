#!/bin/sh
# Exercises personal access tokens across the Nodes of one Network: two
# Nodes serve HTTPS, a device paired for good makes tokens at one, and a
# client outside the Network calls each Node with a token made at the
# other: it acts on either Node's sessions from either, a token's scope
# and level hold at both, and a token revoked at one is refused at the
# other, its stream there ended.
# Requires Go and Docker; no agent account is used.
set -eu
cd "$(dirname "$0")/.."

image=vandra-api-test
work=$(mktemp -d /tmp/vandra-net-api.XXXXXX)
a=vandra-net-api-a-$$
b=vandra-net-api-b-$$
device=vandra-net-api-device-$$
client=vandra-net-api-client-$$
net=vandra-net-api-net-$$
# Keep this /24 apart from the other Docker tests'.
subnet=$(( $$ % 254 + 1 ))
started=$(date +%s)
runner=""

fail() { echo "Network API test: $*" >&2; exit 1; }
cleanup() {
  status=$?
  trap - EXIT
  if [ "$status" -ne 0 ]; then
    for container in "$a" "$b"; do
      echo "Network API test failed; $container's log follows" >&2
      docker exec "$container" tail -60 /tmp/vandra.log >&2 2>/dev/null || true
      docker exec "$container" tail -30 /tmp/node.out >&2 2>/dev/null || true
    done
    for output in "$work"/*.log; do
      [ -f "$output" ] || continue
      echo "$output:" >&2
      cat "$output" >&2
    done
  fi
  docker rm -f "$client" "$device" "$b" "$a" >/dev/null 2>&1 || true
  if [ -n "$runner" ]; then wait "$runner" 2>/dev/null || true; fi
  docker network rm "$net" >/dev/null 2>&1 || true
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

# status calls a method at a Node (studio or annex) with curl and answers
# the HTTP status, the body in $work/io/$1.body.
status() {
  name=$1
  at=$2
  token=$3
  method=$4
  body=$5
  docker exec "$client" curl -sS -o "/io/$name.body" -w '%{http_code}' -X POST -H 'Content-Type: application/json' \
    -H "Authorization: Bearer $token" --data "$body" "https://$at.test:8443/api/$method"
}
expect_status() {
  want=$1
  name=$2
  shift 2
  got=$(status "$name" "$@") || fail "$name: curl failed"
  [ "$got" = "$want" ] || fail "$name: HTTP $got, want $want: $(cat "$work/io/$name.body")"
}
body() { cat "$work/io/$1.body"; }
code_of() { jq -r .code "$work/io/$1.body"; }
# make_token makes a token on the device, at a Node: at, name, level,
# scope, seconds.
make_token() {
  at=$1
  shift
  docker exec "$device" pair-dial -state /io/device.json token "$at" "$@" >"$work/token-$1.log" 2>&1 ||
    fail "token.create of $1 at $at failed: $(cat "$work/token-$1.log")"
  awk '$1 == "token" {print $2}' "$work/token-$1.log"
}
token_id() { awk '$1 == "id" {print $2}' "$work/token-$1.log"; }

echo "builds the static Linux binaries and the test image"
arch=$(docker version --format '{{.Server.Arch}}')
case "$arch" in amd64|arm64) ;; *) fail "unsupported Docker server architecture: $arch" ;; esac
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$work/vandra" ./cmd/vandra
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$work/pair-dial" ./test/pair-dial
docker build -q -t "$image" test/api >/dev/null

echo "1. starts two Nodes of one Network, each serving HTTPS"
mkdir "$work/io" "$work/certs"
# Each Node has a certificate of its own name, which it publishes; the
# callers trust both.
for name in studio annex; do
  docker run --rm -v "$work/certs:/certs" "$image" openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 \
    -nodes -days 1 -subj "/CN=$name.test" -addext "subjectAltName=DNS:$name.test" \
    -keyout "/certs/$name.key" -out "/certs/$name.pem" >/dev/null 2>&1 || fail "could not make $name's certificate"
done
chmod 644 "$work/certs/"*
cat "$work/certs/studio.pem" "$work/certs/annex.pem" >"$work/certs/trusted.pem"
docker network create --internal --subnet "172.31.$subnet.0/24" "$net" >/dev/null
for n in "$a:studio" "$b:annex"; do
  docker run -d --rm --init --name "${n%%:*}" --hostname "${n#*:}" --network "$net" --network-alias "${n#*:}.test" \
    -v "$work/vandra:/usr/local/bin/vandra:ro" -v "$work/certs:/certs:ro" "$image" sleep infinity >/dev/null
  docker exec "${n%%:*}" mkdir -p /work/alpha /work/beta
done
start_node() {
  docker exec -d "$1" sh -c "
    vandra node --dir /tmp/vandra --listen 127.0.0.1:7985 --lan --https-listen :8443 \
      --tls-cert /certs/$2.pem --tls-key /certs/$2.key --agents fake --log /tmp/vandra.log >>/tmp/node.out 2>&1"
  poll 15 "Node $1 did not start" node_ready "$1"
}
node_ready() { docker exec "$1" vandra nodes --dir /tmp/vandra >/dev/null 2>&1; }
start_node "$a" studio
invite() {
  docker exec "$a" vandra pair --dir /tmp/vandra | awk -v subnet="$subnet" '
    $1 ~ ("^http://172[.]31[.]" subnet "[.][0-9]+:7985/#/networks/") {print $1; exit}'
}
# approve allows the pairing code the command logging to $1 shows, and
# waits for the command to end well.
approve() {
  log=$1
  code_shown() {
    code=$(awk '/^Code: [0-9]+[.]/ {gsub(/[.]/, "", $2); print $2; exit} /^code [0-9]+$/ {print $2; exit}' "$log")
    [ -n "$code" ]
  }
  poll 15 "no pairing code in $log" code_shown
  docker exec "$a" vandra pair allow --dir /tmp/vandra "$code" >/dev/null || fail "could not allow $log"
  wait "$runner" || fail "$log failed: $(cat "$log")"
  runner=""
}
link=$(invite)
[ -n "$link" ] || fail "no invite on the Nodes' network"
docker exec "$b" vandra join --dir /tmp/vandra --name annex "$link" >"$work/join.log" 2>&1 &
runner=$!
approve "$work/join.log"
start_node "$b" annex
both_online() {
  for container in "$a" "$b"; do
    docker exec "$container" vandra nodes --dir /tmp/vandra | sed 's/ · [0-9]* ms$//' |
      awk 'NR > 1 && $NF == "online" {found++} END {exit found != 1}' || return 1
  done
}
poll 30 "the Nodes did not reach each other" both_online
published() { docker exec "$a" vandra nodes --dir /tmp/vandra | awk '$2 == "annex" && index($3, "wss://annex.test") == 1 {found++} END {exit !found}'; }
poll 30 "annex did not publish its endpoint" published
docker run -d --rm --init --name "$device" --network "$net" -v "$work/pair-dial:/usr/local/bin/pair-dial:ro" \
  -v "$work/certs:/certs:ro" -v "$work/io:/io" -e SSL_CERT_FILE=/certs/trusted.pem "$image" sleep infinity >/dev/null
docker run -d --rm --init --name "$client" --network "$net" -v "$work/certs:/certs:ro" -v "$work/io:/io" \
  -e SSL_CERT_FILE=/certs/trusted.pem "$image" sleep infinity >/dev/null

echo "2. a device paired for good makes tokens at studio, and one of annex at annex"
docker exec "$device" pair-dial -state /io/device.json "$(invite)" >"$work/pair.log" 2>&1 &
runner=$!
approve "$work/pair.log"
full=$(make_token studio full control network 3600)
reader=$(make_token studio reader read network 3600)
doomed=$(make_token studio doomed read network 3600)
alpha=$(make_token studio alpha control project=/work/alpha 3600)
annexed=$(make_token annex annexed control node 3600)
annex_holds() { [ "$(status held annex "$full" session.list '{}')" = 200 ]; }
poll 15 "annex did not take studio's token" annex_holds

echo "3. a token made at studio acts at annex on both Nodes' sessions, and at studio on annex's"
expect_status 200 on-studio annex "$full" session.create '{"node":"studio","agent":"fake","cwd":"/work/alpha","title":"at studio"}'
at_studio=$(jq -r .uri "$work/io/on-studio.body")
case "$at_studio" in vandra://*) ;; *) fail "no session made at studio: $(body on-studio)" ;; esac
expect_status 200 on-annex studio "$full" session.create '{"node":"annex","agent":"fake","cwd":"/work/beta","title":"at annex"}'
at_annex=$(jq -r .uri "$work/io/on-annex.body")
[ "${at_studio%/sessions/*}" != "${at_annex%/sessions/*}" ] || fail "both sessions are of one Node: $at_studio $at_annex"
expect_status 200 send-studio annex "$full" session.send "{\"session\":\"$at_studio\",\"text\":\"from annex\"}"
expect_status 200 send-annex studio "$full" session.send "{\"session\":\"$at_annex\",\"text\":\"from studio\"}"
replied() { status "$1" "$2" "$full" session.read "{\"session\":\"$3\"}" >/dev/null && grep -q "You said: $4" "$work/io/$1.body"; }
poll 30 "studio's session did not answer, read at annex" replied read-studio annex "$at_studio" "from annex"
poll 30 "annex's session did not answer, read at studio" replied read-annex studio "$at_annex" "from studio"
expect_status 200 list annex "$full" session.list '{}'
jq -e --arg s "$at_studio" --arg a "$at_annex" '[.sessions[].uri] | (index($s) != null) and (index($a) != null)' \
  "$work/io/list.body" >/dev/null || fail "annex does not list both Nodes' sessions: $(body list)"
docker exec "$client" curl -sS -o /io/events.body -H "Authorization: Bearer $full" "https://annex.test:8443/api/events?limit=500" ||
  fail "events: curl failed"
jq -e '[.events[].node] | unique | length == 2' "$work/io/events.body" >/dev/null ||
  fail "annex's events are not of both Nodes: $(head -c 2000 "$work/io/events.body")"
cursor=$(jq -r .cursor "$work/io/events.body")
docker exec "$client" curl -sS -o /io/events-after.body -H "Authorization: Bearer $full" \
  "https://studio.test:8443/api/events?cursor=$cursor" || fail "events after: curl failed"
jq -e '.events | length == 0' "$work/io/events-after.body" >/dev/null ||
  fail "a cursor from annex read again at studio: $(head -c 2000 "$work/io/events-after.body")"

echo "4. at studio, a token made there talks to annex's session: sends, steers, follows its reply, stops its turn"
expect_status 200 follow-now studio "$full" session.follow "{\"session\":\"$at_annex\"}"
follow_from=$(jq -r .cursor "$work/io/follow-now.body")
[ -n "$follow_from" ] && [ "$follow_from" != null ] || fail "follow answered no cursor: $(body follow-now)"
expect_status 200 send-over studio "$full" session.send "{\"session\":\"$at_annex\",\"text\":\"over the wire\"}"
expect_status 200 follow-reply studio "$full" session.follow \
  "{\"session\":\"$at_annex\",\"cursor\":\"$follow_from\",\"until\":\"idle\",\"wait\":30}"
grep -q 'You said: over the wire' "$work/io/follow-reply.body" || fail "following annex's session at studio missed its reply: $(body follow-reply)"
expect_status 200 steer-over studio "$full" session.send "{\"session\":\"$at_annex\",\"text\":\"steered over\",\"steer\":true}"
poll 30 "the steered message's reply was not read at studio" replied read-steer studio "$at_annex" "steered over"
expect_status 200 slow-over studio "$full" session.send "{\"session\":\"$at_annex\",\"text\":\"delegate slowly sleep\"}"
annex_state() {
  status "state-$1" studio "$full" session.list '{}' >/dev/null &&
    jq -e --arg a "$at_annex" --arg s "$1" '.sessions[] | select(.uri == $a) | .state == $s' "$work/io/state-$1.body" >/dev/null
}
poll 15 "annex's slow turn did not start" annex_state SESSION_STATE_RUNNING
expect_status 200 cancel-over studio "$full" turn.cancel "{\"session\":\"$at_annex\"}"
poll 15 "annex's turn did not stop when cancelled from studio" annex_state SESSION_STATE_IDLE
expect_status 403 reader-compact studio "$reader" session.compact "{\"session\":\"$at_annex\"}"
expect_status 200 compact-over studio "$full" session.compact "{\"session\":\"$at_annex\"}"
jq -e '.state == "started" and (has("position") | not)' "$work/io/compact-over.body" >/dev/null ||
  fail "studio did not receive the compaction result: $(body compact-over)"
poll 30 "annex did not finish compacting" annex_state SESSION_STATE_IDLE
docker exec "$client" curl -sS -o /io/compacted.body -H "Authorization: Bearer $full" \
  "https://studio.test:8443/api/events?cursor=$cursor&limit=500" || fail "compaction events: curl failed"
jq -e --arg a "$at_annex" '[.events[] | select(.type == "session.compacted" and (.node + "/sessions/" + .session) == $a and .sessionCompacted.turn)] | length == 1' \
  "$work/io/compacted.body" >/dev/null || fail "expected one successful compaction at annex: $(body compacted)"
# The same over MCP, as a controlling agent's tools call it.
mcp_send=$(docker exec "$client" curl -sS -o /io/mcp-send.body -w '%{http_code}' -X POST -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' -H 'MCP-Protocol-Version: 2025-11-25' -H "Authorization: Bearer $full" \
  --data "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"session_send\",\"arguments\":{\"session\":\"$at_annex\",\"text\":\"by mcp\"}}}" \
  https://studio.test:8443/mcp) || fail "/mcp: curl failed"
[ "$mcp_send" = 200 ] && jq -e '.result.isError | not' "$work/io/mcp-send.body" >/dev/null ||
  fail "/mcp at studio could not send to annex's session: $mcp_send $(body mcp-send)"
poll 30 "the message sent by MCP was not answered" replied read-mcp studio "$at_annex" "by mcp"
expect_status 200 list-at-studio studio "$full" session.list '{}'
jq -e --arg a "$at_annex" '([.sessions[].uri] | index($a) != null) and (.unreachable | length == 0)' "$work/io/list-at-studio.body" >/dev/null ||
  fail "studio does not list annex's session: $(body list-at-studio)"

echo "4b. at studio, a token lists what annex's session asks it, and answers it there by the Node it names"
expect_status 200 ask-over studio "$full" session.send "{\"session\":\"$at_annex\",\"text\":\"questions\"}"
asked() {
  status requests studio "$reader" request.list '{}' >/dev/null &&
    jq -e '.requests | length > 0' "$work/io/requests.body" >/dev/null
}
poll 30 "annex's questions were not listed at studio" asked
annex_node=${at_annex%/sessions/*}
jq -e --arg s "$at_annex" --arg n "$annex_node" '.requests[0] as $r | $r.session == $s and $r.node == $n and
  ($r.questions.questions | map(.id) == ["db","extras"]) and (.unreachable // [] | length == 0)' "$work/io/requests.body" >/dev/null ||
  fail "request.list at studio: $(body requests)"
status alpha-requests studio "$alpha" request.list '{}' >/dev/null
jq -e '(.requests // []) | length == 0' "$work/io/alpha-requests.body" >/dev/null || fail "a studio project's token listed annex's request: $(body alpha-requests)"
request=$(jq -r '.requests[0].id' "$work/io/requests.body")
expect_status 200 answer-over studio "$full" request.answer \
  "{\"requestId\":\"$request\",\"node\":\"$annex_node\",\"answers\":[{\"questionId\":\"db\",\"choices\":[\"SQLite\"]},{\"questionId\":\"extras\",\"choices\":[\"Docs\"]}]}"
poll 30 "annex's agent was not given the answers from studio" replied read-answered studio "$at_annex" "questions Answered db=SQLite, extras=Docs"

echo "5. scope and level hold at the Node a token was not made at"
expect_status 403 reader-send annex "$reader" session.send "{\"session\":\"$at_studio\",\"text\":\"read only\"}"
[ "$(code_of reader-send)" = forbidden ] || fail "reader send: $(body reader-send)"
expect_status 403 reader-archive studio "$reader" session.archive "{\"session\":\"$at_annex\"}"
expect_status 200 alpha-read annex "$alpha" session.read "{\"session\":\"$at_studio\"}"
expect_status 403 alpha-annex annex "$alpha" session.read "{\"session\":\"$at_annex\"}"
expect_status 403 alpha-create-annex annex "$alpha" session.create '{"node":"annex","agent":"fake","cwd":"/work/alpha"}'
expect_status 200 annexed-read studio "$annexed" session.read "{\"session\":\"$at_annex\"}"
expect_status 403 annexed-studio studio "$annexed" session.read "{\"session\":\"$at_studio\"}"
expect_status 403 annexed-create studio "$annexed" session.create '{"node":"studio","agent":"fake","cwd":"/work/alpha"}'

echo "6. a token revoked at studio is refused at annex, and its stream there ends"
docker exec -d "$client" sh -c "curl -sSN -H 'Accept: text/event-stream' -H 'Authorization: Bearer $doomed' \
  'https://annex.test:8443/api/events' >/io/doomed.sse 2>/io/doomed.sse.err; echo \$? >/io/doomed.sse.done"
streaming() { grep -q '^id: ' "$work/io/doomed.sse" 2>/dev/null || [ -f "$work/io/doomed.sse.done" ]; }
poll 10 "the stream to be revoked did not open" streaming
[ ! -f "$work/io/doomed.sse.done" ] || fail "the stream to be revoked ended early: $(cat "$work/io/doomed.sse")"
docker exec "$device" pair-dial -state /io/device.json revoke studio "$(token_id doomed)" >/dev/null || fail "token.revoke failed"
doomed_done() { [ -f "$work/io/doomed.sse.done" ]; }
poll 5 "the revoked token's stream at annex did not end" doomed_done
expect_status 401 doomed-annex annex "$doomed" session.list '{}'
expect_status 401 doomed-studio studio "$doomed" session.list '{}'

echo "Network API tests passed in $(( $(date +%s) - started )) seconds"
