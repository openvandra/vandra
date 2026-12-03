# Vandra

Your agents. Your machines. Any device.

Vandra is a self-hosted workspace for the coding agents you already use
(Claude Code, Codex, pi). Agents run on your own machines; you watch and
drive them from any device, anywhere. No required server, no third-party account.

Status: early development.

## Running a relay

When a Node and a device cannot reach each other directly, they can meet at
a relay. A relay admits only members of a Network, and devices with an
invite only to pair with the Node that made it, and forwards their
end-to-end encrypted streams; it cannot read them.

On a host with Docker, a public IP, and DNS for your relay's name:

```sh
cd deploy/relay
cp .env.example .env    # set RELAY_DOMAIN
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

## License

[AGPL-3.0](LICENSE). Contributions require signing the contributor license
agreement; see [CONTRIBUTING.md](CONTRIBUTING.md).
