import { expect, it } from "vitest";
import { addLayout, relayWays } from "./relayWays.ts";

it("offers Cloudflare first, and only where this Node can deploy", () => {
  expect(relayWays(true)[0]).toBe("cloudflare");
  expect(relayWays(false)).not.toContain("cloudflare");
});

it("lays the ways out for a Network with no relay, and hides them when it cannot add one", () => {
  expect(addLayout(0, 3, false)).toBe("ways");
  expect(addLayout(1, 3, false)).toBe("button");
  expect(addLayout(3, 3, false)).toBe("none");
  expect(addLayout(0, 3, true)).toBe("none");
});
