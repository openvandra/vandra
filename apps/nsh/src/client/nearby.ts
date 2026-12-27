import type { PairTarget } from "@openvandra/keywire/nodekit";

export type NearbyNode = {
  network: string;
  key: string;
  name: string;
  networkName: string;
  address: string;
};
const hexKey = (value: unknown): value is string =>
  typeof value === "string" && /^[a-f0-9]{64}$/.test(value);
export function lan(value: string): boolean {
  if (!/^\d{1,3}(\.\d{1,3}){3}$/.test(value)) return false;
  const n = value.split(".").map(Number);
  if (n.some((part) => part > 255)) return false;
  return (
    n[0] === 10 ||
    (n[0] === 172 && n[1] >= 16 && n[1] <= 31) ||
    (n[0] === 192 && n[1] === 168) ||
    (n[0] === 169 && n[1] === 254) ||
    (n[0] === 100 && n[1] >= 64 && n[1] <= 127)
  );
}
const clean = (value: unknown): string =>
  typeof value === "string"
    ? Array.from(value)
        .filter((c) => c.charCodeAt(0) >= 32 && !(c.charCodeAt(0) >= 127 && c.charCodeAt(0) <= 159))
        .join("")
        .trim()
        .slice(0, 64)
    : "";
export function parseNearby(json: string): NearbyNode[] {
  if (new TextEncoder().encode(json).length > 64 * 1024)
    throw new Error("Nearby results exceed the limit.");
  const rows: unknown = JSON.parse(json);
  if (!Array.isArray(rows) || rows.length > 64) throw new Error("Invalid nearby results.");
  const result = new Map<string, NearbyNode>();
  for (const row of rows) {
    if (row?.v !== "1" || !hexKey(row.net) || !hexKey(row.key)) continue;
    const port = typeof row.port === "string" && /^\d{1,5}$/.test(row.port) ? Number(row.port) : 0;
    if (port < 1 || port > 65535) continue;
    const candidates = [
      row.resolved,
      ...(typeof row.addrs === "string" ? row.addrs.split(",").slice(0, 12) : []),
    ];
    const host = candidates.find((value) => typeof value === "string" && lan(value));
    const name = clean(row.name);
    if (!host || !name) continue;
    const node = {
      network: row.net,
      key: row.key,
      name,
      networkName: clean(row.network),
      address: `${host}:${port}`,
    };
    result.set(`${node.network}/${node.key}`, node);
  }
  return [...result.values()];
}
export function nearbyTarget(node: NearbyNode): PairTarget {
  const [host, port] = node.address.split(":");
  if (
    !hexKey(node.network) ||
    !hexKey(node.key) ||
    !lan(host) ||
    !/^\d{1,5}$/.test(port) ||
    Number(port) < 1 ||
    Number(port) > 65535 ||
    node.address !== `${host}:${port}`
  )
    throw new Error("Invalid nearby Node.");
  const bytes = (value: string) =>
    Uint8Array.from(value.match(/../g)!, (pair) => Number.parseInt(pair, 16));
  return {
    network: bytes(node.network),
    node: bytes(node.key),
    url: `ws://${node.address}/ws`,
    data: new TextEncoder().encode(JSON.stringify({ os: "ios" })),
  };
}
