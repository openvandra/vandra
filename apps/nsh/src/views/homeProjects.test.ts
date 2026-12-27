import { create } from "@bufbuild/protobuf";
import { ProjectSchema, SessionSchema, SessionState } from "@vandra/app";
import { expect, test } from "nsh/test";
import { conversationRows } from "./conversationRows.ts";
import { homeProjects } from "./homeProjects.ts";

test("home projects sum their conversations and skip removed projects", () => {
  const projects = [
    create(ProjectSchema, { path: "/work/app", addedMs: 1n }),
    create(ProjectSchema, { path: "/work/old", addedMs: 1n, hidden: true }),
  ];
  const rows = conversationRows(
    [
      create(SessionSchema, {
        id: "a",
        cwd: "/work/app",
        createdMs: 5n,
        state: SessionState.RUNNING,
      }),
      create(SessionSchema, { id: "b", cwd: "/work/old", createdMs: 9n }),
    ],
    [],
    [],
  );
  const listed = homeProjects(projects, rows, "");
  expect(listed.map((project) => [project.name, project.active, project.status])).toEqual([
    ["app", 5, "running"],
  ]);
  expect(homeProjects(projects, rows, "missing")).toEqual([]);
});
