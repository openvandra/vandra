# Vandra

Your agents. Your machines. Any device.

Vandra is a self-hosted workspace for the coding agents you already use
(Claude Code, Codex, pi). Agents run on your own machines; you watch and
drive them from any device, anywhere. No required server, no third-party account.

Status: early development. See the [roadmap](ROADMAP.md) for what is next
and where you can help.

## Quick start

Install a published build and start your first conversation with the
[user manual](apps/web/src/manuals/user.md).

To run from source instead, install the
[prerequisites](CONTRIBUTING.md#prerequisites) and start a Node with a
simulated agent, which needs no account:

```sh
pnpm install --frozen-lockfile
make vandra
bin/vandra node --agents fake
```

Use `--agents auto` to offer the agents installed on your machine.

The [native client preview](apps/nsh/README.md) runs on macOS, iPhone and
Android. See the guide to build it from source and pair with a Node.

## Working from the command line

You can list sessions, start conversations, send messages with files, read
history, interrupt work, answer approvals and questions, and archive sessions
directly against this machine's running Node through its local control socket
(the same device identity and permissions as `vandra call`):

```sh
vandra session list
vandra session new --agent claude --cwd /path/to/repo "Summarize the open issues"
echo "Run the unit tests" | vandra session send --file report.txt <session-id> -
vandra session read --limit 40 <session-id>
vandra session cancel <session-id>
vandra session archive <session-id>
```

`vandra session read` reads bounded conversation summaries through `session.read`
and marks truncated entries in both human output and `--json` (truncation is
inferred from the Node's summary tail marker, so a message ending literally
with that same marker is also flagged as truncated).

Pending tool approvals and agent questions are inspected in full and answered
one at a time (there is no approve-all option, and requests with truncated tool
input may only be rejected):

```sh
vandra requests
vandra requests show <request-id>
vandra requests answer --option allow <request-id>
vandra requests answer --answer q1="Option A" <request-id>
```

Every command accepts `--json` for stable JSON output and strips terminal
control characters from displayed text. Mutating commands accept `--op OP` (or
draw and print one before sending). The Node deduplicates retries with the same
`--op` only under the same CLI device identity and within its retention window.
If a command times out or loses its connection after sending, Vandra reports an
uncertain outcome instead of auto-resending; check state with `vandra session
read` or `vandra requests` before taking further action.

Exit codes:

| Code | Meaning                                                           |
| ---- | ----------------------------------------------------------------- |
| `0`  | Success                                                           |
| `1`  | Failure or refusal from the Node                                  |
| `2`  | Invalid arguments or usage                                        |
| `5`  | Outcome uncertain after timeout or disconnect (check state first) |

## Adding your own agent

An agent Vandra does not ship joins as a plugin, a program of its own in any
language. [Writing an agent plugin](examples/agent-plugin/README.md) starts
from a small working one. A plugin has no sandbox and inherits the Node's
environment: add only programs you trust.

## Updating Nodes

Use the desktop client once to upgrade older Nodes to a build supporting
CLI and API updates. The CLI talks to the running Node in your account's
directory. Use `--dir DIR` to select another local Node.

```sh
vandra update --all --dry-run --json
vandra update
vandra update --node studio --wait 5m
vandra update --all
```

Only owner Nodes in the same Network participate. A borrowed Exit belongs
to its lender's Network. It cannot be updated through the borrower's token,
App or CLI. Each target verifies the signed release and its own platform
package. The CLI installs serially, local last, and verifies the running
build after reconnecting. A manually started Node may need a manual restart.

The CLI preflights the entire batch. Without a wait, a busy Node needing
an update blocks `--all` before any installation. A current Node with active
turns does not block it. A dry run reports busy sessions without installing.
Use `--wait 5m` to wait up to five minutes per Node. Only choose
`--update-anyway` if you accept cancelling agent installations and
interrupting active turns on the selected Nodes, as with **Update anyway** in the App. A borrowed run that cannot
drain in time still stops the update.

### HTTP and MCP

Create a **Manage** token scoped to one Node or the Network. A Node token
can check or install only on its Node. Updating all requires Network scope.
Read, Message, Control, project and session tokens cannot update Nodes.

Send a bearer-authenticated POST to `/mcp`. For example, to check one
Node without installing, use the following JSON-RPC message.

```json
{
  "jsonrpc": "2.0",
  "id": 1,
  "method": "tools/call",
  "params": {
    "name": "node_checkUpdate",
    "arguments": { "node": "studio", "operationId": "check-001" }
  }
}
```

| MCP tool             | HTTP POST                 | Example arguments                               |
| -------------------- | ------------------------- | ----------------------------------------------- |
| `node_checkUpdate`   | `/api/node.checkUpdate`   | `{"operationId":"check-001","node":"studio"}`   |
| `node_installUpdate` | `/api/node.installUpdate` | `{"operationId":"install-001","node":"studio"}` |
| `node_updateAll`     | `/api/node.updateAll`     | `{"operationId":"fleet-001"}`                   |

Omit `node` to use the token's Node or the receiving Node. Use a fresh
`operationId` for each operation. Retry at the same endpoint with the same
token, ID and arguments to retrieve the recorded outcome. A new check
needs a new ID. Installation replies report acceptance. Check the running
version after reconnecting. The App and API submit updates for eligible
Nodes, entry last, and report individual refusals. Inspect each batch
result. To confirm interruption after a refusal, retry the affected Node
with a new ID and `"force":true`. Force can cancel agent installations
and interrupt turns on every selected Node.

## Auto-compact

In **Plugins → Auto-compact → This machine**, add rules for the sessions
on a Node. Each row takes an agent ID, a model ID and either a fixed token
count or a percentage of the context window. Use `*` for any agent or model.
For example, these rows set a shared default and two exceptions.

| Agent    | Model  | Threshold |
| -------- | ------ | --------- |
| `*`      | `*`    | `60%`     |
| `claude` | `*`    | `120000`  |
| `claude` | `opus` | `75%`     |

The Node checks a session override first, then an exact pair, an agent
rule, a model rule and finally `*/*`. Row order does not matter. Match the
selected model ID exactly. When the session uses the agent default, the
Node can match the reported model at turn end. A zero disables Vandra's
attempt for that match. The Node accepts up to 64 unique rows, 4,096 bytes
in total. `compactRules` stores the example as
`*/*=60%, claude/*=120000, claude/opus=75%`.

The shipped `inproc/1` plugin declares its category, icon and localized
help in `presentation`. Its `config` schema describes the table columns,
separators and initial values. NSH renders the table with the shared
settings form. The Node binds `contributes.compact_policy` to the declared
threshold, rules and priority fields and checks the plugin's enabled state
before running the policy. The Node owns session state and queue admission.

Explicit limits accept 0 to 1,000,000 tokens or 1% to 100%. Percentages
round up and wait for a known window. The provider's declared capacity
wins over a model lookup or measurement. Unmatched sessions use the Node
threshold. Its factory default is the smaller of 300,000 tokens and 70%
of a known window. Explicit thresholds take effect as entered.

The Node measures the main context after a successful turn. A long tool
loop can exhaust the window before the next check. Choose a threshold
that leaves space for the next turn and the summary.

With a Manage token for the whole Node, read or change the default.

```sh
vandra compact-policy
vandra compact-policy --threshold 350000
```

With Control access, change one session or restore inheritance.
Use `--threshold off` to skip automatic attempts. The positional
`on` and `off` settings control urgent queue promotion separately.

```sh
vandra compact-policy --session SESSION --threshold 250000
vandra compact-policy --session SESSION --threshold inherit
```

Read access suffices to inspect the policy and recent attempts. Pass
`--page N` with the returned `previousPage` to see older records. A missing
token count means the agent supplied no measurement. The recorded
threshold is the Node's effective target in tokens.

```sh
vandra compact-policy --session SESSION
```

Queued work runs first. A failed attempt or a summary still above the
threshold suppresses further attempts until a fresh measurement falls
below it. A native compaction during a tool loop suppresses the
idle attempt for that turn. Manual compaction remains available.

### Agent behavior

Upgrade the Node and its agent plugins together. The `auto-compact`
capability lets the Node schedule the agent's existing compact command.
Disable the plugin to return control to the agents.

- Claude Code launches with automatic and idle compaction disabled.
  `/compact` remains available. Provider capacity still bounds the launch.
- pi cancels automatic attempts through its per-turn extension and permits
  manual and Node commands.
- Codex and agy-acp accept Node commands but retain native triggers. Vandra asks
  Codex to defer earlier user thresholds when opening a thread. Codex
  0.163.0 caps that setting at 90% of the model window. Already loaded
  threads may retain their previous setting.
  agy-acp needs a reported context measurement. Its cumulative usage across
  a turn cannot determine context occupancy.
- Agents without this capability and native terminal sessions skip the policy.

### Claude Code process changes

The Node checks changes at the next turn end, even during a running
turn. The native setting changes on the next safe launch. An active
process keeps its settings while it has background tasks, scheduled
wakeups or a schedule awaiting confirmation. An inherited process or
one that just finished a background task gets a quiet period to receive
a delayed completion notification. Ordinary turns can still restart
immediately. If the old window exceeds the new capacity or an older
process cannot confirm it fits, messages wait for a safe restart.
A change alone never wakes a session.

If the login or endpoint changes, or an older holder cannot confirm the
identity, pending messages stay queued while the earlier work runs.
After two minutes of inconclusive checks the queue pauses with
`earlier_work`. Check the provider and the running work before resuming
the queue. Stopping the process can discard pending wakeups.

## Claude Code auto memory

Claude Code sessions in the same project share a memory directory. To keep
one session from automatically using that directory, open **More → Advanced**
in the conversation and choose **Off**. Other sessions keep their settings.

For Claude Code chat sessions, set `claude_auto_memory` with the MCP tools
`session_create` and `session_update` and read it with `session_list`. The
HTTP API methods are `session.create`, `session.update` and `session.list`.
Tokens need control access to change the setting. Guests cannot change it,
even with manage access.

| Value     | Effect from the next turn                                             |
| --------- | --------------------------------------------------------------------- |
| `default` | Inherit Claude Code settings and environment.                         |
| `on`      | Set `autoMemoryEnabled` to true and clear the inherited disable flag. |
| `off`     | Set `autoMemoryEnabled` to false and set the disable flag.            |

Omitting the field keeps the current value on update and inherits the
source value on copy. Pass `default` to reset it. Vandra lets the current
turn finish and resumes the conversation with the new setting next turn.
This does not erase earlier context.

The menu requires a Node and Claude plugin that advertise support. Older
Nodes can silently ignore unknown fields. When forwarding an explicit
setting, Vandra checks the target's support first and refuses the request
if it cannot confirm support.

### Reading shared instructions with auto memory off

Claude Code has one switch for automatic reads and writes. In our tests,
`off` stopped automatic loading of `MEMORY.md`. To provide shared instructions,
the project owner can explicitly import a file in the project's `CLAUDE.md`.
For example, `@memory/MEMORY.md` works for a file inside the project.

Claude Code normally stores memory outside the project. Its
[external import instructions](https://code.claude.com/docs/en/memory)
require approval in an interactive terminal in that project first. We
verified that noninteractive sessions skipped unapproved external imports.
We did not test loading after approval. Vandra leaves instruction files alone.

**Off does not restrict file tools.** An authorized tool can still write
to the memory directory. Also, `on` clears the disable flag inherited from
the parent process, but a user setting under `env` can set it again.
See the [Claude Code test notes](test/bridge/claude-memory.md) for measured
results and limits.

## Manuals

- [User manual](apps/web/src/manuals/user.md) — run a Node, pair a device and start a conversation.
- [Integration manual](apps/web/src/manuals/integration.md) — choose token permissions and connect a script or MCP client.

## Claude Code web access

If model calls work but WebFetch reports a verification error or HTTP 403,
check the proxy settings of the Claude Code process on the requesting
Node first. Even when you borrow a model through an Exit, the Exit
forwards tool calls to the requester, where WebFetch runs. A model
gateway or provider handles model requests. Claude Code can still contact
`api.anthropic.com` separately to check a domain.

Vandra passes through `HTTPS_PROXY`, `HTTP_PROXY`, `ALL_PROXY` and
`NO_PROXY`. When the Claude Code engine runs with user settings disabled,
Vandra also reads missing proxy variables from the `env` section of
`~/.claude/settings.json` (or `$CLAUDE_CONFIG_DIR/settings.json`).
An existing process variable takes precedence, even with different casing.

A desktop app or service may have a different environment from your shell.
Check that the process has the intended proxy and that `NO_PROXY` matches
your network policy. After changing the launch environment, restart the
requesting Node and try a fresh session. If the failure persists,
compare with standalone Claude Code on the same machine. Report the OS,
versions, launch method and whether both attempts failed. Omit proxy
addresses, credentials and environment dumps.

## Running a relay

When a Node and a device cannot reach each other directly, they can meet at
a relay. A relay admits only members of a Network, and devices with an
invite only to pair with the Node that made it, and forwards their
end-to-end encrypted streams; it cannot read them.

On a host with Docker, a public IP, and DNS for your relay's name:

```sh
cd deploy/relay
cp .env.example .env    # set RELAY_DOMAIN and RELAY_PAGE
docker compose up -d
```

Caddy obtains a certificate for `RELAY_DOMAIN` and forwards to `vandra relay`,
which keeps its key in a volume. `https://RELAY_DOMAIN/healthz` reports
whether the relay is up, its version and how many sessions are connected.

Then point each Node at it:

```sh
vandra node --relay wss://relay.example.com/
```

`--relay` is repeatable (up to three relays) and also accepted by
`vandra service install`. Without Docker, `vandra relay --tls-cert FILE
--tls-key FILE` serves TLS itself.

The relay serves no web page. The web client is static files: build it
with `VITE_RELAY=wss://relay.example.com/ pnpm --filter @vandra/web build`
and put `internal/webui/dist` on any static host. Set `RELAY_PAGE` to its
address: a Node registered at the relay links phones to that page, and
only that page and the official web app, https://app.vandra.live, may
look up Nodes at the relay. Whoever serves the web
client can read everything in the browsers that load it, so serve it
yourself or use one you trust. To serve both on one domain, route the
relay's WebSocket, `/nearby`, `/reach` and `/healthz` to it in your
reverse proxy and everything else to the files.

## Exits on a Node

A Node lends through a separate Exit process with its own identity, Network,
listener and grants. Guests cannot reach the Node through it. The process
uses its own agent plugins and may lend the person’s existing sign-ins.

When a session uses local tools through an Exit, the requesting Node
shares its operating system with the Exit so the model can choose the
right command syntax. Strict Exit privacy omits this platform note.

Each Node can turn Exits off in its machine settings. It then neither lends
nor uses cross-Network Exits; retained grants resume when it turns them back
on. `vandra node --exit=false` fixes Exits off for that run; `--exit=true`
fixes them on. Without the flag, Exits start on until changed in settings.
The same flag is accepted by `vandra service install`.

Exits lend Claude Code and Codex. On macOS and Linux, when an Exit can set up
its private memory storage (a RAM disk on macOS, or a `tmpfs` on Linux) and
vault, live engine state runs in memory—ephemeral for Codex—and Claude Code
snapshots kept between turns are encrypted on disk with a key derived from a
root only the borrower holds. This does not apply on Windows, or when memory
storage or the vault cannot be created: the Exit logs a warning and falls back
to ordinary disk storage without encrypted snapshots. Even with memory storage,
unencrypted swap on Linux can still page memory or `tmpfs` to disk, and Claude
Code on macOS writes caches under `~/Library/Caches`. Exit privacy settings
(`private`, `sealed`, and their `-strict` variants) currently refuse turns
because Exit protection attestation is disabled in this build.

None of this protects against the lender: whoever controls the lending machine
can read a running turn's memory, including that turn's key, and with it the
conversation's kept sessions. Lend only to, and borrow only from, people you
trust. Unless its configuration is declared its own, as in the Exit image, an
Exit's Claude Code shares the person's: a borrowed run's process records there,
which hold its session id and working folder but nothing of the conversation,
are removed as the run ends, and may remain if the Exit crashes. A private
session can still send what it holds to a session that is not private, with
`message_send`: privacy is per session, and that message is the sender's
choice.

### Sizing a Claude Code Exit

Allow roughly 150–350 MB of RAM per live Claude Code process, plus room
for the OS, Vandra and other work. Parallel subagents can each need a
process, and a run can stay in memory between turns. For example, four
live runs can use 0.6–1.4 GB on their own. The engine keeps up to 24
runs, so on a small host start with a few and check memory and swap use
before increasing parallelism.

On a standalone Exit, run `vandra exit status` (add `--dir DIR` if
needed). The `cache rewrite` line shows the share of prompt cache tokens
written across all grants over the past hour and day. A high rate can
help flag lost cache reuse, but does not identify the cause.

## Pairing through a trusted address

A Node can allow browsers to request pairing at additional addresses.
Set `VANDRA_PAIRING_TRUSTED_HOSTS` in the Node process environment and
restart it. For example, when running the Node directly:

```sh
VANDRA_PAIRING_TRUSTED_HOSTS='node.example.com,*.nodes.example.com,192.168.10.42,192.168.20.0/24,fd12:3456::/48' vandra node
```

The comma-separated entries accept exact hostnames, wildcard subdomains,
individual IP addresses, and IPv4 or IPv6 CIDR ranges. A wildcard
matches subdomains at any depth. List the base domain separately to
include it. CIDR ranges match IP addresses used to open the page in the
browser. The browser's source IP and the IPs that a domain resolves to
have no effect on this setting.

At a trusted address, open the Node's page and select the Network.
Compare the six-digit code and approve it from an already paired
device or the Node console. The Node password works here if configured.
The browser's Origin must match the request Host and port. If you use a
reverse proxy, forward the original Host and WebSocket connections on
`/ws`. When the proxy terminates TLS, set `X-Forwarded-Proto: https` to
enforce an HTTPS Origin. For a managed Node service, set the variable
in the service environment.

## Pairing browsers with OpenID Connect

Open the target Node's HTTPS page in an unpaired browser on the same
machine or on another device that can reach it. For example, a browser
on machine A can open `https://node.example.com` for a Node running on
machine B and select **Pair with** an identity provider. B handles the
OIDC callback and grants A's browser ordinary device membership in B's
Network without a six-digit code.

On a new machine, run `vandra join https://node.example.com` or paste the
target Node's HTTPS address into desktop setup. Open the sign-in link,
check the machine name, and sign in with one of the target's providers.
The same allowed subjects can **add a Network owner** this way. The machine
that started the join keeps the credential and completes pairing. The sign-in
link can be opened on another device for a headless Node. Use `vandra nodes`
and `vandra nodes remove <key prefix>` on an existing Node to remove an owner.

Existing paired devices can reconnect without an identity provider. To
remove a paired browser's access, revoke it in **Devices & relays**. Removing a
subject from the provider configuration prevents future pairings for
that subject.

Open the target Node in **Network → Machines** and expand **Joining → OpenID
Connect**. Enter its HTTPS origin, trusted web client origins (if hosted
separately), and add providers. Each provider needs an alphanumeric lowercase
ID beginning with a letter, issuer URL, client ID, client secret and a
comma-separated list of allowed subject IDs. Save, then switch it on. Changes
take effect immediately; OIDC starts off on a new Node.

Register `https://node.example.com/auth/oidc/work/callback` as the redirect
URI for a provider whose ID is `work`. The provider must support authorization
code flow with S256 PKCE. Allowed subjects are the `sub` values issued by that
provider for this client. Only include web client origins you trust with access
to the Node's Network.

Use a direct HTTPS listener or a trusted TLS reverse proxy that forwards
the original Host, sets `X-Forwarded-Proto: https`, and forwards WebSocket
connections on `/ws`.

The Node saves enabled flags and public configuration in `admission.json` in
its state directory. The OIDC process owns its secrets in
`admission/oidc/secrets.json` (mode 0600); clients see only whether each secret
is set. Leave a secret blank to keep it, enter a replacement, or clear it while
the plugin is off. Providers without a secret cannot admit devices.
The plugin issues short-lived evidence for a normal member knock; the Node
records `oidc` and `provider:subject` on the device. After disabling OIDC,
`vandra devices revoke --plugin oidc` revokes its recorded devices.

Pending logins live in encrypted, authenticated browser cookies for five
minutes, so unauthenticated starts do not occupy server-side slots behind a
reverse proxy. The plugin keeps its random cookie key in its private state
directory. A separate bounded replay set records successfully verified
callbacks until their cookies expire; approved receipts and evidence have
their own bounded capacity.

## Agent memory limits on Linux

To limit each new Claude Code, Pi or ACP process tree that Vandra keeps
alive across restarts, set `VANDRA_AGENT_MEMORY_MIB` in the Node environment.
For example, to allow 4 GiB per tree, run

```sh
VANDRA_AGENT_MEMORY_MIB=4096 vandra node
```

Leave the variable unset to disable this policy. The minimum is 128 MiB.
A managed Node reads the setting from its service environment. Existing
processes retain their limits when a Node takes them over.

Each holder and its agent run in a [systemd user scope](https://man7.org/linux/man-pages/man1/systemd-run.1.html)
with [MemoryHigh and MemoryMax](https://man7.org/linux/man-pages/man5/systemd.resource-control.5.html).
Throttling starts at 80% of the limit, rounded down to whole MiB. At the
hard limit Linux may terminate a process in the scope, including the agent.
Allow room for the holder and all tools. ACP sessions that share one process
share this budget. This setting leaves other launch paths, including Codex
app servers, external plugins, browsers and terminals, unchanged.

This requires a running user manager, `/usr/bin/systemd-run` with
`--slice-inherit`, and a visible cgroup v2 memory controller. Since a new scope
sits outside the Node service, Vandra refuses to move agents out of a leaf
with its own memory high or hard limit. Place shared limits on the parent
slice. A new holder checks both limits before starting its agent. If setup
fails, that agent cannot start under this policy.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for prerequisites, build and test
commands, code generation, and pull request guidelines.

## Security

Do not report security vulnerabilities in public issues. See
[SECURITY.md](SECURITY.md) for supported versions and private reporting
instructions.

## License

[AGPL-3.0](LICENSE). Contributions are accepted under the same license.

Run `vandra licenses` offline to read the [Vandra license and third-party
notices](cmd/vandra/LICENSES.txt) for the Node's Go dependencies.
