import { expect, it } from "vitest";
import { keepRows } from "./rowIdentity.ts";
import type { Row } from "./turns.ts";

const user = (id: string): Row => ({
  kind: "user",
  entry: { kind: "message", role: "user", id, text: id, live: false },
});
const turn = (id: string, text: string, state: "running" | "done" = "done"): Row => ({
  kind: "turn",
  id,
  state,
  entries: [{ kind: "message", role: "agent", id: `${id}-a`, text, live: state === "running" }],
});

it("keeps unchanged rows as they were and takes the one a live update changed", () => {
  const before = [user("u1"), turn("t1", "done one"), user("u2"), turn("t2", "partial", "running")];
  const after = keepRows(before, [
    user("u1"),
    turn("t1", "done one"),
    user("u2"),
    turn("t2", "partial and more", "running"),
  ]);
  expect(after[0]).toBe(before[0]);
  expect(after[1]).toBe(before[1]);
  expect(after[2]).toBe(before[2]);
  expect(after[3]).not.toBe(before[3]);
  expect(after[3]).toMatchObject({ entries: [{ text: "partial and more" }] });
});

it("takes a row whose state changed, and new rows, as given", () => {
  const before = [user("u1"), turn("t1", "x", "running")];
  const next = [user("u1"), turn("t1", "x"), user("u2")];
  const after = keepRows(before, next);
  expect(after[0]).toBe(before[0]);
  expect(after[1]).toBe(next[1]);
  expect(after[2]).toBe(next[2]);
});
