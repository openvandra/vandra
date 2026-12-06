import { execFileSync } from "node:child_process";
import { encode, formatInvite, parseLink, twinLink } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { installCommand, joinWays, shellQuoted } from "./addMachine.ts";

const bytes = (b: number, n = 32) => encode(new Uint8Array(n).fill(b));
const base = { network: bytes(1), id: bytes(3, 16), key: bytes(2), secret: bytes(4) };
const lan = twinLink(
  "http://192.168.1.20:7878",
  formatInvite({ ...base, at: "http://192.168.1.20:7878" }),
);
const loop = twinLink(
  "http://127.0.0.1:7878",
  formatInvite({ ...base, at: "http://127.0.0.1:7878" }),
);
const relayed = twinLink(
  "https://app.example",
  formatInvite({ ...base, via: "wss://one.example", relay: bytes(5, 16) }),
);
const relays = [
  { url: "wss://one.example", connected: true },
  { url: "wss://two.example", connected: true },
  { url: "wss://down.example", connected: false },
  { url: "ws://127.0.0.1:9000", connected: true },
];

describe("add a machine", () => {
  it("passes the link to the script as one word, whatever it holds", () => {
    const link = "https://example.test/#/networks/a'b;$(touch x)`id` c";
    const echoed = execFileSync("sh", ["-c", `printf %s ${shellQuoted(link)}`]).toString();
    expect(echoed).toBe(link);
    expect(installCommand("https://n.test/#/networks/k")).toBe(
      "curl -fsSL https://vandra.live/install.sh | sh -s -- 'https://n.test/#/networks/k'",
    );
  });

  it("offers each connected relay first, then the local network", () => {
    const ways = joinWays([loop, lan, relayed], relays);
    expect(ways.map((w) => w.key)).toEqual([
      "relay wss://one.example",
      "relay wss://two.example",
      "lan",
    ]);
    const two = parseLink(ways[1]!.link);
    expect(two.kind === "invite" && two.invite).toMatchObject({
      ...base,
      via: "wss://two.example",
      relay: bytes(5, 16),
    });
    expect(ways[2]!.link).toBe(lan);
  });

  it("falls back to the link another device opens, never loopback", () => {
    expect(joinWays([loop], relays)).toEqual([]);
    expect(joinWays([loop, "https://n.test/#/networks/k"], [])).toEqual([
      { kind: "site", key: "site", link: "https://n.test/#/networks/k" },
    ]);
  });
});
