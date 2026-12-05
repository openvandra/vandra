import { expect, it } from "vitest";
import { readPairInput } from "./pairInput.ts";

it("tells a link, a code and an address apart, a link first", () => {
  const link = "vandra://relays/relay.example.com";
  expect(readPairInput(` ${link} `)).toEqual({
    kind: "link",
    hash: `#/open/${encodeURIComponent(link)}`,
  });
  // A twin is a link on whatever origin it was copied from.
  expect(readPairInput("https://elsewhere.example/#/relays/relay.example.com")?.kind).toBe("link");
  // A page of the app's own is no link, nor an address.
  expect(readPairInput("https://elsewhere.example/#/settings")).toBeUndefined();
  expect(readPairInput("abcd-2345")).toEqual({ kind: "code", code: "ABCD2345" });
  expect(readPairInput("192.168.1.10")).toMatchObject({
    kind: "address",
    address: { page: "http://192.168.1.10:7878/" },
  });
  // Too long for a code, so an address.
  expect(readPairInput("abcd23456")?.kind).toBe("address");
  expect(readPairInput("   ")).toBeUndefined();
  expect(readPairInput("not an address")).toBeUndefined();
});
