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

## License

[AGPL-3.0](LICENSE). Contributions require signing the contributor license
agreement; see [CONTRIBUTING.md](CONTRIBUTING.md).
