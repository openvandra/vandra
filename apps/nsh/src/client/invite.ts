import type { PairTarget } from "@openvandra/keywire/nodekit";
import { decodeId, parseLink, parseTwin } from "@vandra/app";

import { type EndpointPolicy, validateEndpoint } from "./endpoint.ts";

export function pairingTarget(text: string, policy: EndpointPolicy = "macos"): PairTarget {
  const input = text.trim();
  const { link, page } = input.startsWith("vandra:")
    ? { link: parseLink(input), page: "" }
    : parseTwin(input);
  if (link.kind !== "invite") throw new Error("Paste a Node pairing link.");
  const relay = link.invite.via && link.invite.relay;
  const endpoint = relay
    ? { relay: { url: validateEndpoint(link.invite.via!, policy), node: decodeId(relay) } }
    : { url: validateEndpoint(`${(link.invite.at || page).replace(/^http/, "ws")}/ws`, policy) };
  if (!link.invite.secret) throw new Error("Create a fresh pairing link on the Node.");
  return {
    network: decodeId(link.invite.network),
    node: decodeId(link.invite.key),
    secret: decodeId(link.invite.secret),
    ...endpoint,
    data: new TextEncoder().encode(JSON.stringify({ os: policy })),
  };
}
