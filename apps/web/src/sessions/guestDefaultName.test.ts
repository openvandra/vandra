import { describe, expect, it } from "vitest";
import { randomGuestName, savedGuestName } from "./guestDefaultName.ts";

describe("a guest's name before they give one", () => {
  it("is Guest and four hex digits", () => {
    expect(randomGuestName(new Uint8Array([0x0f, 0xa2, 0xff]))).toBe("Guest 0FA2");
  });
  it("is the name given before, never one that cannot be shown", () => {
    expect(savedGuestName(["", " ", "a\u0000b", "Ann", "Bo"])).toBe("Ann");
    expect(savedGuestName([])).toBeUndefined();
  });
});
