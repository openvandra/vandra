import { create } from "@bufbuild/protobuf";
import { PastSessionSchema, ProjectSchema, SessionSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { type SearchMachine, workspaceFound } from "./search-choices.ts";

const here = "a".repeat(64);
const other = "b".repeat(64);
const machines = (): SearchMachine[] => [
  {
    key: here,
    name: "linux-box",
    projects: [create(ProjectSchema, { path: "/work/orchard", addedMs: 1n })],
    sessions: [
      create(SessionSchema, { id: "s1", title: "Prune the orchard", createdMs: 2n }),
      create(SessionSchema, { id: "s2", title: "Prune old", unlisted: true }),
      create(SessionSchema, { id: "s3", title: "", createdMs: 1n }),
    ],
    history: [
      create(PastSessionSchema, { id: "claude:p", cwd: "/work/garden", updatedMs: 3n }),
      create(PastSessionSchema, { id: "claude:q", cwd: "/work/sam", home: true }),
    ],
  },
  {
    key: other,
    name: "mac-box",
    projects: [create(ProjectSchema, { path: "/code/orchard" })],
    sessions: [create(SessionSchema, { id: "s4", title: "Prune the pears", createdMs: 5n })],
  },
];
const shown = (text: string) => {
  const found = workspaceFound(machines(), here, text, "Untitled conversation");
  return {
    machines: found.machines.map((m) => [
      m.node === here ? "here" : "other",
      m.projects.map((p) => [p.path, p.listed, p.hint ?? ""]),
      m.conversations.map((c) => c.id.slice(65)),
    ]),
    path: found.path,
  };
};

test("before typing, search shows only here's latest, history folders included", () => {
  expect(shown("")).toEqual({
    machines: [
      [
        "here",
        [
          ["/work/garden", false, ""],
          ["/work/orchard", true, "work"],
        ],
        ["s1", "s3"],
      ],
    ],
    path: "",
  });
});

test("typed text finds every machine's projects and conversations, here first", () => {
  expect(shown("prune").machines).toEqual([
    ["here", [], ["s1"]],
    ["other", [], ["s4"]],
  ]);
  expect(shown("orchard").machines).toEqual([
    ["here", [["/work/orchard", true, "work"]], ["s1"]],
    ["other", [["/code/orchard", true, "code"]], []],
  ]);
  expect(shown("untitled").machines).toEqual([["here", [], ["s3"]]]);
});

test("a typed path no project here has is a folder to add here", () => {
  expect(shown("/work/new")).toEqual({ machines: [], path: "/work/new" });
  expect(shown("~/code/app").path).toBe("~/code/app");
  expect(shown("/work/orchard").path).toBe("");
  // Another machine's project at the path is not here's.
  expect(shown("/code/orchard").path).toBe("/code/orchard");
});

test("archived-only project directories omitted from agent history still appear in search", () => {
  const input: SearchMachine[] = [
    {
      key: here,
      name: "linux-box",
      projects: [create(ProjectSchema, { path: "/work/removed-repo", hidden: true })],
      sessions: [
        create(SessionSchema, {
          id: "s-archived",
          agent: "agy-acp",
          native: "nat-1",
          cwd: "/work/removed-repo",
          title: "Archived work",
          stoppedMs: 50n,
          unlisted: true,
        }),
      ],
      history: [],
    },
  ];
  const found = workspaceFound(input, here, "removed-repo", "Untitled conversation");
  expect(found.machines).toHaveLength(1);
  expect(found.machines[0]!.projects.map((p) => [p.path, p.listed, p.active])).toEqual([
    ["/work/removed-repo", false, 50],
  ]);
});
