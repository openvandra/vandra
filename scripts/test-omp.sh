#!/bin/sh
# Runs the omp agent against a real omp in Docker: a throwaway home and
# a fake OpenAI-compatible model served by the test; no account and no
# network beyond fetching the image.
# Usage: scripts/test-omp.sh [go test flags]
set -eu
cd "$(dirname "$0")/.."
image=vandra-omp-test
docker build -q -t "$image" test/omp >/dev/null
modcache=$(go env GOMODCACHE)
# A module replaced by a local checkout is mounted where go.mod names it.
replaced=$(go list -m -f '{{with .Replace}}{{.Path}}{{end}}' github.com/openvandra/keywire/go)
case $replaced in /*) local_mods="-v $(dirname "$replaced"):$(dirname "$replaced"):ro" ;; *) local_mods="" ;; esac
go mod download
docker run --rm \
	-v "$PWD:/src:ro" \
	-v "$modcache:/go/pkg/mod:ro" -e GOMODCACHE=/go/pkg/mod $local_mods \
	"$image" go test -tags ompreal -run Real -count=1 "$@" ./internal/app/omp/
