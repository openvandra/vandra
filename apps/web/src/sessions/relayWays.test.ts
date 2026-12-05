import { expect, it } from "vitest";
import { MAX_RELAYS } from "./relays.ts";
import { addLayout, relayWays } from "./relayWays.ts";

it("offers Cloudflare first, and only where this Node can deploy", () => {
  expect(relayWays(true)[0]).toBe("cloudflare");
  expect(relayWays(false)).not.toContain("cloudflare");
});

it("lays the ways out for a Network with no relay, and hides them when it cannot add one", () => {
  expect(addLayout(0, MAX_RELAYS, false)).toBe("ways");
  expect(addLayout(1, MAX_RELAYS, false)).toBe("button");
  expect(addLayout(5, MAX_RELAYS, false)).toBe("button");
  expect(addLayout(MAX_RELAYS, MAX_RELAYS, false)).toBe("none");
  expect(addLayout(0, MAX_RELAYS, true)).toBe("none");
});
