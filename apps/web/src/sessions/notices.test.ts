import { create } from "@bufbuild/protobuf";
import { EventSchema, RequestKind, SessionSchema, SessionState, TurnEnd } from "@vandra/app";
import { expect, test } from "vitest";
import { noticeOf, quietNotices, seenOf } from "./notices.ts";

const sessions = ["a"].map((id) => create(SessionSchema, { id, title: id }));

const ended = (outcome: TurnEnd, more: { error?: string; continues?: boolean } = {}) =>
  create(EventSchema, {
    type: "turn.ended",
    session: "a",
    payload: { case: "turnEnded", value: { outcome, ...more } },
  });

test("turns that end are news, unless stopped or followed by another", () => {
  expect(noticeOf(ended(TurnEnd.COMPLETED), sessions)).toEqual({
    session: "a",
    title: "a",
    body: "Finished",
  });
  expect(noticeOf(ended(TurnEnd.LIMIT_REACHED, { error: "no quota" }), sessions)?.body).toBe(
    "Failed: no quota",
  );
  expect(noticeOf(ended(TurnEnd.CANCELLED), sessions)).toBeUndefined();
  expect(noticeOf(ended(TurnEnd.COMPLETED, { continues: true }), sessions)).toBeUndefined();
  // Of a session not known here: nothing to name it by.
  expect(noticeOf(ended(TurnEnd.COMPLETED), [])).toBeUndefined();
});

test("a request opened is news", () => {
  const opened = (kind: RequestKind, title = "") =>
    create(EventSchema, {
      type: "request.opened",
      session: "a",
      payload: { case: "requestOpened", value: { kind, title } },
    });
  expect(noticeOf(opened(RequestKind.PERMISSION, "run ls"), sessions)?.body).toBe("Asks to run ls");
  expect(noticeOf(opened(RequestKind.QUESTIONS), sessions)?.body).toBe("Has a question for you");
});

test("an agent gone quiet is news, once", () => {
  const quiet = create(SessionSchema, {
    id: "a",
    title: "a",
    state: SessionState.RUNNING,
    quietSinceMs: 5n,
  });
  const loud = create(SessionSchema, { id: "a", title: "a", state: SessionState.RUNNING });
  expect(quietNotices(seenOf([loud]), [quiet])).toEqual([
    { session: "a", title: "a", body: "The agent has shown no sign of life for a while" },
  ]);
  expect(quietNotices(seenOf([quiet]), [quiet])).toEqual([]);
  // First seen quiet: not news.
  expect(quietNotices(seenOf([]), [quiet])).toEqual([]);
});
