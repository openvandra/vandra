import { expect, test } from "vitest";
import { projectOf } from "./startSuggestions.ts";

test("names the project a directory is in, a worktree's too", () => {
  const projects = [{ path: "/w/app" }, { path: "/w/app/libs/ui" }];
  expect(projectOf("/w/app/.claude/worktrees/x1", projects)).toBe("app");
  expect(projectOf("/w/app/libs/ui/src", projects)).toBe("ui");
  expect(projectOf("/w/apple", projects)).toBe("");
  expect(projectOf("C:\\w\\app", [{ path: "C:\\w\\app" }])).toBe("app");
});
