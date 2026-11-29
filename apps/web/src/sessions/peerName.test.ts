import { encode, formatInvite, twinLink } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { peerName } from "./peerName.ts";

const bytes = (b: number, n = 32) => new Uint8Array(n).fill(b);
const invite = (key: number, at: string) =>
  formatInvite({
    network: encode(bytes(1)),
    id: encode(bytes(3, 16)),
    key: encode(bytes(key)),
    at,
  });
const found = [
  { key: "02".repeat(32), name: "Studio", link: invite(2, "http://10.0.0.2:7878"), network: "aa" },
];

describe("peerName", () => {
  it("names a pasted link's Node as found nearby", () => {
    expect(peerName(invite(2, "http://10.0.0.9:7878"), found)).toBe("Studio");
  });

  it("falls back to where a Node not found nearby is", () => {
    expect(peerName(invite(4, "https://node.example.com"), found)).toBe("node.example.com");
    expect(
      peerName(twinLink("https://page.example", invite(4, "http://10.0.0.9:7878")), found),
    ).toBe("10.0.0.9");
  });
});
