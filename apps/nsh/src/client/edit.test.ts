import { create } from "@bufbuild/protobuf";
import {
  AgentSchema,
  AttachmentSchema,
  ItemSchema,
  SessionSchema,
  SessionState,
  TurnSchema,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { NativeClient } from "./client.ts";
import { editablePoints, editRewound } from "./edit.ts";

function fixture() {
  return {
    ...new NativeClient().snapshot,
    connected: true,
    selected: "session",
    queued: 0,
    sessions: [create(SessionSchema, { id: "session", agent: "fake", state: SessionState.IDLE })],
    agents: [create(AgentSchema, { id: "fake", fork: true })],
    items: [
      create(ItemSchema, {
        id: "user",
        kind: { case: "user", value: { text: "Synthetic message" } },
      }),
    ],
    itemOffsets: new Map([["user", 0n]]),
    transcriptEpoch: new Uint8Array([1]),
    turnRecords: [create(TurnSchema, { id: "turn", start: 0n, epoch: new Uint8Array([1]) })],
  };
}
test("edit points require current authoritative history with no queued work", () => {
  const state = fixture();
  expect(editablePoints(state).get("user")?.at).toBe("");
  expect(editablePoints({ ...state, queued: undefined }).size).toBe(0);
  expect(editablePoints({ ...state, queued: 1 }).size).toBe(0);
  expect(editablePoints({ ...state, catchingUp: true }).size).toBe(0);
  expect(editablePoints({ ...state, transcriptEpoch: new Uint8Array([2]) }).size).toBe(0);
  expect(editablePoints({ ...state, itemOffsets: new Map() }).size).toBe(0);
  state.turnRecords[0].attachments.push(
    create(AttachmentSchema, { blob: "synthetic", name: "synthetic.txt", at: 0 }),
  );
  expect(editablePoints(state).size).toBe(0);
});
test("editing cannot cut through a missing or silent preceding turn", () => {
  const state = fixture();
  state.items.push(
    create(ItemSchema, { id: "second", kind: { case: "user", value: { text: "Second" } } }),
  );
  state.itemOffsets.set("second", 1n);
  state.turnRecords.push(
    create(TurnSchema, { id: "turn2", start: 1n, epoch: new Uint8Array([1]) }),
  );
  expect(editablePoints(state).has("second")).toBe(false);
  const partial = { ...state, items: state.items.slice(1), itemOffsets: new Map([["second", 1n]]) };
  expect(editablePoints(partial).size).toBe(0);
});

test("uncertain edits need the matching epoch's explicit rewound record", () => {
  const state = fixture();
  const point = editablePoints(state).get("user")!;
  expect(editRewound(point, [])).toBe(false);
  expect(editRewound(point, state.turnRecords)).toBe(false);
  expect(
    editRewound(point, [
      create(TurnSchema, { id: "turn", rewound: true, epoch: new Uint8Array([2]) }),
    ]),
  ).toBe(false);
  expect(
    editRewound(point, [
      create(TurnSchema, { id: "turn", rewound: true, epoch: new Uint8Array([1]) }),
    ]),
  ).toBe(true);
});
