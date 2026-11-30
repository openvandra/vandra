import { expect, it } from "vitest";
import { settled, settledProjects } from "./useArrangement.ts";

it("shows a move until its Node says it, and no longer", () => {
  const placed = new Map([
    ["n:said", { pinned: true, rank: 1n }],
    ["n:waiting", { pinned: false, rank: 2n }],
    ["n:gone", { pinned: false, rank: 3n }],
  ]);
  const rows = new Map([
    ["n:said", { pinned: true, rank: 1n }],
    ["n:waiting", { pinned: false, rank: 0n }],
  ]);
  expect([...settled(placed, (id) => rows.get(id)).keys()]).toEqual(["n:waiting"]);
  // Nothing said yet: the same, not a copy.
  const waiting = new Map([["n:waiting", { pinned: false, rank: 2n }]]);
  expect(settled(waiting, (id) => rows.get(id))).toBe(waiting);

  const ranks = new Map([
    ["n:/w/said", 1n],
    ["n:/w/waiting", 2n],
  ]);
  const kept = new Map([["n:/w/said", 1n]]);
  expect([...settledProjects(ranks, (id) => kept.get(id)).keys()]).toEqual(["n:/w/waiting"]);
});
