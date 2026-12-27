#!/usr/bin/env bash
set -euo pipefail

flags=(-count=1)
case "$MODE" in
  test) ;;
  race) flags+=(-race) ;;
  *) echo "Unknown test mode: $MODE" >&2; exit 1 ;;
esac

# Every package has one owner, including future packages. Only the slow
# single-package lanes need to divide their top-level tests as well.
root=$(go list -m)
all=$(go list ./...)
packages=()
while read -r pkg; do
  case "$pkg" in
    "$root/internal/app") owner=app ;;
    "$root/internal/app/claude")
      owner=components
      if [[ "$MODE" == race ]]; then owner=claude; fi ;;
    "$root/internal/app/"*) owner=components ;;
    *) owner=rest ;;
  esac
  if [[ "$owner" == "${SHARD%-[12]}" ]]; then
    packages+=("$pkg")
  fi
done <<< "$all"
if (( ${#packages[@]} == 0 )); then
  echo "No packages for shard: $SHARD" >&2
  exit 1
fi

case "$SHARD" in
  app-[12]|claude-[12])
    # Take alternating names from the same sorted list. The complement
    # also runs examples, fuzz seeds and tests outside the ASCII subset.
    names=$(go test "${flags[@]}" -list '^Test' "${packages[@]}" |
      LC_ALL=C grep -E '^Test[a-zA-Z0-9_]*$' | LC_ALL=C sort)
    mapfile -t tests <<< "$names"
    if (( ${#tests[@]} < 2 )); then
      echo "Cannot split $SHARD into two nonempty sets" >&2
      exit 1
    fi
    first=()
    for ((i=0; i<${#tests[@]}; i+=2)); do first+=("${tests[i]}"); done
    pattern=$(IFS='|'; echo "^(${first[*]})$")
    if [[ "$SHARD" == *-1 ]]; then
      flags+=(-run "$pattern")
    else
      flags+=(-skip "$pattern")
    fi ;;
  components|rest) ;;
  *) echo "Unknown shard: $SHARD" >&2; exit 1 ;;
esac
go test "${flags[@]}" "${packages[@]}"
