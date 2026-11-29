import { create } from "@bufbuild/protobuf";
import { RequestSchema, SessionSchema, SessionState, TurnStatus } from "@vandra/app";
import { expect, test } from "vitest";
import { notices, seenOf } from "./notices.ts";

const session = (id: string, state: SessionState, status = TurnStatus.UNSPECIFIED, error = "") =>
  create(SessionSchema, { id, title: id, state, lastTurn: { status, error } });

test("turns that end are news, unless the reader stopped them", () => {
  const running = ["a", "b", "c", "d"].map((id) => session(id, SessionState.RUNNING));
  const seen = seenOf([...running, session("e", SessionState.IDLE)], [], 0);
  const now = [
    session("a", SessionState.IDLE, TurnStatus.COMPLETED),
    session("b", SessionState.IDLE, TurnStatus.FAILED, "no model"),
    session("c", SessionState.IDLE, TurnStatus.CANCELLED),
    session("d", SessionState.RUNNING),
    session("e", SessionState.IDLE, TurnStatus.COMPLETED),
    // First seen already idle: what it did is not news.
    session("f", SessionState.IDLE, TurnStatus.COMPLETED),
  ];
  expect(notices(seen, now, [])).toEqual([
    { session: "a", title: "a", body: "Finished" },
    { session: "b", title: "b", body: "Failed: no model" },
  ]);
});

test("an agent gone quiet is news, once", () => {
  const quiet = create(SessionSchema, {
    id: "a",
    title: "a",
    state: SessionState.RUNNING,
    quietSinceMs: 5n,
  });
  const loud = create(SessionSchema, { id: "a", title: "a", state: SessionState.RUNNING });
  expect(notices(seenOf([loud], [], 0), [quiet], [])).toEqual([
    { session: "a", title: "a", body: "The agent has shown no sign of life for a while" },
  ]);
  expect(notices(seenOf([quiet], [], 0), [quiet], [])).toEqual([]);
  // First seen quiet: not news.
  expect(notices(seenOf([], [], 0), [quiet], [])).toEqual([]);
});

test("requests made since the client watched are news, once", () => {
  const s = session("a", SessionState.RUNNING);
  const ask = (id: string, createdMs: number) =>
    create(RequestSchema, {
      id,
      sessionId: "a",
      createdMs: BigInt(createdMs),
      kind: { case: "permission", value: { title: "run ls" } },
    });
  const old = ask("r0", 50);
  const seen = seenOf([s], [], 100);
  expect(notices(seen, [s], [old, ask("r1", 200)])).toEqual([
    { session: "a", title: "a", body: "Asks to run ls" },
  ]);
  expect(notices(seenOf([s], [ask("r1", 200)], 100), [s], [ask("r1", 200)])).toEqual([]);
  const question = create(RequestSchema, {
    id: "q",
    sessionId: "a",
    createdMs: 300n,
    kind: { case: "questions", value: {} },
  });
  expect(notices(seen, [s], [question])).toEqual([
    { session: "a", title: "a", body: "Has a question for you" },
  ]);
});
