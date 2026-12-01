import { create } from "@bufbuild/protobuf";
import { ProjectSchema, SessionSchema, sessionUri } from "@vandra/app";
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

it("moves a pinned child to Pinned with its descendants, independent of its parent", () => {
  const node = "0123456789abcdef0123456789abcdef";
  const network = new Uint8Array(32);
  const parentId = "a".repeat(26),
    childId = `${"b".repeat(25)}a`,
    grandchildId = `${"c".repeat(25)}a`;
  const members = [{ entry: { key, name: "box", node } }] as unknown as NodeClient[];
  const parent = session(parentId, 1);
  const child = session(childId, 2, { parent: sessionUri(network, node, parentId) });
  const grandchild = session(grandchildId, 3, { parent: sessionUri(network, node, childId) });
  const state = models([parent, child, grandchild]);
  const read = () => nodeProjects(members, state);
  const before = read();
  expect(ids(before.pinned)).toEqual([]);
  expect(ids(before.projects[0]!.conversations)).toEqual([parentId]);
  expect(ids(before.projects[0]!.conversations[0]!.children!)).toEqual([childId]);
  child.pinned = true;
  const pinned = read();
  expect(ids(pinned.projects[0]!.conversations)).toEqual([parentId]);
  expect(pinned.projects[0]!.conversations[0]!.children).toBeUndefined();
  expect(ids(pinned.pinned)).toEqual([childId]);
  expect(ids(pinned.pinned[0]!.children!)).toEqual([grandchildId]);
  parent.pinned = true;
  expect(ids(read().pinned)).toEqual([childId, parentId]);
  child.pinned = false;
  const returned = read();
  expect(ids(returned.pinned)).toEqual([parentId]);
  expect(ids(returned.pinned[0]!.children!)).toEqual([childId]);
  expect(ids(returned.pinned[0]!.children![0]!.children!)).toEqual([grandchildId]);
});
