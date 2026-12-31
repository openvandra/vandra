#!/bin/sh
# release.sh builds a release of Vandra into bin/release/vVERSION and, with
# publish, uploads it as a GitHub release of the public releases repository.
#
#   scripts/release.sh VERSION [--required] build, sign, notarize and check
#   scripts/release.sh VERSION publish   then upload what was built
#
# The Mac app and its disk image are signed with VANDRA_SIGN_IDENTITY
# (default "Developer ID Application"), found with VANDRA_SIGN_KEYCHAIN
# (default vandra-codesign), and notarized with the notarytool keychain
# profile VANDRA_NOTARY_PROFILE. The update manifest is signed with the
# release key kept in the login keychain as the generic password
# vandra-release-key. The Android app is signed with its release key, as
# scripts/build-android.sh finds it. VANDRA_RELEASES names the releases
# repository.
set -eu
cd "$(dirname "$0")/.."

version="${1:-}"
action=build
required=false
if [ "$#" -gt 0 ]; then shift; fi
for arg in "$@"; do
  case "$arg" in
    --required) required=true ;;
    publish) action=publish ;;
    *) echo "release: unknown argument $arg" >&2; exit 2 ;;
  esac
done
repo="${VANDRA_RELEASES:-Bowl42/vandra-releases}"
if ! printf '%s' "$version" | grep -Eq '^[0-9]+[.][0-9]+[.][0-9]+(-test)?$' || [ "$(printf '%s' "$version" | wc -l)" -ne 0 ]; then
  echo "usage: $0 MAJOR.MINOR.PATCH [--required] [publish]" >&2
  exit 2
fi
git fetch origin main:refs/remotes/origin/main
tag="v$version"
destination="bin/release/$tag"
# Keep the snapshot on the destination volume for atomic installation.
mkdir -p bin/release
check=$(mktemp -d bin/release/.stage.XXXXXX)
trap 'rm -rf "$check"' EXIT
chmod 700 "$check"
out="$check/$tag"

checked_handshake() {
  set -- "$@" -dir "$out" -version "$version" -repo "$repo"
  go run ./scripts/releasecheck "$@" -receipt "$check/receipt" >"$check/uploads"
  previous=$(gh release view --repo "$repo" --json tagName --jq .tagName)
  scripts/test-release-handshake.sh "$version" "$out/Vandra.app.zip" \
    "${previous#v}" "${VANDRA_PREVIOUS_ZIP:-bin/release/$previous/Vandra.app.zip}" "$check/receipt"

  # The release directory can change while the browser handshake runs.
  go run ./scripts/releasecheck "$@" -receipt "$check/after" >"$check/after-uploads"
  cmp "$check/receipt" "$check/after"
  cmp "$check/uploads" "$check/after-uploads"
}

if [ "$action" = publish ]; then
  # Nodes would take a test build as the latest release.
  case "$version" in *-test) echo "release: test builds are never published" >&2; exit 1 ;; esac
  # The checker below runs from this tree: it must be the committed one.
  [ -z "$(git status --porcelain)" ] || { echo "release: the tree has uncommitted changes" >&2; exit 1; }
  [ -d "$destination" ] && [ ! -L "$destination" ] || { echo "release: missing release directory" >&2; exit 1; }
  cp -RP "$destination" "$out"
  [ ! -L "$out" ] && [ ! -L "$out/NOTES.md" ] && [ -f "$out/NOTES.md" ] || exit 1
  # The notes are public: nothing of this machine or of a person in them.
  if grep -nE -e "$HOME|/Users/|/home/" -e '[[:alnum:]._%+-]+@[[:alnum:].-]+\.[[:alpha:]]{2,}' \
    -e '(^|[[:space:]])@[[:alnum:]_-]+' -e '([0-9]{1,3}\.){3}[0-9]{1,3}' -e '\.local\b' "$out/NOTES.md" >&2; then
    echo "release: NOTES.md holds what may not be published (see RELEASING.md, Release notes)" >&2
    exit 1
  fi
  checked_handshake
  set --
  while IFS= read -r asset; do
    set -- "$@" "$asset"
  done <"$check/uploads"
  gh release create "$tag" --repo "$repo" --title "Vandra $version" --notes-file "$out/NOTES.md" "$@"
  echo "published $tag at https://github.com/$repo/releases/tag/$tag"
  exit 0
fi
[ "$action" = build ] || { echo "release: unknown action $action" >&2; exit 2; }

[ -z "$(git status --porcelain)" ] || { echo "release: the tree has uncommitted changes" >&2; exit 1; }
[ "$(git rev-parse HEAD)" = "$(git rev-parse origin/main)" ] || { echo "release requires current main" >&2; exit 1; }
source_record=$(go run ./scripts/checkgates -commit HEAD -version "$version")
[ -n "${VANDRA_NOTARY_PROFILE:-}" ] || {
  echo "release: set VANDRA_NOTARY_PROFILE to a notarytool keychain profile" >&2
  echo "  (xcrun notarytool store-credentials NAME --key KEY.p8 --key-id ID --issuer ISSUER)" >&2
  exit 1
}
security find-generic-password -s vandra-release-key >/dev/null 2>&1 ||
  { echo "release: no vandra-release-key in the login keychain" >&2; exit 1; }
command -v 7zz >/dev/null || { echo "release requires 7zz" >&2; exit 1; }
command -v makensis >/dev/null || { echo "release: the Windows installer needs makensis (brew install makensis)" >&2; exit 1; }
# Every Android release shares one key: a debug build could not update it.
[ -f "${VANDRA_ANDROID_KEYSTORE:-$HOME/.config/vandra-signing/android-release.p12}" ] &&
  security find-generic-password -s vandra-android-key-password >/dev/null 2>&1 ||
  { echo "release: no Android release key (see scripts/build-android.sh)" >&2; exit 1; }

export VERSION="$version"
BUILT="$(git log -1 --format=%ct)"
export BUILT
export VANDRA_SIGN_IDENTITY="${VANDRA_SIGN_IDENTITY:-Developer ID Application}"
export VANDRA_SIGN_KEYCHAIN="${VANDRA_SIGN_KEYCHAIN:-vandra-codesign}"

scripts/build-macos.sh
scripts/package-macos.sh
make linux windows-zip windows-app
VANDRA_VERSION="$version" VANDRA_BUILT="$BUILT" scripts/build-android.sh

mkdir "$out"
cp bin/Vandra.dmg bin/Vandra.app.zip bin/linux/vandra-linux-amd64.tar.gz bin/linux/vandra-linux-arm64.tar.gz \
  bin/windows/vandra-windows-amd64.zip bin/windows/vandra-windows-arm64.zip \
  bin/windows/Vandra-Setup-amd64.exe bin/windows/Vandra-Setup-arm64.exe \
  bin/windows/vandra-app-windows-amd64.zip bin/windows/vandra-app-windows-arm64.zip bin/Vandra.apk "$out/"

# Nothing of the machine that built it may ship: no home directory or
# user name in any executable.
ditto -x -k "$out/Vandra.app.zip" "$check/mac"
unzip -q "$out/Vandra.apk" -d "$check/android"
if grep -rlaF -e "$HOME" -e "/Users/$(id -un)/" "$check/android" >&2; then
  echo "release: Vandra.apk holds a path of this machine" >&2
  exit 1
fi
for arch in amd64 arm64; do
  mkdir -p "$check/$arch" "$check/windows-$arch" "$check/app-$arch" &&
    tar -xzf "$out/vandra-linux-$arch.tar.gz" -C "$check/$arch" &&
    unzip -q "$out/vandra-windows-$arch.zip" -d "$check/windows-$arch" &&
    unzip -q "$out/vandra-app-windows-$arch.zip" -d "$check/app-$arch"
done
for f in "$check/mac/Vandra.app/Contents/MacOS/Vandra" "$check/mac/Vandra.app/Contents/Helpers/vandra" \
  "$check/amd64/vandra" "$check/arm64/vandra" "$check/windows-amd64/vandra.exe" "$check/windows-arm64/vandra.exe" \
  "$check/app-amd64/Vandra.exe" "$check/app-amd64/bin/vandra.exe" \
  "$check/app-arm64/Vandra.exe" "$check/app-arm64/bin/vandra.exe" \
  "$out/Vandra-Setup-amd64.exe" "$out/Vandra-Setup-arm64.exe"; do
  # The bytes themselves: strings(1) on macOS passes over some sections,
  # such as a symbol table's debug entries.
  if LC_ALL=C grep -aqF -e "$HOME" -e "/Users/$(id -un)/" "$f"; then
    echo "release: $f holds a path of this machine" >&2
    exit 1
  fi
done

printf '%s\n' "$source_record" >"$out/SOURCE"
checked_handshake -prepare
security find-generic-password -s vandra-release-key -w |
  go run ./scripts/releasesign -version "$version" -built "$BUILT" -required="$required" \
    -notes "https://github.com/$repo/releases/tag/$tag" \
    -base "https://github.com/$repo/releases/download/$tag/" \
    darwin-arm64="$out/Vandra.app.zip" \
    linux-amd64="$out/vandra-linux-amd64.tar.gz" linux-arm64="$out/vandra-linux-arm64.tar.gz" \
    windows-amd64="$out/vandra-windows-amd64.zip" windows-arm64="$out/vandra-windows-arm64.zip" \
    windows-amd64-app="$out/vandra-app-windows-amd64.zip" windows-arm64-app="$out/vandra-app-windows-arm64.zip" \
    android="$out/Vandra.apk" \
    > "$out/stable.json"

cat > "$out/NOTES.md" <<NOTES
Vandra $version.

| | |
|---|---|
| Mac (Apple silicon, macOS 14 or later) | \`Vandra.dmg\` |
| Linux x86-64 | \`vandra-linux-amd64.tar.gz\` |
| Linux ARM64 | \`vandra-linux-arm64.tar.gz\` |
| Windows x64 | \`Vandra-Setup-amd64.exe\` |
| Windows ARM64 | \`Vandra-Setup-arm64.exe\` |
| Windows x64, the command only | \`vandra-windows-amd64.zip\` |
| Windows ARM64, the command only | \`vandra-windows-arm64.zip\` |
| Android 11 or later, ARM64 or ARMv7 | \`Vandra.apk\` |

\`Vandra.app.zip\`, \`vandra-app-windows-*.zip\` and \`stable.json\` are for updates in place; \`SHA256SUMS\` lists every file's digest.
NOTES
(cd "$out" && LC_ALL=C && export LC_ALL && shasum -a 256 SOURCE Vandra* stable.json vandra-* > SHA256SUMS)
security find-generic-password -s vandra-release-key -w |
  go run ./scripts/releasesign -version "$version" -attest "$repo" -dir "$out"
go run ./scripts/installrelease "$out" "$destination"
echo "built $destination; check it, then: $0 $version publish"
