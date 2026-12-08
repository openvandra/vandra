// vandra:// links that name what a Network holds: Nodes, their sessions,
// threads, messages, agents, projects and events. Read and written as the Node
// does; links.ts reads every kind of link.

export const scheme = "vandra://";
const alphabet = "abcdefghijklmnopqrstuvwxyz234567";
// The lengths of a 128-bit id and a 256-bit Network in base32.
const idLength = 26;
export const networkLength = 52;
const maxAgent = 32;

export type UriKind = "node" | "session" | "thread" | "message" | "agent" | "project" | "event";

export interface Uri {
  kind: UriKind;
  network: string;
  node: string;
  session?: string;
  thread?: string;
  message?: string;
  agent?: string;
  project?: string;
  // event is an event's seq in its Node's log, in decimal.
  event?: string;
}

// UriError is "invalid" for a link not in its only form, "unsupported" for
// a well-formed one naming a kind of thing not known here, which a newer
// Vandra may know.
export class UriError extends Error {
  constructor(readonly code: "invalid" | "unsupported") {
    super(code === "invalid" ? "malformed vandra URI" : "unsupported link type");
  }
}

export function encode(bytes: Uint8Array): string {
  let out = "";
  let bits = 0;
  let value = 0;
  for (const b of bytes) {
    value = (value << 8) | b;
    bits += 8;
    while (bits >= 5) {
      out += alphabet[(value >>> (bits - 5)) & 31];
      bits -= 5;
    }
  }
  if (bits > 0) out += alphabet[(value << (5 - bits)) & 31];
  return out;
}

// decodeId is the bytes of s, an id, Network or key as a link writes it.
export function decodeId(s: string): Uint8Array<ArrayBuffer> {
  const out = new Uint8Array(Math.floor((s.length * 5) / 8));
  let bits = 0;
  let value = 0;
  let i = 0;
  for (const c of s) {
    value = ((value << 5) | alphabet.indexOf(c)) & 0xffff;
    bits += 5;
    if (bits >= 8) {
      bits -= 8;
      out[i++] = (value >>> bits) & 0xff;
    }
  }
  return out;
}

// canonical reports whether s is the base32 of n bytes in its only form:
// lower case, no padding, its unused last bits zero.
export function canonical(s: string, length: number): boolean {
  if (s.length !== length) return false;
  let bits = 0;
  let value = 0;
  for (const c of s) {
    const v = alphabet.indexOf(c);
    if (v < 0) return false;
    value = ((value << 5) | v) & 0xff;
    bits += 5;
    if (bits >= 8) bits -= 8;
  }
  return (value & ((1 << bits) - 1)) === 0;
}

export const validId = (s: string) => canonical(s, idLength);

const fromHex = (hex: string) =>
  Uint8Array.from({ length: hex.length / 2 }, (_, i) =>
    Number.parseInt(hex.slice(i * 2, i * 2 + 2), 16),
  );

// uriNetworkId is how a URI names network.
export const uriNetworkId = (network: Uint8Array): string => encode(network);

// sameThing says whether two URIs name the same thing: equal in every
// part.
export const sameThing = (a: Uri, b: Uri): boolean =>
  a.kind === b.kind &&
  a.network === b.network &&
  a.node === b.node &&
  a.session === b.session &&
  a.thread === b.thread &&
  a.message === b.message &&
  a.agent === b.agent &&
  a.project === b.project &&
  a.event === b.event;

// uriNodeId is how a URI names the Node whose roster id is hex.
export const uriNodeId = (hex: string): string => encode(fromHex(hex));

// sessionUri names session on the Node whose roster id is node, in hex, in
// network.
export const sessionUri = (network: Uint8Array, node: string, session: string): string =>
  formatUri({ kind: "session", network: encode(network), node: uriNodeId(node), session });

// agentUri names a kind of agent on the Node whose roster id is node, in
// hex, in network.
export const agentUri = (network: Uint8Array, node: string, agent: string): string =>
  formatUri({ kind: "agent", network: encode(network), node: uriNodeId(node), agent });

// newId draws a 128-bit id, for a session, provider or project.
export function newId(): string {
  return encode(crypto.getRandomValues(new Uint8Array(16)));
}

export const invalid = () => new UriError("invalid");

// unknownOrInvalid tells a type of thing not known apart from a malformed
// path: the first is a lower-case word.
export function unknownOrInvalid(segs: string[]): UriError {
  const [type, ...rest] = segs;
  if (!type || !isWord(type) || rest.some((s) => s === "")) {
    return invalid();
  }
  return new UriError("unsupported");
}

// isWord says whether s is a lower-case word, as type words and fragment
// keys are.
export const isWord = (s: string) => s.length <= maxAgent && /^[a-z]+$/.test(s);

export function id(s: string | undefined): string {
  if (s === undefined || !validId(s)) throw invalid();
  return s;
}

// validSeq says whether s is an event's seq as a link writes it: decimal,
// from 1, no leading zero, at most 2^64-1.
const validSeq = (s: string | undefined): s is string =>
  s !== undefined && /^[1-9][0-9]{0,19}$/.test(s) && BigInt(s) <= 0xffffffffffffffffn;

// parseResource reads what follows a Network in a link naming one of its
// resources.
export function parseResource(network: string, segs: string[]): Uri {
  if (segs[0] !== "nodes") throw unknownOrInvalid(segs);
  // Segments come in pairs of a type and an id.
  if (segs.length % 2 !== 0) throw invalid();
  const u: Uri = { kind: "node", network, node: id(segs[1]) };
  const more = segs.slice(2);
  if (more.length === 0) return u;
  const [type, value] = more;
  switch (type) {
    case "sessions": {
      u.kind = "session";
      u.session = id(value);
      const under = more.slice(2);
      if (under.length === 0) return u;
      if (under.length !== 2) throw invalid();
      if (under[0] === "threads") return { ...u, kind: "thread", thread: id(under[1]) };
      if (under[0] === "messages") return { ...u, kind: "message", message: id(under[1]) };
      throw unknownOrInvalid(under);
    }
    case "agents":
      if (
        more.length !== 2 ||
        !value ||
        value.length > maxAgent ||
        !/^[a-z][a-z0-9-]*$/.test(value)
      ) {
        throw invalid();
      }
      return { ...u, kind: "agent", agent: value };
    case "projects":
      if (more.length !== 2) throw invalid();
      return { ...u, kind: "project", project: id(value) };
    case "events":
      if (more.length !== 2 || !validSeq(value)) throw invalid();
      return { ...u, kind: "event", event: value };
  }
  throw unknownOrInvalid(more);
}

// formatUri writes u in its only form.
export function formatUri(u: Uri): string {
  const node = `${scheme}networks/${u.network}/nodes/${u.node}`;
  switch (u.kind) {
    case "node":
      return node;
    case "session":
      return `${node}/sessions/${u.session}`;
    case "thread":
      return `${node}/sessions/${u.session}/threads/${u.thread}`;
    case "message":
      return `${node}/sessions/${u.session}/messages/${u.message}`;
    case "agent":
      return `${node}/agents/${u.agent}`;
    case "project":
      return `${node}/projects/${u.project}`;
    case "event":
      return `${node}/events/${u.event}`;
  }
}
