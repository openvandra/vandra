import relay, { type Env } from "@bowl42/keywire-relay-cloudflare";

export { DiscoveryDirectoryObject, RelayNetwork } from "@bowl42/keywire-relay-cloudflare";

export default {
  fetch: (req: Request, env: Env) => relay.fetch(req, env),
} satisfies ExportedHandler<Env>;
