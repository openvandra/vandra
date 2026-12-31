import { expect, it } from "vitest";
import { entryNode, lastNode } from "./nodePreference.ts";

it("defaults to the last used known Node, else the entry Node", () => {
  expect(lastNode(["entry", "other"], "entry", "other")).toBe("other");
  expect(lastNode(["entry"], "entry", "removed")).toBe("entry");
  expect(lastNode(["entry", "other"], "entry", null)).toBe("entry");
});

it("falls back to a surviving Node when the paired entry Node is removed", () => {
  const entry = { entry: { key: "genesis" } };
  const surviving = { entry: { key: "beta" } };
  expect(entryNode([entry, surviving], "genesis")).toBe(entry);
  expect(entryNode([surviving], "genesis")).toBe(surviving);
  expect(entryNode([], "genesis")).toBeUndefined();
});
