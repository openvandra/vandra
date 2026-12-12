#!/bin/sh
# Exercises personal access tokens and the HTTP API from outside the
# Network: a device paired for good makes tokens as Settings does, and a
# client on another machine calls the Node over HTTPS with vandra api,
# vandra mcp and curl, at /api and /mcp, within and outside each token's
# scope and level.
# Requires Go and Docker; no agent account is used.
set -eu
cd "$(dirname "$0")/.."

image=vandra-api-test
work=$(mktemp -d /tmp/vandra-api.XXXXXX)
node=vandra-api-node-$$
device=vandra-api-device-$$
client=vandra-api-client-$$
net=vandra-api-net-$$
# Keep this /24 apart from the other Docker tests'.
subnet=$(( $$ % 254 + 1 ))
api=https://studio.test:8443
started=$(date +%s)

fail() { echo "API test: $*" >&2; exit 1; }
cleanup() {
  status=$?
  trap - EXIT
  if [ "$status" -ne 0 ]; then
    echo "API test failed; the Node's log follows" >&2
    docker exec "$node" tail -60 /tmp/vandra.log >&2 2>/dev/null || true
    docker exec "$node" tail -30 /tmp/node.out >&2 2>/dev/null || true
    for output in "$work"/*.log; do
      [ -f "$output" ] || continue
      echo "$output:" >&2
      cat "$output" >&2
    done
  fi
  docker rm -f "$client" "$device" "$node" >/dev/null 2>&1 || true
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

# on runs a command in the client container, with the token named by $1.
on() {
  token=$1
  shift
  docker exec -e VANDRA_NODE="$api" -e VANDRA_TOKEN="$token" "$client" "$@"
}
# call makes one call with vandra api, its answer in $work/$1.json.
call() {
  name=$1
  token=$2
  shift 2
  on "$token" vandra api "$@" >"$work/$name.json" 2>"$work/$name.log" || fail "$name: vandra api $* failed: $(cat "$work/$name.log")"
}
# status makes a call with curl and answers its HTTP status, the body in
# $work/$1.body.
status() {
  name=$1
  token=$2
  method=$3
  body=$4
  set -- -sS -o "/io/$name.body" -w '%{http_code}' -X POST -H 'Content-Type: application/json' --data "$body"
  [ -z "$token" ] || set -- "$@" -H "Authorization: Bearer $token"
  docker exec "$client" curl "$@" "$api/api/$method"
}
expect_status() {
  want=$1
  name=$2
  shift 2
  got=$(status "$name" "$@") || fail "$name: curl failed"
  [ "$got" = "$want" ] || fail "$name: HTTP $got, want $want: $(cat "$work/io/$name.body")"
}
code_of() { jq -r .code "$work/io/$1.body"; }
# token makes a token on the device: name, level, scope, seconds.
make_token() {
  docker exec "$device" pair-dial -state /io/device.json token studio "$@" >"$work/token-$1.log" 2>&1 ||
    fail "token.create of $1 failed: $(cat "$work/token-$1.log")"
  awk '$1 == "token" {print $2}' "$work/token-$1.log"
}
token_id() { awk '$1 == "id" {print $2}' "$work/token-$1.log"; }

echo "builds the static Linux binaries and the test image"
arch=$(docker version --format '{{.Server.Arch}}')
case "$arch" in amd64|arm64) ;; *) fail "unsupported Docker server architecture: $arch" ;; esac
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$work/vandra" ./cmd/vandra
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$work/pair-dial" ./test/pair-dial
docker build -q -t "$image" test/api >/dev/null

echo "1. starts a Node serving HTTPS to its network, with two projects"
mkdir "$work/io" "$work/certs"
docker run --rm -v "$work/certs:/certs" "$image" openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 \
  -nodes -days 1 -subj /CN=studio.test -addext subjectAltName=DNS:studio.test \
  -keyout /certs/node.key -out /certs/node.pem >/dev/null 2>&1 || fail "could not make the Node's certificate"
chmod 644 "$work/certs/"*
docker network create --internal --subnet "172.30.$subnet.0/24" "$net" >/dev/null
docker run -d --rm --init --name "$node" --hostname studio --network "$net" --network-alias studio.test \
  -v "$work/vandra:/usr/local/bin/vandra:ro" -v "$work/certs:/certs:ro" "$image" sleep infinity >/dev/null
docker exec "$node" mkdir -p /work/alpha /work/beta
docker exec -d "$node" sh -c '
  vandra node --dir /tmp/vandra --listen 127.0.0.1:7985 --lan --https-listen :8443 \
    --tls-cert /certs/node.pem --tls-key /certs/node.key --agents fake --log /tmp/vandra.log >>/tmp/node.out 2>&1'
node_ready() { docker exec "$node" vandra nodes --dir /tmp/vandra >/dev/null 2>&1; }
poll 15 "the Node did not start" node_ready
for c in "$device" "$client"; do
  docker run -d --rm --init --name "$c" --network "$net" -v "$work/vandra:/usr/local/bin/vandra:ro" \
    -v "$work/pair-dial:/usr/local/bin/pair-dial:ro" -v "$work/certs:/certs:ro" -v "$work/io:/io" \
    -e SSL_CERT_FILE=/certs/node.pem "$image" sleep infinity >/dev/null
done

echo "2. pairs a device for good, which makes tokens as Settings does"
invite() {
  docker exec "$node" vandra pair --dir /tmp/vandra | awk -v subnet="$subnet" '
    $1 ~ ("^http://172[.]30[.]" subnet "[.][0-9]+:7985/#/networks/") {print $1; exit}'
}
link=$(invite)
[ -n "$link" ] || fail "no invite on the Node's network"
docker exec "$device" pair-dial -state /io/device.json "$link" >"$work/pair.log" 2>&1 &
pairing=$!
pair_code() { awk '$1 == "code" {print $2; exit}' "$work/pair.log"; }
has_code() { [ -n "$(pair_code)" ]; }
poll 15 "the device did not show a pairing code" has_code
docker exec "$node" vandra pair allow --dir /tmp/vandra "$(pair_code)" >/dev/null || fail "could not allow the device"
wait "$pairing" || fail "the device did not pair: $(cat "$work/pair.log")"
full=$(make_token full control network 3600)
alpha=$(make_token alpha control project=/work/alpha 3600)
reader=$(make_token reader read node 3600)
doomed=$(make_token doomed read network 3600)
for t in "$full" "$alpha" "$reader" "$doomed"; do
  case "$t" in vandra_*) [ "${#t}" -eq 67 ] || fail "a token is not 67 characters: $t" ;; *) fail "no token made" ;; esac
done

echo "3. refuses callers without a valid token, and the API over plain HTTP"
expect_status 401 none "" session.list '{}'
[ "$(code_of none)" = unauthenticated ] || fail "no token: $(cat "$work/io/none.body")"
expect_status 401 garbage "not-a-token" session.list '{}'
# Its last character, of the checksum, changed: well formed, but the
# checksum no longer holds.
case "$full" in *a) last=b ;; *) last=a ;; esac
expect_status 401 wrong "${full%?}$last" session.list '{}'
lan_ip=$(docker inspect -f "{{(index .NetworkSettings.Networks \"$net\").IPAddress}}" "$node")
plain=$(docker exec "$client" curl -sS -o /io/plain.body -w '%{http_code}' -X POST -H "Authorization: Bearer $full" \
  --data '{}' "http://$lan_ip:7985/api/session.list") || fail "plain HTTP: curl failed"
[ "$plain" = 403 ] && [ "$(code_of plain)" = insecure ] || fail "plain HTTP answered $plain: $(cat "$work/io/plain.body")"
on "" vandra api session.list '{}' >"$work/notoken.log" 2>&1 && fail "vandra api ran without a token"
grep -q 'no token' "$work/notoken.log" || fail "vandra api without a token: $(cat "$work/notoken.log")"

echo "4. a full token lists, starts and talks to a session, and reads its events live"
call list-empty "$full" session.list '{}'
jq -e '.sessions // [] | length == 0' "$work/list-empty.json" >/dev/null || fail "a new Node listed sessions: $(cat "$work/list-empty.json")"
docker exec "$client" curl -sS -o /io/openapi.json -w '%{http_code}' -H "Authorization: Bearer $full" "$api/api/openapi.json" \
  >"$work/openapi.status" || fail "openapi.json: curl failed"
[ "$(cat "$work/openapi.status")" = 200 ] || fail "openapi.json answered $(cat "$work/openapi.status")"
jq -e '.paths["/api/session.send"].post and .paths["/api/session.create"].post' "$work/io/openapi.json" >/dev/null ||
  fail "openapi.json does not offer a control token its methods"
docker exec -d "$client" sh -c "curl -sSN -H 'Accept: text/event-stream' -H 'Authorization: Bearer $full' \
  '$api/api/events' >/io/full.sse 2>/io/full.sse.err; echo \$? >/io/full.sse.done"
full_open() { [ -s "$work/io/full.sse" ] || [ -f "$work/io/full.sse.done" ]; }
poll 10 "the event stream did not open" full_open
[ ! -f "$work/io/full.sse.done" ] || fail "the event stream ended at once: $(cat "$work/io/full.sse.err")"
call create "$full" session.create '{"agent":"fake","cwd":"/work/alpha","title":"alpha"}'
session=$(jq -r '.id // .session.id // empty' "$work/create.json")
[ -n "$session" ] || fail "session.create answered no id: $(cat "$work/create.json")"
call send "$full" session.send "{\"session\":\"$session\",\"text\":\"hello from outside\"}"
replied() {
  on "$full" vandra api session.read "{\"session\":\"$session\"}" >"$work/read.json" 2>"$work/read.log" &&
    grep -q 'You said: hello from outside' "$work/read.json"
}
poll 30 "the fake agent's reply was not read back" replied
live() { grep -q "$session" "$work/io/full.sse"; }
poll 10 "the event stream did not carry the session's events live" live
grep -q '^event: ' "$work/io/full.sse" && grep -q '^id: ' "$work/io/full.sse" || fail "the stream is not text/event-stream"
call events "$full" events
jq -e --arg s "$session" '.cursor and ([.events[] | select(tostring | contains($s))] | length > 0)' "$work/events.json" >/dev/null ||
  fail "the events batch holds no event of the session: $(head -c 2000 "$work/events.json")"
cursor=$(jq -r .cursor "$work/events.json")
call events-after "$full" events --cursor "$cursor"
jq -e '.events | length == 0' "$work/events-after.json" >/dev/null || fail "events past the head: $(cat "$work/events-after.json")"
call list-full "$full" session.list '{}'
jq -e --arg s "$session" '[.sessions[] | tostring | select(contains($s))] | length == 1' "$work/list-full.json" >/dev/null ||
  fail "session.list does not list the session: $(cat "$work/list-full.json")"
call create-beta "$full" session.create '{"agent":"fake","cwd":"/work/beta","title":"beta"}'
beta=$(jq -r '.id // .session.id // empty' "$work/create-beta.json")
[ -n "$beta" ] || fail "no beta session"

echo "5. project, session, read and message tokens reach only their scope and level"
call list-alpha "$alpha" session.list '{}'
jq -e --arg a "$session" --arg b "$beta" '([.sessions[] | tostring] | (map(select(contains($a))) | length == 1) and (map(select(contains($b))) | length == 0))' \
  "$work/list-alpha.json" >/dev/null || fail "a project's token listed outside its project: $(cat "$work/list-alpha.json")"
expect_status 403 alpha-read-beta "$alpha" session.read "{\"session\":\"$beta\"}"
[ "$(code_of alpha-read-beta)" = forbidden ] || fail "alpha read beta: $(cat "$work/io/alpha-read-beta.body")"
expect_status 403 alpha-send-beta "$alpha" session.send "{\"session\":\"$beta\",\"text\":\"not yours\"}"
expect_status 403 alpha-create-beta "$alpha" session.create '{"agent":"fake","cwd":"/work/beta"}'
expect_status 200 alpha-read-alpha "$alpha" session.read "{\"session\":\"$session\"}"
call events-alpha "$alpha" events
jq -e --arg b "$beta" '[.events[] | tostring | select(contains($b))] | length == 0' "$work/events-alpha.json" >/dev/null ||
  fail "a project's token read another project's events"
jq -e --arg a "$session" '[.events[] | tostring | select(contains($a))] | length > 0' "$work/events-alpha.json" >/dev/null ||
  fail "a project's token read none of its project's events"
expect_status 403 reader-compact "$reader" session.compact "{\"session\":\"$session\"}"
expect_status 403 reader-send "$reader" session.send "{\"session\":\"$session\",\"text\":\"read only\"}"
[ "$(code_of reader-send)" = forbidden ] || fail "reader send: $(cat "$work/io/reader-send.body")"
expect_status 403 reader-create "$reader" session.create '{"agent":"fake","cwd":"/work/alpha"}'
expect_status 404 reader-device-only "$reader" token.revoke "{\"id\":\"$(token_id full)\"}"
expect_status 200 reader-list "$reader" session.list '{}'
messenger=$(make_token messenger message node 3600)
expect_status 200 messenger-send "$messenger" session.send "{\"session\":\"$session\",\"text\":\"a message token talks\"}"
expect_status 403 messenger-create "$messenger" session.create '{"agent":"fake","cwd":"/work/alpha"}'
[ "$(code_of messenger-create)" = forbidden ] || fail "messenger create: $(cat "$work/io/messenger-create.body")"
one=$(make_token one read "session=$beta" 3600)
call list-one "$one" session.list '{}'
jq -e --arg a "$session" --arg b "$beta" '([.sessions[] | tostring] | (map(select(contains($b))) | length == 1) and (map(select(contains($a))) | length == 0))' \
  "$work/list-one.json" >/dev/null || fail "a session's token listed another session: $(cat "$work/list-one.json")"
expect_status 200 one-read-own "$one" session.read "{\"session\":\"$beta\"}"
expect_status 403 one-read-other "$one" session.read "{\"session\":\"$session\"}"
expect_status 403 one-create "$one" session.create '{"agent":"fake","cwd":"/work/beta"}'
docker exec "$client" curl -sS -H "Authorization: Bearer $reader" "$api/api/openapi.json" >"$work/openapi-read.json"
jq -e '(.paths["/api/session.read"].post != null) and (.paths["/api/session.send"] == null)' "$work/openapi-read.json" >/dev/null ||
  fail "openapi.json offers a read token more than reading"
on "$reader" vandra api session.read "{\"session\":\"$session\"}" | grep -q 'You said: hello from outside' ||
  fail "a read token could not read the transcript"

echo "6. revoking a token ends its open stream, and its next call is refused"
docker exec -d "$client" sh -c "curl -sSN -H 'Accept: text/event-stream' -H 'Authorization: Bearer $doomed' \
  '$api/api/events' >/io/doomed.sse 2>/io/doomed.sse.err; echo \$? >/io/doomed.sse.done"
# A live stream has sent a place in the feed; a refusal sends none.
streaming() { grep -q '^id: ' "$work/io/$1.sse" 2>/dev/null || [ -f "$work/io/$1.sse.done" ]; }
poll 10 "the stream to be revoked did not open" streaming doomed
[ ! -f "$work/io/doomed.sse.done" ] || fail "the stream to be revoked ended early: $(cat "$work/io/doomed.sse")"
device_revoke() { docker exec "$device" pair-dial -state /io/device.json revoke studio "$1" >/dev/null; }
device_revoke "$(token_id doomed)" || fail "token.revoke failed"
doomed_done() { [ -f "$work/io/doomed.sse.done" ]; }
poll 5 "the revoked token's stream did not end" doomed_done
expect_status 401 doomed-after "$doomed" session.list '{}'
docker exec "$client" curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $doomed" "$api/api/events" >"$work/doomed-events.status"
[ "$(cat "$work/doomed-events.status")" = 401 ] || fail "a revoked token read events"

echo "7. an expired token is refused, and its stream ends when it expires"
# Made here, so slow steps before cannot outlive it.
# Taken before the token is made, so its 12 seconds start no earlier.
brief_made=$(date +%s)
brief=$(make_token brief read network 12)
call brief-ok "$brief" session.list '{}'
docker exec -d "$client" sh -c "curl -sSN -H 'Accept: text/event-stream' -H 'Authorization: Bearer $brief' \
  '$api/api/events' >/io/brief.sse 2>/io/brief.sse.err; echo \$? >/io/brief.sse.done"
poll 5 "the brief token's stream did not open" streaming brief
[ ! -f "$work/io/brief.sse.done" ] || fail "the brief token's stream ended at once: $(cat "$work/io/brief.sse")"
brief_done() { [ -f "$work/io/brief.sse.done" ]; }
poll 20 "the brief token's stream outlived it" brief_done
[ $(( $(date +%s) - brief_made )) -ge 11 ] || fail "the brief token's stream ended before the token expired"
expect_status 401 brief-after "$brief" session.list '{}'
on "$brief" vandra api session.list '{}' >"$work/brief-cli.log" 2>&1 && fail "vandra api ran with an expired token"
grep -qi 'unauthenticated\|401' "$work/brief-cli.log" || fail "vandra api with an expired token: $(cat "$work/brief-cli.log")"

echo "8. vandra mcp serves the token's methods as tools over stdio"
printf '%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}' \
  '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' \
  "{\"jsonrpc\":\"2.0\",\"id\":3,\"method\":\"tools/call\",\"params\":{\"name\":\"session_read\",\"arguments\":{\"session\":\"$session\"}}}" \
  "{\"jsonrpc\":\"2.0\",\"id\":4,\"method\":\"tools/call\",\"params\":{\"name\":\"session_read\",\"arguments\":{\"session\":\"$beta\"}}}" \
  >"$work/io/mcp.in"
docker exec -e VANDRA_NODE="$api" -e VANDRA_TOKEN="$alpha" "$client" sh -c 'timeout 30 vandra mcp </io/mcp.in >/io/mcp.out' ||
  fail "vandra mcp failed"
mcp() { jq -c "select(.id == $1)" "$work/io/mcp.out"; }
mcp 1 | jq -e '.result.serverInfo and .result.capabilities.tools' >/dev/null || fail "MCP initialize: $(mcp 1)"
mcp 2 | jq -e '[.result.tools[].name] | (index("session_read") != null) and (index("session_list") != null)' >/dev/null ||
  fail "MCP tools/list: $(mcp 2 | head -c 1000)"
mcp 3 | jq -e '(.result.isError | not) and (.result.content[0].text | contains("You said: hello from outside"))' >/dev/null ||
  fail "MCP tools/call: $(mcp 3 | head -c 1000)"
mcp 4 | jq -e '.result.isError == true and (.result.content[0].text | contains("forbidden"))' >/dev/null ||
  fail "MCP tools/call outside the token's scope: $(mcp 4 | head -c 1000)"

echo "9. the Node serves the same tools at /mcp over HTTPS, with no local process"
remote=$(make_token remote read project=/work/alpha 3600)
# mcp_post posts one MCP message to /mcp: name, token, body, then curl's
# further arguments; it answers the HTTP status, the body in $work/io/$1.body.
mcp_post() {
  name=$1
  token=$2
  body=$3
  shift 3
  docker exec "$client" curl -sS -o "/io/$name.body" -D "/io/$name.headers" -w '%{http_code}' -X POST \
    -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
    -H "Authorization: Bearer $token" "$@" --data "$body" "$api/mcp"
}
expect_mcp() {
  want=$1
  name=$2
  shift 2
  got=$(mcp_post "$name" "$@") || fail "$name: curl failed"
  [ "$got" = "$want" ] || fail "$name: HTTP $got, want $want: $(cat "$work/io/$name.body")"
}
expect_mcp 200 mcp-init "$remote" \
  '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}'
jq -e '.result.protocolVersion == "2025-11-25" and .result.capabilities.tools' "$work/io/mcp-init.body" >/dev/null ||
  fail "/mcp initialize: $(cat "$work/io/mcp-init.body")"
! grep -qi '^mcp-session-id:' "$work/io/mcp-init.headers" || fail "/mcp made a session"
expect_mcp 202 mcp-initialized "$remote" '{"jsonrpc":"2.0","method":"notifications/initialized"}' -H 'MCP-Protocol-Version: 2025-11-25'
expect_mcp 200 mcp-list "$remote" '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' -H 'MCP-Protocol-Version: 2025-11-25'
jq -e '[.result.tools[].name] | (index("session_read") != null) and (index("session_send") == null) and (index("session_compact") == null)' "$work/io/mcp-list.body" >/dev/null ||
  fail "/mcp tools/list for a read token: $(head -c 1000 "$work/io/mcp-list.body")"
expect_mcp 200 mcp-compact "$full" \
  "{\"jsonrpc\":\"2.0\",\"id\":11,\"method\":\"tools/call\",\"params\":{\"name\":\"session_compact\",\"arguments\":{\"session\":\"$session\"}}}" \
  -H 'MCP-Protocol-Version: 2025-11-25'
jq -e '(.result.isError | not) and (.result.content[0].text | fromjson | .state == "started" and (has("position") | not))' \
  "$work/io/mcp-compact.body" >/dev/null || fail "MCP compact: $(cat "$work/io/mcp-compact.body")"
compacted() { grep -q '^event: session.compacted' "$work/io/full.sse"; }
poll 30 "the stream did not report compaction" compacted
expect_mcp 200 mcp-call "$remote" \
  "{\"jsonrpc\":\"2.0\",\"id\":3,\"method\":\"tools/call\",\"params\":{\"name\":\"session_read\",\"arguments\":{\"session\":\"$session\"}}}" \
  -H 'MCP-Protocol-Version: 2025-11-25'
jq -e '(.result.isError | not) and (.result.content[0].text | contains("You said: hello from outside"))' "$work/io/mcp-call.body" >/dev/null ||
  fail "/mcp tools/call: $(head -c 1000 "$work/io/mcp-call.body")"
meta='"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}'
expect_mcp 200 mcp-modern "$remote" \
  "{\"jsonrpc\":\"2.0\",\"id\":4,\"method\":\"tools/call\",\"params\":{\"name\":\"session_read\",\"arguments\":{\"session\":\"$beta\"},$meta}}" \
  -H 'MCP-Protocol-Version: 2026-07-28' -H 'Mcp-Method: tools/call' -H 'Mcp-Name: session_read'
jq -e '.result.resultType == "complete" and .result.isError == true and (.result.content[0].text | contains("forbidden"))' \
  "$work/io/mcp-modern.body" >/dev/null || fail "/mcp tools/call outside the token's scope: $(cat "$work/io/mcp-modern.body")"
expect_mcp 401 mcp-no-token "" '{"jsonrpc":"2.0","id":5,"method":"tools/list"}'
plain=$(docker exec "$client" curl -sS -o /io/mcp-plain.body -w '%{http_code}' -X POST -H "Authorization: Bearer $remote" \
  --data '{"jsonrpc":"2.0","id":6,"method":"tools/list"}' "http://$lan_ip:7985/mcp") || fail "/mcp over plain HTTP: curl failed"
[ "$plain" = 403 ] && [ "$(code_of mcp-plain)" = insecure ] || fail "/mcp over plain HTTP answered $plain: $(cat "$work/io/mcp-plain.body")"

echo "10. with the owner's leave, the API answers plain HTTP from the local network, and refuses it again at once"
lan_api() { docker exec "$device" pair-dial -state /io/device.json lanapi studio "$1" >/dev/null || fail "lanapi $1 failed"; }
# plain_mcp posts an MCP message over the local network's plain HTTP.
plain_mcp() {
  docker exec "$client" curl -sS -o "/io/$1.body" -w '%{http_code}' -X POST -H 'Content-Type: application/json' \
    -H "Authorization: Bearer $remote" --data "$2" "http://$lan_ip:7985/mcp"
}
lan_api on
got=$(plain_mcp plain-on '{"jsonrpc":"2.0","id":7,"method":"tools/list"}') || fail "plain /mcp: curl failed"
[ "$got" = 200 ] || fail "plain /mcp, allowed, answered $got: $(cat "$work/io/plain-on.body")"
jq -e '[.result.tools[].name] | index("session_read") != null' "$work/io/plain-on.body" >/dev/null ||
  fail "plain /mcp tools/list: $(head -c 1000 "$work/io/plain-on.body")"
got=$(plain_mcp plain-call "{\"jsonrpc\":\"2.0\",\"id\":8,\"method\":\"tools/call\",\"params\":{\"name\":\"session_read\",\"arguments\":{\"session\":\"$session\"}}}") ||
  fail "plain /mcp call: curl failed"
[ "$got" = 200 ] && jq -e '.result.isError | not' "$work/io/plain-call.body" >/dev/null ||
  fail "plain /mcp tools/call answered $got: $(head -c 1000 "$work/io/plain-call.body")"
# A page of a site whose name is rebound to the Node sends an Origin equal
# to its Host: refused, at /mcp and /api; the Node's own page passes.
for path in mcp api/session.list; do
  got=$(docker exec "$client" curl -sS -o /dev/null -w '%{http_code}' -X POST -H "Authorization: Bearer $remote" \
    -H 'Host: rebound.test:7985' -H 'Origin: http://rebound.test:7985' --data '{}' "http://$lan_ip:7985/$path") ||
    fail "rebinding /$path: curl failed"
  [ "$got" = 403 ] || fail "a page rebinding its name to the Node reached /$path: $got"
done
got=$(docker exec "$client" curl -sS -o /dev/null -w '%{http_code}' -X POST -H "Authorization: Bearer $remote" \
  -H "Origin: http://$lan_ip:7985" --data '{"jsonrpc":"2.0","id":10,"method":"ping"}' "http://$lan_ip:7985/mcp") ||
  fail "own page /mcp: curl failed"
[ "$got" = 200 ] || fail "the Node's own page could not reach /mcp: $got"
lan_api off
got=$(plain_mcp plain-off '{"jsonrpc":"2.0","id":9,"method":"tools/list"}') || fail "plain /mcp: curl failed"
[ "$got" = 403 ] && [ "$(code_of plain-off)" = insecure ] || fail "plain /mcp, turned off, answered $got: $(cat "$work/io/plain-off.body")"

echo "11. a token finds what a session waits for it to answer, reads it whole and answers it"
call ask "$full" session.send "{\"session\":\"$session\",\"text\":\"questions\"}"
waiting() {
  on "$reader" vandra api request.list '{}' >"$work/requests.json" 2>"$work/requests.log" &&
    jq -e '.requests | length > 0' "$work/requests.json" >/dev/null
}
poll 30 "the agent's questions were not listed" waiting
jq -e --arg s "$session" '.requests[0] as $r | ($r.session | endswith("/sessions/" + $s)) and ($r.node | startswith("vandra://")) and
  ($r.questions.questions | map(.id) == ["db","extras"]) and
  ($r.questions.questions[0].choices | map(.label) == ["SQLite","Postgres"]) and
  $r.questions.questions[0].other and $r.questions.questions[1].multiple' "$work/requests.json" >/dev/null ||
  fail "request.list: $(cat "$work/requests.json")"
on "$alpha" vandra api request.list '{}' | jq -e '.requests | length == 1' >/dev/null || fail "a project's token did not list its project's request"
on "$one" vandra api request.list '{}' | jq -e '(.requests // []) | length == 0' >/dev/null || fail "another session's token listed the request"
request=$(jq -r '.requests[0].id' "$work/requests.json")
call answer "$full" request.answer "{\"requestId\":\"$request\",\"answers\":[{\"questionId\":\"db\",\"text\":\"whatever is lighter\"},{\"questionId\":\"extras\",\"choices\":[\"Docs\",\"Tests\"]}]}"
answered() {
  on "$full" vandra api session.read "{\"session\":\"$session\"}" >"$work/answered.json" 2>/dev/null &&
    grep -q 'Answered db=whatever is lighter, extras=Docs Tests' "$work/answered.json"
}
poll 30 "the agent was not given the answers" answered
on "$reader" vandra api request.list '{}' | jq -e '(.requests // []) | length == 0' >/dev/null || fail "an answered request is still listed"

echo "12. a message sent with a token reaches the agent as any of its user's, marked for people alone"
marker=$(make_token marker-zqx message node 3600)
call marker-send "$marker" session.send "{\"session\":\"$session\",\"text\":\"marked words\"}"
call marker-follow "$marker" session.follow "{\"session\":\"$session\",\"until\":\"idle\",\"wait\":30}"
said() {
  on "$full" vandra api session.read "{\"session\":\"$session\"}" >"$work/marker-read.json" 2>"$work/marker-read.log" &&
    grep -q 'You said: marked words' "$work/marker-read.json"
}
poll 30 "the agent did not answer the token's message" said
# The agent was given the words alone: its echo is them, and nothing an
# agent reads of the session names the token.
grep -q 'You said: marked words"' "$work/marker-read.json" || fail "the agent was given more than the words: $(grep -o 'You said: marked words[^"]*' "$work/marker-read.json")"
marker_id=$(token_id marker-zqx)
[ -n "$marker_id" ] || fail "no id for the marker token"
for f in marker-read.json marker-follow.json; do
  if grep -qE "marker-zqx|$marker_id" "$work/$f"; then
    fail "$f names the token a message was sent with"
  fi
done

echo "13. the tokens' call log records each call with what came of it"
docker exec "$device" pair-dial -state /io/device.json calls studio >"$work/calls.json" 2>"$work/calls.log" ||
  fail "could not read the call log: $(cat "$work/calls.log")"
logged() {
  jq -e --arg t "$(token_id "$1")" --arg m "$2" --arg o "$3" -s \
    'map(select(.token == $t and .method == $m and .outcome == $o)) | length > 0' "$work/calls.json" >/dev/null ||
    fail "the call log has no $2 by $1 with outcome $3"
}
logged full session.list ok
logged full session.create ok
logged full session.send ok
logged full session.compact ok
logged reader session.compact forbidden
logged full events ok
logged alpha session.read forbidden
logged alpha session.create forbidden
logged reader session.send forbidden
logged reader token.revoke not_found
logged messenger session.send ok
logged messenger session.create forbidden
logged one session.read forbidden
logged doomed events unauthenticated
logged brief session.list ok
logged brief events expired
logged remote session.read ok
logged remote session.read forbidden
jq -e -s --arg b "$beta" --arg t "$(token_id alpha)" 'map(select(.token == $t and .method == "session.read" and .session == $b)) | length > 0' \
  "$work/calls.json" >/dev/null || fail "the call log does not name the session a refused call named"

# The image has no zone database, as a minimal Linux has none.
if docker exec "$node" grep -q 'does not load' /tmp/vandra.log; then
  fail "the Node could not load its price catalog: $(docker exec "$node" grep 'does not load' /tmp/vandra.log)"
fi

echo "API tests passed in $(( $(date +%s) - started )) seconds"
