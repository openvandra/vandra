import { EXIT_NO_EXPIRY } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { expiryFrom, grantEnd } from "./grantExpiry.ts";

describe("grant expiry", () => {
  it("reads no expiry as none, an unknown end as unknown, never as past", () => {
    expect(grantEnd(EXIT_NO_EXPIRY)).toBe("none");
    expect(grantEnd(0n)).toBeUndefined();
    expect(grantEnd(86_400_000n)).toEqual(new Date(86_400_000));
  });

  it("takes 1 to 366 whole days, or no expiry", () => {
    expect(expiryFrom("2", false, 0)).toBe(172_800_000n);
    expect(expiryFrom("", true, 0)).toBeUndefined();
    for (const bad of ["0", "367", "1.5", "", "x"]) expect(expiryFrom(bad, false, 0)).toBeNull();
  });
});
