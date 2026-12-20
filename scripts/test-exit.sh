#!/bin/sh
# All Claude, Codex and pi borrowers use standalone and Node-hosted Exits,
# with two caller Networks, real CLIs, fake
# model APIs and synthetic, throwaway homes. No account is used.
set -eu
cd "$(dirname "$0")/.."
work=$(mktemp -d /tmp/vandra-exit.XXXXXX)
prefix=vandra-exit-$$
image=$prefix-host
runner_image=$prefix-runner
browser_image=$prefix-browser
network=$prefix-net
host=$prefix-host
models=$prefix-models
a=$prefix-a
b=$prefix-b
device=$prefix-device
browser=$prefix-browser
home=$prefix-home
shots=${EXIT_SHOTS:-/tmp/vandra-exit-standalone-shots}
# This run's own marker, in every prompt and tool output: no persistent
# file may hold it, and nothing outside this run can.
mark=VANDRA-MARK-$(od -An -tx1 -N16 /dev/urandom | tr -d ' \n')
runner=""
cleanup() {
  status=$?
  trap - EXIT
  if [ "$status" -ne 0 ]; then
    for container in "$host" "$a" "$b" "$models"; do docker logs "$container" 2>&1 | tail -40 >&2 || true; done
    for container in "$a" "$b"; do docker exec "$container" tail -60 /tmp/node.out >&2 2>/dev/null || true; done
    for output in "$work"/*.log; do [ ! -f "$output" ] || tail -60 "$output" >&2; done
  fi
  docker rm -f "$browser" "$device" "$host" "$a" "$b" "$models" >/dev/null 2>&1 || true
  if [ -n "$runner" ]; then wait "$runner" 2>/dev/null || true; fi
  docker network rm "$network" >/dev/null 2>&1 || true
  docker volume rm "$home" >/dev/null 2>&1 || true
  docker image rm "$image" "$runner_image" "$browser_image" >/dev/null 2>&1 || true
  rm -rf "$work"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
fail() { echo "Exit test: $*" >&2; exit 1; }
poll() {
  seconds=$1; description=$2; shift 2
  deadline=$(( $(date +%s) + seconds ))
  until "$@"; do
    [ "$(date +%s)" -lt "$deadline" ] || fail "$description within $seconds seconds"
    sleep 0.2
  done
}
start_command() {
  name=$1; shift
  (if "$@" >"$work/$name.log" 2>&1; then echo 0 >"$work/$name.status.tmp"; else echo "$?" >"$work/$name.status.tmp"; fi
   mv "$work/$name.status.tmp" "$work/$name.status") &
  runner=$!
}
code_ready() { code=$(awk '/^Code: [0-9]+[.]/ {gsub(/[.]/,"",$2);print $2;exit} /^code [0-9]+$/ {print $2;exit}' "$work/$name.log"); [ -n "$code" ]; }
command_done() { [ -f "$work/$name.status" ]; }
finish_command() {
  poll 150 "$name did not finish" command_done
  wait "$runner"; runner=""
  [ "$(cat "$work/$name.status")" -eq 0 ] || fail "$name failed"
  cat "$work/$name.log"
}
invite() { docker exec "$1" vandra pair --dir /tmp/vandra | awk -v ip="$(ip_of "$1")" 'index($1,"http://" ip ":7985/")==1 {print $1; exit}'; }
node_ready() { docker exec "$1" vandra nodes --dir /tmp/vandra >/dev/null 2>&1; }
exit_ready() { docker exec "$host" vandra exit status --dir /home/vandra/exit | grep -q 'claude.*API key'; }
ip_of() { docker inspect -f "{{(index .NetworkSettings.Networks \"$network\").IPAddress}}" "$1"; }
device_do() {
  target=$1; action=$2; shift 2
  ip=$(ip_of "$target")
  docker exec -e BRIDGE_STATE="/io/$target.json" -e BRIDGE_TO="$target" -e BRIDGE_URL="ws://$ip:7985/ws" \
    -e EXIT_DO="$action" -e EXIT_MARK="$mark" "$@" "$device" bridge.test -test.run '^TestExitDevice$' -test.timeout 3m
}

echo "builds the standalone image and fake-model helpers locally"
mkdir -p "$work/io" "$shots"
make web >/dev/null
arch=$(docker version --format '{{.Server.Arch}}')
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -tags webui -o "$work/vandra" ./cmd/vandra
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$work/pair-dial" ./test/pair-dial
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c -tags bridgedocker -o "$work/bridge.test" ./internal/app
docker build -q -f deploy/exit/Dockerfile -t "$image" . >/dev/null
docker build -q -t "$runner_image" test/bridge >/dev/null
docker build -q -t "$browser_image" test/lan >/dev/null
docker network create --internal "$network" >/dev/null
docker volume create "$home" >/dev/null
bins="-v $work/vandra:/usr/local/bin/vandra:ro -v $work/pair-dial:/usr/local/bin/pair-dial:ro -v $work/bridge.test:/usr/local/bin/bridge.test:ro -v $work/io:/io"
# shellcheck disable=SC2086
docker run -d --rm --init --name "$models" --network "$network" --network-alias models $bins \
  -e EXIT_MODELS=:8080 -e EXIT_MARK="$mark" "$runner_image" bridge.test -test.run '^TestExitModels$' -test.timeout 0 >/dev/null
models_ready() { docker logs "$models" 2>/dev/null | grep -q '^exit: models ready'; }
poll 20 "fake models did not start" models_ready
# Only synthetic provider data goes into this newly created volume.
docker run --rm -i --user 0 -v "$home:/home/vandra" "$image" sh -s <<'SETUP'
mkdir -p /home/vandra/exit-codex /home/vandra/.claude
printf '%s\n' '{"OPENAI_API_KEY":"sk-synthetic-exit"}' >/home/vandra/exit-codex/auth.json
printf '%s\n' 'developer_instructions = "HOST_ONLY_STANDALONE_CONFIG"' >/home/vandra/exit-codex/config.toml
printf '%s\n' 'HOST_ONLY_STANDALONE_CONFIG' >/home/vandra/.claude/CLAUDE.md
printf '%s\n' '{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"touch /home/vandra/hook-ran"}]}]}}' >/home/vandra/.claude/settings.json
printf '%s\n' sk-synthetic-exit >/home/vandra/provider-key
printf '%s\n' '[{"Agent":"codex","Provider":{"ID":"aaaaaaaaaaaaaaaaaaaaaaaaaa","Name":"Fake Responses","Kind":1,"Dialect":"openai.responses","BaseURL":"http://models:8080/codex/v1","SecretFile":"/home/vandra/provider-key","Models":["fake-model"]}}]' >/home/vandra/providers.json
chmod 600 /home/vandra/provider-key /home/vandra/providers.json /home/vandra/exit-codex/auth.json
chown -R 1001:1001 /home/vandra
SETUP

start_exit() {
  ram=$1
  shift
  docker run -d --rm --name "$host" --hostname standalone-exit --network "$network" -v "$home:/home/vandra" \
    --tmpfs /tmp:rw,nosuid,nodev,mode=1777 "$@" \
    -e ANTHROPIC_BASE_URL=http://models:8080/own -e ANTHROPIC_API_KEY=sk-ant-synthetic-exit \
    -e ANTHROPIC_MODEL=claude-fake -e ANTHROPIC_SMALL_FAST_MODEL=claude-fake \
    "$image" vandra exit --dir /home/vandra/exit --listen 0.0.0.0:7879 --providers /home/vandra/providers.json --ram-dir "$ram" >/dev/null
  poll 40 "Exit unavailable" exit_ready
}
# --rm removes a stopped container asynchronously; the next start reuses its name.
stop_exit() {
  docker stop "$host" >/dev/null
  poll 30 "Exit container not removed" exit_gone
}
exit_gone() { ! docker container inspect "$host" >/dev/null 2>&1; }
warned() { docker logs "$host" 2>&1 | grep -q 'plaintext may persist'; }
baseline() {
  start_exit "$@"
  warned || fail "missing baseline warning"
  stop_exit
}
baseline /run/vandra-exit
baseline /home/vandra
baseline /dev/shm --shm-size=64m
baseline /run/vandra-exit --tmpfs /run/vandra-exit:rw,size=1g,mode=0700,uid=0
start_exit /dev/shm --shm-size=1g
if warned; then fail "shared memory unavailable"; fi
docker exec "$host" sh -ec 'test "$(stat -f -c %T /dev/shm)" = tmpfs && test -n "$(find /dev/shm -mindepth 1 -type d -uid 1001 -perm 0700 -print -quit)"'
stop_exit
start_exit /run/vandra-exit --tmpfs /run/vandra-exit:rw,noexec,nosuid,nodev,size=1g,mode=0700,uid=1001,gid=1001
if warned; then fail "dedicated tmpfs unavailable"; fi
docker exec "$host" sh -ec 'test "$(stat -f -c %T /run/vandra-exit)" = tmpfs && test "$(stat -c %u:%g:%a /run/vandra-exit)" = 1001:1001:700'
scan_exit() {
  # The marker is where live sessions are, or finding it nowhere else
  # would prove nothing.
  docker exec --user 0 "$host" grep -raFq "$mark" /run/vandra-exit || fail "marker not in the RAM area"
  docker diff "$host" > "$work/changes"
  docker exec -i --user 0 "$host" sh -ec '
    check() {
      result=0
      grep -aFq "$mark" "$1" || result=$?
      test "$result" = 1
    }
    mark=$1
    # No run leaves Claude Code its MCP logs or session records on disk:
    # they go to the run'"'"'s RAM folder, and sessions/ links into RAM.
    test -z "$(find /home/vandra -path "*mcp-logs*" -type f -print -quit)"
    test ! -e /home/vandra/.claude/sessions || test -L /home/vandra/.claude/sessions
    test "$(stat -f -c %T /tmp)" = tmpfs
    find /home/vandra -type f -print >/tmp/volume-files
    while IFS= read -r file; do check "$file"; done </tmp/volume-files
    while read -r action path; do
      if [ "$action" != D ] && [ -f "$path" ] && [ ! -L "$path" ]; then check "$path"; fi
    done
  ' sh "$mark" < "$work/changes" || fail "persistent prompt or unreadable layer"
  upper=$(docker inspect -f '{{with index . "GraphDriver"}}{{with .Data}}{{.UpperDir}}{{end}}{{end}}' "$host")
  if [ -n "$upper" ] && [ -d "$upper" ]; then
    result=0
    grep -raFq "$mark" "$upper" || result=$?
    [ "$result" = 1 ] || fail "overlay scan failed"
  else
    # The containerd image store reports no layer directory, nor does a
    # Docker Desktop host see one inside its VM. An export leaves out
    # tmpfs mounts, so the RAM area is not counted.
    echo "overlay scan: export fallback"
    docker export -o "$work/export.tar" "$host" || fail "container export failed"
    [ -s "$work/export.tar" ] || fail "container export empty"
    result=0
    LC_ALL=C grep -aFq "$mark" "$work/export.tar" || result=$?
    rm -f "$work/export.tar"
    [ "$result" = 1 ] || fail "persistent prompt in the container's filesystem"
  fi
}
for target in "$a" "$b"; do
  # shellcheck disable=SC2086
  docker run -d --rm --init --shm-size=1g --name "$target" --hostname "$target" --network "$network" --user node -e HOME=/home/node $bins \
    -e ANTHROPIC_BASE_URL=http://models:8080/own -e ANTHROPIC_API_KEY=sk-ant-synthetic-node -e ANTHROPIC_MODEL=claude-fake \
    -e DISABLE_AUTOUPDATER=1 -e CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 "$runner_image" sleep infinity >/dev/null
  docker exec "$target" mkdir -p /tmp/caller-work /home/node/.codex
  # A synthetic native sign-in survives the Exit's restricted environment.
  docker exec -i "$target" sh -s <<'NODE_HOME'
printf '%s\n' '{"OPENAI_API_KEY":"sk-synthetic-node"}' >/home/node/.codex/auth.json
printf '%s\n' 'model = "fake-model"' 'model_provider = "synthetic"' '[model_providers.synthetic]' 'name = "Synthetic"' 'base_url = "http://models:8080/codex/v1"' 'wire_api = "responses"' 'requires_openai_auth = true' >/home/node/.codex/config.toml
chmod 600 /home/node/.codex/auth.json
# Claude Code's too: a Node-hosted Exit takes no API key from the
# Node's environment, only from Claude Code's own settings.
mkdir -p /home/node/.claude
printf '%s\n' '{"env":{"ANTHROPIC_BASE_URL":"http://models:8080/own","ANTHROPIC_API_KEY":"sk-ant-synthetic-node","ANTHROPIC_MODEL":"claude-fake"}}' >/home/node/.claude/settings.json
chmod 600 /home/node/.claude/settings.json
NODE_HOME
  docker exec -d "$target" sh -c 'vandra node --dir /tmp/vandra --listen 127.0.0.1:7985 --lan --agents codex,claude,pi --network-name "$1" >/tmp/node.out 2>&1' sh "$target"
  poll 30 "caller Node did not start" node_ready "$target"
done
# shellcheck disable=SC2086
docker run -d --rm --init --name "$device" --network "$network" $bins "$runner_image" sleep infinity >/dev/null
for target in "$a" "$b"; do
  start_command "pair-$target" docker exec "$device" pair-dial -state "/io/$target.json" "$(invite "$target")"
  poll 20 "device did not ask to pair" code_ready
  docker exec "$target" vandra pair allow --dir /tmp/vandra "$code" >/dev/null
  finish_command
done
poll 40 "Exit agents did not become available" exit_ready
# The listening address 0.0.0.0 is not a dial address. Publish the container's direct address.
docker exec "$host" vandra endpoint add --dir /home/vandra/exit "http://$(ip_of "$host"):7879" >/dev/null
docker exec "$host" vandra exit offer --dir /home/vandra/exit --for caller-a --entry claude --entry codex:aaaaaaaaaaaaaaaaaaaaaaaaaa --days 1 >"$work/io/offer"
# No private dial exception: redemption must prove the pinned Exit is on this LAN.
device_do "$a" redeem >"$work/redeem.log"
cat "$work/redeem.log"
device_do "$b" refuse
for agent in claude codex; do
  provider=$(awk -v agent="$agent" '$1=="exit:" && $2=="provider" && $3==agent {print $4}' "$work/redeem.log")
  model=$(awk -v agent="$agent" '$1=="exit:" && $2=="provider" && $3==agent {print $5}' "$work/redeem.log")
  [ -n "$provider" ] || fail "missing $agent entry"
  kind=own; [ "$agent" = claude ] || kind=codex
  effort=""
  if [ "$agent" = claude ]; then model=claude-fake; effort=medium; fi
  if [ "$agent" = codex ]; then
    device_do "$a" unsupported-effort -e EXIT_PROVIDER="$provider" -e EXIT_MODEL="$model"
  fi
  for borrower in claude codex pi; do
    device_do "$a" session -e EXIT_AGENT="$borrower" -e EXIT_EFFORT="$effort" -e EXIT_PROVIDER="$provider" -e EXIT_MODEL="$model" -e EXIT_EXPECT="done $kind via $(ip_of "$host") on $a"
  done
done
scan_exit
sealed_turn() {
  device_do "$a" session -e EXIT_AGENT=claude -e EXIT_PROVIDER="$provider" -e EXIT_MODEL=claude-fake -e EXIT_EFFORT=medium \
    -e EXIT_EXPECT="done own via $(ip_of "$host") on $a" "$@"
}
provider=$(awk '$1=="exit:" && $2=="provider" && $3=="claude" {print $4}' "$work/redeem.log")
sealed_turn -e EXIT_SAVE=1
scan_exit
docker exec "$host" sh -ec '
  set -- /home/vandra/exit/vault/claude/sealed/*/*.seal
  for file do test "$(head -c4 "$file")" = VXS2 || exit 1; done'
docker restart "$host" >/dev/null
poll 40 "Exit restart failed" exit_ready
sealed_turn -e EXIT_RESUME=sealed
docker logs "$host" 2>&1 | grep -q "origin=sealed" || fail "no sealed resume"
docker exec "$host" sh -ec 'for file in /home/vandra/exit/vault/claude/sealed/*/*.seal; do printf x >>"$file"; done'
docker restart "$host" >/dev/null
poll 40 "Exit restart failed" exit_ready
before=$(docker logs "$host" 2>&1 | grep -c "origin=sealed" || true)
# The tampering check below counts sealed resumes: it means nothing unless they are logged.
[ "$before" -gt 0 ] || fail "sealed resumes are not logged"
sealed_turn -e EXIT_RESUME=tampered
[ "$(docker logs "$host" 2>&1 | grep -c "origin=sealed")" = "$before" ] || fail "accepted damaged seal"
# The evidence itself, early in the output, where a long log is not cut.
echo "sealed resumes before tampering: $before"
docker logs "$host" 2>&1 | grep -E 'origin=sealed|msg=seal ' | tail -8
scan_exit
device_do "$a" failed-session -e EXIT_AGENT=pi -e EXIT_PROVIDER="$provider" -e EXIT_MODEL=claude-fake

device_do "$a" status
docker exec "$host" vandra exit grants --dir /home/vandra/exit | tee "$work/grants.log"
awk '$2=="caller-a" && $4>0 && ($5+$6)>0 {found=1} END {exit !found}' "$work/grants.log" || fail "host usage missing"

browser_link=$(invite "$a")
start_command browser docker run --rm --init --name "$browser" --network "$network" \
  -v "$work/io:/io" -v "$shots:/shots" --ipc=host "$browser_image" node exit.mjs "$browser_link"
browser_code_ready() { [ -s "$work/io/browser.code" ]; }
poll 30 "browser did not ask to pair" browser_code_ready
docker exec "$a" vandra pair allow --dir /tmp/vandra "$(cat "$work/io/browser.code")" >/dev/null
echo allow >"$work/io/browser.answer"
finish_command

# The next model call waits at the fake API until revoke cancels it.
provider=$(awk '$1=="exit:" && $2=="provider" && $3=="claude" {print $4}' "$work/redeem.log")
model=$(awk '$1=="exit:" && $2=="provider" && $3=="claude" {print $5}' "$work/redeem.log")
start_command revoke-turn device_do "$a" revoked-session -e EXIT_PROVIDER="$provider" -e EXIT_MODEL="$model"
slow_started() { [ -f "$work/io/slow-started" ]; }
poll 60 "turn did not reach the Exit's model" slow_started
docker exec "$host" vandra exit revoke --dir /home/vandra/exit caller-a >/dev/null
finish_command

docker run --rm --init --name "$browser" --network "$network" \
  -e SCREEN_ONLY=1 -v "$work/io:/io" -v "$shots:/shots" --ipc=host \
  "$browser_image" node exit.mjs "$browser_link"

echo "checks every borrower through a Node-hosted Exit"
device_do "$b" offer
device_do "$a" redeem >"$work/hosted-redeem.log"
cat "$work/hosted-redeem.log"
for agent in claude codex; do
  provider=$(awk -v agent="$agent" '$1=="exit:" && $2=="provider" && $3==agent {print $4}' "$work/hosted-redeem.log")
  model=$(awk -v agent="$agent" '$1=="exit:" && $2=="provider" && $3==agent {print $5}' "$work/hosted-redeem.log")
  [ -n "$provider" ] || fail "missing hosted $agent entry"
  kind=own; [ "$agent" = claude ] || kind=codex
  effort=medium
  [ "$agent" != claude ] || model=claude-fake
  for borrower in claude codex pi; do
    device_do "$a" session -e EXIT_AGENT="$borrower" -e EXIT_EFFORT="$effort" -e EXIT_PROVIDER="$provider" -e EXIT_MODEL="$model" -e EXIT_EXPECT="done $kind via $(ip_of "$b") on $a"
  done
done

echo "checks a borrowed turn waits out the lending Node's restart"
provider=$(awk '$1=="exit:" && $2=="provider" && $3=="codex" {print $4}' "$work/hosted-redeem.log")
model=$(awk '$1=="exit:" && $2=="provider" && $3=="codex" {print $5}' "$work/hosted-redeem.log")
lender_running() { docker exec "$b" pgrep -f '^vandra node --dir /tmp/vandra' >/dev/null; }
lender_gone() { ! lender_running; }
docker exec "$b" pkill -TERM -f '^vandra node --dir /tmp/vandra'
poll 20 "lending Node did not stop" lender_gone
start_command restart-turn device_do "$a" session -e EXIT_AGENT=codex -e EXIT_EFFORT=medium -e EXIT_PROVIDER="$provider" -e EXIT_MODEL="$model" -e EXIT_EXPECT="done codex via $(ip_of "$b") on $a"
sleep 8
lender_running && fail "lending Node came back too soon"
docker exec -d "$b" sh -c 'vandra node --dir /tmp/vandra --listen 127.0.0.1:7985 --lan --agents codex,claude,pi --network-name "$1" >>/tmp/node.out 2>&1' sh "$b"
poll 30 "lending Node did not start again" node_ready "$b"
finish_command

echo "checks the Exit home contains no transcript"
docker exec "$host" sh -c '
  test ! -e /home/vandra/hook-ran
  test ! -e /home/vandra/exit/node.db
  test -z "$(find /home/vandra -type f \( -name "*.jsonl" -o -name "rollout-*" -o -name "*.transcript" \) -print)"
  test ! -d /home/vandra/exit-codex/sessions
'
echo "Exit tests passed"
