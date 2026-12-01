import { describe, expect, it } from "vitest";
import { listed } from "../components/agent-app/listed.ts";
import {
  conversationPlaces,
  movedBefore,
  projectPlaces,
  ranked,
  sessionPlaces,
  unpinnedPlace,
} from "./arrange.ts";

const a = "a".repeat(64);
const b = "b".repeat(64);

describe("movedBefore", () => {
  const list = ["1", "2", "3", "4"];
  it("moves an item before another, or after one, or to the end", () => {
    expect(movedBefore(list, "4", "2")).toEqual(["1", "4", "2", "3"]);
    expect(movedBefore(list, "1", "4")).toEqual(["2", "3", "1", "4"]);
    expect(movedBefore(list, "1", undefined, "3")).toEqual(["2", "3", "1", "4"]);
    expect(movedBefore(list, "2", undefined)).toEqual(["1", "3", "4", "2"]);
    // Into the list from another, as when one is pinned.
    expect(movedBefore(list, "9", "1")).toEqual(["9", "1", "2", "3", "4"]);
  });
  it("leaves the list as it was where the place is not in it", () => {
    expect(movedBefore(list, "1", "x")).toEqual(list);
    expect(movedBefore(list, "1", undefined, "x")).toEqual(list);
  });
});

it("ranks a list from 1, telling each Node of its own", () => {
  const order = [`${a}:s1`, `${b}:s2`, `${a}:s3`];
  expect(sessionPlaces(order)).toEqual(
    new Map([
      [
        a,
        [
          { sessionId: "s1", rank: 1n },
          { sessionId: "s3", rank: 3n },
        ],
      ],
      [b, [{ sessionId: "s2", rank: 2n }]],
    ]),
  );
  expect(projectPlaces([`${b}:/w/one`, `${a}:/w/two`])).toEqual(
    new Map([
      [b, [{ path: "/w/one", rank: 1n }]],
      [a, [{ path: "/w/two", rank: 2n }]],
    ]),
  );
  expect(unpinnedPlace(`${a}:s1`)).toEqual(new Map([[a, [{ sessionId: "s1", pinned: false }]]]));
});

it("lists those never placed first, as they come, then the placed by rank", () => {
  const items = [
    { id: "new", rank: 0n },
    { id: "third", rank: 3n },
    { id: "first", rank: 1n },
    { id: "newer", rank: 0n },
  ];
  expect(ranked(items, (i) => i.rank).map((i) => i.id)).toEqual(["new", "newer", "first", "third"]);
});

describe("conversationPlaces", () => {
  const c = (id: string) => ({ id: `${a}:${id}` });
  const lists = {
    pinned: [c("p1"), c("p2")],
    loose: [c("l1"), c("l2")],
    conversationsOf: [
      { conversations: [c("x1"), c("x2"), c("x3")] },
      { conversations: [c("y1"), c("y2")] },
    ],
  };
  const ranks = (places: ReturnType<typeof conversationPlaces>) =>
    (places.get(a) ?? []).map((p) => `${p.sessionId}:${p.rank}`);

  it("ranks its own list as it now is", () => {
    const move = { conversation: c("x3").id, before: c("x1").id };
    expect(ranks(conversationPlaces(move, lists))).toEqual(["x3:1", "x1:2", "x2:3"]);
    const loose = { conversation: c("l1").id, after: c("l2").id };
    expect(ranks(conversationPlaces(loose, lists))).toEqual(["l2:1", "l1:2"]);
  });

  it("rejects drops between pinned, project and no-project lists in either direction", () => {
    const ids = [c("p1").id, c("x1").id, c("y1").id, c("l1").id];
    for (const conversation of ids) {
      for (const before of ids.filter((id) => id !== conversation)) {
        expect(conversationPlaces({ conversation, before }, lists).size).toBe(0);
        expect(conversationPlaces({ conversation, after: before }, lists).size).toBe(0);
      }
    }
  });
});

it("reorders ranks without carrying stale pin state", () => {
  const one = { id: `${a}:one` },
    two = { id: `${a}:two` };
  const lists = { pinned: [], loose: [one, two], conversationsOf: [] };
  expect(conversationPlaces({ conversation: two.id, before: one.id }, lists).get(a)).toEqual([
    { sessionId: "two", rank: 1n },
    { sessionId: "one", rank: 2n },
  ]);
  expect(
    conversationPlaces({ conversation: one.id }, { ...lists, pinned: [one, two] }).get(a),
  ).toEqual([
    { sessionId: "two", rank: 1n },
    { sessionId: "one", rank: 2n },
  ]);
});

it("keeps hidden rows in place on the first arrangement and when the open row moves up", () => {
  const rows = Array.from({ length: 8 }, (_, i) => ({ id: `${a}:s${i}`, rank: 0n }));
  const visible = listed(rows, 3, rows[7]!.id);
  expect(visible.map((c) => c.id)).toEqual([rows[0]!.id, rows[1]!.id, rows[2]!.id, rows[7]!.id]);
  const arranged = (places: ReturnType<typeof conversationPlaces>) => {
    const ranks = new Map(places.get(a)!.map((p) => [`${a}:${p.sessionId}`, p.rank]));
    return ranked(rows, (row) => ranks.get(row.id) ?? row.rank).map((row) => row.id);
  };
  // The first arrangement gives previously unranked rows ranks too. Dropping
  // after the visible prefix must still leave every hidden row behind it.
  const places = conversationPlaces(
    { conversation: visible[0]!.id, after: visible[2]!.id },
    { pinned: [], loose: rows, conversationsOf: [] },
  );
  expect(arranged(places)).toEqual(
    [rows[1]!, rows[2]!, rows[0]!, ...rows.slice(3)].map((row) => row.id),
  );
  // The open row can leave the hidden suffix; every other row keeps its
  // position relative to the others, including those still hidden.
  const project = conversationPlaces(
    { conversation: rows[7]!.id, before: rows[0]!.id },
    { pinned: [], loose: [], conversationsOf: [{ conversations: rows }] },
  );
  expect(arranged(project)).toEqual([rows[7]!, ...rows.slice(0, 7)].map((row) => row.id));
});
