# Provider plugins (`provider/1`)

A `provider/1` plugin owns the exclusive `provider_plane` slot on a Node. At
most one provider plane plugin may be configured or enabled on a Node at a
time; installing a second plugin is refused until the active one is disabled.

## Registration and launch

External provider plugins are registered with `vandra node`:

```sh
vandra node --provider-plugin <id>=<command> [--provider-proxy-addr 127.0.0.1:0]
```

The Node starts the command with a minimal non-secret environment allowlist
(never inheriting host agent API keys or credentials) plus four standard
variables:

- `VANDRA_PLUGIN_PROTOCOL=provider/1`
- `VANDRA_PLUGIN_ID=<id>`
- `VANDRA_PLUGIN_SOCKET=<0600 unix domain socket path>`
- `VANDRA_PLUGIN_DATA_DIR=<0700 isolated plugin data directory>`

All control-plane and data-plane traffic between the Node and the plugin stays
on the `0600` Unix domain socket. On Linux and macOS the Node verifies the
socket peer's effective UID (`SO_PEERCRED` / `LOCAL_PEERCRED`) on every dialed
connection; unsupported platforms fail closed.

## Wire contract (HTTP over Unix socket)

1. `GET /v1/info` — Handshake and liveness probe:

   ```json
   {
     "protocol": "provider/1",
     "id": "<id>",
     "name": "<display name>",
     "instanceId": "<per-run random id>",
     "ready": true,
     "token": "<per-run random token>",
     "capabilities": ["dialects", "presets", "models", "catalog", "proxy", "admin_ui"]
   }
   ```

   The Node verifies `protocol == "provider/1"`, `id` matches configuration,
   `ready == true`, and `capabilities` are a subset of `provider/1`'s cap. Any
   capability not declared is treated as absent. A change in `instanceId` or
   `token` triggers reconnect and re-reconciliation.

2. `PUT /v1/providers` — Declaratively reconciles Vandra's replicated
   `PROVIDER_KIND_ENDPOINT` rows (`{providers: [...]}`) into the plugin.

3. `GET /v1/catalog` (requires capability `catalog`) — Returns the plugin's
   sanitized, secret-free directory of hosted providers (including per-provider
   exposure policy: `local_only`, `network_via_exit`, `restricted`, or
   `agent_pinned_exit` with `pinnedAgent` and optional `allowedNodes`).

4. `GET /v1/presets` (requires capability `presets`) — Returns additional vendor
   presets merged into `provider.catalog`.

5. `GET /v1/providers/{id}/models?refresh=1` (requires capability `models`) —
   Returns live/enriched unprefixed model IDs for provider `{id}`.

6. `ANY /v1/proxy/{id}/...` (requires capability `proxy`) — Proxies one model
   HTTP request (including streaming SSE) for provider `{id}`, authenticated
   with `Authorization: Bearer <token>`.

7. `ANY /v1/ui/...` (requires capability `admin_ui`) — Serves the plugin's
   native web configuration UI over the private Unix domain socket,
   authenticated with `Authorization: Bearer <token>`. The Node exposes this
   UI at `/_provider-plugin-ui/` behind one-time ticket exchange (`provider.adminUI`)
   and an `HttpOnly; SameSite=Strict` cookie, with `X-Frame-Options: SAMEORIGIN`
   and `Content-Security-Policy: frame-ancestors 'self'`. Providers and OAuth
   accounts created inside the plugin UI are automatically mirrored as
   secret-free local rows into Vandra's `providers` collection.

## Security and multi-Node pinned egress

- Agents never connect directly to the plugin and never receive raw vendor API
  keys or OAuth credentials. Each Node owns an in-process loopback proxy
  (`127.0.0.1:0` by default) that issues a distinct random token file per
  provider ID, preventing cross-provider token reuse.
- When a provider plugin is configured on a Node, endpoint resolution fails
  closed while the plugin is unavailable.
- Remote Nodes without any provider plugin installed automatically pull
  sanitized directories (`provider.pluginCatalog`) from egress Nodes. Providers
  with `network_via_exit` or permitted `restricted` exposure are tunneled over
  an end-to-end encrypted Keywire channel (`provider.proxy`); secrets never
  leave the egress Node.
- Providers with `agent_pinned_exit` refuse raw `provider.proxy` tunneling from
  remote Nodes so that both the native agent engine (`pinned_agent`) and model
  egress remain co-pinned to the hosting egress Node via Vandra's Engine Bridge
  (`bridge.turn`).
