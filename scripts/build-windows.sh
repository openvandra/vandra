#!/bin/sh
# build-windows.sh builds the Windows app for x64 and ARM64, each as
#   bin/windows/Vandra-Setup-<arch>.exe   the installer, for a first install
#   bin/windows/vandra-app-windows-<arch>.zip  Vandra.exe and bin/vandra.exe,
#                                              for the app's Node to update both
# The app is Vandra.exe, a window on the Node it runs: bin\vandra.exe, the
# command built as make builds it, with the web client embedded, and web\,
# the app's own copy of the web client for the first launch. Make passes
# VERSION and BUILT; the installer needs makensis (brew install makensis).
set -eu
cd "$(dirname "$0")/.."

version="${VERSION:-}"
built="${BUILT:-$(git log -1 --format=%ct)}"
# Windows numbers a file's version; a build that names none is 0.0.0.
numbers="$(printf '%s' "$version" | sed -n 's/^\([0-9]*\.[0-9]*\.[0-9]*\).*/\1/p')"
numbers="${numbers:-0.0.0}"
ldflags="-s -w -X main.version=$version -X main.built=$built"

work="$(mktemp -d "${TMPDIR:-/tmp}/vandra-windows.XXXXXX")"
trap 'rm -rf "$work"; rm -f apps/windows/rsrc_windows_*.syso' EXIT

# Its icon, manifest (DPI awareness) and version, as resources.
(cd apps/windows && go run github.com/tc-hib/go-winres@v0.3.3 make --in winres.json \
  --out rsrc --arch amd64,arm64 --product-version "$numbers" --file-version "$numbers")
sips -s format ico internal/webui/dist/icon-512.png --resampleHeightWidth 256 256 \
  --out "$work/Vandra.ico" >/dev/null

mkdir -p bin/windows
for arch in amd64 arm64; do
  app="$work/$arch"
  mkdir -p "$app/bin"
  CGO_ENABLED=0 GOOS=windows GOARCH=$arch go build -trimpath -tags webui,relayworker \
    -ldflags "$ldflags" -o "$app/bin/vandra.exe" ./cmd/vandra
  CGO_ENABLED=0 GOOS=windows GOARCH=$arch go build -trimpath \
    -ldflags "-s -w -H windowsgui" -o "$app/Vandra.exe" ./apps/windows
  cp -R internal/webui/dist "$app/web"

  zip="bin/windows/vandra-app-windows-$arch.zip"
  rm -f "$zip"
  (cd "$app" && zip -q -X "$OLDPWD/$zip" Vandra.exe bin/vandra.exe)
  echo "built $zip"

  setup="bin/windows/Vandra-Setup-$arch.exe"
  # makensis aborts (std::bad_alloc) where the locale is not UTF-8, as
  # in a shell with LANG unset.
  LC_ALL=en_US.UTF-8 makensis -V2 -DVERSION="$numbers" -DARCH="$arch" -DSRC="$app" -DICON="$work/Vandra.ico" \
    -DOUT="$PWD/$setup" apps/windows/installer.nsi
  echo "built $setup"
done
