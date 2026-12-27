import { create } from "@bufbuild/protobuf";
import { AttachmentSchema, ItemSchema, SessionSchema, SessionState, TurnSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { promptPlacements } from "./turnPrompts.ts";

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
