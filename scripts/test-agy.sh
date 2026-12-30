#!/bin/sh
# Runs the agy agent against a real agy in Docker: a throwaway home, a
# Gemini API key that is no key, and a fake Gemini API served by the test;
# no account and no network beyond fetching the image.
# Usage: scripts/test-agy.sh [go test flags]
set -eu
cd "$(dirname "$0")/.."
image=vandra-agy-test
docker build -q -t "$image" test/agy >/dev/null
modcache=$(go env GOMODCACHE)
# A module replaced by a local checkout is mounted where go.mod names it.
replaced=$(go list -m -f '{{with .Replace}}{{.Path}}{{end}}' github.com/openvandra/keywire/go)
case $replaced in /*) local_mods="-v $(dirname "$replaced"):$(dirname "$replaced"):ro" ;; *) local_mods="" ;; esac
go mod download
docker run --rm --network none --user 1000:1000 -e HOME=/tmp \
	-v "$PWD:/src:ro" \
	-v "$modcache:/go/pkg/mod:ro" -e GOMODCACHE=/go/pkg/mod $local_mods \
	"$image" go test -tags agyreal -run Real -count=1 "$@" ./internal/app/agy/ ./internal/app/agyacp/
