#!/bin/sh
# Updates real agents the way a Node does, in Docker: a throwaway home
# holding an older release of each, installed by its vendor's own
# installer (Claude Code's, Codex's standalone and Antigravity's native
# ones, and pi by npm), which the Node's own manager finds, checks against
# the newest release and updates; then, in a home of its own, pi's managed
# install by pi's installer. No account; it needs the network, both
# building the image and running, to the vendors' release and download
# hosts (claude.ai, chatgpt.com, releases.openai.com, antigravity.google,
# its updater and storage.googleapis.com, registry.npmjs.org, pi.dev).
# Usage: scripts/test-agent-update.sh [go test flags]
set -eu
cd "$(dirname "$0")/.."
image=vandra-agent-update-test
docker build -q -t "$image" test/agent-update >/dev/null
modcache=$(go env GOMODCACHE)
# A module replaced by a local checkout is mounted where go.mod names it.
replaced=$(go list -m -f '{{with .Replace}}{{.Path}}{{end}}' github.com/openvandra/keywire/go)
case $replaced in /*) local_mods="-v $(dirname "$replaced"):$(dirname "$replaced"):ro" ;; *) local_mods="" ;; esac
go mod download
# Each home is updated in a container of its own.
for home in u m; do
	case $home in
	u) user="" test=TestRealOlderReleasesUpdateToTheNewest ;;
	m) user="--user m -e HOME=/home/m -e PATH=/home/m/.local/bin:/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin" test=TestRealPiManagedInstallUpdatesItself ;;
	esac
	docker run --rm $user \
		-v "$PWD:/src:ro" \
		-v "$modcache:/go/pkg/mod:ro" -e GOMODCACHE=/go/pkg/mod $local_mods \
		"$image" go test -tags agentupdatereal -run "^$test\$" -count=1 -timeout 15m "$@" ./internal/app/
done
