import { create } from "@bufbuild/protobuf";
import { SessionSchema, ToolKind } from "@vandra/app";
import { expect, test } from "vitest";
import { runningCommands } from "./runningCommands.ts";

const command = { kind: ToolKind.EXECUTE, task: "job", title: "make test" };
const build = create(SessionSchema, {
  id: "one",
  title: "Check changes",
  cwd: "/work/branch",
  checkout: "/work/main",
  background: [command, { kind: ToolKind.DELEGATE, task: "agent", title: "Review" }],
});
const serve = create(SessionSchema, {
  id: "two",
  title: "Preview",
  cwd: "/work/main",
  background: [{ ...command, title: "serve", sinceMs: 123n }],
});

test("keeps a reused task ID with its own session and worktree, known starts first", () => {
  const rows = runningCommands([build, serve], "");
  expect(rows.map((c) => [c.session, c.task, c.since, c.cwd])).toEqual([
    ["two", "job", 123, "/work/main"],
    ["one", "job", 0, "/work/branch"],
  ]);
  for (const query of ["TEST", "branch", "changes"]) {
    expect(runningCommands([build, serve], query)).toEqual([rows[1]]);
  }
});

test("omits removed commands, unlisted sessions and native terminals", () => {
  expect(
    runningCommands(
      [
        { ...serve, background: [] },
        { ...build, unlisted: true },
        { ...serve, nativeTerminal: true },
      ],
      "",
    ),
  ).toEqual([]);
});
