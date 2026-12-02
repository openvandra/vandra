import { expect, test } from "vitest";
import { ownerOS } from "./ownerOS.ts";

const meta = (s: string) => ({ meta: new TextEncoder().encode(s) });

test("reads the system from a JSON owner record", () => {
  expect(ownerOS(meta('{"os":"macos","app":"k"}'))).toBe("macos");
});

test("still reads a bare system name from an older Node", () => {
  expect(ownerOS(meta("linux"))).toBe("linux");
});

test("names no system for a malformed record", () => {
  expect(ownerOS(meta('{"os":'))).toBe("");
  expect(ownerOS(meta('{"os":1}'))).toBe("");
});
