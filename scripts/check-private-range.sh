#!/usr/bin/env bash
set -euo pipefail

tip="${TIP:?TIP is required}"
git rev-parse --verify "$tip^{commit}" >/dev/null
if [ "$(git rev-parse --is-shallow-repository)" != false ]; then
  echo "Complete history is required for the private-content guard" >&2
  exit 1
fi
range="$tip"
if [ -n "${BASE:-}" ] && git cat-file -e "$BASE^{commit}" 2>/dev/null; then
  range="$BASE..$tip"
elif [ "${GITHUB_REF_TYPE:-}" = branch ] &&
     [ "${GITHUB_REF:-}" != "refs/heads/${DEFAULT_BRANCH:-}" ] &&
     [ -n "${DEFAULT_BRANCH:-}" ] &&
     baseline="$(git merge-base "refs/remotes/origin/$DEFAULT_BRANCH" "$tip")"; then
  range="$baseline..$tip"
  echo "Previous tip unavailable; checking all commits since trusted branch ancestor $baseline" >&2
else
  echo "Previous tip unavailable; checking all reachable commit messages" >&2
fi
git log --format=%B "$range" >/dev/null
scripts/check-private.sh tree "$range"
