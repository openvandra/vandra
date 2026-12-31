#!/bin/bash
set -euo pipefail
if [[ "$(uname -s)" != Darwin ]]; then
  echo 'Native macOS is required for release acceptance.' >&2
  exit 1
fi
cd "$(dirname "$0")/.."
log_dir="$(mktemp -d)"
trap 'rm -rf "$log_dir"' EXIT
go test -v -count=1 ./internal/app -run '^TestPathGuardDarwinAliases$' | tee "$log_dir/aliases.log"
for name in case decomposed long-s prefix data-volume; do
  grep -Fq -- "--- PASS: TestPathGuardDarwinAliases/$name " "$log_dir/aliases.log"
done
go test -v -count=1 ./cmd/vandra -run '^TestExitRAMOwnership$' | tee "$log_dir/ram.log"
grep -Fq -- '--- PASS: TestExitRAMOwnership ' "$log_dir/ram.log"
if grep -q -- '--- SKIP' "$log_dir/aliases.log" "$log_dir/ram.log"; then
  exit 1
fi
python3 -I scripts/ci-nsh-lock.py
pnpm install --frozen-lockfile --ignore-scripts
export RUNNER_TEMP="$log_dir/tools"
export GITHUB_PATH="$log_dir/path"
mkdir -p "$RUNNER_TEMP"
bash scripts/ci-nsh-install.sh
export PATH="$RUNNER_TEMP/nsh/bin:$PATH"
cd apps/nsh
python3 prepare-nsh-base.py
failed=0
for group in local-onboarding draft-submit session-switch; do
  nsh test --target macos "$group.test.ts" || failed=1
done
sh ./package-macos.sh
python3 test-desktop-upgrade.py .nsh/out/Vandra.app
git diff --exit-code -- nsh.lock
exit "$failed"
