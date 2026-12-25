#!/bin/sh
set -eu
umask 077
[ "$#" -eq 4 ] || [ "$#" -eq 5 ] || {
  echo 'usage: test-release-handshake.sh VERSION ZIP PREVIOUS_VERSION PREVIOUS_ZIP [CHECKED_STATEMENT]' >&2
  exit 2
}
work=$(mktemp -d "${TMPDIR:-/tmp}/vandra-handshake.XXXXXX")
trap 'rm -rf "$work"' EXIT
cp test/lan/package*.json test/lan/firstLook.mjs test/lan/release*.mjs "$work/"
sed -n 's/^const ReleaseKey = "\(.*\)"$/\1/p' internal/node/selfupdate/release.go > "$work/release-key"

stage() {
  dest="$work/$1"
  mkdir "$dest"
  printf '%s' "$2" > "$dest/version"
  dir=$(dirname "$3")
  cp "$3" "$dest/Vandra.app.zip"
  cp "$dir/SOURCE" "$dest/"
  if [ -n "${4:-}" ]; then
    cp "$4" "$dest/receipt"
  else
    cp "$dir/RELEASE.sig" "$dir/SHA256SUMS" "$dest/"
  fi
}
stage candidate "$1" "$2" "${5:-}"
stage previous "$3" "$4"
(
  cd "$work"
  npm ci --ignore-scripts --no-audit --no-fund
  /usr/bin/sandbox-exec -p '(version 1)(allow default)(deny network-outbound)
    (allow network-outbound (remote ip "localhost:*") (remote unix-socket))' node release.mjs
)
unchanged() {
  cmp "$2" "$work/$1/Vandra.app.zip"
  cmp "$(dirname "$2")/SOURCE" "$work/$1/SOURCE"
}
unchanged candidate "$2"
unchanged previous "$4"
