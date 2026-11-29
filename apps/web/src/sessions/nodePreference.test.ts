import { expect, it } from "vitest";
import { lastNode } from "./nodePreference.ts";

it("defaults to the last used known Node, else the entry Node", () => {
  expect(lastNode(["entry", "other"], "entry", "other")).toBe("other");
  expect(lastNode(["entry"], "entry", "removed")).toBe("entry");
  expect(lastNode(["entry", "other"], "entry", null)).toBe("entry");
});
