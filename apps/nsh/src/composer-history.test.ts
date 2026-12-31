import { create } from "@bufbuild/protobuf";
import {
  AttachmentSchema,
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

function userItem(
  id: string,
  text: string,
  options: { attachedTo?: string; steer?: boolean } = {},
) {
  return create(ItemSchema, {
    id,
    kind: {
      case: "user",
      value: create(UserMessageSchema, {
        text,
        attachedTo: options.attachedTo ?? "",
        steer: options.steer ?? false,
      }),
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
  expect(sentMessageHistory({ items, liveIds: ["u4"], turnsReady: true })).toEqual([
    "second",
    "first",
  ]);
});

test("sentMessageHistory skips attachedTo reads while preserving original file mentions", () => {
  const items = [
    userItem("u1", "check @shot.png please"),
    userItem("u2", "@shot.png", { attachedTo: "u1" }),
    userItem("u3", "@only.png"),
    userItem("u4", "@only.png", { attachedTo: "u3" }),
    userItem("u5", "@orphan.png", { attachedTo: "before-window" }),
  ];
  expect(sentMessageHistory({ items, turnsReady: true })).toEqual([
    "@only.png",
    "check @shot.png please",
  ]);
});

test("sentMessageHistory strips matching Node-added attachment lines while keeping user-typed text", () => {
  const items = [
    userItem("u1", "[Attached: /tmp/only.pdf]"),
    userItem("u2", "review this\n\n[Attached: /tmp/a.pdf]\n[Attached: /tmp/b.txt]"),
    userItem("u3", "[Attached: /tmp/inline.txt]\nfollowed by text"),
    userItem("u4", "[Attached: summary]"),
  ];
  const itemOffsets = new Map<string, bigint>([
    ["u1", 0n],
    ["u2", 1n],
    ["u3", 2n],
    ["u4", 3n],
  ]);
  const turnRecords = [
    create(TurnSchema, {
      id: turnId(1n),
      epoch,
      start: 0n,
      end: 1n,
      startedMs: 1n,
      attachments: [create(AttachmentSchema, { name: "only.pdf" })],
    }),
    create(TurnSchema, {
      id: turnId(2n),
      epoch,
      start: 1n,
      end: 2n,
      startedMs: 2n,
      attachments: [
        create(AttachmentSchema, { name: "a.pdf" }),
        create(AttachmentSchema, { name: "b.txt" }),
      ],
    }),
    create(TurnSchema, {
      id: turnId(3n),
      epoch,
      start: 2n,
      end: 3n,
      startedMs: 3n,
      attachments: [create(AttachmentSchema, { name: "inline.txt" })],
    }),
    create(TurnSchema, {
      id: turnId(4n),
      epoch,
      start: 3n,
      end: 4n,
      startedMs: 4n,
    }),
  ];
  expect(
    sentMessageHistory({
      items,
      turnRecords,
      turnsReady: true,
      itemOffsets,
      transcriptEpoch: epoch,
    }),
  ).toEqual([
    "[Attached: summary]",
    "[Attached: /tmp/inline.txt]\nfollowed by text",
    "review this",
  ]);
});

test("sentMessageHistory filters host and guest messages by ownership and waits for turnsReady", () => {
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
      turnsReady: false,
      itemOffsets,
      transcriptEpoch: epoch,
    }),
  ).toEqual([]);

  expect(
    sentMessageHistory({
      items,
      turnRecords,
      turnsReady: true,
      itemOffsets,
      transcriptEpoch: epoch,
      ownsGuest: (guest) => guest.name === "me",
    }),
  ).toEqual(["my message"]);

  expect(
    sentMessageHistory({
      items,
      turnRecords,
      turnsReady: true,
      itemOffsets,
      transcriptEpoch: epoch,
    }),
  ).toEqual(["host"]);
});

test("sentMessageHistory excludes steers, including unmarked codex and pi steers", () => {
  const codexSession = create(SessionSchema, { id: "s1", agent: "codex" });
  const items = [
    userItem("u1", "opening"),
    userItem("u2", "marked steer", { steer: true }),
    userItem("u3", "unmarked steer"),
  ];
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
      end: 3n,
      startedMs: 1n,
    }),
  ];

  expect(
    sentMessageHistory({
      session: codexSession,
      items,
      turnRecords,
      turnsReady: true,
      itemOffsets,
      transcriptEpoch: epoch,
    }),
  ).toEqual(["opening"]);
});

test("sentMessageHistory includes completed prompt-only turns, skips running ones, and excludes watch wakes", () => {
  const session = create(SessionSchema, {
    id: "s1",
    state: SessionState.RUNNING,
    turns: 5n,
  });
  const items = [
    userItem("u1", "recorded"),
    userItem("u2", "watch wake text"),
    userItem("u3", "user steer during watch", { steer: true }),
  ];
  const itemOffsets = new Map<string, bigint>([
    ["u1", 0n],
    ["u2", 2n],
    ["u3", 3n],
  ]);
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
      end: 4n,
      startedMs: 3n,
      prompt: "watch wake text",
      watch: {},
      outcome: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
    }),
    create(TurnSchema, {
      id: turnId(4n),
      epoch,
      start: 4n,
      end: 5n,
      startedMs: 4n,
      prompt: "unrecorded watch wake",
      watch: {},
      outcome: create(TurnOutcomeSchema, { status: TurnStatus.FAILED }),
    }),
    create(TurnSchema, {
      id: turnId(5n),
      epoch,
      start: 5n,
      startedMs: 5n,
      prompt: "still running",
    }),
  ];

  expect(
    sentMessageHistory({
      session,
      items,
      turnRecords,
      turnsReady: true,
      itemOffsets,
      transcriptBase: 0n,
      transcriptEpoch: epoch,
    }),
  ).toEqual(["failed before recording", "recorded"]);
});

test("sentMessageHistory bounds recall to the latest 100 messages", () => {
  const items = Array.from({ length: 110 }, (_, i) => userItem(`u${i}`, `Message ${i}`));
  const history = sentMessageHistory({ items, turnsReady: true });
  expect(history).toHaveLength(100);
  expect(history[0]).toBe("Message 109");
  expect(history.at(-1)).toBe("Message 10");
  expect(sameHistory(history, [...history])).toBe(true);
  expect(sameHistory(history, ["Different"])).toBe(false);
});
