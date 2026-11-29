import { create } from "@bufbuild/protobuf";
import { PairingSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { nextPairing, pairingTitle } from "./pairings.ts";

const pairing = (id: string, startedMs = 1n, expiresMs = 100n) =>
  create(PairingSchema, { id, startedMs, expiresMs });

describe("nextPairing", () => {
  it("handles empty and expired collections including the exact deadline", () => {
    expect(nextPairing([], 50)).toBeUndefined();
    expect(nextPairing([pairing("a", 0n, 49n), pairing("b", 1n, 50n)], 50)).toBeUndefined();
  });
  it("skips expired rows and orders by start then id without changing the mirror", () => {
    const rows = [pairing("old", 0n, 50n), pairing("b"), pairing("c", 2n), pairing("a")];
    expect(nextPairing(rows, 50)?.id).toBe("a");
    expect(rows[0]?.id).toBe("old");
    expect(
      nextPairing(
        rows.filter((p) => p.id !== "a"),
        50,
      )?.id,
    ).toBe("b");
  });
});

it.each([
  [false, "Android · Chrome", "A device asks to pair: Android · Chrome"],
  [true, "Garden Node", "A Node asks to join: Garden Node"],
  [false, "", "A device asks to pair"],
  [true, "", "A Node asks to join"],
])("names pairing requests", (node, name, expected) => {
  expect(pairingTitle(create(PairingSchema, { node, name }))).toBe(expected);
});
