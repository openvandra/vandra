import { expect, it } from "vitest";
import { browserName } from "./browserName.ts";

it.each([
  [
    "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Version/18.0 Mobile/15E148 Safari/604.1",
    "iPhone · Safari",
  ],
  [
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/130.0.0.0 Safari/537.36",
    "Mac · Chrome",
  ],
  [
    "Mozilla/5.0 (Linux; Android 14; Example) AppleWebKit/537.36 Chrome/130.0.0.0 Mobile Safari/537.36",
    "Android · Chrome",
  ],
  [
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/130.0.0.0 Safari/537.36 Edg/130.0.0.0",
    "Windows · Edge",
  ],
  [
    "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) CriOS/130.0.0.0 Mobile Safari/604.1",
    "iPhone · Chrome",
  ],
  [
    "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) FxiOS/130.0 Mobile Safari/604.1",
    "iPhone · Firefox",
  ],
  [
    "Mozilla/5.0 (iPad; CPU OS 18_0 like Mac OS X) Version/18.0 Mobile Safari/604.1",
    "iPad · Safari",
  ],
  ["", "Browser"],
  ["unknown", "Browser"],
  ["Chrome/130.0", "Browser"],
  ["Android unknown", "Browser"],
])("names %s", (ua, expected) => expect(browserName(ua)).toBe(expected));
