#!/bin/sh
# Exercise the Claude Code adapter with a temporary home and a fake model.
# Claude Code requires a non-root user for the adapter's permission flags.
set -eu
cd "$(dirname "$0")/.."
image=vandra-bridges-test
docker build -q -t "$image" test/bridge >/dev/null
modcache=$(go env GOMODCACHE)
# A module replaced by a local checkout is mounted where go.mod names it.
replaced=$(go list -m -f '{{with .Replace}}{{.Path}}{{end}}' github.com/openvandra/keywire/go)
case $replaced in /*) local_mods="-v $(dirname "$replaced"):$(dirname "$replaced"):ro" ;; *) local_mods="" ;; esac
go mod download
exec docker run --rm --network none --user node \
	-v "$PWD:/src:ro" \
	-v "$modcache:/go/pkg/mod:ro" -e GOMODCACHE=/go/pkg/mod $local_mods \
	"$image" go test -tags claudereal -run '^TestReal' -count=1 "$@" ./internal/app/claude
