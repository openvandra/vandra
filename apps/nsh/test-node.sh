#!/bin/sh
set -eu
cd "$(dirname "$0")"
python3 prepare-nsh-base.py
capture=false
if [ "${1:-}" = "--capture" ]; then capture=true; shift; fi
identity_service=org.openvandra.vandra.identity
if [ "${VANDRA_NSH_IOS:-}" = 1 ]; then identity_service=org.openvandra.preview.identity; fi
keychain=false
if [ "${1:-}" = "--keychain" ]; then keychain=true; shift; fi
if [ "$keychain" = true ] && [ "${VANDRA_NSH_IOS:-}" = 1 ]; then
  echo "--keychain is the macOS restart test; use the packaged iOS identity probe" >&2
  exit 1
fi
android=false
if [ "${VANDRA_NSH_ANDROID:-}" = 1 ]; then
  android=true
  if [ "$keychain" = true ] || [ "${VANDRA_NSH_IOS:-}" = 1 ] || [ "${VANDRA_NSH_NETWORKS:-}" = 1 ] || [ "${VANDRA_NSH_START_REQUEST:-}" = 1 ]; then
    echo "The Android check does not combine with --keychain, VANDRA_NSH_IOS, VANDRA_NSH_NETWORKS or VANDRA_NSH_START_REQUEST" >&2
    exit 1
  fi
  if [ -z "${ANDROID_SERIAL:-}" ]; then
    echo "Name the emulator in ANDROID_SERIAL" >&2
    exit 1
  fi
  for argument in "$@"; do
    case "$argument" in
      --device | --device=* | --attach | --attach=*)
        echo "The Android check runs on ANDROID_SERIAL; $argument would name another target" >&2
        exit 1
        ;;
    esac
  done
fi
forwarded=
account=
mkdir -p .nsh
fixture_dir=$(mktemp -d "${TMPDIR:-.}/vandra-nsh.XXXXXX")
fixture_pid=
second_pid=
cleanup() {
  if [ -n "$second_pid" ]; then kill -INT "$second_pid" 2>/dev/null || true; wait "$second_pid" || true; fi
  if [ -n "$fixture_pid" ]; then kill -INT "$fixture_pid" 2>/dev/null || true; wait "$fixture_pid" || true; fi
  for port in $forwarded; do adb -s "$ANDROID_SERIAL" reverse --remove "tcp:$port" >/dev/null 2>&1 || true; done
  if [ -n "$account" ] && [ "$android" = false ]; then security delete-generic-password -s "$identity_service" -a "$account" >/dev/null 2>&1 || true; fi
  if [ -n "$account" ] && [ "${VANDRA_NSH_IOS:-}" = 1 ]; then
    python3 - "$account" <<'CLEAN_IDENTITY'
from pathlib import Path
import sys
account = sys.argv[1]
if not account.startswith("test-") or any(c not in "test-0123456789abcdefABCDEF" for c in account):
    raise SystemExit("Invalid disposable identity account")
root = Path.home() / "Library/Developer/CoreSimulator/Devices"
for path in root.glob(f"*/data/Containers/Data/Application/*/Library/Application Support/org.openvandra.preview/identity/{account}.json"):
    path.unlink(missing_ok=True)
CLEAN_IDENTITY
  fi
  rm -f .nsh/node2.json .nsh/node.json .nsh/node.test.ts .nsh/node-reopen.test.ts .nsh/phone.test.ts
  rm -rf "$fixture_dir"
}
trap cleanup EXIT HUP INT TERM
go build -o "$fixture_dir/node" ../../test/nsh
mkdir -p "$fixture_dir/home" "$fixture_dir/bin"
cat > "$fixture_dir/bin/scutil" <<'SYNTHETIC'
#!/bin/sh
printf '%s\n' 'Synthetic Node'
SYNTHETIC
chmod +x "$fixture_dir/bin/scutil"
if [ "${VANDRA_NSH_TERMINAL:-}" = 1 ]; then
  printf '%s\n' "PS1='synthetic> '" "RPROMPT=''" > "$fixture_dir/home/.zshrc"
  printf '%s\n' "PS1='synthetic> '" > "$fixture_dir/home/.bashrc"
fi
rm -f .nsh/node.json
if [ "${VANDRA_NSH_PROJECT:-}" = 1 ]; then
  mkdir -p "$fixture_dir/state/synthetic-project" "$fixture_dir/state/synthetic-scratch"
  env -i HOME="$fixture_dir/home" PATH=/usr/bin:/bin git -C "$fixture_dir/state/synthetic-project" init -q -b main
  env -i HOME="$fixture_dir/home" PATH=/usr/bin:/bin git -C "$fixture_dir/state/synthetic-project" -c user.name=Synthetic -c user.email=synthetic@example.invalid commit --allow-empty -qm 'Synthetic initial tree'
  python3 - "$fixture_dir/state" <<'SYNTHETIC_HISTORY'
import json, pathlib, sys
state = pathlib.Path(sys.argv[1]).resolve()
(state / "transcripts").mkdir()
def synthetic_turn(role, label, **fields):
    return dict(id=f"past-{role}", role=role, text=f"Synthetic past {label}", **fields)

rows = [
    synthetic_turn("user", "conversation", cwd=str(state / "synthetic-project")),
    synthetic_turn("agent", "reply"),
]
(state / "transcripts" / "synthetic-past.jsonl").write_text("".join(json.dumps(row) + "\n" for row in rows))
SYNTHETIC_HISTORY
fi
delay=${VANDRA_NSH_FIXTURE_DELAY:-20ms}
if [ "${VANDRA_NSH_IOS:-}" = 1 ] || [ "${VANDRA_NSH_ANDROID:-}" = 1 ]; then delay=${VANDRA_NSH_FIXTURE_DELAY:-200ms}; fi
env -i HOME="$fixture_dir/home" PATH="$fixture_dir/bin:/usr/bin:/bin" VANDRA_NSH_FIXTURE_DELAY="$delay" "$fixture_dir/node" -dir "$fixture_dir/state" -output "$PWD/.nsh/node.json" -relay="${VANDRA_NSH_RELAY:-false}" -password-only="${VANDRA_NSH_PASSWORD:-false}" -manual-pairing="${VANDRA_NSH_PAIR_DEVICE:-false}" -provider-fixture="${VANDRA_NSH_PROVIDERS:-false}" -recovery-fixture="${VANDRA_NSH_RECOVERY:-false}" -voice-fixture="${VANDRA_NSH_VOICE:-false}" -second-node="${VANDRA_NSH_NOTICE_PRESS:-false}" &
fixture_pid=$!
i=0
while [ ! -f .nsh/node.json ]; do
  kill -0 "$fixture_pid"
  i=$((i + 1))
  if [ "$i" -ge 150 ]; then
    echo "Synthetic Node did not publish its pairing link within 15 seconds" >&2
    exit 1
  fi
  sleep 0.1
done
if [ "${VANDRA_NSH_NETWORKS:-}" = 1 ]; then
  if [ "$keychain" = true ]; then
    echo "The multiple-Network fixture uses disposable in-memory identities" >&2
    exit 1
  fi
  env -i HOME="$fixture_dir/home" PATH="$fixture_dir/bin:/usr/bin:/bin" VANDRA_NSH_FIXTURE_DELAY="$delay" "$fixture_dir/node" -dir "$fixture_dir/state2" -output "$PWD/.nsh/node2.json" -relay="${VANDRA_NSH_RELAY:-false}" &
  second_pid=$!
  i=0
  while [ ! -f .nsh/node2.json ]; do
    kill -0 "$second_pid"
    i=$((i + 1))
    if [ "$i" -ge 150 ]; then echo "Second synthetic Node did not start" >&2; exit 1; fi
    sleep 0.1
  done
fi
if [ "$keychain" = true ] || [ "${VANDRA_NSH_ANDROID:-}" = 1 ] || { [ "${VANDRA_NSH_IOS:-}" = 1 ] && [ "${VANDRA_NSH_NETWORKS:-}" != 1 ]; }; then
  account="test-$(uuidgen)"
  python3 - "$account" <<'PYCODE'
import json, sys
from pathlib import Path
p = Path('.nsh/node.json')
data = json.loads(p.read_text())
data['account'] = sys.argv[1]
p.write_text(json.dumps(data))
PYCODE
fi
if [ "${VANDRA_NSH_GUEST_MANAGE:-}" = 1 ]; then
  python3 - <<'PYCODE'
import json
from pathlib import Path
p = Path('.nsh/node.json')
data = json.loads(p.read_text())
data['guestManage'] = True
p.write_text(json.dumps(data))
PYCODE
fi
if [ "${VANDRA_NSH_NETWORKS:-}" = 1 ] && [ "${VANDRA_NSH_IOS:-}" = 1 ]; then
  sed "s/const capture = false/const capture = $capture/" networks.check.ts > .nsh/node.test.ts
  python3 ios.py test .nsh/node.test.ts "$@"
elif [ "$android" = true ]; then
  # The emulator's loopback is its own; forward the fixture's Node and relay ports to this host's.
  ports=$(python3 -c 'import json, re; d = json.load(open(".nsh/node.json")); print(*sorted({int(p) for p in re.findall(r"//127\.0\.0\.1:(\d+)", d["invite"] + " " + d.get("relay", ""))}))')
  if [ -z "$ports" ]; then
    echo "The synthetic Node published no port on 127.0.0.1" >&2
    exit 1
  fi
  for port in $ports; do
    adb -s "$ANDROID_SERIAL" reverse --no-rebind "tcp:$port" "tcp:$port" >/dev/null
    forwarded="$forwarded $port"
  done
  source=phone.check.ts
  if [ "${VANDRA_NSH_SHARE_MESSAGES:-}" = 1 ]; then source=share-messages.check.ts; fi
  sed -e "s/const capture = false/const capture = $capture/" -e 's/const platform = "macos"/const platform = "android"/' "$source" > .nsh/phone.test.ts
  python3 android.py test .nsh/phone.test.ts "$@"
elif [ "${VANDRA_NSH_IOS:-}" = 1 ]; then
  source=phone.check.ts
  if [ "${VANDRA_NSH_START_REQUEST:-}" = 1 ]; then source=start-request.check.ts; fi
  if [ "${VANDRA_NSH_PHONE_SMOKE:-}" = 1 ]; then source=phone-smoke.check.ts; fi
  if [ "${VANDRA_NSH_SHARE_MESSAGES:-}" = 1 ]; then source=share-messages.check.ts; fi
  sed -e "s/const capture = false/const capture = $capture/" -e 's/const platform = "macos"/const platform = "ios"/' "$source" > .nsh/phone.test.ts
  python3 ios.py test .nsh/phone.test.ts "$@"
else
  source=node.check.ts
  if [ "${VANDRA_NSH_TERMINAL:-}" = 1 ]; then source=terminal.check.ts; fi
  if [ "${VANDRA_NSH_ANONYMOUS:-}" = 1 ]; then source=anonymous.check.ts; fi
  if [ "${VANDRA_NSH_PROJECT:-}" = 1 ]; then source=project.check.ts; fi
  if [ "${VANDRA_NSH_SHARING:-}" = 1 ]; then source=sharing.check.ts; fi
  if [ "${VANDRA_NSH_OWN_CONFIG:-}" = 1 ]; then source=own-configuration.check.ts; fi
  if [ "${VANDRA_NSH_NETWORK_SETTINGS:-}" = 1 ]; then source=network-settings.check.ts; fi
  if [ "${VANDRA_NSH_VOICE:-}" = true ]; then source=voice.check.ts; fi
  if [ "${VANDRA_NSH_SUGGESTIONS:-}" = 1 ]; then source=suggestions.check.ts; fi
  if [ "${VANDRA_NSH_RECOVERY:-}" = true ]; then source=recovery.check.ts; fi
  if [ "${VANDRA_NSH_PROVIDERS:-}" = true ]; then source=providers.check.ts; fi
  if [ "${VANDRA_NSH_PASSWORD:-}" = true ]; then source=password.check.ts; fi
  if [ "${VANDRA_NSH_EDIT:-}" = 1 ]; then source=edit.check.ts; fi
  if [ "${VANDRA_NSH_FOLLOW_UP:-}" = 1 ]; then source=follow-up.check.ts; fi
  if [ "${VANDRA_NSH_MANAGEMENT:-}" = 1 ]; then source=management.check.ts; fi
  if [ "${VANDRA_NSH_SHELL:-}" = 1 ]; then source=shell.check.ts; fi
  if [ "${VANDRA_NSH_WINDOW:-}" = 1 ]; then source=window.check.ts; fi
  if [ "${VANDRA_NSH_NOTICE_PRESS:-}" = true ]; then source=notice-press.check.ts; fi
  if [ "${VANDRA_NSH_STILL_ASKED:-}" = 1 ]; then source=still-asked.check.ts; fi
  if [ "${VANDRA_NSH_SECRET_LOST:-}" = 1 ]; then source=secret-lost.check.ts; fi
  if [ "${VANDRA_NSH_START_REQUEST:-}" = 1 ]; then source=start-request.check.ts; fi
  if [ "${VANDRA_NSH_NETWORKS:-}" = 1 ]; then source=networks.check.ts; fi
  if [ "${VANDRA_NSH_GUEST:-}" = 1 ]; then source=guest.check.ts; fi
  if [ "${VANDRA_NSH_GUEST_MANAGE:-}" = 1 ]; then source=guest-manage.check.ts; fi
  if [ "${VANDRA_NSH_GUEST_MENTIONS:-}" = 1 ]; then source=guest-mentions.check.ts; fi
  if [ "${VANDRA_NSH_PAIR_DEVICE:-}" = true ]; then source=pair-device.check.ts; fi
  if [ "${VANDRA_NSH_RELAY_CODE:-}" = 1 ]; then source=relay-pair.check.ts; fi
  if [ "${VANDRA_NSH_HISTORY_PROFILE:-}" = 1 ]; then source=history-profile.check.ts; fi
  if [ "${VANDRA_NSH_ATTACHMENTS:-}" = 1 ]; then source=attachments.check.ts; fi
  if [ "${VANDRA_NSH_SHARE_MESSAGES:-}" = 1 ]; then source=share-messages.check.ts; fi
  sed -e "s/const capture = false/const capture = $capture/" -e "s/const desktop = false/const desktop = true/" "$source" > .nsh/node.test.ts
  nsh test .nsh/node.test.ts "$@"
fi
if [ "$keychain" = true ]; then
  cp node-reopen.check.ts .nsh/node-reopen.test.ts
  nsh test .nsh/node-reopen.test.ts "$@"
  if security find-generic-password -s "$identity_service" -a "$account" >/dev/null 2>&1; then
    echo "Forgotten test identity remains in Keychain" >&2
    exit 1
  fi
fi
