#!/bin/sh
set -eu
umask 077
[ "$#" -eq 4 ] || [ "$#" -eq 5 ] || {
  echo 'usage: test-release-handshake.sh VERSION ZIP PREVIOUS_VERSION PREVIOUS_ZIP [CHECKED_STATEMENT]' >&2
  exit 2
}
work=$(mktemp -d "${TMPDIR:-/tmp}/vandra-handshake.XXXXXX")
runner_pid=""
cleanup() {
  status=$?
  trap - EXIT
  if [ -n "$runner_pid" ]; then
    kill -TERM "$runner_pid" 2>/dev/null || true
    wait "$runner_pid" 2>/dev/null || true
  fi
  rm -rf "$work"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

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

timeout_secs="${VANDRA_HANDSHAKE_TIMEOUT:-420}"
node --input-type=module -e '
  import { spawn } from "node:child_process";
  const seconds = Number(process.argv[1]);
  if (!Number.isFinite(seconds) || seconds <= 0) {
    console.error(`test-release-handshake: invalid timeout ${process.argv[1]}`);
    process.exit(2);
  }
  const child = spawn("/bin/sh", ["-eu", "-c", process.argv[2]], {
    cwd: process.argv[3],
    stdio: "inherit",
    detached: true,
  });
  let timedOut = false;
  let signaled = false;
  const killGroup = (sig) => {
    try { process.kill(-child.pid, sig); } catch {}
  };
  const terminate = (delayMs) => {
    killGroup("SIGTERM");
    setTimeout(() => killGroup("SIGKILL"), delayMs).unref();
  };
  const timer = setTimeout(() => {
    timedOut = true;
    console.error(`test-release-handshake: timed out after ${seconds}s`);
    terminate(5000);
  }, seconds * 1000);
  timer.unref();
  for (const sig of ["SIGHUP", "SIGINT", "SIGTERM"]) {
    process.on(sig, () => {
      signaled = true;
      terminate(3000);
    });
  }
  child.on("error", (err) => {
    clearTimeout(timer);
    console.error(`test-release-handshake: ${err.message}`);
    process.exit(1);
  });
  child.on("exit", (code, signal) => {
    clearTimeout(timer);
    if (timedOut) process.exit(124);
    if (signaled || signal) process.exit(1);
    process.exit(code ?? 1);
  });
' "$timeout_secs" '
  npm ci --ignore-scripts --no-audit --no-fund --userconfig /dev/null
  /usr/bin/sandbox-exec -p '\''(version 1)(allow default)(deny network-outbound)
    (allow network-outbound (remote ip "localhost:*") (remote unix-socket))'\'' node release.mjs
' "$work" &
runner_pid=$!
wait "$runner_pid"
runner_pid=""

unchanged() {
  cmp "$2" "$work/$1/Vandra.app.zip"
  cmp "$(dirname "$2")/SOURCE" "$work/$1/SOURCE"
}
unchanged candidate "$2"
unchanged previous "$4"
