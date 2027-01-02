import { create, toBinary } from "@bufbuild/protobuf";
import { ItemSchema, TurnSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { LiveHandoff, Transcript } from "./transcript.ts";

const item = (id: string, text = id) =>
  create(ItemSchema, { id, kind: { case: "agent", value: { text } } });
const bytes = (id: string, text = id) => toBinary(ItemSchema, item(id, text));

test("committed messages replace live snapshots and reset drops previous history", () => {
  const history = new Transcript();
  history.append(0n, [bytes("one", "complete")]);
  expect(history.items([item("one", "partial"), item("two")]).map((i) => i.kind)).toEqual([
    item("one", "complete").kind,
    item("two").kind,
  ]);
  expect(history.liveIds([item("one", "partial"), item("two")])).toEqual(["two"]);
  history.append(1n, [bytes("two")]);
  expect(history.liveIds([item("two")])).toEqual([]);
  history.reset();
  expect(history.items([])).toEqual([]);
});

function replay(
  live: LiveHandoff,
  previous: LiveHandoff["incoming"],
  historyPending: boolean,
  livePending: boolean,
) {
  live.historyPending = historyPending;
  live.livePending = livePending;
  return live.visible(previous);
}

test("an unfinished live replay cannot erase a reply after history catches up", () => {
  const history = new Transcript();
  const live = new LiveHandoff();
  const previous = [item("reply", "reading"), item("obsolete")];
  live.incoming = [item("reply", "partial")];
  expect(replay(live, previous, true, true)).toEqual(previous);
  history.append(0n, [bytes("reply", "complete")]);
  const held = replay(live, previous, false, true);
  expect(history.items(held)).toEqual([item("reply", "complete"), item("obsolete")]);
  expect(history.liveIds(held)).toEqual(["obsolete"]);
  live.incoming = [];
  expect(replay(live, held, false, false)).toEqual([]);
  expect(history.items([])).toEqual([item("reply", "complete")]);
});

test("a synced live reply replaces its held copy while history is pending", () => {
  const live = new LiveHandoff();
  live.incoming = [item("reply", "new"), item("next")];
  const held = replay(live, [item("first"), item("reply", "old")], true, false);
  expect(held).toEqual([item("first"), ...live.incoming]);
  expect(replay(live, held, false, false)).toEqual(live.incoming);
});

test("repeated live resets preserve the latest visible versions in reading order", () => {
  const live = new LiveHandoff();
  const old = [item("first"), item("reply", "before")];
  live.incoming = [item("reply", "complete"), item("next")];
  const shown = replay(live, old, true, false);
  expect(shown).toEqual([old[0], ...live.incoming]);
  live.incoming = [];
  const retained = replay(live, shown, true, false);
  expect(retained).toEqual(shown);
  live.incoming = [item("first", "updated")];
  expect(replay(live, retained, true, false)).toEqual([live.incoming[0], ...shown.slice(1)]);
  live.incoming = [];
  expect(replay(live, retained, false, false)).toEqual([]);
});

test("the first visible live batch survives a second reset before history arrives", () => {
  const live = new LiveHandoff();
  live.incoming = [item("reply", "complete")];
  const shown = replay(live, [], true, false);
  live.incoming = [];
  expect(replay(live, shown, true, true)).toEqual(shown);
});

test("history evicts old rows by count and bytes and rejects oversized messages", () => {
  const history = new Transcript();
  history.append(
    0n,
    Array.from({ length: 1001 }, (_, i) => bytes(String(i))),
  );
  expect(history.items([]).length).toBe(1000);
  expect(history.items([])[0].id).toBe("1");
  history.reset();
  history.append(0n, [bytes("one", "x".repeat(4500000)), bytes("two", "x".repeat(4500000))]);
  expect(history.items([]).map((i) => i.id)).toEqual(["two"]);
  expect(() => history.append(2n, [new Uint8Array(8 * 1024 * 1024 + 1)])).toThrow();
  expect(history.items([]).map((i) => i.id)).toEqual(["two"]);
});

test("older pages prepend without replacing live history and stale resets discard their response", async () => {
  const history = new Transcript();
  const epoch = new Uint8Array([1]);
  history.reset(2n, epoch);
  history.append(2n, [bytes("three")]);
  await history.earlier(async () => ({ epoch, offset: 0n, entries: [bytes("one"), bytes("two")] }));
  expect(history.items([]).map((i) => i.id)).toEqual(["one", "two", "three"]);
  expect(history.more).toBe(false);
  history.reset(2n, epoch);
  await history.earlier(async () => {
    history.reset(0n, new Uint8Array([2]));
    history.append(0n, [bytes("new")]);
    return { epoch, offset: 0n, entries: [bytes("old"), bytes("older")] };
  });
  expect(history.items([]).map((i) => i.id)).toEqual(["new"]);
});

test("wrong epochs and noncontiguous ranges never enter history", async () => {
  const history = new Transcript();
  const epoch = new Uint8Array([1]);
  history.reset(2n, epoch);
  history.append(2n, [bytes("three")]);
  await history.earlier(async () => ({
    epoch: new Uint8Array([2]),
    offset: 1n,
    entries: [bytes("two")],
  }));
  expect(history.items([]).map((i) => i.id)).toEqual(["three"]);
  let failed = false;
  try {
    await history.earlier(async () => ({ epoch, offset: 0n, entries: [bytes("gap")] }));
  } catch {
    failed = true;
  }
  expect(failed).toBe(true);
  expect(history.items([]).map((i) => i.id)).toEqual(["three"]);
});

test("attachments follow the turn epoch and recorded user item rather than matching text", () => {
  const history = new Transcript();
  const epoch = new Uint8Array([1]);
  history.reset(10n, epoch);
  history.append(10n, [
    toBinary(
      ItemSchema,
      create(ItemSchema, { id: "user", kind: { case: "user", value: { text: "same prompt" } } }),
    ),
  ]);
  const turn = create(TurnSchema, {
    id: "turn",
    epoch,
    start: 10n,
    end: 11n,
    attachments: [{ name: "synthetic.txt", blob: "file" }],
  });
  expect(history.attachments([turn]).user[0].name).toBe("synthetic.txt");
  expect(history.attachments([{ ...turn, epoch: new Uint8Array([2]) }])).toEqual({});
  expect(history.attachments([{ ...turn, rewound: true }])).toEqual({});
  expect(history.attachments([{ ...turn, start: 9n }])).toEqual({});
});

test("durable offsets survive prepend and deduplication while live-only items have none", async () => {
  const history = new Transcript();
  const epoch = new Uint8Array([7]);
  history.reset(2n, epoch);
  history.append(2n, [bytes("same"), bytes("same", "updated")]);
  const held = history.offsets;
  expect(history.items([item("live")]).map((i) => i.id)).toEqual(["same", "live"]);
  expect(history.offsets.get("same")).toBe(3n);
  expect(history.offsets.has("live")).toBe(false);
  expect(history.offsets).toBe(held);
  await history.earlier(async () => ({
    epoch,
    offset: 0n,
    entries: [bytes("first"), bytes("second")],
  }));
  expect(history.offsets.get("same")).toBe(3n);
  expect(history.offsets.get("first")).toBe(0n);
  expect(history.epoch).toEqual(epoch);
  history.reset(0n, new Uint8Array([8]));
  expect(history.offsets.size).toBe(0);
  expect(history.epoch).toEqual(new Uint8Array([8]));
});

test("turn attachments do not migrate to a steer or a later turn", () => {
  const history = new Transcript();
  const epoch = new Uint8Array([5]);
  history.reset(0n, epoch);
  history.append(
    0n,
    [true, false].map((steer, n) =>
      toBinary(
        ItemSchema,
        create(ItemSchema, {
          id: String(n),
          kind: { case: "user", value: { steer, text: "Example" } },
        }),
      ),
    ),
  );
  const earlier = create(TurnSchema, {
    id: "01",
    epoch,
    startedMs: 1n,
    attachments: [{ name: "earlier.png" }],
  });
  const next = create(TurnSchema, { id: "02", epoch, start: 1n, startedMs: 2n });
  expect(history.attachments([earlier, next])).toEqual({});
});

test("running first turn attaches files before the Node records its transcript epoch", () => {
  const history = new Transcript();
  const epoch = new Uint8Array([9]);
  history.reset(0n, epoch);
  history.append(0n, [
    toBinary(
      ItemSchema,
      create(ItemSchema, {
        id: "first-user",
        kind: {
          case: "user",
          value: { text: "Hello\n\n[Attached: /tmp/uploads/photo.jpg]" },
        },
      }),
    ),
  ]);
  const runningFirst = create(TurnSchema, {
    id: "0001",
    epoch: new Uint8Array(),
    start: 0n,
    startedMs: 100n,
    attachments: [{ name: "photo.jpg", blob: "blob-1" }],
  });
  expect(history.attachments([runningFirst])["first-user"]?.[0]?.name).toBe("photo.jpg");
  // An ended turn whose empty epoch was never updated does not match a populated epoch.
  expect(history.attachments([{ ...runningFirst, outcome: {} }])).toEqual({});
  // A running turn starting past offset 0 with an empty epoch does not match.
  expect(history.attachments([{ ...runningFirst, start: 1n }])).toEqual({});
});
