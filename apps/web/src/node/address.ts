import { type NodeProbe, nodePort, type RelayAnswer } from "./nearby.ts";

// An address a person gives for their Vandra or a relay, read both ways:
// the page a Node would serve there, and the relay that would answer there.
export interface Address {
  // page is the http or https address, ending in "/", of a Node's page.
  page: string;
  // relay is the ws or wss URL of a relay at the same place.
  relay: string;
  // host names it, with its port if it has one.
  host: string;
  // next is where to try after it, where the address was given without a
  // scheme or a port: over plain HTTP, then at a Node's port.
  next?: Address;
}

const maxAddress = 200;

// plainHost says a host is reached over plain HTTP when no scheme is
// given: an IP address, this computer, or a name on the local network.
function plainHost(host: string): boolean {
  return (
    host.startsWith("[") ||
    /^\d+\.\d+\.\d+\.\d+$/.test(host) ||
    host === "localhost" ||
    host.endsWith(".local")
  );
}

// readAddress reads what a person typed: a URL of any of http, https, ws
// and wss, or a bare host with or without a port. A bare IP address or
// .local name is tried over plain HTTP, any other name over https and
// then plain HTTP. Without a port, it is tried at a Node's port too, over
// plain HTTP as a Node serves it: first for an IP address or .local name,
// as one on the local network is likeliest a Node, and any other web
// server its computer runs on the default port would answer as a relay
// refusing the page does; last for any other name.
// Undefined if it is no address.
export function readAddress(typed: string): Address | undefined {
  const value = typed.trim();
  if (!value || value.length > maxAddress || /[\s\\]/.test(value)) return undefined;
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(value)) return read(value);
  const hostPort = value.split(/[/?#]/, 1)[0]!;
  const rest = value.slice(hostPort.length);
  const hasPort = /:\d+$/.test(hostPort);
  const host = hostPort.replace(/:\d+$/, "").toLowerCase();
  const atNode = `http://${hostPort}:${nodePort}${rest}`;
  const tries = plainHost(host)
    ? hasPort
      ? [`http://${value}`]
      : [atNode, `http://${value}`]
    : [`https://${value}`, `http://${value}`, ...(hasPort ? [] : [atNode])];
  const addresses = tries.map(read);
  if (addresses.some((a) => !a)) return undefined;
  return addresses.reduceRight<Address | undefined>(
    (next, a) => (next ? { ...a!, next } : a),
    undefined,
  );
}

function read(text: string): Address | undefined {
  let url: URL;
  try {
    url = new URL(text);
  } catch {
    return undefined;
  }
  const secure = { "https:": true, "wss:": true, "http:": false, "ws:": false }[url.protocol];
  if (secure === undefined || !url.hostname || url.username || url.password) return undefined;
  if (url.search || url.hash) return undefined;
  return {
    page: `${secure ? "https" : "http"}://${url.host}/`,
    relay: `${secure ? "wss" : "ws"}://${url.host}${url.pathname}`,
    host: url.host,
  };
}

// startAddress is the address the page first tries: its own, unless it is
// the official web app's, which is neither a Node nor a relay.
export const startAddress = (origin: string, webApp: string): string =>
  origin === webApp ? "" : origin;

// blocked says a page at pageProtocol may not ask address at all: an
// https page may not reach a plain http address, but where it is this
// computer's, in a browser that lets it.
export function blocked(pageProtocol: string, address: Address, reachesLoopback: boolean): boolean {
  if (pageProtocol !== "https:" || address.page.startsWith("https:")) return false;
  const host = new URL(address.page).hostname;
  const loopback = host === "localhost" || host === "[::1]" || /^127\./.test(host);
  return !(loopback && reachesLoopback);
}

// Meaning is what an address turned out to be: a relay listing Nodes; a
// relay that does not let this page look them up; a Node; or nothing that
// answered as either.
export type Meaning = "relay" | "refused" | "node" | "none";

// meaning reads the answers at an address. A relay's listing is the
// surest; a Node says it is one; a host that answered only opaquely, as
// any web server does, is a relay refusing this page only where no Node
// said it serves there.
export function meaning(relay: RelayAnswer, node: NodeProbe | undefined): Meaning {
  if (relay.kind === "nearby") return "relay";
  if (node) return "node";
  return relay.kind === "refused" ? "refused" : "none";
}

// onLocalNetwork says whether page, an address's, names a computer on the
// local network the browser may let an https page dial over plain HTTP: a
// private or link-local IP address, or a .local name.
export function onLocalNetwork(page: string): boolean {
  const host = new URL(page).hostname.replace(/^\[|\]$/g, "").toLowerCase();
  if (host.endsWith(".local")) return true;
  const v4 = /^(\d+)\.(\d+)\.\d+\.\d+$/.exec(host);
  if (v4) {
    const [a, b] = [Number(v4[1]), Number(v4[2])];
    return (
      a === 10 ||
      (a === 172 && b >= 16 && b < 32) ||
      (a === 192 && b === 168) ||
      (a === 169 && b === 254)
    );
  }
  return /^f[cd][0-9a-f]{0,2}:/.test(host) || /^fe[89ab][0-9a-f]?:/.test(host);
}

// socketOf is the WebSocket a Node at page takes knocks on.
export const socketOf = (page: string): string => `${page.replace(/^http/, "ws")}ws`;
