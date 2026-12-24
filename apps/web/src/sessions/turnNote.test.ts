import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { BinaryWriter, WireType } from "@bufbuild/protobuf/wire";
import {
  type Session,
  SessionSchema,
  SessionState,
  TurnNoteSchema,
  TurnOutcomeSchema,
  TurnStatus,
  WakeupKind,
  WakeupsStopReason,
} from "@vandra/app";
import { expect, test } from "vitest";
import { turnNotice } from "./model.ts";
import { noteText, sessionNote } from "./turnNote.ts";

const stopped = create(TurnNoteSchema, {
  atMs: 1n,
  kind: {
    case: "wakeupsStopped",
    value: {
      reason: WakeupsStopReason.TOO_MANY,
      most: 32,
      wakeups: [{ kind: WakeupKind.RECURRING, dueMs: 1n }, { kind: WakeupKind.SELF }],
      more: 5,
    },
  },
});

const idle = (status: TurnStatus, note = stopped): Session =>
  create(SessionSchema, { state: SessionState.IDLE, lastTurn: { status, note } });

test("a note is told of a turn however it ended, and is no failure", () => {
  expect(sessionNote(idle(TurnStatus.COMPLETED))?.atMs).toBe(1n);
  expect(turnNotice(idle(TurnStatus.COMPLETED))).toBeUndefined();
  expect(sessionNote(idle(TurnStatus.FAILED))?.atMs).toBe(1n);
  expect(turnNotice(idle(TurnStatus.FAILED))?.error).toBe("");
  // What happened, each wakeup, those not listed and how to go on.
  expect(noteText(stopped).split("\n")).toHaveLength(5);
  // And that there may have been others.
  const { atMs, kind } = stopped;
  if (kind.case !== "wakeupsStopped") throw new Error("another kind");
  const value = { ...kind.value, incomplete: true };
  const incomplete = create(TurnNoteSchema, { atMs, kind: { case: "wakeupsStopped", value } });
  expect(noteText(incomplete).split("\n")).toHaveLength(6);
});

test("a note of a kind from a later Node is left out", () => {
  const later = new BinaryWriter()
    .tag(7, WireType.LengthDelimited)
    .bytes(new BinaryWriter().tag(99, WireType.LengthDelimited).bytes(new Uint8Array()).finish())
    .finish();
  const outcome = fromBinary(TurnOutcomeSchema, later);
  expect(outcome.note).toBeDefined();
  const s = create(SessionSchema, { state: SessionState.IDLE, lastTurn: outcome });
  expect(sessionNote(s)).toBeUndefined();
  // It is kept for who knows it.
  expect(toBinary(TurnOutcomeSchema, outcome)).toEqual(later);
});
