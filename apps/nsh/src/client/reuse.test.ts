import { create } from "@bufbuild/protobuf";
import { SessionSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { reuse } from "./reuse.ts";

test("an equal result is the previous one, so its readers are not told of a change", () => {
  const previous = {
    projects: [{ id: "/code/app", conversations: [{ id: "a", status: "running" }] }],
    targets: new Map([["a", { node: "n", id: "a" }]]),
  };
  const next = {
    projects: [{ id: "/code/app", conversations: [{ id: "a", status: "running" }] }],
    targets: new Map([["a", { node: "n", id: "a" }]]),
  };
  expect(reuse(previous, next)).toBe(previous);
});

test("a changed row is new while its unchanged siblings stay the same objects", () => {
  const previous = [
    { id: "a", status: "running", created: 2n },
    { id: "b", status: undefined, created: 1n },
  ];
  const next = [
    { id: "a", status: "running", created: 2n },
    { id: "b", status: "error", created: 1n },
  ];
  const result = reuse(previous, next);
  expect(result).not.toBe(previous);
  expect(result[0]).toBe(previous[0]);
  expect(result[1]).toBe(next[1]);
  expect(reuse(previous, previous.slice(0, 1))).not.toBe(previous);
  expect(reuse({ a: 1 }, { a: 1, b: undefined })).toEqual({ a: 1, b: undefined });
});

test("messages and maps compare by what they hold", () => {
  const session = create(SessionSchema, { id: "a", title: "One" });
  expect(reuse(session, create(SessionSchema, { id: "a", title: "One" }))).toBe(session);
  expect(reuse(session, create(SessionSchema, { id: "a", title: "Two" })).title).toBe("Two");
  const map = new Map([["a", 1]]);
  expect(reuse(map, new Map([["a", 1]]))).toBe(map);
  expect(reuse(map, new Map([["a", 2]]))).not.toBe(map);
});
