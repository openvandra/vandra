type ProbeEntry = {
  network: Uint8Array<ArrayBuffer>;
  key: Uint8Array<ArrayBuffer>;
  name: string;
  networkName?: string;
  password?: true;
};
type NodeProbe = { node?: ProbeEntry };

// Keep the native parser independent of browser sign-in and window bridges.
// Match the discovery response in apps/web/src/node/nearby.ts.
export const localNode = "127.0.0.1:7878";

// readProbe reads a Node's answer to GET /vandra.
export function readProbe(body: unknown): NodeProbe | undefined {
  if (typeof body !== "object" || body === null) return undefined;
  const { vandra, node } = body as Record<string, unknown>;
  if (vandra !== "node") return undefined;
  const here = entry(node);
  return {
    ...(here && { node: { ...here, ...(passwordOf(node) && { password: true as const }) } }),
  };
}

function entry(value: unknown): ProbeEntry | undefined {
  if (typeof value !== "object" || value === null) return undefined;
  const { network, key, name, networkName } = value as Record<string, unknown>;
  const n = hex(network, 32);
  const k = hex(key, 32);
  if (!n || !k || typeof name !== "string" || !name || name.length > 64) return undefined;
  return {
    network: n,
    key: k,
    name,
    ...(typeof networkName === "string" &&
      networkName &&
      networkName.length <= 64 && { networkName }),
  };
}

const passwordOf = (value: unknown) => (value as { password?: unknown }).password === true;

function hex(value: unknown, bytes: number): Uint8Array<ArrayBuffer> | undefined {
  if (typeof value !== "string" || !new RegExp(`^[0-9a-f]{${bytes * 2}}$`).test(value))
    return undefined;
  return Uint8Array.from(value.match(/../g)!, (b) => parseInt(b, 16));
}
