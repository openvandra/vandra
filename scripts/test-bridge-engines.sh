#!/bin/sh
# Runs the model bridge tests against the real Claude Code and Codex in
# Docker: throwaway homes, fake model APIs served by the tests, no account
# and no network beyond fetching the image. DEEPSEEK_API_KEY, when set, is
# passed through by name for tests that opt into a real model.
# Usage: scripts/test-bridge-engines.sh [go test flags]
set -eu
cd "$(dirname "$0")/.."
image=vandra-bridges-test
docker build -q -t "$image" test/bridge >/dev/null
modcache=$(go env GOMODCACHE)
# A module replaced by a local checkout is mounted where go.mod names it.
replaced=$(go list -m -f '{{with .Replace}}{{.Path}}{{end}}' github.com/openvandra/keywire/go)
case $replaced in /*) local_mods="-v $(dirname "$replaced"):$(dirname "$replaced"):ro" ;; *) local_mods="" ;; esac
go mod download
# By name only, so the key never appears in argv.
key=
[ -z "${DEEPSEEK_API_KEY:-}" ] || key=-eDEEPSEEK_API_KEY
exec docker run --rm $key \
	-v "$PWD:/src:ro" \
	-v "$modcache:/go/pkg/mod:ro" -e GOMODCACHE=/go/pkg/mod $local_mods \
	"$image" go test -tags bridgereal -run '^TestReal' -count=1 "$@" ./internal/app/...
