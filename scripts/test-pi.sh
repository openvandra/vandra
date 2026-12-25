#!/bin/sh
# Runs the pi adapter against a real pi in Docker: a throwaway agent
# directory, a fake model served by the test, no account and no network
# beyond fetching the image; once driving the adapter itself, once run as
# the plugin a Node runs. Usage: scripts/test-pi.sh [go test flags]
set -eu
cd "$(dirname "$0")/.."
image=vandra-pi-test
docker build -q -t "$image" test/pi >/dev/null
modcache=$(go env GOMODCACHE)
# A module replaced by a local checkout is mounted where go.mod names it.
replaced=$(go list -m -f '{{with .Replace}}{{.Path}}{{end}}' github.com/openvandra/keywire/go)
case $replaced in /*) local_mods="-v $(dirname "$replaced"):$(dirname "$replaced"):ro" ;; *) local_mods="" ;; esac
go mod download
for plugin in "" 1; do
	docker run --rm \
		-v "$PWD:/src:ro" \
		-v "$modcache:/go/pkg/mod:ro" -e GOMODCACHE=/go/pkg/mod $local_mods \
		-e VANDRA_PI_PLUGIN=$plugin \
		"$image" go test -tags pireal -run Real -count=1 "$@" ./internal/app/pi/
done
