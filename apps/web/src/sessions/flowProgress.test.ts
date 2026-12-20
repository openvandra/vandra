import { create, toBinary } from "@bufbuild/protobuf";
import {
  decodeQueue,
  ItemSchema,
  QueuedMessageSchema,
  QueueIndexSchema,
  TurnSchema,
  TurnStatus,
} from "@vandra/app";
import { expect, it } from "vitest";
import { decisionError, flowCheckpoint, flowProgress, flowQueueWait } from "./flowProgress.ts";

const epoch = new Uint8Array([7]);
const queue = decodeQueue([
  {
    id: "index",
    data: toBinary(
      QueueIndexSchema,
      create(QueueIndexSchema, {
        flow: [
          { entry: 1n, turn: "a" },
          { entry: 2n, removed: true },
          { entry: 3n, turn: "c" },
        ],
      }),
    ),
  },
]);
const turn = create(TurnSchema, {
  id: "a",
  prompt: "plan",
  epoch,
  start: 10n,
  end: 12n,
  outcome: { status: TurnStatus.COMPLETED },
});
const items = ["early", "result", "other"].map((text) =>
  create(ItemSchema, { kind: { case: "agent", value: { text } } }),
);

it("uses the recorded turn boundaries even with a dropped step and unrelated replies", () => {
  const failed = create(TurnSchema, {
    id: "c",
    prompt: "review",
    outcome: { status: TurnStatus.FAILED, error: "stopped" },
  });
  const steps = flowProgress(queue, [failed, turn], items, 10n, epoch);
  expect(steps.map((s) => [s.prompt, s.result, s.error])).toEqual([
    ["plan", "result", ""],
    [undefined, undefined, undefined],
    ["review", undefined, "stopped"],
  ]);
});
it("does not present another transcript or a partial result as a step reply", () => {
  expect(flowProgress(queue, [turn], items, 10n, new Uint8Array([8]))[0]?.result).toBeUndefined();
  expect(flowProgress(queue, [turn], items.slice(0, 1), 10n, epoch)[0]?.result).toBeUndefined();
  expect(
    flowProgress(queue, [{ ...turn, rewound: true }], items, 10n, epoch)[0]?.prompt,
  ).toBeUndefined();
});

it("only associates pending decisions with the active flow turn", () => {
  const running = create(TurnSchema, { id: "c", prompt: "review" });
  expect(flowProgress(queue, [running], items, 10n, epoch, "c")[2]?.waiting).toBe("decision");
  expect(
    flowProgress(queue, [running], items, 10n, epoch, "unrelated").some((step) => step.waiting),
  ).toBe(false);
});

it("offers only the first pending checkpoint, after the preceding step has started", () => {
  const entries = [2n, 3n].map((id) => create(QueuedMessageSchema, { id, flowStep: true }));
  const flow = create(QueueIndexSchema, {
    flow: [{ entry: 1n }, { entry: 2n, pauseBefore: true }, { entry: 3n, pauseBefore: true }],
  }).flow;
  const run = { ...queue, entries, flow };
  expect(flowCheckpoint(run)).toBeUndefined();
  flow[0]!.turn = "a";
  expect(flowCheckpoint(run)).toBe(2n);
  expect(
    flowCheckpoint({ ...run, starting: entries[0], entries: entries.slice(1) }),
  ).toBeUndefined();
  flow[1]!.removed = true;
  expect(flowCheckpoint({ ...run, entries: entries.slice(1) })).toBe(3n);
});

it("offers older pages only for a recorded result reachable in the current transcript", () => {
  const previous = flowProgress(queue, [turn], items.slice(1), 11n, epoch)[0]!;
  expect(previous.result).toBeUndefined();
  expect(previous.earlier).toBe(true);
  const complete = flowProgress(queue, [turn], items, 10n, epoch)[0]!;
  expect(complete.result).toBe("result");
  expect(complete.earlier).toBe(false);
  expect(flowProgress(queue, [turn], [], 12n, new Uint8Array([8]))[0]?.earlier).toBe(false);
  expect(flowProgress(queue, [{ ...turn, end: 10n }], [], 12n, epoch)[0]?.earlier).toBe(false);
});

it("binds a checkpoint answer to the prompt reviewed and counts the combined UTF-8 bytes", () => {
  const prompt = "apply";
  const draft = { prompt, text: "Use the second option." };
  expect(decisionError(prompt, undefined)).toBeUndefined();
  expect(decisionError(prompt, draft)).toBeUndefined();
  expect(decisionError("skip", draft)).toBe("flow.changed");
  const text = `${"a".repeat(65536 - prompt.length - 2 - 3)}✓`;
  expect(decisionError(prompt, { prompt, text })).toBeUndefined();
  expect(decisionError(prompt, { prompt, text: `${text}a` })).toBe("flow.decisionTooLong");
});

it("keeps a memory hold on its starting entry without asking for a decision", () => {
  const starting = create(QueuedMessageSchema, { id: 1n, text: "plan" });
  const flow = create(QueueIndexSchema, { flow: [{ entry: 1n }, { entry: 2n }] }).flow;
  const run = { ...queue, starting, flow, waitingForMemory: true };
  const waits = () => flowProgress(run, [], [], 0n, epoch).map((s) => s.waiting);
  expect(waits()).toEqual(["memory", undefined]);
  run.waitingForMemory = false;
  expect(waits()).toEqual([undefined, undefined]);
});

it("recovers a deferred flow from the Node queue without attributing unrelated work", () => {
  const run = decodeQueue([
    {
      id: "index",
      data: toBinary(
        QueueIndexSchema,
        create(QueueIndexSchema, {
          order: [2n],
          flow: [{ entry: 1n, turn: "a" }, { entry: 2n }],
          waitingForSlot: true,
        }),
      ),
    },
    {
      id: "2",
      data: toBinary(
        QueuedMessageSchema,
        create(QueuedMessageSchema, { id: 2n, text: "apply", flowStep: true }),
      ),
    },
  ]);
  expect(flowQueueWait(run)).toBe("capacity");
  run.waitingForSlot = false;
  run.waitingForEarlierWork = true;
  expect(flowQueueWait(run)).toBe("earlier");
  run.flow[1]!.pauseBefore = true;
  expect(flowQueueWait(run)).toBeUndefined();
  expect(flowCheckpoint(run)).toBe(2n);
});
