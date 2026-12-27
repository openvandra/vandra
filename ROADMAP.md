# Roadmap

Vandra is in early development and there is more to do than its maintainers
can finish alone. This page lists what we want next and where help is most
useful. It has no dates, and the order can change.

**How to pick something up.** Comment on the matching issue, or open one if
there is none, and say what you plan to do. For anything marked _design
first_, agree on the approach in the issue before writing much code. See
[CONTRIBUTING.md](CONTRIBUTING.md) for setup, checks and pull requests.

## Principles

These decide most design questions, so check a proposal against them.

- **Your machines, your data.** No required server and no third-party
  account. A relay forwards encrypted streams and cannot read them.
- **The Node is the source of truth.** Clients cache and display. Everything
  a client can do should also work from the CLI and the API.
- **Local first.** Show what the device already has, refresh in the
  background and never block the interface on the network.
- **Never lose or repeat a message.** If the outcome is unknown, say so
  instead of guessing or resending.
- **Clients wait for the Node to confirm.** Approvals, pairing, revocation and
  updates do not pretend to succeed before the Node confirms them.

## Now

### Native client

One native client for macOS, iOS and Android, built on
[agentui-nsh](https://github.com/openvandra/agentui-nsh). New interface work
goes there. The web client stays supported and gets fixes, but few new
features.

The client is being merged into this repository. Until `apps/nsh` is on
`main`, open an issue before starting on it.

- Close the remaining gaps with the current desktop and mobile apps.
- Accessibility: screen reader labels, keyboard navigation and large text.
- Foldables, tablets and small windows.
- Memory use, startup time and scrolling in very long conversations.
- Translations of the interface.
- Windows and Linux builds. _Design first._

### A Node that runs on its own

The desktop apps on macOS and Windows still run the Node as part of
themselves. It should be a background service that keeps working when a
client closes, updates or is removed. `vandra service install` is the starting point.

- Move an existing Mac safely, with a way back. Two Nodes must never use the
  same data directory at once. _Design first._
- Show in every client whether the Node is running. Start and stop it from a
  client on the same machine.
- Update the Node separately from its clients.

### Context and cost

- Keep the size of a model's context window separate from the point where a
  conversation is compacted, consistently for every provider.
- Automatic compaction of long Claude Code sessions while they are idle. This
  is in review. Equivalent support for other agents comes after it.

## Next

### Plugins

- Let a built-in plugin declare its settings once and have clients draw the
  form. Defaults per machine, with overrides per session.
- A settings page for plugins in the native client.
- Translation, so you can write in your language while the agent works in
  another.
- More [agent plugins](examples/agent-plugin/README.md).
- Third-party plugin distribution, signing and isolation. Plugins have no
  sandbox today. _Design first._

### Shared formats and networking

- [agentwire](https://github.com/openvandra/agentwire): one neutral format for
  the transcripts and live events of different coding agents.
- [keywire](https://github.com/openvandra/keywire): let several applications
  share one Network while each keeps its own permissions. _Design first._

## Good places to start

- Reproduce a reported bug and add a failing test.
- Fix intermittent tests. Include how often the test failed before and after.
- Improve the [user manual](apps/web/src/manuals/user.md) or the
  [integration manual](apps/web/src/manuals/integration.md), especially where
  you got stuck.
- Try Vandra on a Linux distribution or Windows version we have not covered
  and report what happened.
- Correct or add interface translations.

## Not planned

- A hosted service that everyone has to use.
- Features for reselling access to a model account or subscription.
- Letting content from an agent or plugin draw approval, password or pairing
  screens. Those always stay part of the client.
