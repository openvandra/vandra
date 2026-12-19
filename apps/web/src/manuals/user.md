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

### If Claude Code cannot sign in

First check which account handled the request. A local conversation can use
Claude Code's own sign-in or a selected provider. A borrowed run can use the
Exit owner's sign-in. Ask that owner to check the account privately.

An expired or revoked token alone does not establish a suspension. If Claude
Code asks you to sign in again, use its own sign-in flow on the machine
running it. For a configured provider, check that provider's account status.

If Anthropic confirms a suspension, stop retrying with that account. The
account owner can sign in at [claude.ai](https://claude.ai/) and follow
[Anthropic's appeal instructions](https://support.claude.com/en/articles/8241253-safeguards-warnings-and-appeals).
Changing the Exit cannot restore an account. To continue unrelated work,
start a new conversation with another agent you are authorized to use.

Vandra cannot determine why Anthropic restricted an account or quantify the
risk of using a bridge. Before sharing access, check
[Anthropic's rules for Claude Code and credentials](https://code.claude.com/docs/en/legal-and-compliance).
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

## What to check first

| Symptom                        | First check                                                                                                                  |
| ------------------------------ | ---------------------------------------------------------------------------------------------------------------------------- |
| The browser cannot connect     | Keep the Node running and open `http://127.0.0.1:7878` on its computer. Check the terminal for a port conflict.              |
| The phone cannot find the Node | Check LAN access, local network permission and whether the Wi-Fi isolates devices. Try a fresh LAN link to bypass discovery. |
| Pairing expired or was refused | Request a new invitation. Check the new code on both devices.                                                                |
| Your agent is missing          | Run the agent's own command as the Node's OS user. Check its installation, sign-in and the Node's `--agents` selection.      |
| An update is waiting           | Check for active work and pending agent installs. If the app says it manages its own updates, use that app's updater.        |
