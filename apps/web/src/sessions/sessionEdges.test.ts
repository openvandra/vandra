import { expect, it } from "vitest";
import { sessionParents } from "./sessionEdges.ts";

it("never changes ownership for a dependency", () => {
  const parents = sessionParents([
    { type: "parent", from: "a", to: "owner" },
    { type: "depends_on", from: "a", to: "b" },
    { type: "depends_on", from: "b", to: "c" },
  ]);
  expect([...parents]).toEqual([["a", "owner"]]);
});
