import { create } from "@bufbuild/protobuf";
import {
  GuestSchema,
  ItemSchema,
  SessionSchema,
  SessionState,
  TurnOutcomeSchema,
  TurnSchema,
  TurnStatus,
  turnId,
  UserMessageSchema,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { sameHistory, sentMessageHistory } from "./composer-history.ts";

const epoch = new Uint8Array([1, 2, 3, 4]);

function userItem(id: string, text: string, attachedTo = "") {
  return create(ItemSchema, {
    id,
    kind: {
      case: "user",
      value: create(UserMessageSchema, { text, attachedTo }),
    },
  });
}

test("sentMessageHistory recalls only committed user messages with text, newest first", () => {
  const items = [
    userItem("u1", "first"),
    userItem("u2", "second"),
    userItem("u3", "   "),
    userItem("u4", "streaming"),
  ];
  expect(sentMessageHistory({ items, liveIds: ["u4"] })).toEqual(["second", "first"]);
});

test("sentMessageHistory folds attachedTo mention reads instead of recalling them separately", () => {
  const items = [
    userItem("u1", "check @shot.png please"),
    userItem("u2", "@shot.png", "u1"),
    userItem("u3", "@orphan.png", "before-window"),
  ];
  expect(sentMessageHistory({ items })).toEqual(["check please"]);
});

test("sentMessageHistory filters host and guest messages by ownership", () => {
  const items = [userItem("u1", "host"), userItem("u2", "my message"), userItem("u3", "other")];
  const itemOffsets = new Map<string, bigint>([
    ["u1", 0n],
    ["u2", 1n],
    ["u3", 2n],
  ]);
  const turnRecords = [
    create(TurnSchema, {
      id: turnId(1n),
      epoch,
      start: 0n,
      end: 1n,
      startedMs: 1n,
    }),
    create(TurnSchema, {
      id: turnId(2n),
      epoch,
      start: 1n,
      end: 2n,
      startedMs: 2n,
      guest: create(GuestSchema, { name: "me" }),
    }),
    create(TurnSchema, {
      id: turnId(3n),
      epoch,
      start: 2n,
      end: 3n,
      startedMs: 3n,
      guest: create(GuestSchema, { name: "other" }),
    }),
  ];

  expect(
    sentMessageHistory({
      items,
      turnRecords,
      itemOffsets,
      transcriptEpoch: epoch,
      ownsGuest: (guest) => guest.name === "me",
    }),
  ).toEqual(["my message"]);

  expect(
    sentMessageHistory({
      items,
      turnRecords,
      itemOffsets,
      transcriptEpoch: epoch,
    }),
  ).toEqual(["host"]);
});

test("sentMessageHistory includes completed prompt-only turns and skips running ones", () => {
  const session = create(SessionSchema, {
    id: "s1",
    state: SessionState.RUNNING,
    turns: 3n,
  });
  const items = [userItem("u1", "recorded")];
  const itemOffsets = new Map<string, bigint>([["u1", 0n]]);
  const turnRecords = [
    create(TurnSchema, {
      id: turnId(1n),
      epoch,
      start: 0n,
      end: 1n,
      startedMs: 1n,
      outcome: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
    }),
    create(TurnSchema, {
      id: turnId(2n),
      epoch,
      start: 1n,
      end: 2n,
      startedMs: 2n,
      prompt: "failed before recording",
      outcome: create(TurnOutcomeSchema, { status: TurnStatus.FAILED }),
    }),
    create(TurnSchema, {
      id: turnId(3n),
      epoch,
      start: 2n,
      startedMs: 3n,
      prompt: "still running",
    }),
  ];

  expect(
    sentMessageHistory({
      session,
      items,
      turnRecords,
      itemOffsets,
      transcriptBase: 0n,
      transcriptEpoch: epoch,
    }),
  ).toEqual(["failed before recording", "recorded"]);
});

test("sentMessageHistory bounds recall to the latest 100 messages", () => {
  const items = Array.from({ length: 110 }, (_, i) => userItem(`u${i}`, `Message ${i}`));
  const history = sentMessageHistory({ items });
  expect(history).toHaveLength(100);
  expect(history[0]).toBe("Message 109");
  expect(history.at(-1)).toBe("Message 10");
  expect(sameHistory(history, [...history])).toBe(true);
  expect(sameHistory(history, ["Different"])).toBe(false);
});
