import { expect, test } from "vitest";
import { pagesCallout } from "./pagesCallout.ts";

test("a touch-first screen counts the agent's pages on the panel's button; with a mouse, the small window shows them", () => {
  expect(pagesCallout(true, [false, false, false])).toEqual({
    kind: "count",
    count: 3,
    attention: false,
  });
  expect(pagesCallout(true, [false, true])).toEqual({ kind: "count", count: 2, attention: true });
  expect(pagesCallout(false, [false, true])).toEqual({ kind: "window" });
  expect(pagesCallout(true, [])).toBeNull();
  expect(pagesCallout(false, undefined)).toBeNull();
});
