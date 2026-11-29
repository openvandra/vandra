import { encode, formatInvite, twinLink } from "@vandra/app";
import { expect, test } from "vitest";
import { linkOfHash } from "../sessions/route.ts";
import { landing, parseInvite, readLink } from "./invite.ts";

const bytes = (b: number, n = 32) => new Uint8Array(n).fill(b);
const session = encode(bytes(5, 16));
const link = formatInvite({
  network: encode(bytes(1)),
  id: encode(bytes(10, 16)),
  key: encode(bytes(2)),
  secret: encode(bytes(3)),
  at: "https://node.example",
  open: session,
});
const hashOf = (twin: string) => twin.slice(twin.indexOf("#"));

test("reads an invite from its twin or as the apps hand it on", () => {
  for (const hash of [
    hashOf(twinLink("https://page.example", link)),
    `#/open/${encodeURIComponent(link)}`,
  ]) {
    const invite = parseInvite(hash);
    expect(invite?.network).toEqual(bytes(1));
    expect(invite?.node).toEqual(bytes(2));
    expect(invite?.inviteID).toEqual(bytes(10, 16));
    expect(invite?.secret).toEqual(bytes(3));
    expect(invite?.url).toBe("wss://node.example/ws");
    expect(invite && landing(invite)).toBe(`#/n/020202020202/c/${session}`);
  }
});

test("a knock has no secret and a relayed invite its relay", () => {
  const knock = formatInvite({
    network: encode(bytes(1)),
    id: encode(bytes(10, 16)),
    key: encode(bytes(2)),
    via: "wss://relay.example/",
    relay: encode(bytes(4, 16)),
  });
  const invite = parseInvite(hashOf(twinLink("https://page.example", knock)));
  expect(invite?.secret).toBeUndefined();
  expect(invite?.url).toBeUndefined();
  expect(invite?.relayURL).toBe("wss://relay.example/");
  expect(invite?.relayNode).toEqual(bytes(4, 16));
});

test("only a link in the address is read, and what is not one is no invite", () => {
  for (const hash of [
    "#/settings",
    "#/relays",
    "#/open/https%3A%2F%2Fnode.example",
    "#/open/%E0%A4%A",
    `#pair=${"01".repeat(32)}`,
  ])
    expect(linkOfHash(hash)).toBeUndefined();
  expect(parseInvite("#/relays/relay.example")).toBeUndefined();
  expect(parseInvite(hashOf(twinLink("https://page.example", link)).replace("key=", "kee="))).toBe(
    undefined,
  );
});

test("a link of a kind not known here is unsupported, not malformed", () => {
  expect(readLink(linkOfHash("#/planets/x"))).toEqual({ kind: "unsupported" });
  expect(readLink(linkOfHash("#/networks/x"))).toBeUndefined();
});
