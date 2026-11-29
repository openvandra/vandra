import { create, type MessageInitShape, toBinary } from "@bufbuild/protobuf";
import { expect, test } from "vitest";
import { LiveEntrySchema } from "./gen/vandra/app/v1/app_pb.ts";
import { LiveItems, Resets, Resubscribes } from "./live.ts";

const entry = (change: MessageInitShape<typeof LiveEntrySchema>["change"]) =>
  toBinary(
    LiveEntrySchema,
    create(LiveEntrySchema, { change } as MessageInitShape<typeof LiveEntrySchema>),
  );
const agent = (id: string, text: string) =>
  entry({ case: "whole", value: { id, kind: { case: "agent", value: { text } } } });
const append = (id: string, from: number, text: string) =>
  entry({ case: "append", value: { id, from: BigInt(from), text } });

const texts = (live: LiveItems) =>
  live.items().map((i) => (i.kind.case === "agent" ? i.kind.value.text : i.id));

test("appends at the Node's UTF-8 offsets, past characters of several bytes", () => {
  const live = new LiveItems();
  // "é" is 2 bytes, "🙂" 4: offsets are the Node's, not UTF-16 units.
  expect(live.apply([agent("a", "é🙂"), append("a", 6, " ok"), append("a", 9, "!")])).toBe(true);
  expect(texts(live)).toEqual(["é🙂 ok!"]);
});

test("refuses an append that does not follow on, so the log is read again", () => {
  const live = new LiveItems();
  expect(live.apply([agent("a", "hello")])).toBe(true);
  expect(live.apply([append("a", 3, "lo again")])).toBe(false);
  expect(live.apply([append("b", 0, "x")])).toBe(false);
  live.reset();
  expect(live.apply([agent("a", "hello"), entry({ case: "drop", value: "a" })])).toBe(true);
  expect(texts(live)).toEqual([]);
});

test("following again backs off, then gives up for the rows", () => {
  let now = 0;
  const again = new Resubscribes(3, 100, 60_000, () => now);
  // Each time the log is followed again and does not follow on.
  expect([again.failed(), again.failed(), again.failed()]).toEqual([100, 200, undefined]);
  // A quiet minute between failures starts the count over.
  const later = new Resubscribes(3, 100, 60_000, () => now);
  later.failed();
  later.failed();
  now += 60_000;
  expect(later.failed()).toBe(100);
});

test("a log that keeps starting over before it is caught up is given up for the rows", () => {
  const resets = new Resets(3);
  // Each checkpoint starts the reader over before it reaches the end.
  expect([resets.reset(), resets.reset(), resets.reset()]).toEqual([true, true, false]);
  const caught = new Resets(3);
  caught.reset();
  caught.reset();
  caught.synced();
  expect(caught.reset()).toBe(true);
});
