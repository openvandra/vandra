#!/bin/sh
# Exercises a Relay between private bridges: a Node registers at it; another
# Node and a browser reach it away through the Relay, then directly at home.
# The Go Relay uses deploy/relay/Dockerfile's runtime,
# or, given "worker", is apps/relay-worker in local workerd behind a proxy
# standing in for Cloudflare's edge.
# Requires pnpm, Go and Docker; no agent account is used.
set -eu
cd "$(dirname "$0")/.."

kind=${1:-go}
case "$kind" in go|worker) ;; *) echo "usage: $0 [go|worker]" >&2; exit 2 ;; esac

image=vandra-lan-test
relay_image=vandra-relay-test-$$
work=$(mktemp -d /tmp/vandra-relay.XXXXXX)
relay=vandra-relay-relay-$$
a=vandra-relay-a-$$
b=vandra-relay-b-$$
device=vandra-relay-device-$$
browser=vandra-relay-browser-$$
page=vandra-relay-page-$$
home=vandra-relay-home-$$
out=vandra-relay-out-$$
# Keep these /24s apart from the LAN (172.28) and Nodes (172.29) tests.
subnet=$(( $$ % 254 + 1 ))
subnet2=$(( subnet % 254 + 1 ))
runner=""

fail() { echo "Relay test: $*" >&2; exit 1; }
cleanup() {
  status=$?
  trap - EXIT
  if [ "$status" -ne 0 ]; then
    docker logs "$relay" >&2 2>/dev/null || true
    for container in "$a" "$b"; do
      echo "Relay test failed; $container log follows" >&2
      docker exec "$container" tail -60 /tmp/vandra.log >&2 2>/dev/null || true
      docker exec "$container" vandra nodes --dir /tmp/vandra >&2 2>/dev/null || true
    done
    for output in "$work"/*.log; do
      [ -f "$output" ] || continue
      echo "$output:" >&2
      cat "$output" >&2
    done
  fi
  docker rm -f "$page" "$browser" "$device" "$b" "$a" "$relay" >/dev/null 2>&1 || true
  if [ -n "$runner" ]; then wait "$runner" 2>/dev/null || true; fi
  docker network rm "$out" "$home" >/dev/null 2>&1 || true
  docker rmi "$relay_image" >/dev/null 2>&1 || true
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
  docker exec "$a" vandra pair --dir /tmp/vandra | awk -v subnet="$subnet" '
    $1 ~ ("^http://172[.]30[.]" subnet "[.][0-9]+:7985/#/networks/") {print $1; exit}
  '
}
relay_invite() {
  docker exec "$a" vandra pair --dir /tmp/vandra | awk '
    index($1, "http://page.test:8080/#/networks/") == 1 && $1 ~ /&relay=/ {print $1; exit}
  '
}

start_node() {
  docker exec -d "$1" sh -c "
    vandra node --dir /tmp/vandra --listen 127.0.0.1:7985 --lan --agents fake --log /tmp/vandra.log $2 >>/tmp/node.out 2>&1
  "
  poll 12 "Node $1 did not start" node_ready "$1"
}
node_ready() { docker exec "$1" vandra nodes --dir /tmp/vandra >/dev/null 2>&1; }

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
finish() {
  poll "$1" "$case_name did not finish" command_done
  wait "$runner"
  runner=""
  [ "$(cat "$work/$case_name.status")" -eq 0 ] || fail "$case_name failed"
}
approve() {
  poll 10 "$case_name did not report a pairing code" code_ready
  docker exec "$a" vandra pair allow --dir /tmp/vandra "$code" >/dev/null
  finish 15
}

# path_of prints how $1 reaches the Node named $2: online, relayed or forwarded.
path_of() {
  docker exec "$1" vandra nodes --dir /tmp/vandra | awk -v name="$2" '
    $2 == name {for (i = 3; i <= NF; i++) if ($i ~ /^(online|relayed|forwarded)$/) path = $i}
    END {print path}
  '
}
reaches() { [ "$(path_of "$1" "$2")" = "$3" ]; }
device_reaches() {
  docker exec "$device" pair-dial -state /io/device.json reach node-a >"$work/reach.log" 2>&1 &&
    grep -qx "welcome 1 $1" "$work/reach.log"
}
shell_says() {
  echo 1 >"$work/io/shell.$1.tmp"
  mv "$work/io/shell.$1.tmp" "$work/io/shell.$1"
}
browser_says() {
  # A report it made just before exiting still counts.
  [ -s "$work/io/browser.$1" ] && return 0
  [ ! -f "$work/$case_name.status" ] || fail "browser exited before reporting $1"
  return 1
}
page_says() {
  # A report it made just before exiting still counts.
  [ -s "$work/io/page.$1" ] && return 0
  [ ! -f "$work/$case_name.status" ] || fail "browser exited before reporting $1"
  return 1
}

echo "builds the embedded web client and static Linux test binaries"
make web >/dev/null 2>&1 || fail "web build failed"
arch=$(docker version --format '{{.Server.Arch}}')
case "$arch" in amd64|arm64) ;; *) fail "unsupported Docker server architecture: $arch" ;; esac
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -tags webui -o "$work/vandra" ./cmd/vandra
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -o "$work/pair-dial" ./test/pair-dial
docker build -q -t "$image" test/lan >/dev/null
if [ "$kind" = worker ]; then
  # Bundle on the host, where the linked keywire packages are available.
  # The container runs that bundle without workspace or absolute dependencies.
  context="$work/worker"
  mkdir -p "$context/apps/relay-worker/src"
  cp test/relay-worker/* "$context"
  cp apps/relay-worker/wrangler.jsonc "$context/apps/relay-worker/"
  pnpm --filter @vandra/relay-worker exec wrangler deploy --dry-run --outdir "$context/apps/relay-worker/src" >/dev/null
  node --input-type=module -e '
    import fs from "node:fs";
    const wrangler = JSON.parse(fs.readFileSync("apps/relay-worker/node_modules/wrangler/package.json", "utf8"));
    const root = JSON.parse(fs.readFileSync("package.json", "utf8"));
    fs.writeFileSync(process.argv[1], JSON.stringify({
      private: true, packageManager: root.packageManager,
      dependencies: { wrangler: wrangler.version }
    }));
  ' "$context/package.json"
  printf 'allowBuilds:\n  esbuild: true\n  workerd: true\n' >"$context/pnpm-workspace.yaml"
  # Wrangler must execute the bundled JavaScript, without bundling it again.
  sed -i.bak 's|"main": "src/index.ts"|"main": "src/index.js", "no_bundle": true|' "$context/apps/relay-worker/wrangler.jsonc"
  docker build -q -t "$relay_image" "$context" >/dev/null || fail "the Worker image did not build"
else
  # Build on the host, where local Go module replacements are available;
  # keep the deployment image's runtime and unprivileged entry point.
  context="$work/relay"
  mkdir -p "$context/data"
  cp "$work/vandra" "$context/vandra"
  sed -n '/^FROM gcr/,$p' deploy/relay/Dockerfile |
    sed 's/--from=build //g; s|COPY /vandra |COPY vandra |; s| /data /data| data /data|' >"$context/Dockerfile"
  docker build -q -t "$relay_image" "$context" >/dev/null
fi

echo "1. starts a Relay reachable from home and from outside, and A at home"
# Internal bridges do not route to each other: only the Relay spans both.
docker network create --internal --subnet "172.30.$subnet.0/24" "$home" >/dev/null
docker network create --internal --subnet "172.30.$subnet2.0/24" "$out" >/dev/null
if [ "$kind" = worker ]; then
  docker run -d --rm --init --name "$relay" --network "$home" --network-alias relay \
    "$relay_image" http://page.test:8080/ >/dev/null
else
  docker run -d --rm --init --name "$relay" --network "$home" --network-alias relay \
    "$relay_image" --listen :8443 --page http://page.test:8080/ >/dev/null
fi
docker network connect --alias relay "$out" "$relay"
for name in a b; do
  docker run -d --rm --init --name "vandra-relay-$name-$$" --hostname "node-$name" --network "$home" \
    -v "$work/vandra:/usr/local/bin/vandra:ro" "$image" sleep infinity >/dev/null
done
mkdir "$work/io"
docker run -d --rm --init --name "$device" --network "$home" \
  -v "$work/pair-dial:/usr/local/bin/pair-dial:ro" -v "$work/io:/io" "$image" sleep infinity >/dev/null
relay_up() { docker exec "$a" curl -fsS http://relay:8443/healthz | grep -q '^{"ok":true'; }
poll 60 "the Relay did not come up" relay_up
start_node "$a" "--relay ws://relay:8443/"
# The Worker's health spans no Network object, so it counts no sessions.
if [ "$kind" = go ]; then
  relay_counts_a() { docker exec "$a" curl -fsS http://relay:8443/healthz | grep -Eq '^\{"ok":true,"version":"[^"]+","sessions":[1-9]'; }
  poll 15 "the Relay health did not count A's session" relay_counts_a
fi
docker exec "$a" curl -fsS -D - -o /dev/null -H 'Origin: http://page.test:8080' http://relay:8443/nearby |
  grep -qi '^access-control-allow-origin: http://page.test:8080' ||
  fail "the Relay did not let its page look up Nodes"
if docker exec "$a" curl -fsS -D - -o /dev/null -H 'Origin: https://other.example' http://relay:8443/nearby |
  grep -qi '^access-control-allow-origin'; then
  fail "the Relay let another page look up Nodes"
fi

echo "2. joins B and pairs a device while they are at home"
link=$(invite)
[ -n "$link" ] || fail "no invite for B"
start_command join-b docker exec "$b" vandra join --dir /tmp/vandra --name node-b "$link"
approve
start_node "$b" ""
link=$(invite)
start_command pair-device docker exec "$device" pair-dial -state /io/device.json "$link"
approve
poll 15 "B did not reach A directly" reaches "$b" node-a online
poll 10 "the device did not reach A directly" device_reaches direct

echo "3. moves B and the device out: both reach A through the Relay"
for container in "$b" "$device"; do
  docker network connect "$out" "$container"
  docker network disconnect "$home" "$container"
done
poll 90 "B did not reach A through the Relay" reaches "$b" node-a relayed
# A learns that B's direct connection died only when keepalive gives up.
poll 60 "A did not see B through the Relay" reaches "$a" node-b relayed
poll 30 "the device did not reach A through the Relay" device_reaches relayed

echo "4. brings B and the device home: both move back to the direct path"
for container in "$b" "$device"; do
  docker network connect "$home" "$container"
done
poll 60 "B did not move back to the direct path" reaches "$b" node-a online
poll 15 "the device did not reach A directly again" device_reaches direct

echo "5. pairs a browser at home, uses A away through the Relay, then directly again"
# Away, the browser would otherwise reach A forwarded through B.
for container in "$b" "$device"; do
  docker network disconnect "$out" "$container"
done
link=$(invite)
[ -n "$link" ] || fail "no invite for the browser"
start_command browser docker run --rm --init --name "$browser" --network "$home" \
  -v "$work/io:/io" --ipc=host "$image" node relay.mjs "$link"
poll 30 "browser did not report a pairing code" browser_says code
docker exec "$a" vandra pair allow --dir /tmp/vandra "$(cat "$work/io/browser.code")" >/dev/null
echo allow >"$work/io/shell.answer.tmp"
mv "$work/io/shell.answer.tmp" "$work/io/shell.answer"
poll 30 "browser did not connect at home" browser_says home
docker network connect "$out" "$browser"
docker network disconnect "$home" "$browser"
shell_says away
poll 150 "browser did not work through the Relay" browser_says away
docker network connect "$home" "$browser"
shell_says back
poll 90 "browser did not move back to the direct path" browser_says done
finish 10
cat "$work/$case_name.log"

echo "6. pairs a browser that reaches only the Relay, on the page the Relay names"
link=$(relay_invite)
[ -n "$link" ] || fail "A's invite had no link to the Relay's page"
start_command page docker run --rm --init --name "$page" --network "$out" \
  -v "$work/io:/io" -v "$PWD/internal/webui/dist:/web:ro" --add-host page.test:127.0.0.1 --ipc=host "$image" node relayPage.mjs "$link"
poll 45 "browser did not report a pairing code on the Relay's page" page_says code
docker exec "$a" vandra pair allow --dir /tmp/vandra "$(cat "$work/io/page.code")" >/dev/null
echo allow >"$work/io/shell.page.answer.tmp"
mv "$work/io/shell.page.answer.tmp" "$work/io/shell.page.answer"
poll 90 "browser did not reach B forwarded through A" page_says home
# At home its WebSockets still fail, as Safari's would from an https page.
docker network connect "$home" "$page"
echo 1 >"$work/io/shell.page.home.tmp"
mv "$work/io/shell.page.home.tmp" "$work/io/shell.page.home"
poll 150 "browser did not list A's conversations through the Relay" page_says done
finish 10
cat "$work/$case_name.log"

echo "Relay tests passed ($kind)"
