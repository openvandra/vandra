import { create, type MessageInitShape, toBinary } from "@bufbuild/protobuf";
import { expect, test } from "vitest";
import { LiveEntrySchema } from "./gen/vandra/app/v1/app_pb.ts";
import { LiveItems, Resubscribes } from "./live.ts";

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

test("a running tool's output grows by appends", () => {
  const live = new LiveItems();
  const result = entry({
    case: "whole",
    value: {
      id: "c",
      kind: { case: "toolResult", value: { callId: "c", running: true, output: "1\n" } },
    },
  });
  expect(live.apply([result, append("c", 2, "2\n")])).toBe(true);
  const k = live.items()[0]?.kind;
  expect(k?.case === "toolResult" && k.value.output).toBe("1\n2\n");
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

test("following again backs off to a ceiling, and starts over after a quiet minute", () => {
  let now = 0;
  const again = new Resubscribes(100, 300, 60_000, () => now);
  expect([again.failed(), again.failed(), again.failed(), again.failed()]).toEqual([
    100, 200, 300, 300,
  ]);
  now += 60_000;
  expect(again.failed()).toBe(100);
});
