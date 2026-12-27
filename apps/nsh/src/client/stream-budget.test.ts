import { create, toBinary } from "@bufbuild/protobuf";
import type { LogHandler, Remote } from "@openvandra/keywire/state";
import { type Item, ItemSchema, LiveEntrySchema, ToolKind } from "@vandra/app";
import { expect, test } from "nsh/test";
import { type ProjectedRow, projectRows } from "../views/rowProjection.ts";
import { followLive } from "./live.ts";
import { Transcript } from "./transcript.ts";
import { collectTranscriptImages } from "./transcript-images.ts";
import { indexedToolPart, indexTranscript } from "./turns.ts";

const whole = (text: string) =>
  toBinary(
    LiveEntrySchema,
    create(LiveEntrySchema, {
      change: {
        case: "whole",
        value: { id: "answer", kind: { case: "agent", value: { text } } },
      },
    }),
  );
const append = (from: number, text: string) =>
  toBinary(
    LiveEntrySchema,
    create(LiveEntrySchema, {
      change: { case: "append", value: { id: "answer", from: BigInt(from), text } },
    }),
  );

function fixture(count: number) {
  let driver!: LogHandler;
  const remote = {
    log: (_: string, next: LogHandler) => {
      driver = next;
      return { close() {} };
    },
  } as unknown as Remote;
  const transcript = new Transcript();
  transcript.append(
    0n,
    Array.from({ length: count }, (_, i) =>
      toBinary(
        ItemSchema,
        create(ItemSchema, {
          id: String(i),
          kind: { case: "user", value: { text: "Question" } },
        }),
      ),
    ),
  );
  let last: Item | undefined;
  let projections = 0;
  let previous = new Map<string, ProjectedRow>();
  const stop = followLive(
    remote,
    "sample",
    (live) => {
      const items = transcript.items(live);
      collectTranscriptImages(items, []);
      last = items.at(-1);
      previous = new Map(projectRows(items, [], previous).map((row) => [row.row.id, row]));
      projections++;
    },
    (error) => {
      throw error;
    },
  );
  return {
    send: (...entries: Uint8Array[]) => driver.entries(0n, entries, true),
    projections: () => projections,
    text: () => (last?.kind.case === "agent" ? last.kind.value.text : undefined),
    stop,
  };
}

test("text deltas keep the projection and respect replacement, UTF-8 gaps and close", () => {
  const f = fixture(1);
  try {
    f.send(whole("a"), append(1, "中"));
    f.send(append(4, "🌱"));
    expect(f.text()).toBe("a中🌱");
    const count = f.projections();
    f.send(whole("b"));
    expect(f.text()).toBe("b");
    f.send(append(5, "bad"));
    expect(f.text()).toBe(undefined);
    f.stop();
    f.send(whole("late"));
    expect(f.text()).toBe(undefined);
    expect(count).toBe(1);
  } finally {
    f.stop();
  }
});

test("invalid tool input is parsed at most once per immutable item", () => {
  const item = create(ItemSchema, {
    kind: { case: "toolCall", value: { kind: ToolKind.READ } },
  });
  let reads = 0;
  if (item.kind.case !== "toolCall") throw new Error("Missing tool");
  Object.defineProperty(item.kind.value, "input", {
    get() {
      reads++;
      return "{";
    },
  });
  const index = indexTranscript([item], []);
  for (let i = 0; i < 10; i++) expect(indexedToolPart(item, index).path).toBe(undefined);
  expect(reads).toBe(1);
});

test("stream frame budget across history and answer lengths", () => {
  let rebuilds = 0;
  let slowestMedian = 0;
  for (const [history, length] of [
    [5, 1024],
    [500, 1024],
    [500, 102400],
    [990, 1048576],
  ]) {
    const f = fixture(history);
    try {
      const base = "a|b ".repeat(length / 4);
      for (let run = 0; run < 3; run++) {
        f.send(whole(base));
        const before = f.projections();
        const samples = [];
        for (let i = 0; i < 50; i++) {
          const entry = append(length + 4 * i, "中|");
          const start = performance.now();
          f.send(entry);
          samples.push(performance.now() - start);
        }
        expect(f.text() === base + "中|".repeat(50)).toBe(true);
        samples.sort((a, b) => a - b);
        slowestMedian = Math.max(slowestMedian, samples[25]);
        rebuilds += f.projections() - before;
        console.log(
          `STREAM rows=${history} bytes=${length} run=${run} median=${samples[25]} p95=${samples[47]} max=${samples[49]} rebuilds=${f.projections() - before}`,
        );
      }
    } finally {
      f.stop();
    }
  }
  expect(slowestMedian < 8).toBe(true);
  expect(rebuilds).toBe(0);
});
