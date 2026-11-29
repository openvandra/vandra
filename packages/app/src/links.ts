// vandra:// links of every kind: resources, invites and relays, read and
// written as the Node does. internal/app/internal/uri/LINKS.md is their
// grammar; testdata/vectors/uri holds the cases both readers agree on.
import {
  canonical,
  formatUri,
  id,
  invalid,
  isWord,
  networkLength,
  parseResource,
  scheme,
  type Uri,
  UriError,
  unknownOrInvalid,
} from "./uri.ts";

// InviteLink pairs a device with a Node, or has a Node join the Network;
// without a secret it knocks. Keys are base32, as links write them.
export interface InviteLink {
  network: string;
  id: string;
  key: string;
  secret?: string;
  // at is where the Node's page is, http(s)://host[:port].
  at?: string;
  // via is a relay that reaches the Node, whose id there is relay.
  via?: string;
  relay?: string;
  // open is a session to open once let in.
  open?: string;
}

export type Link =
  | { kind: Uri["kind"]; uri: Uri }
  | { kind: "invite"; invite: InviteLink }
  // relay is the wss URL a relay link names.
  | { kind: "relay"; relay: string }
  // app opens the app, at nothing in particular.
  | { kind: "app" };

const maxLength = 1024;
const maxAddress = 200;

// The very expressions the Go reader has: a lower-case host name or IPv4
// address, or an IPv6 one in brackets, with an optional port; and path
// segments of unreserved ASCII, without "." or "..".
const hostPort = String.raw`(?:[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?|\[[0-9a-f:.]+\])(?::[1-9][0-9]{0,4})?`;
const segments = String.raw`(?:/(?:[A-Za-z0-9_~-][A-Za-z0-9._~-]*|\.[A-Za-z0-9_~-][A-Za-z0-9._~-]*|\.\.[A-Za-z0-9._~-]+))*`;
const baseURL = new RegExp(`^https?://${hostPort}$`);
const relayURL = new RegExp(`^wss?://${hostPort}${segments}/?$`);
const relayPath = new RegExp(`^${hostPort}${segments}$`);

// parseFragment reads the text after '#': pairs joined by '&', each a
// lower-case key, '=' and a percent-encoded value. A key twice is
// malformed, as an unknown one is not.
function parseFragment(s: string): Map<string, string> {
  const f = new Map<string, string>();
  for (const pair of s.split("&")) {
    const at = pair.indexOf("=");
    const key = pair.slice(0, at);
    const raw = pair.slice(at + 1);
    if (at < 0 || !key || !isWord(key) || !raw || f.has(key)) throw invalid();
    let value: string;
    try {
      value = decodeURIComponent(raw);
    } catch {
      throw invalid();
    }
    f.set(key, value);
  }
  return f;
}

// escape percent-encodes all but unreserved ASCII, as both readers expect.
const escapeValue = (s: string) =>
  encodeURIComponent(s).replace(
    /[!'()*]/g,
    (c) => `%${c.charCodeAt(0).toString(16).toUpperCase()}`,
  );

function formatFragment(pairs: [string, string | undefined][]): string {
  const kept = pairs.filter((p): p is [string, string] => !!p[1]);
  return kept.length ? `#${kept.map(([k, v]) => `${k}=${escapeValue(v)}`).join("&")}` : "";
}

function parseInvite(network: string, inviteId: string, f: Map<string, string>): InviteLink {
  const key = f.get("key");
  if (!key || !canonical(key, networkLength) || /^a+$/.test(key)) throw invalid();
  const inv: InviteLink = { network, id: inviteId, key };
  const secret = f.get("secret");
  if (secret !== undefined) {
    if (!canonical(secret, networkLength)) throw invalid();
    inv.secret = secret;
  }
  const at = f.get("at");
  if (at !== undefined) {
    if (at.length > maxAddress || !baseURL.test(at)) throw invalid();
    inv.at = at;
  }
  const via = f.get("via");
  const relay = f.get("relay");
  if ((via === undefined) !== (relay === undefined)) throw invalid();
  if (via !== undefined) {
    if (via.length > maxAddress || !relayURL.test(via)) throw invalid();
    inv.via = via;
    inv.relay = id(relay);
  }
  const open = f.get("open");
  if (open !== undefined) inv.open = id(open);
  return inv;
}

// parseLink reads s, a link in its only form. Unknown fragment keys are
// ignored; an unknown type word throws an "unsupported" UriError.
export function parseLink(s: string): Link {
  if (s.length > maxLength || s.slice(0, scheme.length).toLowerCase() !== scheme) throw invalid();
  const rest = s.slice(scheme.length);
  const hash = rest.indexOf("#");
  const path = hash < 0 ? rest : rest.slice(0, hash);
  const f = hash < 0 ? new Map<string, string>() : parseFragment(rest.slice(hash + 1));
  // The first word names the kind of root; it is case-insensitive, as a
  // host is.
  const segs = path.split("/");
  segs[0] = segs[0]!.toLowerCase();
  switch (segs[0]) {
    case "networks": {
      const network = segs[1];
      if (network === undefined || !canonical(network, networkLength)) throw invalid();
      if (segs[2] === "invites") {
        if (segs.length !== 4) throw invalid();
        return { kind: "invite", invite: parseInvite(network, id(segs[3]), f) };
      }
      const uri = parseResource(network, segs.slice(2));
      return { kind: uri.kind, uri };
    }
    case "app":
      if (segs.length !== 1) throw invalid();
      return { kind: "app" };
    case "relays": {
      if (segs.length < 2) throw invalid();
      const host = path.slice("relays/".length);
      if (host.length > maxAddress || !relayPath.test(host)) throw invalid();
      return { kind: "relay", relay: `wss://${host}` };
    }
  }
  throw unknownOrInvalid(segs);
}

// parseUri reads s, a link naming a resource in its only form. A link of
// another kind throws an "unsupported" UriError here.
export function parseUri(s: string): Uri {
  const link = parseLink(s);
  if (link.kind === "invite" || link.kind === "relay" || link.kind === "app")
    throw new UriError("unsupported");
  return link.uri;
}

export function formatInvite(inv: InviteLink): string {
  return `${scheme}networks/${inv.network}/invites/${inv.id}${formatFragment([
    ["key", inv.key],
    ["secret", inv.secret],
    ["at", inv.at],
    ...(inv.via
      ? ([
          ["via", inv.via],
          ["relay", inv.relay],
        ] as [string, string][])
      : []),
    ["open", inv.open],
  ])}`;
}

// formatRelay is the link offering relay, a wss URL as a relay link names.
// appLink opens the app, at nothing in particular.
export const appLink = `${scheme}app`;

export const formatRelay = (relay: string) => `${scheme}relays/${relay.replace(/^wss:\/\//, "")}`;

export function formatLink(link: Link): string {
  switch (link.kind) {
    case "invite":
      return formatInvite(link.invite);
    case "relay":
      return formatRelay(link.relay);
    case "app":
      return appLink;
  }
  return formatUri(link.uri);
}

// twinLink is link's https twin on page, an origin serving the web app: the
// link sits whole in the page's fragment, which no server is sent.
export function twinLink(page: string, link: string): string {
  const rest = link.slice(scheme.length);
  const hash = rest.indexOf("#");
  const base = `${page.replace(/\/$/, "")}/#/`;
  return hash < 0 ? base + rest : `${base + rest.slice(0, hash)}?${rest.slice(hash + 1)}`;
}

// hashLink is the vandra:// link a page's fragment holds as a twin does,
// "#/<path>[?<fragment>]", unread.
export function hashLink(hash: string): string {
  const rest = hash.replace(/^#\//, "");
  const q = rest.indexOf("?");
  return q < 0 ? scheme + rest : `${scheme + rest.slice(0, q)}#${rest.slice(q + 1)}`;
}

// parseTwin reads s, a link's https twin, as twinLink writes it; page is
// its origin.
export function parseTwin(s: string): { link: Link; page: string } {
  if (s.length > maxAddress + maxLength) throw invalid();
  const m = /^(https?):\/\/([^/?#@\\]*)\/?(#.*)?$/.exec(s);
  const page = m && `${m[1]}://${m[2]}`;
  if (!m || !page || !baseURL.test(page) || !m[3]?.startsWith("#/")) throw invalid();
  return { link: parseLink(hashLink(m[3])), page };
}
