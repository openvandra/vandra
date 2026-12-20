#!/bin/sh
# Two real loopback relays, one impaired mid-turn inside a disposable container.
set -eu
cd "$(dirname "$0")/.."
work=$(mktemp -d /tmp/vandra-relays.XXXXXX)
trap 'rm -rf "$work"' EXIT
arch=$(docker version --format '{{.Server.Arch}}')
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c -tags exitnetem -o "$work/app.test" ./internal/app
docker run --rm --cap-add NET_ADMIN -v "$work/app.test:/app.test:ro" alpine:3.22 \
  sh -ec 'apk add --no-cache iproute2 >/dev/null; /app.test -test.v -test.run "^TestExitRelayNetem$" -test.timeout 2m'
