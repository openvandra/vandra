#!/bin/sh
# Build the NSH client with the permanent Vandra application ID.
set -eu
cd "$(dirname "$0")/.."
export JAVA_HOME="${JAVA_HOME:-/opt/homebrew/opt/openjdk@21}"
export ANDROID_HOME="${ANDROID_HOME:-$HOME/Library/Android/sdk}"
export PATH="$JAVA_HOME/bin:$ANDROID_HOME/platform-tools:$PATH"
version="${VANDRA_VERSION:-$(git rev-parse --short=8 HEAD)}"
built="${VANDRA_BUILT:-$(git log -1 --format=%ct)}"
keystore="${VANDRA_ANDROID_KEYSTORE:-$HOME/.config/vandra-signing/android-release.p12}"
tools=$(ls -d "$ANDROID_HOME"/build-tools/*/ | tail -1)
mkdir -p bin
stage=$(mktemp -d "$PWD/bin/.android.XXXXXX")
trap 'rm -rf "$stage"' EXIT

# Cargo splits plain RUSTFLAGS at spaces, including spaces in a checkout path.
CARGO_ENCODED_RUSTFLAGS=$(python3 - <<'PYTHON'
import os

separator = "\x1f"
flags = os.environ.get("CARGO_ENCODED_RUSTFLAGS")
args = flags.split(separator) if flags else os.environ.get("RUSTFLAGS", "").split()
args.extend([f"--remap-path-prefix={os.environ['HOME']}=/build/home",
             f"--remap-path-prefix={os.getcwd()}=/build/vandra"])
print(separator.join(args))
PYTHON
)
export CARGO_ENCODED_RUSTFLAGS
python3 apps/nsh/android.py package --name Vandra --id org.openvandra.vandra \
  --app-version "$version" --build "$built" --out "$stage"
apk="$stage/Vandra.apk"
if [ -f "$keystore" ] && security find-generic-password -s vandra-android-key-password >/dev/null 2>&1; then
  # Only apksigner receives the password, never the build or its dependencies.
  KS_PASS="$(security find-generic-password -s vandra-android-key-password -w)" \
    "${tools}apksigner" sign --ks "$keystore" --ks-pass env:KS_PASS \
    --v1-signing-enabled false --v2-signing-enabled true --v3-signing-enabled true \
    --out "$stage/signed.apk" "$apk"
  apk="$stage/signed.apk"
elif [ -n "${VANDRA_VERSION:-}" ]; then
  echo 'Missing Android release key' >&2
  exit 1
fi
"${tools}apksigner" verify "$apk"
"${tools}aapt" dump badging "$apk" > "$stage/badging"
grep -F "package: name='org.openvandra.vandra' versionCode='$built' versionName='$version'" "$stage/badging"
if grep -q '^application-debuggable' "$stage/badging"; then
  echo 'Refusing a debuggable Android package' >&2
  exit 1
fi
mv "$apk" bin/Vandra.apk
