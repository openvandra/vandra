#!/usr/bin/env bash
# Partition the complete package list, including packages added in the future.
set -euo pipefail

flags=(-count=1)
case "$MODE" in
  test) ;;
  race) flags+=(-race) ;;
  *) echo "Unknown test mode: $MODE" >&2; exit 1 ;;
esac

all=$(go list ./...)
packages=()
while read -r pkg; do
  case "$pkg" in
    */internal/app) shard=app ;;
    */internal/app/*) shard=components ;;
    *) shard=rest ;;
  esac
  if [[ "$shard" == "$SHARD" ]]; then
    packages+=("$pkg")
  fi
done <<< "$all"
if (( ${#packages[@]} == 0 )); then
  echo "No packages for shard: $SHARD" >&2
  exit 1
fi
go test "${flags[@]}" "${packages[@]}"
