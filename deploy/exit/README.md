# Standalone Exit

Standalone hosting is supported on Linux and macOS, not Windows.

Build locally from the repository root:

```sh
docker build -f deploy/exit/Dockerfile -t vandra-exit .
docker volume create exit-account-one
docker run -d --name exit-account-one \
  -p 7879:7879 -v exit-account-one:/home/vandra \
  vandra-exit
```

The image contains Vandra, Claude Code 2.1.318 and Codex 0.163.0. It runs as
UID 1001. Its single home volume holds the agents' own sign-in and the Exit's
identity, grants and usage. Use one container and one volume per account.

The image sets `CODEX_HOME=/home/vandra/exit-codex` inside that volume. Outside
Docker, set `CODEX_HOME` to an absolute path dedicated to this Exit, separate from
your personal `~/.codex`. Sign in there with `vandra exit signin codex`; never copy
credentials into it. The command attaches Codex's native login flow to your
terminal. Vandra does not read or copy credential contents for sign-in.

Standalone Codex refuses to start or serve a bridged turn if its home contains
`AGENTS.md` or `AGENTS.override.md`, since Codex would expose those instructions
to callers. The refusal names the file, and `vandra exit status` reports startup
refusals. Keep this home dedicated to the Exit. Node-hosted Exits retain their
existing disclosure of global instructions.

Sign in at your terminal using the agent's own interactive flow:

```sh
docker exec -it exit-account-one vandra exit signin claude
# Or: docker exec -it exit-account-one vandra exit signin codex
docker exec exit-account-one vandra exit status
# Replace 192.0.2.10 with an address callers can reach.
docker exec exit-account-one vandra endpoint add \
  --dir /home/vandra/.config/vandra/exit http://192.0.2.10:7879
docker exec exit-account-one vandra exit offer --for laptop --entry claude --days 30
```

Paste the printed offer into the caller Network's **Settings → Exits** within
15 minutes. Offers are single use. Sign-in status refreshes every 30 seconds.

Borrowing Nodes first look for the pinned Exit on their own LAN. A fresh signed
unicast challenge must prove the observed source address and listener port before
they dial that private address at `/ws`. Offers and address refreshes alone never
grant private dial permission. Discovery is best effort; public direct endpoints
and relays remain the fallback. Exact local IP:port pairs can still be entered
manually when adding an offer, including loopback for a same-machine Exit.

```sh
docker exec exit-account-one vandra exit grants
docker exec exit-account-one vandra exit expiry --days 90 laptop
docker exec exit-account-one vandra exit revoke laptop
```

`--no-expiry`, with `offer` or `expiry`, lends until revoked. `expiry` changes
a grant's end in place, while it has not ended: the caller's Network picks up
the new end on its next check of the Exit, without a new offer.

Revocation cancels active turns and closes the caller's connections. Expiry
also ends active turns. The Exit keeps usage counters, not conversations.

When a turn fails, the caller sees the failure as the Exit's engine reported
it: its kind, numbers and own message, which may name this machine's paths or
endpoints. Start the Exit with `--hide-engine-errors` to tell callers only a
general reason instead. A conversation too long and a usage limit's reset
reach the caller's agent either way, so it can compact or wait.

The default command listens on port 7879. Direct and LAN addresses use the
Node's endpoint configuration. For a public endpoint behind a proxy, use
`vandra endpoint add --dir /home/vandra/.config/vandra/exit https://exit.example`
inside the container before creating an offer. Configure HTTPS or a relay with the
same transport flags as a Node:

```sh
docker run -d --name exit-account-one \
  -v exit-account-one:/home/vandra vandra-exit \
  vandra exit --listen 0.0.0.0:7879 --relay wss://relay.example
```

Additional flags: `--dir`, `--lan`, `--https-listen`, `--tls-cert`, `--tls-key`.
No web UI is served by this process. HTTPS certificates must be readable by
UID 1001. Relay URLs and explicit endpoints must be reachable by the caller.

To lend an endpoint provider, pass `--providers /home/vandra/providers.json`.
This file contains at most 32 descriptors, each scoped to an agent:

```json
[
  {
    "Agent": "codex",
    "Provider": {
      "ID": "aaaaaaaaaaaaaaaaaaaaaaaaaa",
      "Name": "Endpoint",
      "Kind": 1,
      "Dialect": "openai.responses",
      "BaseURL": "https://api.example/v1",
      "SecretFile": "/home/vandra/endpoint-key",
      "Models": ["example-model"]
    }
  }
]
```

`Kind: 1` means an endpoint. Claude account providers use `Kind: 2`, with
`Agent: "claude"`, an empty `BaseURL` and `Dialect`, and the path to the
person-provided setup-token in `SecretFile`. A bridge can never be lent. The dialect must be one
that the agent declares. Keep the provider file and secret file private to
the container user. Provider descriptors must be regular files owned by the current
user, mode 0644 or stricter (no group/other write permission). Secret files must be
mode 0600 or stricter (no group/other permissions). Their parent directories must
not be writable by group or other users. Vandra rejects unsafe files without
changing them. Then offer `--entry codex:aaaaaaaaaaaaaaaaaaaaaaaaaa`. Agent sign-in
credentials remain owned and managed by the native CLIs.
