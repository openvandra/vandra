import { create } from "@bufbuild/protobuf";
import { SessionSchema, SubagentSchema, SubagentState } from "@vandra/app";
import { expect, test } from "vitest";
import {
  subagentModelLabel,
  subagentOfRow,
  subagentRowId,
  subagentRows,
  withSubagents,
} from "./subagents.ts";

const session = create(SessionSchema, {
  subagents: [
    create(SubagentSchema, {
      call: "c1",
      title: "Explore",
      sinceMs: 10n,
      state: SubagentState.DONE,
    }),
    create(SubagentSchema, { call: "c/2", sinceMs: 30n, state: SubagentState.RUNNING }),
  ],
});

test("names a subagent's row after its conversation, whatever its call", () => {
  const id = subagentRowId("key:sess", "toolu/a/x");
  expect(subagentOfRow(id)).toEqual({ conversation: "key:sess", call: "toolu/a/x" });
  expect(subagentOfRow("key:sess")).toBeUndefined();
});

test("lists subagents under their conversation among those it started, latest first", () => {
  const rows = subagentRows(session, "p");
  expect(rows.map((r) => [r.id, r.status])).toEqual([
    ["p/a/c/2", "running"],
    ["p/a/c1", undefined],
  ]);
  const started: Record<string, number> = { p: 0, child: 20, "p/a/c1": 10, "p/a/c/2": 30 };
  const tree = withSubagents(
    [
      { id: "p", title: "P", children: [{ id: "child", title: "Child" }] },
      { id: "q", title: "Q" },
    ],
    (id) => (id === "p" ? rows : []),
    (id) => started[id] ?? 0,
  );
  expect(tree[0]!.children!.map((c) => c.id)).toEqual(["p/a/c/2", "child", "p/a/c1"]);
  expect(tree[1]!.children).toBeUndefined();
});

test("names a child's recorded model with its session's provider, including Exits", () => {
  const agent = { id: "claude", name: "Claude Code" };
  const providers = [{ id: "exit", name: "Remote · Codex" }];
  expect(
    subagentModelLabel({ agent: "claude", provider: "exit" }, "gpt-child", agent, providers),
  ).toBe("Remote · Codex · gpt-child");
  expect(
    subagentModelLabel({ agent: "claude", provider: "" }, "claude-haiku-x", agent, providers),
  ).toContain("claude-haiku-x");
  expect(
    subagentModelLabel({ agent: "claude", provider: "" }, "claude-haiku-x", agent, providers),
  ).toContain("Claude Code");
  expect(subagentModelLabel({ agent: "claude", provider: "exit" }, "", agent, providers)).toBe("");
});
