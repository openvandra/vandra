import { describe, expect, it } from "vitest";
import { kept, visited } from "./panels.ts";

describe("kept", () => {
  it("keeps those used last, the one changed among them", () => {
    let all = new Map<string, number>();
    for (const key of ["a", "b", "c"]) all = kept(all, key, 0, (v) => v + 1, 3);
    all = kept(all, "a", 0, (v) => v + 1, 3);
    all = kept(all, "d", 0, (v) => v + 1, 3);
    expect([...all]).toEqual([
      ["c", 1],
      ["a", 2],
      ["d", 1],
    ]);
  });
});

describe("visited", () => {
  it("puts a page newly shown first, once, and keeps only the latest", () => {
    const p = (id: string) => ({ id });
    let visits = visited([], [], [p("a")], 1, 2);
    visits = visited(visits, [p("a")], [p("b")], 2, 2);
    // Shown still, it does not count again.
    expect(visited(visits, [p("b")], [p("b")], 3, 2)).toBe(visits);
    visits = visited(visits, [p("b")], [p("a")], 4, 2);
    visits = visited(visits, [p("a")], [p("c")], 5, 2);
    expect(visits.map((v) => [v.page.id, v.at])).toEqual([
      ["c", 5],
      ["a", 4],
    ]);
  });
});
