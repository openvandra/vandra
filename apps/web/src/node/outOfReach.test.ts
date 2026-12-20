import { expect, it } from "vitest";
import { outOfReach } from "./outOfReach.ts";

it("offers to pair again only once no Node of the Network is reached", () => {
  const tried = { state: "waiting", retries: 2 } as const;
  expect(outOfReach([tried, { state: "closed", retries: 1 }])).toBe(true);
  // One machine offline is that machine's, not the Network's.
  expect(outOfReach([tried, { state: "connected", retries: 0 }])).toBe(false);
  // Still reaching for one the first time.
  expect(outOfReach([tried, { state: "waiting", retries: 0 }])).toBe(false);
  expect(outOfReach([])).toBe(false);
});
