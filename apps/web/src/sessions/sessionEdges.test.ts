import { expect, it } from "vitest";
import { sessionRelations } from "./sessionEdges.ts";

it("keeps multiple prerequisites and cycles separate from ownership across lists", () => {
  const a = { id: "node:a", title: "A" };
  const b = { id: "node:b", title: "B" };
  const c = { id: "other:a", title: "C" };
  const { parents, dependencies } = sessionRelations(
    [
      { type: "parent", from: a.id, to: "archived" },
      { type: "parent", from: "archived", to: b.id },
      { type: "depends_on", from: a.id, to: b.id },
      { type: "depends_on", from: a.id, to: c.id },
      { type: "depends_on", from: a.id, to: c.id },
      { type: "depends_on", from: c.id, to: a.id },
      { type: "depends_on", from: b.id, to: "archived" },
    ],
    [[a, b], [c]],
  );
  expect([...parents]).toEqual([
    [a.id, "archived"],
    ["archived", b.id],
  ]);
  expect(dependencies).toEqual(
    new Map([
      [a, new Set([b, c])],
      [c, new Set([a])],
    ]),
  );
});
