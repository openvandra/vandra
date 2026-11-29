#!/bin/sh
# Opens the official web app unpaired on the computer of a Node listening at
# 127.0.0.1:7878, as it is served to everyone, with no relay: Chromium that
# is already let reach the computer's network finds the Node at once and
# pairs by knocking; Chromium not let looks only when asked, one blocked
# says so, and WebKit does not look at all. Another Node on the local
# network is listed too; given by a name, it is offered to open, as this
# page may not ask it over plain HTTP; given by its IP address, Chromium
# let reach the local network dials it from this page and knocks, and one
# blocked offers to open it instead. A
# relay given by its address, or by a pasted relay link, is looked up, a
# code too, and kept no longer than the page; one that does not allow the
# page says so, and an address where nothing answers says that.
# Requires
# pnpm, Go and Docker; no agent account is used.
set -eu
cd "$(dirname "$0")/.."
image=vandra-lan-test
work=$(mktemp -d /tmp/vandra-local.XXXXXX)
node=vandra-local-node-$$
desk=vandra-local-desk-$$
relay=vandra-local-relay-$$
browser=vandra-local-browser-$$
net=vandra-local-$$
fail() { echo "local test: $*" >&2; exit 1; }
cleanup() {
  status=$?
  trap - EXIT
  if [ "$status" -ne 0 ]; then
    docker exec "$node" tail -50 /tmp/vandra.log >&2 2>/dev/null || true
    cat "$work"/*.log >&2 2>/dev/null || true
  fi
  docker rm -f "$browser" "$node" "$desk" "$relay" >/dev/null 2>&1 || true
  docker network rm "$net" >/dev/null 2>&1 || true
  rm -rf "$work"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

echo "builds the web client as the official web app has it, with no relay"
VITE_RELAY= make web >/dev/null 2>&1 || fail "web build failed"
arch=$(docker version --format '{{.Server.Arch}}')
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -tags webui -o "$work/vandra" ./cmd/vandra
docker build -q -t "$image" test/lan >/dev/null

echo "starts a Node at this computer's 127.0.0.1:7878, and another on its local network"
mkdir "$work/io" "$work/certs"
docker network create "$net" >/dev/null
docker run --rm -v "$work/certs:/certs" "$image" openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 \
  -nodes -days 1 -subj /CN=relay.test -addext subjectAltName=DNS:relay.test \
  -keyout /certs/relay.key -out /certs/relay.pem >/dev/null 2>&1 || fail "could not make the relay's certificate"
chmod 644 "$work/certs/"*
docker run -d --rm --name "$relay" --network "$net" --network-alias relay.test -v "$work/vandra:/usr/local/bin/vandra:ro" \
  -v "$work/certs:/certs:ro" "$image" vandra relay --listen :8443 --tls-cert /certs/relay.pem --tls-key /certs/relay.key >/dev/null
docker run -d --rm --name "$node" --hostname studio --network "$net" -v "$work/vandra:/usr/local/bin/vandra:ro" "$image" \
  vandra node --dir /tmp/vandra --listen 127.0.0.1:7878 --agents fake --log /tmp/vandra.log >/dev/null
docker run -d --rm --name "$desk" --hostname desk --network "$net" --network-alias desk -v "$work/vandra:/usr/local/bin/vandra:ro" \
  -v "$work/certs:/certs:ro" -e SSL_CERT_FILE=/certs/relay.pem "$image" \
  vandra node --dir /tmp/vandra --listen 127.0.0.1:7878 --lan --relay wss://relay.test:8443 --agents fake \
  --log /tmp/vandra.log >/dev/null
for n in "$node" "$desk"; do
  i=0
  until docker exec "$n" vandra pair --dir /tmp/vandra >/dev/null 2>&1; do
    i=$((i + 1))
    [ "$i" -le 60 ] || fail "Node did not start within 12 seconds"
    sleep 0.2
  done
done

# run_case runs a browser on the Node's computer: in its network namespace.
run_case() {
  docker run --rm --name "$browser" --network "container:$node" -v "$work/io:/io" \
    -v "$PWD/internal/webui/dist:/web:ro" --ipc=host "$image" node local.mjs "$1" >"$work/$1.log" 2>&1
}

for engine in webkit chromium-unallowed chromium-denied chromium-relay chromium-refused; do
  run_case "$engine" || fail "$engine assertions failed"
  cat "$work/$engine.log"
done

# knocked runs a case that knocks on the Node at, and allows its code there.
knocked() {
  run_case "$1" &
  runner=$!
  i=0
  while [ ! -s "$work/io/$1.code" ]; do
    kill -0 "$runner" 2>/dev/null || { wait "$runner" || true; fail "$1 stopped before showing a pairing code"; }
    i=$((i + 1))
    [ "$i" -le 150 ] || fail "$1 did not show a pairing code within 30 seconds"
    sleep 0.2
  done
  docker exec "$2" vandra pair allow --dir /tmp/vandra "$(cat "$work/io/$1.code")" >/dev/null ||
    fail "could not allow $1's pairing code"
  echo allow >"$work/io/$1.answer"
  wait "$runner" || fail "$1 assertions failed"
  cat "$work/$1.log"
}
knocked chromium "$node"
knocked chromium-lan "$desk"
echo "local tests passed"
