import { create } from "@bufbuild/protobuf";
import {
  AgentSchema,
  AttachmentSchema,
  ItemSchema,
  SessionSchema,
  SessionState,
  TurnOutcomeSchema,
  TurnSchema,
  TurnStatus,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { NativeClient } from "./client.ts";
import { editablePoints, editRewound, failedMessageActions, promptRowId } from "./edit.ts";

function fixture() {
  return {
    ...new NativeClient().snapshot,
    connected: true,
    turnsReady: true,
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

test("unrecorded failed turns offer retry, edit, and delete on any agent without fork", () => {
  const epoch = new Uint8Array([1]);
  const state = {
    ...new NativeClient().snapshot,
    connected: true,
    turnsReady: true,
    selected: "session",
    queued: 0,
    sessions: [create(SessionSchema, { id: "session", agent: "acp", state: SessionState.IDLE })],
    agents: [create(AgentSchema, { id: "acp", fork: false })],
    items: [],
    itemOffsets: new Map<string, bigint>(),
    transcriptEpoch: epoch,
    turnRecords: [
      create(TurnSchema, {
        id: "0000000000000001",
        unrecorded: true,
        prompt: "Older failed prompt",
        start: 0n,
        end: 0n,
        epoch,
        outcome: create(TurnOutcomeSchema, { status: TurnStatus.FAILED, error: "503" }),
      }),
      create(TurnSchema, {
        id: "0000000000000002",
        unrecorded: true,
        prompt: "Latest failed prompt",
        start: 0n,
        end: 0n,
        epoch,
        outcome: create(TurnOutcomeSchema, { status: TurnStatus.FAILED, error: "429" }),
      }),
    ],
  };

  const actions = failedMessageActions(state);
  const older = actions.get(promptRowId("0000000000000001"));
  const latest = actions.get(promptRowId("0000000000000002"));

  // Older unrecorded failure can be deleted, but not edited/retried out of order.
  expect(older?.remove).toEqual({ kind: "dismiss", turn: "0000000000000001", epoch });
  expect(older?.edit).toBeUndefined();
  expect(older?.retry).toBeUndefined();

  // Latest unrecorded failure offers delete, edit, and 1-click retry even when agent.fork=false.
  expect(latest?.remove).toEqual({ kind: "dismiss", turn: "0000000000000002", epoch });
  expect(latest?.edit).toEqual({
    kind: "dismiss",
    turn: "0000000000000002",
    text: "Latest failed prompt",
    epoch,
  });
  expect(latest?.retry).toEqual({
    target: {
      kind: "dismiss",
      turn: "0000000000000002",
      expectedLastTurn: "0000000000000002",
      epoch,
    },
    text: "Latest failed prompt",
  });

  // editRewound checks dismissed flag for dismiss edits.
  expect(editRewound(latest!.edit!, state.turnRecords)).toBe(false);
  expect(
    editRewound(latest!.edit!, [
      create(TurnSchema, { id: "0000000000000002", dismissed: true, epoch }),
    ]),
  ).toBe(true);
  expect(failedMessageActions({ ...state, turnsReady: false }).size).toBe(0);
  expect(failedMessageActions({ ...state, sessionInvalidated: true }).size).toBe(0);
});

test("recorded failed turn delete and retry require fork, latest turn, and safe adjacent cut", () => {
  const epoch = new Uint8Array([1]);
  const base = {
    ...new NativeClient().snapshot,
    connected: true,
    turnsReady: true,
    selected: "session",
    queued: 0,
    sessions: [create(SessionSchema, { id: "session", agent: "claude", state: SessionState.IDLE })],
    agents: [create(AgentSchema, { id: "claude", fork: true })],
    items: [
      create(ItemSchema, { id: "u1", kind: { case: "user", value: { text: "First" } } }),
      create(ItemSchema, { id: "a1", kind: { case: "agent", value: { text: "Reply" } } }),
      create(ItemSchema, { id: "u2", kind: { case: "user", value: { text: "Failed second" } } }),
    ],
    itemOffsets: new Map<string, bigint>([
      ["u1", 0n],
      ["a1", 1n],
      ["u2", 2n],
    ]),
    transcriptEpoch: epoch,
    turnRecords: [
      create(TurnSchema, {
        id: "0000000000000001",
        start: 0n,
        end: 2n,
        epoch,
        outcome: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
      }),
      create(TurnSchema, {
        id: "0000000000000002",
        start: 2n,
        end: 3n,
        epoch,
        outcome: create(TurnOutcomeSchema, { status: TurnStatus.FAILED, error: "boom" }),
      }),
    ],
  };

  const ok = failedMessageActions(base).get("u2");
  expect(ok?.remove).toEqual({
    kind: "rewind",
    item: "u2",
    at: "a1",
    turn: "0000000000000002",
    expectedLastTurn: "0000000000000002",
    epoch,
  });
  expect(ok?.retry?.text).toBe("Failed second");

  // Without fork support, recorded failed turn cannot be deleted via rewind.
  expect(
    failedMessageActions({
      ...base,
      agents: [create(AgentSchema, { id: "claude", fork: false })],
    }).size,
  ).toBe(0);

  // If a trailing tool call separates a1 from u2, unsafe cut is refused.
  const withTool = {
    ...base,
    items: [
      base.items[0]!,
      base.items[1]!,
      create(ItemSchema, {
        id: "tc1",
        kind: { case: "toolCall", value: { tool: "bash" } },
      }),
      base.items[2]!,
    ],
    itemOffsets: new Map<string, bigint>([
      ["u1", 0n],
      ["a1", 1n],
      ["tc1", 2n],
      ["u2", 3n],
    ]),
    turnRecords: [
      create(TurnSchema, {
        id: "0000000000000001",
        start: 0n,
        end: 3n,
        epoch,
        outcome: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
      }),
      create(TurnSchema, {
        id: "0000000000000002",
        start: 3n,
        end: 4n,
        epoch,
        outcome: create(TurnOutcomeSchema, { status: TurnStatus.FAILED, error: "boom" }),
      }),
    ],
  };
  expect(failedMessageActions(withTool).has("u2")).toBe(false);

  // Dismissed turns are excluded from editablePoints too.
  expect(
    editablePoints({
      ...base,
      turnRecords: [
        base.turnRecords[0]!,
        create(TurnSchema, { ...base.turnRecords[1]!, dismissed: true }),
      ],
    }).has("u2"),
  ).toBe(false);
});
