# Vandra native preview

This client uses Native Shell (nsh) on macOS, iPhone and Android. It can pair
with a Vandra Node, open sessions, send messages and handle requests. The
packaged Mac app can also run its own Node. Phones always pair with a Node.

Use a disposable Network while evaluating the preview. Device identity and
session data are local to this installation. Losing the app's storage may
require revoking a device and pairing again. Settings can check for and install
Node updates. To update the native client, build a new copy from source
and quit the old one before replacing it.

## Prepare the workspace

Use a full checkout for the `@vandra/app` workspace package and test fixtures.
Install Git, Python 3, Node.js 24 or newer, pnpm 11.7.0,
Rust with Cargo (edition 2024), and the [nsh CLI](https://nsh.dev) **0.8.1**.
Cargo needs access to crates.io or a populated mirror. The native UI dependency
is [agentui-nsh](https://github.com/openvandra/agentui-nsh) at the exact
Git tag `0.1.43`. Verify the resolved commit in `nsh.lock` before building.

From the repository root, run

```sh
pnpm install --frozen-lockfile --ignore-scripts
cd apps/nsh
```

Stay in this directory for the platform commands below. The launchers prepare
[three pinned nsh crate patches](patches/VANDRA.md) below `.nsh/`. Before
using the CLI directly, run `python3 prepare-nsh-base.py` again whenever
these patches change. Do not copy generated files between platforms.

## Mac

The macOS package replaces Vandra.app. It opens the original local Node
through the bundled helper, using the Node's app device in memory. Quit the
old app before replacing it. The separate NSH preview keeps its own profile.

Use macOS with Xcode and its command line tools, and Go 1.27.5. Select the
full Xcode developer directory and complete its initial setup first.

```sh
sh ./package-macos.sh
open ".nsh/out/Vandra.app"
```

The script builds the Go helper, packages the app, verifies the patched crates,
embeds the helper and checks the ad hoc signatures. This build is for local
use and has no notarization. For UI development, run
`python3 prepare-nsh-base.py` and `nsh run --target macos`. Use the packaged
app to start a Network because the development host lacks the embedded helper.

With a saved local Node, Vandra uses the existing app device. It connects
to a running Node or starts the helper with the original data directory
(`~/Library/Application Support/vandra`) and loopback port 7878. Quitting
stops only the helper the app started. To join a different Network, use
its pairing link.

## iPhone

Use a Mac with Xcode at `/Applications/Xcode.app`, the iOS SDK and a matching
simulator runtime. On Apple silicon, to try the simulator, run

```sh
rustup target add aarch64-apple-ios-sim
python3 ios.py run --target ios-simulator
```

For hardware, use your own registered bundle ID in `nsh.json`, matching
development identity and provisioning profile, and a paired device with
Developer Mode enabled. Keep signing files outside the checkout. For example,
with the signing identity, profile path and device ID in your environment, run

```sh
rustup target add aarch64-apple-ios
python3 ios.py package --target ios --sign "$SIGN_IDENTITY" --profile "$PROFILE"
python3 ios.py run --target ios --device "$DEVICE_ID"
```

The launcher stages an iOS manifest under `.nsh/ios/`. Grant local network
access for discovery or paste an invite. QR scanning requires camera access.
Simulator behavior does not establish device signing, background reconnection
or camera support on a physical phone.

## Android

Install JDK 21, the Android SDK with platform tools, build tools, a platform
and NDK 27.1.12297006. Set `JAVA_HOME` and `ANDROID_HOME` and put `adb` on
PATH. For an ARM64 emulator or development phone with debugging enabled, run

```sh
rustup target add aarch64-linux-android
python3 android.py package
adb devices
python3 android.py run --device "$ANDROID_SERIAL"
```

Set `ANDROID_SERIAL` to the exact serial from `adb devices` before running
the last command. The launcher stages the project under `.nsh/android/` and
requires an explicit device. Backup is disabled to avoid duplicating device
identity. Use HTTPS or WSS for remote addresses. Plain HTTP and WS are
limited to local endpoints. An emulator's loopback belongs to the emulator.

## Checks

From the repository root, run

```sh
pnpm exec biome check apps/nsh
pnpm --filter @vandra/nsh typecheck
pnpm --filter @vandra/nsh test
cd apps/nsh
nsh test --target macos local-onboarding.test.ts
nsh test --target macos page-interactions.test.ts
```

The last two commands need a Mac desktop session. The default test command
includes the patched editor tests and the headless suite. Checks that need
a device, a live fixture or Keychain access are separate.

## Updating the component library

1. Land the library change in [agentui-nsh](https://github.com/openvandra/agentui-nsh)
   after its **CI required** check passes. Record the public merge commit and
   release tag. Verify that the tag resolves to that exact commit.
2. In a fresh checkout of this repository, set the GitHub tag and matching
   exact version in `apps/nsh/nsh.json`. From `apps/nsh`, run
   `python3 prepare-nsh-base.py` and `nsh check` to resolve the dependency.
   Compare the full 40-character commit in `nsh.lock` with the reviewed commit.
   Include the manifest and lock together. Run `python3 -I scripts/ci-nsh-lock.py`
   from the repository root. Never substitute a local path or a branch.
3. The app checks its own extensions, types, formatting and headless scenarios.
   One macOS job checks local onboarding, draft submission and session switching.
   The library owns its Rust workspace, gallery and native component tests.

Changes under `apps/nsh` (including the pin) or `packages/app` trigger native
checks. Go-only and browser-only changes skip them. Changes to a bundled Go
helper can therefore break the app without a native PR failure. The smaller
window group can also miss platform-specific behavior.
Clean packaging runs on relevant pushes to main and on manual **CI** runs.
Run **CI** on the exact release candidate before distribution. This also
checks packaging and helper integration that a PR does not exercise.
