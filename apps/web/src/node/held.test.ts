import { expect, it } from "vitest";
import { Held } from "./held.ts";

it("lets the least lately used go past its count or its bytes", () => {
  const held = new Held<string>(2, 10, (s) => s.length);
  held.set("a", "aaa");
  held.set("b", "bbb");
  // Used again, a is the latest.
  held.get("a");
  held.set("c", "ccc");
  expect([held.get("a"), held.get("b"), held.get("c")]).toEqual(["aaa", undefined, "ccc"]);
  held.set("d", "dddddddd");
  expect([held.get("a"), held.get("c"), held.get("d")]).toEqual([undefined, undefined, "dddddddd"]);
  // One too large for it all is not held, nor lets the rest go.
  held.set("e", "e".repeat(11));
  expect([held.get("d"), held.get("e")]).toEqual(["dddddddd", undefined]);
});
