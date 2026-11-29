#!/bin/sh
# Rejects changes that would commit docs/ or the private marker, or name
# docs/ in a commit message.
#   check-private.sh staged        staged changes (pre-commit)
#   check-private.sh message FILE  a commit message (commit-msg)
#   check-private.sh tree [RANGE]  tracked tree, plus commit messages in RANGE (CI)
set -eu

marker="VANDRA-""PRIVATE"
fail() { echo "check-private: $*" >&2; exit 1; }

# $1 is a revision, or empty for the index.
check_gitignore() {
  git show "${1:-}:.gitignore" 2>/dev/null | grep -qx '/docs' ||
    fail ".gitignore must contain the line /docs"
}

check_paths() {
  if printf '%s\n' "$@" | grep -Eq '^docs(/|$)'; then
    fail "paths under docs/ must not be committed"
  fi
}

case "${1:-}" in
staged)
  check_paths $(git diff --cached --name-only)
  check_gitignore ""
  if git diff --cached -U0 | grep '^+' | grep -q "$marker"; then
    fail "staged content contains the private marker"
  fi
  ;;
message)
  if grep -v '^#' "$2" | grep -Eq "$marker|(^|[^[:alnum:]])docs/"; then
    fail "commit message references docs/"
  fi
  ;;
tree)
  check_paths $(git ls-files)
  check_gitignore HEAD
  if git grep -lI "$marker" -- ':!scripts/check-private.sh' >/dev/null; then
    fail "tracked files contain the private marker: $(git grep -lI "$marker" -- ':!scripts/check-private.sh' | tr '\n' ' ')"
  fi
  if [ -n "${2:-}" ] && git log --format=%B "$2" | grep -Eq "$marker|(^|[^[:alnum:]])docs/"; then
    fail "a commit message in $2 references docs/"
  fi
  ;;
*) fail "usage: check-private.sh staged | message FILE | tree [RANGE]" ;;
esac
