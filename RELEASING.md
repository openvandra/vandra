# Releasing Vandra

A release is built on a maintainer's Mac by `scripts/release.sh` and
published as a GitHub release of the public repository
[`Bowl42/vandra-releases`](https://github.com/Bowl42/vandra-releases), which
holds releases only, no source. Nodes find new releases there and update
themselves; vandra.live links to the same files. Nothing else hosts them.

## What a release is

| File                                                     | For                                                                                        |
| -------------------------------------------------------- | ------------------------------------------------------------------------------------------ |
| `Vandra.dmg`                                             | installing on a Mac (Apple silicon, macOS 14 or later), signed and notarized               |
| `Vandra.app.zip`                                         | Macs updating in place: the same app, signed, notarized and stapled                        |
| `vandra-linux-amd64.tar.gz`, `vandra-linux-arm64.tar.gz` | Linux, each holding the one file `vandra`                                                  |
| `Vandra-Setup-amd64.exe`, `Vandra-Setup-arm64.exe`       | installing the Windows app, for the person who runs it, unsigned                           |
| `vandra-app-windows-amd64.zip`, `…-arm64.zip`            | the Windows app updating in place: `Vandra.exe` and `bin/vandra.exe`                       |
| `vandra-windows-amd64.zip`, `vandra-windows-arm64.zip`   | Windows without the app, each holding the one file `vandra.exe`, unsigned                  |
| `Vandra.apk`                                             | the Android app (Android 11 or later, ARM64 or ARMv7), signed with the Android release key |
| `stable.json`                                            | the update manifest Nodes check                                                            |
| `SHA256SUMS`                                             | digests of all payloads, SOURCE and stable.json                                            |
| `SOURCE`                                                 | version, commit, tree, input digest and acceptance record digest                           |
| `RELEASE.sig`                                            | Ed25519 signature binding SOURCE and SHA256SUMS                                            |
| `NOTES.md`                                               | public release notes, editable after signing                                               |

These names are fixed. Nodes fetch
`https://github.com/Bowl42/vandra-releases/releases/latest/download/stable.json`,
and vandra.live links to `…/releases/latest/download/<name>`; renaming a
file breaks one or the other.

`stable.json` is `{"manifest": base64, "signature": base64}`: the manifest
lists the version, an optional `required` boolean, the build stamp (the commit's time in unix seconds) and,
for each `GOOS-GOARCH` (and the Windows app's `windows-<arch>-app` and
`android`), the file's URL, size and SHA-256; the signature is
Ed25519 over the manifest's bytes with the release key, whose public half is
`selfupdate.ReleaseKey` in `internal/node/selfupdate/release.go`.

## Source acceptance and publishing

Build only from a clean checkout at the newly fetched tip of origin/main.
The release script runs checkgates on that commit. With Exit protection
disabled, no acceptance record is needed. Enabling it requires a separate
approval and a passing multi-platform acceptance run with the switch enabled.

For the enabled tree, the pipeline reads the digest with
`go run ./scripts/checkgates -inputs`. After all required tests pass on
the hosted macOS and Linux configurations and both Docker configurations,
it pipes private JSON evidence into `go run ./scripts/checkgates -generate`.
The evidence supplies Digest, Enabled, Platforms, Versions (claude and codex),
Passed (test numbers mapped to successful run IDs), and Approval (the
approval message ID). Commit only the generated `gates/exit-protection.json`.
It contains hashes of the private identifiers. Keep the original evidence
private.

The record counts only once the release key signs it. With the record
committed, its owner runs, at the repository root,

```sh
security find-generic-password -s vandra-release-key -w | go run ./scripts/releasesign -acceptance
```

which signs `vandra-exit-acceptance-v1`, a newline and the record's bytes
into `gates/exit-protection.sig`, and commits that file. checkgates
refuses an enabled tree whose record is unsigned or signed with another key.

Any change to tracked inputs other than the record, its signature,
Markdown at the root or the root LICENSE requires fresh
acceptance. checkgates refuses code that embeds one of those files.

The release script checks binary stamps before signing and at publish.
It checks the Node in each archive, mounted disk image and extracted
installer against SOURCE. The release signature covers the bytes of
`vandra-release-attest-v1` followed by a newline, SOURCE, another newline
and SHA256SUMS. The public verifier checks both signatures, every asset,
the repository URL and version, main ancestry, tree and acceptance.
Docker images (`deploy/*/Dockerfile`) are not release assets: they are
outside the release gate, RELEASE.sig and the binary stamp checks, and
their builds carry no VCS stamp. Publishing an image would need source
checks of its own first.

Publish only with the release script and separate release approval.
A tag or a manual upload cannot produce a valid update signature.

## Once per Mac

1. **Signing identity.** A Developer ID Application certificate, put in a
   keychain of its own with `scripts/setup-macos-signing.sh` (see its
   header). Builds find it as `VANDRA_SIGN_KEYCHAIN=vandra-codesign`.
2. **Notarization.** A notarytool keychain profile, from an App Store
   Connect team key with the Developer role:

   ```sh
   xcrun notarytool store-credentials vandra-notary \
     --key AuthKey_XXXX.p8 --key-id XXXX --issuer XXXX
   ```

3. **Release key.** The Ed25519 seed, base64, as the generic password
   `vandra-release-key` in the login keychain. It never leaves the keychain:
   `release.sh` pipes it to `scripts/releasesign` on stdin. Check it matches
   the key the Nodes carry: `releasesign` prints the public key it signed
   with, which must equal `selfupdate.ReleaseKey`.
4. **GitHub.** `gh` signed in with permission to create releases in
   `Bowl42/vandra-releases`.
5. **Windows installer.** `makensis`, from `brew install makensis`, and `7zz` from `brew install sevenzip`.
6. **Android NSH build and release key.** Install the toolchain described in
   [the Android build instructions](apps/nsh/README.md#android) and run
   `rustup target add aarch64-linux-android armv7-linux-androideabi`.
   A PKCS12 keystore at
   `~/.config/vandra-signing/android-release.p12` (or
   `VANDRA_ANDROID_KEYSTORE`), mode 600, with its password as the generic
   password `vandra-android-key-password` in the login keychain. Android
   updates an app only with one signed by the same key: lose it and every
   installed app must be removed and installed again, so keep a copy of
   both apart from the Mac. Without it, `make android` signs with the
   machine's debug key, which cannot update a released app.

## Browser handshake gates

Install the frozen workspace dependencies with `pnpm install --frozen-lockfile`
(Node 24 or newer), then run `make test` (which runs
`VANDRA_TEST_REMOTE=1 go test -race ./...`, the broker benchmark, and
`pnpm test`). To run just the frame-bound handshake checks directly, use
`make test-handshake` (or
`VANDRA_TEST_REMOTE=1 go test -race -v -count=1 -run '^TestFrameBound' ./internal/app`)
and require passes for `TestFrameBoundDefaultClient`,
`TestFrameBoundRemote/member` and `TestFrameBoundRemote/guest`. A skip or
missing result fails acceptance.

Keep the latest stable release's `Vandra.app.zip`, `SOURCE`, `SHA256SUMS`
and `RELEASE.sig` together in `bin/release/vVERSION/`, or set
`VANDRA_PREVIOUS_ZIP` to the ZIP in another such directory. The release
script looks up the latest stable tag with `gh` and runs
`scripts/test-release-handshake.sh` on an Apple silicon Mac (`darwin/arm64`)
with Chrome, Go, Node 24 or newer, and npm. The script stages both archives
in an isolated temporary directory, runs
`npm ci --ignore-scripts --no-audit --no-fund`, and executes `node release.mjs`
under macOS `sandbox-exec` with outbound network restricted to localhost and
Unix sockets. Keep test logs private.

Build signs the same private snapshot it checks and installs the complete
signed directory atomically. Publish takes a new private copy, including the
edited notes, and uploads directly from that checked copy.

After `releasecheck -prepare`, the gate uses the checked source and ZIP
digest before signing the manifest. Publish repeats the gate after verifying
the signed release and before uploading. Both runs verify the predecessor's
release signature, both Developer ID signatures, versions and source stamps.
To repeat with two signed releases, run from the checkout root

```sh
scripts/test-release-handshake.sh 0.2.101 bin/release/v0.2.101/Vandra.app.zip \
  0.2.100 bin/release/v0.2.100/Vandra.app.zip
```

Headless Chrome pairs with an isolated fake-agent Node and exchanges a
message in a new session. A second profile pairs with the previous build.
The candidate must reopen that profile at the same origin, retain the
device, network, Node and device count, and exchange messages in the old
and a new session. Version 0.2.100 can persist pairing while offline, so
only for that predecessor the local command creates the session and the
first browser message waits for the upgrade.

## Each release

1. Merge what ships into `main` and make sure `make check` passes.
2. From a clean checkout of that commit:

   ```sh
   VANDRA_NOTARY_PROFILE=vandra-notary scripts/release.sh 0.2.0
   ```

   It builds the Mac app and disk image (signing, notarizing and stapling
   both), builds the Linux packages, the Windows app and command and the
   Android app, refuses to go on if any binary holds a
   path of the build machine, and writes everything to
   `bin/release/v0.2.0/` with `stable.json` and `NOTES.md`. Notarization
   takes a few minutes.

3. Check what was built before anyone can download it:

   ```sh
   cd bin/release/v0.2.0
   spctl -a -t open --context context:primary-signature -v Vandra.dmg   # accepted, Notarized Developer ID
   xcrun stapler validate Vandra.dmg
   shasum -a 256 -c SHA256SUMS
   ```

   Edit `NOTES.md` to say what changed, following [Release notes](#release-notes);
   it becomes the release's public text.

4. Publish:

   ```sh
   scripts/release.sh 0.2.0 publish
   ```

   The release is public at once, and it becomes the latest release, so
   every Node offers it within a day (or at once on "Check for updates").

5. Tag the commit in this repository, `git tag v0.2.0 && git push origin v0.2.0`.

Versions only go up. A Node offers a release whose build stamp is newer than
its own, so release from a commit newer than the last release's.

## Release notes

`NOTES.md` is published as is, to anyone, in a public repository. It says
what the release does for someone using Vandra, and nothing else:

- **Only what changed, as a user sees it:** new features, changes in
  behaviour, bug fixes, known problems, and steps a user must take (such as
  reinstalling the Linux service). Plain and short, in English.
- **Never where the work came from:** no person, customer, company or team
  who asked for something or reported a bug; no names, handles, emails or
  `@mentions`; no issue, ticket, chat or document links or numbers from
  anywhere private; no internal plans, milestones or reasons.
- **Never anything of a machine:** no paths, host or machine names, IP
  addresses, network names, account or key IDs, logs or screenshots of a
  real setup.
- **Not copied from commits or notes:** write it fresh from what changed;
  commit messages and notes may hold what must not ship.

`release.sh publish` refuses notes holding a path of this machine, an
email address, an `@mention`, an IP address or a `.local` host name, but
reading the notes is still the release's last step.

## How Nodes update

Linux and macOS Nodes run `update-trial` before replacing the installed build.
Hotfixes branched from code predating this command lack it and fail that check.
Build hotfixes from a revision that includes the command. Windows keeps its
previous installation flow pending native startup and timeout cleanup tests.
A release refused for the Node's own start options stays refused after they
change, until someone installs it again by hand or a newer one is published.

- A Node checks `stable.json` a minute after it starts and then daily,
  unless "Check automatically" is off in its settings. It sends nothing but
  the request. A build without a stamp (a local `go build`) never offers
  updates.
- Ordinary releases install when someone asks, from any device of the
  Network, and refuse while agent turns run unless asked again to go ahead.
  "Update all" on a client asks each Node it reaches, one after another,
  to install its available release, the Node it connects through last;
  each Node fetches and verifies its own release. An offline Node is not
  asked.
- A signed manifest with `"required": true` installs without a client
  request when a check finds a newer build and automatic checks are on
  (the default). This also applies to the first check after startup, so an
  offline Node catches up after returning. Required releases may interrupt
  agent turns. The Node logs and audits the install as initiated by itself.
  It verifies the manifest again before installing, including that it is
  still required, then applies every normal download and platform check.
  Development builds never install updates.
- Before installing it checks the manifest's signature and the file's size
  and SHA-256. On a Mac it also checks the new app is signed by a
  certificate Apple issued to the running app's team, then swaps the bundle;
  the app notices and relaunches. On Linux it replaces the executable and,
  under the systemd service, exits for systemd to restart it; otherwise it
  asks to be restarted. On Windows it moves the running `vandra.exe` aside,
  which the next start removes, and puts the new one in its place; under
  the logon task `vandra service install` makes, `vandra service run`
  starts it again at once. The Windows app's Node (`bin\vandra.exe` beside
  `Vandra.exe`) takes the manifest's `windows-<arch>-app` file instead and
  replaces both; the app notices and relaunches.

To build a required release, use:

```sh
VANDRA_NOTARY_PROFILE=vandra-notary scripts/release.sh 0.2.0 --required
```

The flag is passed to `releasesign -required` and covered by the manifest's
Ed25519 signature. Publish the already built files with the usual
`scripts/release.sh 0.2.0 publish`; publishing never changes the manifest.
Nodes must already run a release supporting required updates for this flag
to take effect. Ship that support before a release changing the wire protocol.

Unattended installation and restart need a running macOS or Windows app,
the marked systemd service, or the Windows scheduled-task supervisor.
A standalone command still needs a manual restart; older unmarked systemd
units need reinstallation as described below. The Android NSH client uses
`org.openvandra.vandra`. The previous WebView client (`dev.vandra.android`)
checks for its own package name and cannot install this APK as an update.
Install `Vandra.apk` from the release, open the new app and pair once.
The two apps can coexist. Install subsequent APKs over the NSH client
using the same application ID and signing key.

The web client is embedded in each Node and changes when that Node restarts
on the new executable. A separately hosted page must be deployed separately;
updating Nodes does not deploy it. Loaded HTTP(S) pages check their own
origin's HTML every minute, on returning online and on visibility changes.
They reload when the module entry changes and no typed input or open dialog
would be lost. A page left with unsent input will wait.

## If the release key is lost or leaks

Nodes trust only the key built into them, so a new key needs a release
signed with the old one that carries the new public key. If the old key is
lost, installed Nodes can no longer update themselves; their users must
download a new release by hand. If it leaks, publish such a release at once
and keep the new seed apart from the old.

## Testing an update before a release

Automated install tests generate a throwaway Ed25519 key, serve the manifest
and synthetic archive from a local TLS test server, and set the test Updater's
key, HTTP client and executable path explicitly. They install only into a
temporary directory. This needs neither the real release key nor publication;
never read the maintainer's release key for automated tests.

`VANDRA_UPDATE_MANIFEST` replaces the manifest URL. Signatures are still
checked against the built-in key, so a test release must be signed with the
release key. To try a real update without any Node seeing it:

1. From a clean checkout newer than the last release, build a test version:
   `VANDRA_NOTARY_PROFILE=vandra-notary scripts/release.sh 0.2.0-test`.
2. Upload only what a Mac needs, as a prerelease, which never becomes the
   latest release. `scripts/release.sh VERSION publish` refuses a test
   version, which Nodes would take as the latest release:

   ```sh
   cd bin/release/v0.2.0-test
   gh release create v0.2.0-test --repo Bowl42/vandra-releases --prerelease \
     --title "Test release (temporary)" --notes "Temporary." Vandra.app.zip stable.json
   ```

3. Unpack the last real release's `Vandra.app.zip` into a scratch folder and
   run its Node there, on a state directory and port of its own, so it
   touches nothing of the Vandra in use:

   ```sh
   VANDRA_UPDATE_MANIFEST=https://github.com/Bowl42/vandra-releases/releases/download/v0.2.0-test/stable.json \
     /tmp/upd/Vandra.app/Contents/Helpers/vandra node --dir /tmp/upd/state --listen 127.0.0.1:7992
   ```

   Pair a browser with the link it prints (`vandra pair allow --dir
/tmp/upd/state CODE`), open the machine's settings, check for updates and
   update. Run this way, outside the app, the Node installs and then asks to
   be restarted; inside the app, the app relaunches by itself. After a
   restart it reports the test version and is up to date.

4. Delete the test release and its tag:
   `gh release delete v0.2.0-test --repo Bowl42/vandra-releases --yes --cleanup-tag`.

Don't open a second Vandra app to test: apps share one state directory.

### On a Network of its own

`scripts/test-network.sh` keeps a separate Network on other machines, running
the signed packages of published releases, to take an update there first and
only then on the Nodes in use. Name the machines as `ssh` knows them, a Linux
one first; a Mac that has a Vandra of its own is named `mac-node=HOST` and runs
only the command there:

```sh
export VANDRA_TEST_NETWORK="linux=HOST mac=HOST"
scripts/test-network.sh up 0.2.0         # install, start and join them
scripts/test-network.sh upgrade 0.2.1    # through the Nodes' own updates
scripts/test-network.sh watch 10         # nothing may change for 10 minutes
scripts/test-network.sh rollback 0.2.0   # put the older packages back
scripts/test-network.sh down             # stop it and delete its directories
```

It needs `gh`, `jq` and OpenSSL 3 here (macOS's own `openssl` is LibreSSL and
cannot check the signatures), `jq` on the machines, and someone signed in at
the screen of a `mac=` one, as the user `ssh` signs in as. A machine keeps the
kind it was set up as: named as another, every command refuses before
touching any of them.

`upgrade` and `rollback` fail unless each Node then runs the official build
and still has its Network, Nodes, devices, session and replies. `watch` fails
where a Node is stopped or cannot be reached. Only the fake agent is offered,
and no Node there signs in to anything. The Nodes are told of the one release
named, not of the latest, also after a rollback. Run again on a Node that has
the version already, either says that there is nothing to compare with.

`rollback` goes on where an update broke something: a Node that is stopped, or
has lost its session, is rolled back too, with nothing to compare with, which
it says. It fails at the end where the session is still missing. A Node that
runs but does not answer cannot say whether a turn is running, so `rollback`
stops there, after up to two minutes; `rollback 0.2.0 --unanswered` ends that
Node, with any turn in it, and goes on. An `upgrade` of a `mac-node=` cut off
between installing and restarting refuses to run again: `rollback` undoes it.

`down` deletes `~/vandra-test-network` and nothing else. What the app keeps
under its bundle id in `~/Library`, and in the login keychain, is any
Vandra's on that Mac: `down` names what it finds and leaves it, and the next
`up` there refuses until someone has removed it.

The script as it is now has run only in containers, against real Linux Nodes
and a stand-in for the Mac app. It has not been tried with:

- a real Mac: starting the app, the app's own update, the check for someone at
  the screen and the signature checks;
- a real `mac-node=`: `upgrade` and `rollback`;
- an `ssh` connection or a download that really breaks off;
- `mark` on a real machine;
- `rollback --unanswered` on a Mac app that hangs.

## Linux service

A Node exits for systemd to restart it only under a unit that marks it as
the service (`VANDRA_SERVICE=systemd`). Units installed before 0.1.0 lack
the mark; run `vandra service install` again on those machines, or the
Node asks to be restarted by hand after each update.

## Native macOS acceptance

Actions do not schedule macOS runners; existing Windows jobs remain unchanged.
Before distributing a release, check out the
exact release candidate on a native Apple Silicon macOS machine with Xcode command-line tools,
the Go version from `go.mod`, Node 26, pnpm 11.7.0 and Rust 1.101.0 installed.
Run `bash scripts/verify-macos-release.sh` from a graphical login session.
It retains the original five filesystem alias assertions, RAM disk ownership
checks, and all 32 NSH onboarding, draft submission and session switching cases.
Alias skips fail acceptance. Keep the complete NSH output and verify all 32 cases
execute without skips before release. Clipboard/file paste, composition input
and macOS host interactions require this native acceptance; Linux headless and
experimental GTK results do not establish their macOS behavior.

Daily required CI still enforces Linux business/security/headless tests, Darwin
guest portable Go and data-volume assertions, Swift, and Linux-hosted packaging
under their existing trigger conditions. Native-only acceptance is not a daily
merge gate. The manual NSH migration probe records GTK portability separately;
its skipped or unsupported assertions are not successful release coverage.
