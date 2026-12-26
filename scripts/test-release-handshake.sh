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
  trap '' HUP INT TERM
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
grace_secs="${VANDRA_HANDSHAKE_GRACE:-12}"
kill_wait_secs="${VANDRA_HANDSHAKE_KILL_WAIT:-5}"
node --input-type=module -e '
  import { spawn } from "node:child_process";
  const parsePositive = (raw, name) => {
    const value = Number(raw);
    if (!Number.isFinite(value) || value <= 0) {
      console.error(`test-release-handshake: invalid ${name} ${raw}`);
      process.exit(2);
    }
    return value;
  };
  const timeoutSecs = parsePositive(process.argv[1], "timeout");
  const graceMs = parsePositive(process.argv[2], "grace") * 1000;
  const killWaitMs = parsePositive(process.argv[3], "kill-wait") * 1000;

  let pgid = 0;
  let timer = null;
  let timedOut = false;
  let signaled = false;
  let reaping = null;
  let finishing = false;

  const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
  const killGroup = (sig) => {
    if (!pgid) return;
    try { process.kill(-pgid, sig); } catch {}
  };
  const groupAlive = () => {
    if (!pgid) return false;
    try {
      process.kill(-pgid, 0);
      return true;
    } catch (err) {
      return Boolean(err && err.code !== "ESRCH");
    }
  };
  const waitGroupGone = async (maxMs) => {
    const deadline = Date.now() + maxMs;
    while (Date.now() < deadline) {
      if (!groupAlive()) return true;
      await sleep(50);
    }
    return !groupAlive();
  };
  const reapGroup = () => {
    if (reaping) return reaping;
    reaping = (async () => {
      if (!pgid) return;
      killGroup("SIGTERM");
      if (await waitGroupGone(graceMs)) return;
      killGroup("SIGKILL");
      if (!(await waitGroupGone(killWaitMs))) {
        console.error(`test-release-handshake: process group ${pgid} still alive after SIGKILL`);
      }
    })();
    return reaping;
  };
  const finish = (code) => {
    if (finishing) return;
    finishing = true;
    if (timer) clearTimeout(timer);
    void reapGroup().finally(() => process.exit(code));
  };

  for (const sig of ["SIGHUP", "SIGINT", "SIGTERM"]) {
    process.on(sig, () => {
      signaled = true;
      finish(1);
    });
  }
  if (finishing) process.exit(1);

  const child = spawn("/bin/sh", ["-eu", "-c", process.argv[4]], {
    cwd: process.argv[5],
    stdio: "inherit",
    detached: true,
  });
  pgid = child.pid ?? 0;

  timer = setTimeout(() => {
    timedOut = true;
    console.error(`test-release-handshake: timed out after ${timeoutSecs}s`);
    finish(124);
  }, timeoutSecs * 1000);
  timer.unref();

  child.on("error", (err) => {
    if (timer) clearTimeout(timer);
    console.error(`test-release-handshake: ${err.message}`);
    finish(1);
  });
  child.on("exit", (code, signal) => {
    if (timer) clearTimeout(timer);
    if (timedOut || signaled || finishing) return;
    const exitCode = signal ? 1 : (code ?? 1);
    if (groupAlive()) {
      finish(exitCode);
      return;
    }
    process.exit(exitCode);
  });
' "$timeout_secs" "$grace_secs" "$kill_wait_secs" '
  npm ci --ignore-scripts --no-audit --no-fund --userconfig /dev/null
  /usr/bin/sandbox-exec -p '\''(version 1)(allow default)(deny network-outbound)
    (allow network-outbound (remote ip "localhost:*") (remote unix-socket))'\'' node release.mjs
' "$work" &
runner_pid=$!
set +e
wait "$runner_pid"
rc=$?
set -e
runner_pid=""
if [ "$rc" -ne 0 ]; then
  exit "$rc"
fi

unchanged() {
  cmp "$2" "$work/$1/Vandra.app.zip"
  cmp "$(dirname "$2")/SOURCE" "$work/$1/SOURCE"
}
unchanged candidate "$2"
unchanged previous "$4"
