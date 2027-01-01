import { create } from "@bufbuild/protobuf";
import { EventSchema, RequestKind, SessionSchema, TurnEnd } from "@vandra/app";
import { expect, test } from "vitest";
import { noticeOf } from "./notices.ts";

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

test("a request opened is news unless auto-approved", () => {
  const opened = (kind: RequestKind, title = "", autoApproved = false) =>
    create(EventSchema, {
      type: "request.opened",
      session: "a",
      payload: { case: "requestOpened", value: { kind, title, autoApproved } },
    });
  expect(noticeOf(opened(RequestKind.PERMISSION, "run ls"), sessions)?.body).toBe("Asks to run ls");
  expect(noticeOf(opened(RequestKind.PERMISSION, "run ls", true), sessions)).toBeUndefined();
  expect(noticeOf(opened(RequestKind.SECRET, "API token"), sessions)?.body).toBe(
    "Asks you for API token",
  );
  expect(noticeOf(opened(RequestKind.QUESTIONS), sessions)?.body).toBe("Has a question for you");
});

test("an agent gone quiet is news only when quiet turns on", () => {
  const status = (quiet: boolean, changed: string[]) =>
    create(EventSchema, {
      type: "session.status",
      session: "a",
      payload: { case: "sessionStatus", value: { running: true, quiet, changed } },
    });
  expect(noticeOf(status(true, ["quiet"]), sessions)).toEqual({
    session: "a",
    title: "a",
    body: "The agent has shown no sign of life for a while",
  });
  expect(noticeOf(status(true, ["background"]), sessions)).toBeUndefined();
  expect(noticeOf(status(false, ["quiet"]), sessions)).toBeUndefined();
});
