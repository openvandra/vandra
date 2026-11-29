import { expect, it } from "vitest";
import { browserOS } from "./browserOS.ts";

it.each([
  ["macOS", "", "macos"],
  ["Android", "Mozilla/5.0 (X11; Linux x86_64)", "android"],
  ["Chrome OS", "Mozilla/5.0 (X11; CrOS x86_64 14541.0.0)", ""],
  [
    undefined,
    "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Version/18.0 Mobile/15E148 Safari/604.1",
    "ios",
  ],
  [
    undefined,
    "Mozilla/5.0 (Linux; Android 14; Example) AppleWebKit/537.36 Chrome/130.0.0.0 Mobile Safari/537.36",
    "android",
  ],
  [undefined, "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Firefox/130.0", "windows"],
  [
    undefined,
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Version/18.0 Safari/605.1.15",
    "macos",
  ],
  [undefined, "Mozilla/5.0 (X11; Linux x86_64; rv:130.0) Gecko/20100101 Firefox/130.0", "linux"],
  [undefined, "Mozilla/5.0 (X11; CrOS x86_64 14541.0.0) Chrome/130.0.0.0", ""],
  ["", "", ""],
] as const)("reads %s / %s as %s", (platform, ua, os) => expect(browserOS(platform, ua)).toBe(os));
