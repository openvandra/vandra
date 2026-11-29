import { expect, test } from "vitest";
import { validateNetworkName } from "./networkName.ts";

test("validates UTF-8 bytes without trimming or rejecting printable Unicode", () => {
  for (const name of [
    "A",
    "  Avery  ",
    "a".repeat(64),
    "李".repeat(21),
    "🌱".repeat(16),
    "\uFEFFAvery",
  ]) {
    expect(validateNetworkName(name), name).toBeUndefined();
  }
  expect(validateNetworkName("")).toBe("network.nameRequired");
  for (const name of ["a".repeat(65), "李".repeat(22), "🌱".repeat(17)]) {
    expect(validateNetworkName(name)).toBe("network.nameLong");
  }
});

test("rejects control characters and malformed Unicode", () => {
  for (const name of ["A\x00", "A\t", "A\n", "A\x1f", "A\x7f", "A\x85", "A\x9f", "A\ud800"]) {
    expect(validateNetworkName(name)).toBe("network.nameInvalid");
  }
});
