import { create } from "@bufbuild/protobuf";
import {
  AttachmentSchema,
  ItemSchema,
  SessionSchema,
  SessionState,
  TurnSchema,
  turnId,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { projectRows } from "./rowProjection.ts";
import { promptPlacements, turnBounds } from "./turnPrompts.ts";

const epoch = new Uint8Array([1]);
const session = () => create(SessionSchema, { turns: 1n, state: SessionState.RUNNING });
const turn = () =>
  create(TurnSchema, {
    id: "0001",
    prompt: "Synthetic prompt",
    epoch,
    start: 8n,
    startedMs: 1000n,
  });
const user = () =>
  create(ItemSchema, {
    id: "recorded",
    kind: { case: "user", value: { text: "Synthetic prompt" } },
  });

test("Node prompt projects before output until the durable or live user arrives", () => {
  const held = turn();
  const output = create(ItemSchema, {
    id: "output",
    kind: { case: "agent", value: { text: "Reply" } },
  });
  const offsets = new Map([["output", 9n]]);
  expect(promptPlacements(session(), [held], [output], offsets, 8n, epoch)).toEqual([
    { turn: held, before: 0 },
  ]);
  const items = [user(), output];
  offsets.set("recorded", 8n);
  expect(promptPlacements(session(), [held], items, offsets, 8n, epoch)).toEqual([]);
  offsets.delete("recorded");
  expect(promptPlacements(session(), [held], items, offsets, 8n, epoch)).toEqual([]);
  expect(items.map((item) => item.id)).toEqual(["recorded", "output"]);
  expect(offsets.has("prompt:0001")).toBe(false);
});

test("prompt ranges respect epochs, retained history, rewinds and external turns", () => {
  const held = turn();
  const project = () => promptPlacements(session(), [held], [], new Map(), 8n, epoch);
  held.epoch = new Uint8Array([2]);
  expect(project()).toEqual([]);
  held.epoch = epoch;
  held.start = 7n;
  expect(project()).toEqual([]);
  held.start = 8n;
  held.rewound = true;
  expect(project()).toEqual([]);
  held.rewound = false;
  held.external = true;
  expect(project()).toEqual([]);
});

test("running first turn matches recorded user item before its transcript epoch is filled in", () => {
  const held = create(TurnSchema, {
    id: "0001",
    prompt: "Synthetic prompt",
    epoch: new Uint8Array(),
    start: 0n,
    startedMs: 1000n,
    attachments: [create(AttachmentSchema, { name: "photo.jpg", blob: "blob-1" })],
  });
  const row = user();
  const offsets = new Map([[row.id, 0n]]);
  const matches = new Map<string, ReturnType<typeof turn>>();
  expect(promptPlacements(session(), [held], [row], offsets, 0n, epoch, matches)).toEqual([]);
  expect(matches.get(row.id)).toBe(held);
  // Once ended without a matching epoch, it no longer matches.
  expect(
    promptPlacements(session(), [{ ...held, outcome: {} }], [row], offsets, 0n, epoch),
  ).toEqual([]);
});

test("unbegun attachment-only prompts follow history; idle turns are not invented", () => {
  const held = turn();
  held.startedMs = 0n;
  held.prompt = "";
  held.attachments = [create(AttachmentSchema, { name: "synthetic.txt", blob: "fixture" })];
  const row = user();
  const offsets = new Map([[row.id, 7n]]);
  expect(promptPlacements(session(), [held], [row], offsets, 0n, epoch)).toEqual([
    { turn: held, before: 1 },
  ]);
  const idle = session();
  idle.state = SessionState.IDLE;
  expect(promptPlacements(idle, [held], [], new Map(), 0n, epoch)).toEqual([]);
});

const entry = (id: string, kind: "user" | "agent" = "agent", attachedTo = "") =>
  create(ItemSchema, {
    id,
    kind:
      kind === "user"
        ? { case: "user", value: { text: id, attachedTo } }
        : { case: "agent", value: { text: id } },
  });
const own = (n: bigint, start: bigint, more = {}) =>
  create(TurnSchema, {
    id: turnId(n),
    epoch,
    start,
    startedMs: 1n,
    woken: true,
    outcome: {},
    ...more,
  });
const recorded = (items: { id: string }[], count = items.length) =>
  new Map(items.slice(0, count).map((item, i) => [item.id, BigInt(i)]));

test("a turn the agent began on its own starts at its first entry", () => {
  const items = [entry("u1", "user"), entry("a1"), entry("w1"), entry("w2"), entry("u2", "user")];
  const starts = (records: ReturnType<typeof own>[], base = 0n, count = 5) => [
    ...turnBounds()("s", 0n, records, items, recorded(items, count), base, epoch).starts,
  ];
  expect(starts([own(2n, 2n)])).toEqual(["w1"]);
  // A message already begins a turn, and turns with nothing in them begin none.
  expect(starts([own(2n, 4n)])).toEqual([]);
  expect(starts([own(2n, 2n), own(3n, 2n)])).toEqual(["w1"]);
  expect(starts([own(2n, 9n)])).toEqual([]);
  expect(starts([own(2n, 2n, { woken: false })])).toEqual([]);
  expect(starts([own(2n, 2n, { rewound: true })])).toEqual([]);
  expect(starts([own(2n, 2n, { epoch: new Uint8Array([2]) })])).toEqual([]);
  expect(starts([own(2n, 0n, { startedMs: 0n, outcome: undefined })])).toEqual([]);
  expect(starts([own(2n, 2n)], 3n)).toEqual([]);
  expect(
    projectRows(items, [], new Map(), new Set(["w1"])).map(({ row }) => [
      row.id,
      row.items.map((item) => item.id),
    ]),
  ).toEqual([
    ["u1", []],
    ["a1", ["a1"]],
    ["w1", ["w1", "w2"]],
    ["u2", []],
  ]);
});

test("a woken turn keeps its place however its record, output and history arrive", () => {
  const items = [entry("u1", "user"), entry("a0"), entry("a1"), entry("w1"), entry("w2")];
  const find = turnBounds();
  const at = (records: ReturnType<typeof own>[], shown: number, count: number) => {
    const { starts, waiting } = find(
      "s",
      0n,
      records,
      items.slice(0, shown),
      recorded(items, count),
      0n,
      epoch,
    );
    return [[...starts], waiting];
  };
  const running = own(2n, 3n, { outcome: undefined });
  expect(at([own(2n, 0n, { startedMs: 0n, outcome: undefined })], 3, 2)).toEqual([[], false]);
  // The last answer is not in history yet: it is not the new turn's.
  expect(at([running], 3, 2)).toEqual([[], true]);
  expect(at([running], 4, 2)).toEqual([["w1"], false]);
  // The end is heard before history has any of it.
  expect(at([own(2n, 3n)], 5, 2)).toEqual([["w1"], false]);
  expect(at([own(2n, 3n)], 5, 3)).toEqual([["w1"], false]);
  expect(at([own(2n, 3n)], 5, 5)).toEqual([["w1"], false]);
  // A later turn has shown nothing yet, whatever an abandoned one left.
  expect(at([running, own(3n, 5n, { woken: false, outcome: undefined })], 3, 3)).toEqual([
    [],
    true,
  ]);
});

test("a late part of an earlier message does not take a woken turn's place", () => {
  const items = [entry("u1", "user"), entry("a1"), entry("late", "user", "u1"), entry("w1")];
  const { starts } = turnBounds()("s", 0n, [own(2n, 2n)], items, recorded(items), 0n, epoch);
  expect([...starts]).toEqual(["w1"]);
  expect(projectRows(items, [], new Map(), starts).map(({ row }) => row.id)).toEqual([
    "u1",
    "a1",
    "w1",
  ]);
});

test("turns from outside the session neither count nor hide the running one", () => {
  const items = [entry("u1", "user"), entry("a1")];
  const outside = own(9n, 0n, { external: true });
  outside.id = "x0000000000000009";
  const records = [own(1n, 0n, { woken: false, end: 2n }), own(2n, 2n, { outcome: undefined })];
  const { starts, before, waiting } = turnBounds()(
    "s",
    2n,
    [...records, outside],
    items,
    recorded(items),
    0n,
    epoch,
  );
  expect([[...starts], before, waiting]).toEqual([[], true, true]);
});

test("a turn that ends with nothing leaves the one before it as it was", () => {
  const items = [entry("u1", "user"), entry("a1")];
  const { before, waiting } = turnBounds()(
    "s",
    2n,
    [own(1n, 0n, { woken: false, end: 2n }), own(2n, 2n, { end: 2n })],
    items,
    recorded(items),
    0n,
    epoch,
  );
  expect([before, waiting]).toEqual([true, false]);
});

test("work heard before its turn's record begins a row and keeps it", () => {
  const items = [entry("u1", "user"), entry("a1"), entry("w1"), entry("w2")];
  const find = turnBounds();
  const at = (count: bigint, records: ReturnType<typeof own>[], shown: number, kept: number) => {
    const bounds = find(
      "s",
      count,
      records,
      items.slice(0, shown),
      recorded(items, kept),
      0n,
      epoch,
    );
    return [[...bounds.starts], bounds.before];
  };
  // The first answer is still live, and nothing says yet where its turn ended.
  const first = own(1n, 0n, { woken: false, outcome: undefined });
  expect(at(1n, [first], 2, 1)).toEqual([[], false]);
  // The new turn is known before it has begun: the answer is not its.
  expect(at(2n, [first], 2, 1)).toEqual([[], true]);
  expect(at(2n, [first], 3, 1)).toEqual([["w1"], false]);
  const ended = own(1n, 0n, { woken: false, end: 2n });
  expect(at(2n, [ended], 3, 1)).toEqual([["w1"], false]);
  expect(at(2n, [ended, own(2n, 2n, { outcome: undefined })], 4, 1)).toEqual([["w1"], false]);
  expect(at(2n, [ended, own(2n, 2n, { end: 4n })], 4, 4)).toEqual([["w1"], false]);
});

test("the session being read is not a turn beginning", () => {
  const items = [entry("u1", "user"), entry("a1")];
  const find = turnBounds();
  const at = (count: bigint, shown: number) =>
    find("s", count, [], items.slice(0, shown), recorded(items), 0n, epoch).before;
  expect(at(0n, 0)).toBe(false);
  expect(at(3n, 0)).toBe(false);
  expect(at(3n, 2)).toBe(false);
});

test("a turn known by its count alone begins a row that history keeps", () => {
  const items = [entry("u1", "user"), entry("a1"), entry("w1"), entry("w2")];
  const find = turnBounds();
  const at = (count: bigint, shown: number, kept: number) => {
    const bounds = find("s", count, [], items.slice(0, shown), recorded(items, kept), 0n, epoch);
    return [[...bounds.starts], bounds.before];
  };
  expect(at(1n, 2, 2)).toEqual([[], false]);
  expect(at(2n, 2, 2)).toEqual([[], true]);
  expect(at(2n, 3, 2)).toEqual([["w1"], false]);
  expect(at(2n, 4, 4)).toEqual([["w1"], false]);
});

test("work heard before its turn is counted begins a row, and a notice does not", () => {
  const notice = create(ItemSchema, { id: "n1", kind: { case: "notice", value: {} } });
  const items = [entry("u1", "user"), entry("a1"), notice, entry("w1")];
  const find = turnBounds();
  const ended = own(1n, 0n, { woken: false, end: 2n });
  const at = (count: bigint, shown: number) => [
    ...find("s", count, [ended], items.slice(0, shown), recorded(items, 2), 0n, epoch).starts,
  ];
  expect(at(1n, 2)).toEqual([]);
  expect(at(1n, 3)).toEqual([]);
  expect(at(1n, 4)).toEqual(["w1"]);
  expect(at(2n, 4)).toEqual(["w1"]);
});

test("a turn that began while another session was on screen is not the answer's", () => {
  const items = [entry("u1", "user"), entry("a1")];
  const known = new Map();
  const at = (key: string, count: bigint, records: ReturnType<typeof own>[] = []) => {
    // Each visit draws the session anew.
    const bounds = turnBounds(known)(key, count, records, items, recorded(items), 0n, epoch);
    return [bounds.before, bounds.waiting];
  };
  const first = own(1n, 0n, { woken: false, outcome: undefined });
  expect(at("a", 1n, [first])).toEqual([false, false]);
  expect(at("b", 7n)).toEqual([false, false]);
  expect(at("a", 2n, [first])).toEqual([true, true]);
  expect(at("a", 2n, [first, own(2n, 2n, { end: 2n })])).toEqual([true, false]);
});
