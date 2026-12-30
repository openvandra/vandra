import { create } from "@bufbuild/protobuf";
import { SessionSchema, SessionState } from "@vandra/app";
import { expect, test } from "nsh/test";
import { homeSessions, keepOrder } from "./homeSessions.ts";

test("home shows attention and scratch sessions while respecting hidden sessions and search", () => {
  const sessions = [
    create(SessionSchema, { id: "active", title: "Review", state: SessionState.RUNNING }),
    create(SessionSchema, { id: "scratch", title: "Plan", scratch: true }),
    create(SessionSchema, { id: "project", title: "Idle project" }),
    create(SessionSchema, {
      id: "hidden",
      title: "Hidden",
      unlisted: true,
      state: SessionState.RUNNING,
    }),
  ];
  expect(homeSessions(sessions, [], "").map((session) => session.id)).toEqual([
    "active",
    "scratch",
  ]);
  expect(homeSessions(sessions, [], " REVIEW ").map((session) => session.id)).toEqual(["active"]);
});

test("activity preserves touch targets without hiding arrivals or retaining removed rows", () => {
  const now = ["a", "b", "c"];
  expect(keepOrder(now, ["c", "a", "b"])).toBe(now);
  expect(keepOrder(now, ["new", "c", "a"])).toEqual(["new", "a", "c"]);
  expect(keepOrder(now, ["c", "new", "a"])).toEqual(["a", "new", "c"]);
  expect(keepOrder(now, [])).toEqual([]);
  expect(keepOrder([], ["b", "a"])).toEqual(["b", "a"]);
});
