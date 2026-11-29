import { create } from "@bufbuild/protobuf";
import { PastSessionSchema, SearchHitSchema, SessionSchema } from "@vandra/app";
import { expect, test } from "vitest";
import { found } from "./search.ts";

const hit = (agent: string, native: string) =>
  create(SearchHitSchema, { agent, native, item: "i", atMs: 5n, match: "x" });

test("opens what Vandra continues, goes on with the rest, and adds titles", () => {
  const sessions = [
    create(SessionSchema, { id: "v1", agent: "claude", native: "n1", title: "Fix the build" }),
    create(SessionSchema, { id: "v2", agent: "codex", title: "Deploy notes", createdMs: 3n }),
  ];
  const history = [
    create(PastSessionSchema, { id: "claude:n2", title: "Older work" }),
    create(PastSessionSchema, { id: "claude:n3", title: "Bound", session: "v9" }),
  ];
  const out = found(
    "deploy",
    [hit("claude", "n1"), hit("claude", "n2"), hit("claude", "n3"), hit("claude", "gone")],
    sessions,
    history,
  );
  expect(out.map((f) => [f.key, f.title, f.open])).toEqual([
    ["claude:n1", "Fix the build", { session: "v1" }],
    ["claude:n2", "Older work", { past: "claude:n2" }],
    ["claude:n3", "Bound", { session: "v9" }],
    ["claude:gone", "", null],
    ["v2", "Deploy notes", { session: "v2" }],
  ]);
  expect(out[4]?.hit).toBeUndefined();
});
