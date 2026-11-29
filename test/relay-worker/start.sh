#!/bin/sh
# start.sh runs the Worker with the page origin given as $1, then nginx before it.
set -eu
cd /src/apps/relay-worker
# Not through pnpm, which would check the whole workspace's dependencies
# from a network with no way out.
/src/node_modules/.bin/wrangler dev --ip 127.0.0.1 --port 8787 --var "DISCOVERY_ORIGINS:${1%/}" --var "DISCOVERY_PAGE:$1" --show-interactive-dev-session=false &
exec nginx -g 'daemon off;'
