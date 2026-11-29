import { decodeId, type Link, parseLink, parseTwin, UriError } from "@vandra/app";
import { linkOfHash } from "../sessions/route.ts";

// An invite to pair with: the Network, the Node's key, and the invite's id
// and secret; without a secret it knocks.
export interface Invite {
  network: Uint8Array<ArrayBuffer>;
  node: Uint8Array<ArrayBuffer>;
  inviteID: Uint8Array<ArrayBuffer>;
  secret?: Uint8Array<ArrayBuffer> | undefined;
  url?: string | undefined;
  handoff?: string | undefined;
  relayNode?: Uint8Array<ArrayBuffer> | undefined;
  relayURL?: string | undefined;
}

// ReadLink is a link as this version reads it: unsupported where a newer
// Vandra may read it, undefined where it is malformed.
export type ReadLink = Link | { kind: "unsupported" } | undefined;

export function readLink(link: string | undefined): ReadLink {
  if (link === undefined) return undefined;
  try {
    return parseLink(link);
  } catch (e) {
    if (e instanceof UriError && e.code === "unsupported") return { kind: "unsupported" };
    return undefined;
  }
}

// inviteOf is the invite link names, if it is one.
export function inviteOf(link: string | undefined): Invite | undefined {
  const read = readLink(link);
  if (read?.kind !== "invite") return undefined;
  const { invite } = read;
  return {
    network: decodeId(invite.network),
    node: decodeId(invite.key),
    inviteID: decodeId(invite.id),
    secret: invite.secret === undefined ? undefined : decodeId(invite.secret),
    url: invite.at && `${invite.at.replace(/^http/, "ws")}/ws`,
    handoff: invite.open,
    relayNode: invite.relay === undefined ? undefined : decodeId(invite.relay),
    relayURL: invite.via,
  };
}

export const parseInvite = (hash: string) => inviteOf(linkOfHash(hash));

const hex = (b: Uint8Array) => Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");

// invitePeer is whom text, an invite's vandra:// link or its twin, is to:
// the Node's key, in hex, and the host it is at.
export function invitePeer(text: string): { key: string; host: string } | undefined {
  let read: ReadLink;
  let page: string | undefined;
  try {
    read = parseLink(text);
  } catch {
    try {
      ({ link: read, page } = parseTwin(text));
    } catch {
      return undefined;
    }
  }
  if (read.kind !== "invite") return undefined;
  const { at, via, key } = read.invite;
  const where = at ?? via ?? page;
  return { key: hex(decodeId(key)), host: where ? new URL(where).hostname : "" };
}

// relayAddress is value when it names a relay a page may dial: a ws or
// wss URL with a host and no credentials, query or fragment.
export function relayAddress(value: string): string | undefined {
  if (value.length > 200 || /[\s\\]/.test(value)) return undefined;
  try {
    const url = new URL(value);
    if (url.protocol !== "wss:" && url.protocol !== "ws:") return undefined;
    if (!url.hostname || url.username || url.password || url.search || url.hash) return undefined;
    return value;
  } catch {
    return undefined;
  }
}

// landing is the address of the session a handoff invite names, on the
// Node that made it.
export function landing(invite: Invite): string | undefined {
  if (!invite.handoff) return undefined;
  const node = Array.from(invite.node.subarray(0, 6), (b) => b.toString(16).padStart(2, "0"));
  return `#/n/${node.join("")}/c/${invite.handoff}`;
}
