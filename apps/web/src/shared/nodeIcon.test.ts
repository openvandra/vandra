import {
  AndroidIcon,
  AppleIcon,
  BrowserIcon,
  ComputerIcon,
  WindowsNewIcon,
} from "@hugeicons/core-free-icons";
import { expect, test } from "vitest";
import { nodeIcon } from "./nodeIcon.ts";

test.each([
  ["macos", AppleIcon],
  ["ios", AppleIcon],
  ["windows", WindowsNewIcon],
  ["linux", "tux"],
  ["android", AndroidIcon],
  ["freebsd", ComputerIcon],
  ["", ComputerIcon],
  [undefined, ComputerIcon],
] as const)("marks a system %s with its logo", (os, icon) => {
  expect(nodeIcon(os)).toBe(icon);
});

test("marks an unknown system with the fallback", () => {
  expect(nodeIcon("", BrowserIcon)).toBe(BrowserIcon);
  expect(nodeIcon("ios", BrowserIcon)).toBe(AppleIcon);
});
