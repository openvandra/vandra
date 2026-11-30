import { create } from "@bufbuild/protobuf";
import { ProjectSchema, SessionSchema, scopedId } from "@vandra/app";
import { expect, it } from "vitest";
import type { NodeClient } from "../node/nodes.ts";
import type { NodeModel } from "./nodeModels.ts";
import { nodeProjects } from "./nodeProjects.tsx";

const key = "a".repeat(64);
const nodes = [{ entry: { key, name: "box" } }] as unknown as NodeClient[];
const session = (id: string, created: number, more: Record<string, unknown> = {}) =>
  create(SessionSchema, {
    id,
    cwd: "/w/app",
    agent: "claude",
    createdMs: BigInt(created),
    ...more,
  });
const models = (sessions: ReturnType<typeof session>[]) =>
  new Map([
    [
      key,
      {
        sessions,
        history: [],
        projects: [
          create(ProjectSchema, { path: "/w/zed", addedMs: 1n }),
          create(ProjectSchema, { path: "/w/lib", addedMs: 1n, rank: 1n }),
        ],
        usage: new Map(),
        requests: [],
      } as unknown as NodeModel,
    ],
  ]);
const ids = (list: { id: string }[]) => list.map((c) => c.id.slice(65));

const sessions = [
  session("one", 1, { rank: 2n }),
  session("two", 2, { rank: 1n }),
  session("three", 3),
  session("pinned", 4, { pinned: true, rank: 1n }),
  session("loose", 5, { scratch: true, cwd: "/scratch/x" }),
];

it("lists each list as the user arranged it, the pinned apart", () => {
  const views = nodeProjects(nodes, models(sessions));
  // Those never placed first: projects by name, conversations newest first.
  expect(views.projects.map((p) => p.path)).toEqual(["/w/app", "/w/zed", "/w/lib"]);
  expect(ids(views.projects[0]!.conversations)).toEqual(["three", "two", "one"]);
  expect(ids(views.pinned)).toEqual(["pinned"]);
  expect(ids(views.loose)).toEqual(["loose"]);
});

it("shows a move the Nodes have yet to say of", () => {
  const views = nodeProjects(nodes, models(sessions), {
    placed: new Map([[scopedId(key, "one"), { pinned: true, rank: 2n }]]),
    projectRanks: new Map([[scopedId(key, "/w/zed"), 2n]]),
  });
  expect(ids(views.pinned)).toEqual(["pinned", "one"]);
  expect(ids(views.projects[0]!.conversations)).toEqual(["three", "two"]);
  expect(views.projects.map((p) => p.path)).toEqual(["/w/app", "/w/lib", "/w/zed"]);
});
