import { type DiscoveredNode, nearby, normalizeReach, reach } from "@openvandra/keywire/discovery";
import { type OIDCTarget, oidcTarget } from "./oidc.ts";

// A Node this browser may knock on: one a relay has from its network, as
// its GET /nearby lists it, or one the phone app found on the local
// network.
export interface NearbyNode {
  // relay is the ws or wss URL of the relay that has it, and id its
  // 16-byte Node id there.
  relay?: string;
  id?: Uint8Array<ArrayBuffer>;
  // url is its ws URL on the local network, where the app found it.
  url?: string;
  network: Uint8Array<ArrayBuffer>;
  // key is the Node's Noise key.
  key: Uint8Array<ArrayBuffer>;
  name: string;
  // networkName is the name the Node proved its Network has, if any.
  networkName?: string;
  // password says the Node lets a knock bringing its password in at once.
  password?: true;
  // reach is the Node's code a person typed to find it from elsewhere.
  reach?: string;
  // here is the Node of this computer, found at its loopback address.
  here?: true;
  // link is the page another Node on the local network knocks from, which
  // this page cannot do itself: its own.
  link?: string;
}

// nodePort is the port a Node listens on by default.
export const nodePort = 7878;

// localNode is where a Node on this computer listens by default, as the
// macOS and Windows apps' Node does.
export const localNode = `127.0.0.1:${nodePort}`;

// reachesLocal says whether a page at location, in the browser userAgent
// names, may ask the Node at localNode: an https page in WebKit, as
// Safari and every iOS browser, may not reach a plain http address.
export function reachesLocal(location: { protocol: string }, userAgent: string): boolean {
  const webkitOnly =
    /AppleWebKit\//.test(userAgent) && !/Chrome\/|Chromium\/|Edg\/|Firefox\//.test(userAgent);
  return !(location.protocol === "https:" && (webkitOnly || /iPhone|iPad/.test(userAgent)));
}

// fetchLocal asks the Node at localNode about itself and the Nodes it
// heard on the local network, as it answers a page that may knock on it;
// none where there is no Node, or this browser may not reach it.
export async function fetchLocal(signal?: AbortSignal): Promise<NearbyNode[]> {
  try {
    const res = await fetch(`http://${localNode}/discovery`, signal ? { signal } : {});
    return res.ok ? parseLocal(await res.json()) : [];
  } catch {
    return [];
  }
}

// parseLocal reads what the Node at localNode says: itself, to knock on,
// then at most maxNearby Nodes on the local network, each to open its own
// page to knock from.
export function parseLocal(body: unknown): NearbyNode[] {
  if (typeof body !== "object" || body === null) return [];
  const { node, nearby } = body as Record<string, unknown>;
  const here = entry(node);
  if (!here) return [];
  const list: NearbyNode[] = [
    {
      ...here,
      url: `ws://${localNode}/ws`,
      here: true,
      ...(passwordOf(node) && { password: true as const }),
    },
  ];
  for (const other of Array.isArray(nearby) ? nearby.slice(0, maxNearby) : []) {
    const found = entry(other);
    const link = (other as { link?: unknown }).link;
    if (found && typeof link === "string" && /^http:\/\/[^/#?]+\/#\/networks\//.test(link))
      list.push({ ...found, link });
  }
  return list;
}

export interface NodeProbe {
  node?: Omit<NearbyNode, "url">;
  oidc?: OIDCTarget["providers"];
}

// probeNode asks the address page whether a Vandra Node serves there; its
// own page also learns which Node, to knock on. Undefined where none
// answered so, or the browser would not let this page read the answer.
export async function probeNode(
  page: string,
  signal?: AbortSignal,
): Promise<NodeProbe | undefined> {
  try {
    const res = await fetch(new URL("vandra", page), {
      credentials: "omit",
      cache: "no-store",
      ...(signal && { signal }),
    });
    const answer = res.ok ? readProbe(await res.json()) : undefined;
    if (!answer) return;
    const target = await oidcTarget(page, signal);
    return { ...answer, ...(target && { oidc: target.providers }) };
  } catch {
    return undefined;
  }
}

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

function entry(value: unknown): Omit<NearbyNode, "url"> | undefined {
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

const maxNearby = 16;

// NearbyChoice is a Node nearby to knock on, by the name it is shown by.
export interface NearbyChoice {
  node: NearbyNode;
  // Separate so revealing one identifier never reveals the other.
  tag?: string;
}

// nearbyChoices is each Node nearby, this computer's first, named by its
// own name: the Nodes of one Network are not one door, as an address one
// of them advertises may reach another computer, or none. Where two have
// the same name, each also names its Network, or else its key.
export function nearbyChoices(nodes: NearbyNode[]): NearbyChoice[] {
  const ordered = [...nodes.filter((n) => n.here), ...nodes.filter((n) => !n.here)];
  const named = (n: NearbyNode) => ordered.filter((m) => m.name === n.name);
  return ordered.map((node) => {
    const same = named(node);
    if (same.length === 1) return { node };
    const byNetwork = same.filter((m) => m.networkName === node.networkName).length === 1;
    const tag = byNetwork && node.networkName ? node.networkName : keyHex(node.key).slice(0, 6);
    return { node, tag };
  });
}

const keyHex = (b: Uint8Array) => Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");

// RelayAnswer is what a relay said to this page: its nearby Nodes; or,
// refused, that it answers but not this page, as an older relay, or one
// that does not allow this page's origin, does; or that it did not answer.
export type RelayAnswer =
  | { kind: "nearby"; nodes: NearbyNode[] }
  | { kind: "refused" }
  | { kind: "unreachable" };

// askRelay asks relay for its nearby Nodes. A lookup that fails as one
// refused by the browser does, where the relay's host answers a request
// the page may not read, is the relay refusing this page.
export async function askRelay(relay: string, signal?: AbortSignal): Promise<RelayAnswer> {
  try {
    const nodes = (await nearby(relay, signal ? { signal } : {})).map((n) => discovered(n, relay));
    return { kind: "nearby", nodes };
  } catch (error) {
    if (!(error instanceof TypeError)) return { kind: "unreachable" };
    try {
      const host = new URL(relay);
      const page = `${host.protocol === "wss:" ? "https:" : "http:"}//${host.host}/healthz`;
      await fetch(page, {
        mode: "no-cors",
        credentials: "omit",
        cache: "no-store",
        ...(signal && { signal }),
      });
      return { kind: "refused" };
    } catch {
      return { kind: "unreachable" };
    }
  }
}

export function reachCode(typed: string): string | undefined {
  return normalizeReach(typed) || undefined;
}

export async function findReach(code: string, relay: string): Promise<NearbyNode | undefined> {
  try {
    const node = await reach(relay, code);
    return node && { ...discovered(node, relay), reach: normalizeReach(code) };
  } catch {
    return undefined;
  }
}

function discovered(node: DiscoveredNode, relay: string): NearbyNode {
  return {
    relay,
    network: new Uint8Array(node.network),
    id: new Uint8Array(node.node),
    key: new Uint8Array(node.key),
    name: node.name,
    ...(node.networkName && { networkName: node.networkName }),
    ...(takesPassword(node.info) && { password: true as const }),
  };
}

// takesPassword reads a listing's info, which the Node sets to say it
// takes a password.
function takesPassword(info: Uint8Array): boolean {
  try {
    return JSON.parse(new TextDecoder().decode(info))?.password === true;
  } catch {
    return false;
  }
}

// parseFound keeps the well-formed Nodes the app found on the local
// network, at most maxNearby: each at an IPv4 address and port of its own.
export function parseFound(body: unknown): NearbyNode[] {
  if (!Array.isArray(body)) return [];
  const list: NearbyNode[] = [];
  for (const entry of body.slice(0, maxNearby)) {
    if (typeof entry !== "object" || entry === null) continue;
    const { network, key, name, address, networkName } = entry as Record<string, unknown>;
    const n = hex(network, 32);
    const k = hex(key, 32);
    if (!n || !k || typeof name !== "string" || !name || name.length > 64) continue;
    if (typeof address !== "string" || !/^\d{1,3}(\.\d{1,3}){3}:\d{1,5}$/.test(address)) continue;
    list.push({
      url: `ws://${address}/ws`,
      network: n,
      key: k,
      name,
      ...(typeof networkName === "string" &&
        networkName &&
        networkName.length <= 64 && { networkName }),
    });
  }
  return list;
}

function hex(value: unknown, bytes: number): Uint8Array<ArrayBuffer> | undefined {
  if (typeof value !== "string" || !new RegExp(`^[0-9a-f]{${bytes * 2}}$`).test(value))
    return undefined;
  return Uint8Array.from(value.match(/../g)!, (b) => parseInt(b, 16));
}
