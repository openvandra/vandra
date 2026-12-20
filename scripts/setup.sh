#!/bin/sh
# One-time setup for a checkout or worktree: enable the hooks and, when
# VANDRA_NOTES names a directory, link it as docs/.
set -eu
cd "$(dirname "$0")/.."
git config core.hooksPath .githooks

if [ -n "${VANDRA_NOTES:-}" ] && [ ! -e docs ]; then
  [ -d "$VANDRA_NOTES" ] || { echo "setup: VANDRA_NOTES is not a directory: $VANDRA_NOTES" >&2; exit 1; }
  ln -s "$VANDRA_NOTES" docs
  echo "linked docs -> $VANDRA_NOTES"
fi
echo "Hooks enabled. Install Python 3 and Gitleaks 8.30.1 before committing."
