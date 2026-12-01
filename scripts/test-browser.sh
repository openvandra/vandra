#!/bin/sh
# Exercises the Chromium driver and Node browser channels in Docker, with
# synthetic pages and throwaway profiles. No agent or pairing is used.
set -eu
cd "$(dirname "$0")/.."
image=vandra-lan-test
work=$(mktemp -d /tmp/vandra-browser.XXXXXX)
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM
docker build -q -t "$image" test/lan >/dev/null
arch=$(docker version --format '{{.Server.Arch}}')
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c -o "$work/driver.test" ./internal/app/browser
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c -o "$work/app.test" ./internal/app
mkdir -p "$work/browser/chrome"
cat >"$work/browser/chrome/chrome" <<'CHROME'
#!/bin/sh
exec "$(node -e 'process.stdout.write(require("playwright").chromium.executablePath())')" --no-sandbox "$@"
CHROME
chmod +x "$work/browser/chrome/chrome"
docker run --rm --init --ipc=host -v "$work:/checks:ro" \
  -e VANDRA_TEST_BROWSER_DIR=/checks/browser "$image" \
  sh -c '/checks/driver.test -test.v && /checks/app.test -test.v -test.run "TestOnlyDevicesUseTheBrowser|TestADevice|TestAViewer|TestViewers|TestInput|TestReadAhead|TestCursorOvertakes|Test.*Browser|Test.*Page"'
