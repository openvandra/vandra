import relay, { type Env } from "@openvandra/keywire-relay-cloudflare";

export { DiscoveryDirectoryObject, RelayNetwork } from "@openvandra/keywire-relay-cloudflare";

// DEPLOYMENT names the upload, as the Node deploying it set it: a health
// check reports it, so that an answer from the Worker as it was before,
// still reached at a host, cannot pass for this one.
type DeployedEnv = Env & { DEPLOYMENT?: string };

export default {
  fetch: async (req: Request, env: DeployedEnv) => {
    const res = await relay.fetch(req, env);
    if (!res.ok || req.method !== "GET" || new URL(req.url).pathname !== "/healthz") return res;
    const health: object = await res.json();
    // Its own headers: the relay's would describe the body it replaces.
    return Response.json({ ...health, deployment: env.DEPLOYMENT ?? "" });
  },
} satisfies ExportedHandler<DeployedEnv>;
