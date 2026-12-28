# Your first Vandra conversation

The Linux example was tested with Vandra v0.2.83 and downloads the latest release.
For scripts and MCP clients, see the
[integration manual](integration.md).

A **Node** runs on the computer with your projects and agents. A paired
browser or phone can work with that computer's files through its agents.
Start on the computer itself. You can add a phone later.

## Install and start a Node

Choose the download for your computer from the
[release page](https://github.com/Bowl42/vandra-releases/releases/latest).

- **Mac** (Apple silicon, macOS 14 or later) — open `Vandra.dmg`, install
  Vandra and open it.
- **Windows** — run `Vandra-Setup-amd64.exe` for x64 or
  `Vandra-Setup-arm64.exe` for ARM64 and open Vandra. These installers
  are unsigned.
- **Linux** — extract the archive for your CPU and put `vandra` on your
  PATH. The example below does this for x86-64.

On first launch, choose to start on this computer to create your own
Network. To join an existing Network, get an invitation from **Network → Machines →
Add a machine** on a paired device. Paste it in the new computer's setup
screen and choose **Join**. This adds a Network owner. For a phone or
browser, follow the device pairing steps below.

### Try it on Linux without an agent account

Run this in Bash on an x86-64 computer with curl and tar. It installs a
copy under your home directory and runs a local Node in the foreground
with a simulated agent. Use a trusted network and a machine
with port 7878 free. A new Node serves its web app over plain HTTP on
the LAN by default. After pairing, open **Network → Machines**, choose your machine
and turn off **Local network** if you only need local access.

```bash
(
  set -eu
  test ! -e "$HOME/.local/bin/vandra" || { echo "Vandra already installed"; exit 1; }
  work=$(mktemp -d)
  cd "$work"
  base=https://github.com/Bowl42/vandra-releases/releases/latest/download
  archive=vandra-linux-amd64.tar.gz
  curl -fsSLO "$base/$archive"
  curl -fsSLO "$base/SHA256SUMS"
  sha256sum --check --ignore-missing SHA256SUMS
  tar -xzf "$archive"
  mkdir -p "$HOME/.local/bin" "$HOME/vandra-example"
  install -m 755 vandra "$HOME/.local/bin/vandra"
  rm "$archive" SHA256SUMS vandra
  cd "$HOME"
  rmdir "$work"
  "$HOME/.local/bin/vandra" node --agents fake
)
```

Keep that terminal open. In a second terminal, run
`export PATH="$HOME/.local/bin:$PATH"` to use the commands below.

## Pair a browser or phone

1. Open the local pairing link printed by the Node in a browser on the same
   computer. For another link, run `vandra pair` in the second terminal.
   Each invitation is private, works once and expires after ten minutes.
2. Check that the six digits on the new device match the request on your
   Node or paired device. Approve only a request you started. On the CLI,
   run `vandra pair allow 123456` with the actual digits. To refuse it, use
   `vandra pair deny 123456`.
3. Keep the device paired for ongoing access. When you lose a device,
   revoke it in **Devices & relays** from another paired device.

For a phone on the same trusted network, use the LAN
link from `vandra pair` on the phone, or choose **Invite a device** on the
paired machine and scan its QR code. A link starting with `127.0.0.1`
points back to the phone itself. Check the code as above.

## Connecting from the hosted web app

[app.vandra.live](https://app.vandra.live) can connect directly to a LAN
Node without a relay in browsers that allow local
network access from an HTTPS page.

For automatic LAN discovery, the web page asks a Node on the computer
running your browser which machines it has heard from over multicast
DNS (mDNS). If you have no Node on this device or the network blocks
multicast, you can still try the other machine's private IP address.

1. On a paired device, open **Network → Machines**, choose the machine and check
   **Local network**. Copy its LAN IP address and port.
2. On the other device, enter that address (for example,
   `<LAN-IP>:7878`) in **Pairing link, code or address** and choose
   **Connect**. A bare machine name such as `desk` can take a different
   path even if it resolves to the same IP.
3. Allow local network access for the site if you trust it. Compare and
   approve the pairing code as above. If you previously denied access,
   check the site's permissions in the browser.

If you see **Open … to pair there**, the hosted page could not connect
directly. This can happen in WebKit or when you deny local network
access. On a trusted LAN, open the Node's HTTP page at the address you
copied. For an HTTPS-only setup, use an HTTPS invitation from a Node
with a certificate trusted by the browser. If the devices cannot reach
each other, use an invitation through a relay configured on the Node.

When reporting a failure, include the browser and version, whether you
entered an IP or a name, and whether opening the Node's page worked.
In the browser's Network panel, check `GET /vandra` and the `/ws`
WebSocket separately. Note any mixed-content block, permission denial,
timeout or certificate error. Leave out invitation links, codes and tokens.

## Start a conversation

1. Choose **Add project**, select the machine running the Node and pick a
   folder on that machine. For the Linux example, pick `vandra-example`
   in your home directory.
2. Open the project, choose **New conversation** and select an available
   agent. Send `Hello`. The simulated agent echoes your message.
3. Open the same project on a second paired device and select the
   conversation to continue it. When a real agent asks permission to run a
   command, check the command and working directory before approving.

To use your own agent, install and sign in to it on the Node computer.
After the reply finishes, press Ctrl+C in the first terminal and start
`vandra node --agents auto` from the second. This offers installed agents.
Start a new conversation and choose the one you want.

### Place images in a prompt

In a conversation with an agent that supports inline files, such as
Claude Code or Codex, paste an image at the cursor. Its attachment chip
marks its position in the text. For example, type `Before`, paste the
first image, then type `After` and paste the second. To change an image's
position, remove its chip and paste the image at the new position.

If the composer shows attachments in a separate row, the agent receives
the files together. To make the order clear, attach them in the desired
order and refer to them by filename in your prompt.

### If Claude Code cannot sign in

First check which account handled the request. A local conversation can use
Claude Code's own sign-in or a selected provider. A borrowed run can use the
Exit owner's sign-in. Ask that owner to check the account privately.

If Claude Code asks you to sign in again, use its own sign-in flow on the
machine running it. For a configured provider, check the account status
with that provider. If access is still blocked, stop retrying and ask the
account owner to check for notices from Anthropic.

Anthropic's official terms and policies apply to Anthropic accounts,
including when an account is used through a bridge.

For a Vandra bug report, include the Node and Claude Code versions, whether
the run was local or borrowed, and the error category. Omit account details,
tokens, transcripts and raw logs.

## Settings and updates

Open **Network → Machines** and choose the machine you want to change. Check its
agent availability and update preferences there. **This device** applies
to the client you are using.

Use **Check for updates** on the machine. Read the release notes, let
active conversations finish and select **Update to** followed by the version.
The bulk update action names the components it covers, such as **Update
Vandra and agents**, and shows their count. With automatic checks on, a required
release can install even while agents work. If a foreground Node asks you
to restart it, stop it and run your previous start command again.

## Run a Node in the background

You can install the Node as a per-user background service so it starts at
login and keeps running after you close the desktop app or terminal.
Installing or updating Vandra does **not** switch an existing desktop app
setup to a background service automatically; existing installations keep
their current behavior unless you install the service yourself.

Only one Node can own a data directory at a time. Run `vandra health`
(or `vandra health --dir DIR --json`) to check whether a Node is running in
a directory and whether it was started by a `service`, the desktop `app`,
or a `manual` command.

### macOS (`launchd`)

On macOS, the service runs as a per-user LaunchAgent (`vandra.node`) while
you are signed in to your desktop session. It does not run before login,
while signed out, or while the Mac is asleep.

```bash
vandra service install --agents auto
vandra service status
vandra service start
vandra service stop
vandra service repair
vandra service uninstall
```

- `vandra service install [flags]` installs the LaunchAgent using a subset
  of `vandra node` flags (such as `--dir`, `--listen` and `--agents`; run
  `vandra service install --help` to see supported flags) and starts it.
- `vandra service status [--dir DIR] [--json]` reports whether the service
  is `running`, `stopped`, `not installed`, `disabled`, in a `crash loop`,
  hitting a `port conflict`, or pointing at a `wrong directory`.
- `vandra service start [--dir DIR] [--json]` starts an installed service
  and succeeds cleanly if it is already running.
- `vandra service stop [--dir DIR] [--force] [--json]` stops and unloads
  the service for the current session so macOS will not immediately restart
  it, while keeping the LaunchAgent installed for your next login. If the
  service is running, waiting to be restarted by launchd, or loaded with an
  unrecognized state, `stop` refuses because stopping may interrupt active
  work; confirm and pass `--force` to unload it. If `launchctl` itself
  cannot inspect the service, `stop` reports that error (even with
  `--force`). If the service is loaded and explicitly not running with no
  PID, `stop` unloads it directly.
- `vandra service repair [--dir DIR] [--json]` updates an unmodified Vandra
  LaunchAgent definition when the `vandra` executable path has changed and
  resets the crash-loop counter. It refuses while the service is running
  (run `vandra service stop --force` first), does not modify Node data, and leaves
  broken, modified, legacy, or unrecognized plist files untouched (back
  them up, then run `vandra service uninstall` and `vandra service install`).
  If the service was unloaded, `repair` leaves it stopped; run
  `vandra service start` afterwards.
- `vandra service uninstall` stops and removes the LaunchAgent definition
  while leaving your Node data directory and logs intact.

When the macOS desktop app detects a Vandra LaunchAgent managing the same
data directory, it connects to that background service instead of starting
or stopping its own Node. If the service is stopped or disabled in
**System Settings → Login Items**, the app reports that the service is
unavailable rather than launching a second Node.

### Linux and Windows

On Linux (`systemd --user`, `vandra.service`) and Windows (Task Scheduler,
`\Vandra\Node`), `vandra service install [flags]`, `vandra service status`,
and `vandra service uninstall` are supported. On Linux, run
`loginctl enable-linger <user>` if you want the user service to keep
running without an active login session.

`vandra service start`, `stop` and `repair` are currently implemented only
on macOS. On Linux, run `systemctl --user start vandra.service` or
`systemctl --user stop vandra.service` (or re-run `vandra service install`
to rewrite the unit). On Windows, use `schtasks /Run /TN \Vandra\Node` or
`schtasks /End /TN \Vandra\Node` (or re-run `vandra service install` to
recreate the task).

## What to check first

| Symptom                        | First check                                                                                                                  |
| ------------------------------ | ---------------------------------------------------------------------------------------------------------------------------- |
| The browser cannot connect     | Keep the Node running and open `http://127.0.0.1:7878` on its computer. Check the terminal for a port conflict.              |
| The phone cannot find the Node | Check LAN access, local network permission and whether the Wi-Fi isolates devices. Try a fresh LAN link to bypass discovery. |
| Pairing expired or was refused | Request a new invitation. Check the new code on both devices.                                                                |
| Your agent is missing          | Run the agent's own command as the Node's OS user. Check its installation, sign-in and the Node's `--agents` selection.      |
| An update is waiting           | Check for active work and pending agent installs. If the app says it manages its own updates, use that app's updater.        |
