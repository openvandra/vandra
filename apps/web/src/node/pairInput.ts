import { normalizeReach } from "@openvandra/keywire/discovery";
import { linkOfHash } from "../sessions/route.ts";
import { type Address, readAddress } from "./address.ts";

// PairInput is what a person gave the unpaired page to pair by: a link to
// open, as the page reads one it is opened with; a code a Node shows, to
// look up at a relay; or the address of a Node or relay.
export type PairInput =
  | { kind: "link"; hash: string }
  | { kind: "code"; code: string }
  | { kind: "address"; address: Address };

// readPairInput tells apart what was typed, a link first: a vandra:// link
// or its web twin on any origin; then a code; then an address. Undefined
// where it is none of them.
export function readPairInput(typed: string): PairInput | undefined {
  const value = typed.trim();
  if (!value) return undefined;
  if (/^vandra:/i.test(value) || twinOf(value) !== undefined)
    return { kind: "link", hash: `#/open/${encodeURIComponent(value)}` };
  const code = normalizeReach(value);
  if (code) return { kind: "code", code };
  const address = readAddress(value);
  return address && { kind: "address", address };
}

// twinOf is the link a web twin holds, "<origin>/#/<link>", if it is one.
function twinOf(value: string): string | undefined {
  const hash = /^https?:\/\/[^/?#]+\/?(#\/.*)$/is.exec(value)?.[1];
  return hash === undefined ? undefined : linkOfHash(hash);
}
