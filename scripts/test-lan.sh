#!/bin/sh
# Pairs mobile browser engines over LAN HTTP, including stored keys and
# interface changes. Requires pnpm, Go and Docker; no agent account is used.
set -eu
cd "$(dirname "$0")/.."

image=vandra-lan-test
work=$(mktemp -d /tmp/vandra-lan.XXXXXX)
node=vandra-lan-node-$$
browser=vandra-lan-browser-$$
probe=vandra-lan-probe-$$
net=vandra-lan-$$
net2=vandra-lan-change-$$
subnet=$(( $$ % 254 + 1 ))
subnet2=$(( subnet % 254 + 1 ))
runner=""
case_name=""

fail() { echo "LAN test: $*" >&2; exit 1; }
cleanup() {
  status=$?
  trap - EXIT
  if [ "$status" -ne 0 ]; then
    echo "LAN test failed; Node log follows" >&2
    docker exec "$node" tail -50 /tmp/vandra.log >&2 2>/dev/null || docker logs "$node" >&2 2>/dev/null || true
    if [ -n "$case_name" ] && [ -f "$work/$case_name.log" ]; then
      cat "$work/$case_name.log" >&2
    fi
  fi
  docker rm -f "$browser" "$probe" "$node" >/dev/null 2>&1 || true
  if [ -n "$runner" ]; then wait "$runner" 2>/dev/null || true; fi
  docker network rm "$net2" "$net" >/dev/null 2>&1 || true
  rm -rf "$work"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

# A pair request renews the invite, so only ask again after its case ends.
invite() {
  docker exec "$node" vandra pair --dir /tmp/vandra
}
lan_link() {
  awk -v subnet="$1" '
    $1 ~ ("^http://172[.]28[.]" subnet "[.][0-9]+:7985/#/networks/") {print $1; exit}
  '
}
fetch_page() {
  docker run --rm --name "$probe" --network "$1" "$image" \
    node --input-type=module -e '
      const url = process.argv[1];
      const response = await fetch(url, { signal: AbortSignal.timeout(5000) });
      if (!response.ok || !(await response.text()).includes("<div id=\"root\">")) {
        throw new Error(`web client not served at ${url}: HTTP ${response.status}`);
      }
    ' "$2" || fail "web client not served at $2"
}

run_case() {
  case_name=$1
  action=allow
  if [ "$case_name" = deny ]; then action=deny; fi
  link=$(invite | lan_link "$subnet")
  [ -n "$link" ] || fail "no LAN invite for $case_name"
  set -- pair.mjs "$case_name" "$link"
  if [ "$case_name" = handoff ]; then set -- handoff.mjs "$link"; fi
  (
    if docker run --rm --name "$browser" --network "$net" \
      -v "$work/io:/io" --ipc=host "$image" node "$@" \
      >"$work/$case_name.log" 2>&1; then
      echo 0 >"$work/$case_name.status.tmp"
    else
      echo "$?" >"$work/$case_name.status.tmp"
    fi
    mv "$work/$case_name.status.tmp" "$work/$case_name.status"
  ) &
  runner=$!
  i=0
  while [ ! -s "$work/io/$case_name.code" ]; do
    [ ! -f "$work/$case_name.status" ] || fail "$case_name stopped before showing a pairing code"
    i=$((i + 1))
    [ "$i" -le 150 ] || fail "$case_name did not show a pairing code within 30 seconds"
    sleep 0.2
  done
  code=$(cat "$work/io/$case_name.code")
  docker exec "$node" vandra pair "$action" --dir /tmp/vandra "$code" >/dev/null ||
    fail "$case_name: could not $action pairing code"
  echo "$action" >"$work/io/$case_name.answer.tmp"
  mv "$work/io/$case_name.answer.tmp" "$work/io/$case_name.answer"
  # Compare against the full Node roster, including its node announcement,
  # once it has settled: the approval and an earlier case's revocation reach
  # roster.json a moment after the commands that made them return.
  docker exec "$node" cat /tmp/vandra/roster.json >"$work/io/$case_name.roster.tmp"
  i=0
  while :; do
    sleep 0.5
    docker exec "$node" cat /tmp/vandra/roster.json >"$work/io/$case_name.roster.next"
    if cmp -s "$work/io/$case_name.roster.tmp" "$work/io/$case_name.roster.next"; then break; fi
    mv "$work/io/$case_name.roster.next" "$work/io/$case_name.roster.tmp"
    i=$((i + 1))
    [ "$i" -le 20 ] || fail "$case_name: the Node roster did not settle within 10 seconds"
  done
  rm -f "$work/io/$case_name.roster.next"
  mv "$work/io/$case_name.roster.tmp" "$work/io/$case_name.roster"
  case "$case_name" in
    revoke-*)
      i=0
      while [ ! -s "$work/io/$case_name.key" ]; do
        [ ! -f "$work/$case_name.status" ] || fail "$case_name stopped before reporting its key"
        i=$((i + 1))
        [ "$i" -le 150 ] || fail "$case_name did not report its key within 30 seconds"
        sleep 0.2
      done
      key=$(cat "$work/io/$case_name.key")
      docker exec "$node" vandra devices revoke --dir /tmp/vandra "$key" >/dev/null ||
        fail "$case_name: could not revoke device"
      ;;
  esac
  i=0
  while [ ! -f "$work/$case_name.status" ]; do
    i=$((i + 1))
    [ "$i" -le 300 ] || fail "$case_name did not finish within 60 seconds of approval"
    sleep 0.2
  done
  wait "$runner"
  runner=""
  [ "$(cat "$work/$case_name.status")" -eq 0 ] || fail "$case_name browser assertions failed"
  cat "$work/$case_name.log"
  case_name=""
}

wait_network() {
  i=0
  while :; do
    links=$(invite) || fail "could not request invite after network change"
    changed_link=$(printf '%s\n' "$links" | lan_link "$subnet2")
    if [ "$1" = connected ] && [ -n "$changed_link" ]; then return; fi
    if [ "$1" = disconnected ] && [ -z "$changed_link" ]; then return; fi
    i=$((i + 1))
    [ "$i" -lt 20 ] || fail "LAN invites did not reflect network $1 within 10 seconds"
    sleep 0.5
  done
}

echo "builds the embedded web client and static Linux Node"
make web >/dev/null 2>&1 || fail "web build failed"
arch=$(docker version --format '{{.Server.Arch}}')
case "$arch" in amd64|arm64) ;; *) fail "unsupported Docker server architecture: $arch" ;; esac
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -tags webui -o "$work/vandra" ./cmd/vandra

echo "builds the cached Playwright image"
docker build -q -t "$image" test/lan >/dev/null

echo "starts a Node on a private LAN bridge"
docker network create --subnet "172.28.$subnet.0/24" "$net" >/dev/null
mkdir "$work/io" "$work/history"
printf '%s\n' '{"id":"past-user","role":"user","text":"Plan the garden","cwd":"/srv/work/beta"}' >"$work/history/prior.jsonl"
docker run -d --rm --name "$node" --network "$net" \
  -v "$work/vandra:/usr/local/bin/vandra:ro" -v "$work/history:/tmp/vandra/agents/fake/transcripts" "$image" \
  sh -c 'mkdir -p /srv/work/alpha/.git /srv/work/beta /srv/work/.cache &&
    exec vandra node --dir /tmp/vandra --listen 127.0.0.1:7985 --lan --agents fake --log /tmp/vandra.log' >/dev/null
i=0
until links=$(invite 2>/dev/null); do
  i=$((i + 1))
  [ "$i" -le 60 ] || fail "Node did not start within 12 seconds"
  sleep 0.2
done
link=$(printf '%s\n' "$links" | lan_link "$subnet")
[ -n "$link" ] || fail "Node did not print an invite on 172.28.$subnet.0/24"

echo "serves the embedded web client to another LAN container"
fetch_page "$net" "${link%%#*}"

echo "pairs Chromium Pixel 7 and WebKit iPhone 15, reloads, adds a project, lists a history folder, and denies a third device"
run_case chromium
[ -s "$work/io/chromium.project" ] || fail "chromium did not add a project"
docker exec "$node" grep -rqF /srv/work/alpha /tmp/vandra ||
  fail "the Node did not keep the added project"
run_case webkit
run_case deny
run_case revoke-chromium
run_case revoke-webkit
devices=$(docker exec "$node" vandra devices --dir /tmp/vandra)
[ "$(printf '%s\n' "$devices" | awk 'NR > 1 && $2 == "device"' | wc -l)" -eq 2 ] &&
  [ "$(printf '%s\n' "$devices" | wc -l)" -eq 3 ] ||
  fail "expected exactly two paired devices after denial: $devices"

for name in "Android · Chrome" "iPhone · Safari"; do
  printf '%s\n' "$devices" | awk -v name="$name" '$2 == "device" && ($3 " " $4 " " $5) == name && $6 ~ /^[0-9]{4}-/ {found++} END {exit found != 1}' ||
    fail "expected device name $name: $devices"
done

echo "hands a conversation to a phone, which lands in it as a temporary device"
run_case handoff
devices=$(docker exec "$node" vandra devices --dir /tmp/vandra)
[ "$(printf '%s\n' "$devices" | awk '$2 == "temporary"' | wc -l)" -eq 1 ] ||
  fail "expected exactly one temporary device after the handoff: $devices"

echo "publishes and serves a newly connected LAN interface"
docker network create --subnet "172.28.$subnet2.0/24" "$net2" >/dev/null
docker network connect "$net2" "$node"
wait_network connected
fetch_page "$net2" "${changed_link%%#*}"

echo "removes the disconnected LAN interface from invites"
docker network disconnect "$net2" "$node"
wait_network disconnected

echo "LAN tests passed"
