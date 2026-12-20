import { create } from "@bufbuild/protobuf";
import { ProjectSchema, SessionSchema, SessionState, scopedId, sessionUri } from "@vandra/app";
import { expect, it } from "vitest";
import { childFold } from "@/components/agent-app/child-fold.ts";
import type { NodeClient } from "../node/nodes.ts";
import type { NodeModel } from "./nodeModels.ts";
import { nodeProjects } from "./nodeProjects.tsx";
import { fewerChildren } from "./projects.ts";

const network = new Uint8Array(32).fill(1);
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
          create(ProjectSchema, { path: "/w/lib", addedMs: 1n }),
        ],
        usage: new Map(),
        requests: [],
      } as unknown as NodeModel,
    ],
  ]);
const ids = (list: { id: string }[]) => list.map((c) => c.id.slice(65));

it("lists projects by name and conversations by when each last stopped", () => {
  const sessions = [
    session("old", 1, { stoppedMs: 9n }),
    session("running", 2, { stoppedMs: 3n, state: SessionState.RUNNING }),
    session("new", 5),
    session("loose", 4, { scratch: true, cwd: "/scratch/x" }),
  ];
  const views = nodeProjects(nodes, models(sessions), { network });
  expect(views.projects.map((p) => p.path)).toEqual(["/w/app", "/w/lib", "/w/zed"]);
  // One that never stopped stands at when it started; one running, at
  // when it last stopped, until its turn ends.
  expect(ids(views.projects[0]!.conversations)).toEqual(["old", "new", "running"]);
  expect(ids(views.loose)).toEqual(["loose"]);
});

it("lists conversations started from another by when each last stopped too", () => {
  const node = "0b".repeat(16);
  const withNode = [{ entry: { key, name: "box", node } }] as unknown as NodeClient[];
  const [parent, older, newer] = ["p", "o", "n"].map((c) => `${c.repeat(25)}a`) as [
    string,
    string,
    string,
  ];
  const under = { parent: sessionUri(network, node, parent) };
  const sessions = [
    session(parent, 1),
    // Started before the newer one and stopped after it: listed first.
    session(older, 3, { ...under, stoppedMs: 100n }),
    session(newer, 4, { ...under, stoppedMs: 5n }),
  ];
  const [top] = nodeProjects(withNode, models(sessions), { network }).projects[0]!.conversations;
  expect(ids(top!.children ?? [])).toEqual([older, newer]);
});

it("promotes the live subtree when its middle session is archived", () => {
  const node = "0b".repeat(16);
  const withNode = [{ entry: { key, node } }] as unknown as NodeClient[];
  const id = (letter: string) => `${letter.repeat(25)}a`;
  const uri = (letter: string) => sessionUri(network, node, id(letter));
  const sessions = [
    session(id("a"), 1),
    session(id("b"), 2, { parent: uri("a"), unlisted: true }),
    session(id("c"), 3, { parent: uri("b") }),
    session(id("d"), 4, { parent: uri("c"), state: SessionState.RUNNING }),
  ];
  const rows = nodeProjects(withNode, models(sessions), { network }).projects[0]!.conversations;
  expect(ids(rows)).toEqual([id("a")]);
  expect(ids(rows[0]!.children!)).toEqual([id("c")]);
  expect(ids(rows[0]!.children![0]!.children!)).toEqual([id("d")]);
  expect(fewerChildren(rows)[0]!.summary).toMatchObject({ total: 2, running: 1 });

  // The next mirror detaches the branch without changing the old tree.
  sessions[2] = session(id("c"), 3, { parent: "" });
  const updated = nodeProjects(withNode, models(sessions), { network }).projects[0]!.conversations;
  expect(ids(updated)).toEqual([id("c"), id("a")]);
  expect(ids(updated[0]!.children!)).toEqual([id("d")]);
});

it("keeps a foreign Network's identically named owner out of the tree", () => {
  const node = "0b".repeat(16);
  const withNode = [{ entry: { key, node } }] as unknown as NodeClient[];
  const parent = "a".repeat(26);
  const child = `${"c".repeat(25)}a`;
  const sessions = [
    session(parent, 1),
    session(child, 2, { parent: sessionUri(new Uint8Array(32).fill(2), node, parent), depth: 4 }),
  ];
  const rows = nodeProjects(withNode, models(sessions), { network }).projects[0]!.conversations;
  expect(ids(rows)).toEqual([child, parent]);
});

it("uses the canonical session URI for expansion across Networks", () => {
  const node = "0b".repeat(16);
  const withNode = [{ entry: { key, node } }] as unknown as NodeClient[];
  const id = "a".repeat(26);
  for (const network of [new Uint8Array(32).fill(1), new Uint8Array(32).fill(2)]) {
    const views = nodeProjects(withNode, models([session(id, 1)]), { network });
    expect(views.projects[0]!.conversations[0]!.foldKey).toBe(sessionUri(network, node, id));
  }
});

it("leaves a remote ownership link at the root even when both Nodes are visible", () => {
  const other = "b".repeat(64);
  const ownerNode = "0b".repeat(16);
  const both = [
    { entry: { key, node: ownerNode } },
    { entry: { key: other, node: "0c".repeat(16) } },
  ] as unknown as NodeClient[];
  const owner = "a".repeat(26);
  const child = `${"c".repeat(25)}a`;
  const state = models([session(owner, 1)]);
  state.set(
    other,
    models([session(child, 2, { parent: sessionUri(network, ownerNode, owner) })]).get(key)!,
  );
  const rows = nodeProjects(both, state, { network }).projects.flatMap((p) => p.conversations);
  expect(ids(rows)).toEqual([owner, child]);
});

it("keeps moved siblings visible under the selected owner as turns start and stop", () => {
  const node = "0b".repeat(16);
  const withNode = [{ entry: { key, node } }] as unknown as NodeClient[];
  const id = (letter: string) => `${letter.repeat(25)}a`;
  const uri = (letter: string) => sessionUri(network, node, id(letter));
  const current = scopedId(key, id("p"));
  const sessions = [
    session(id("p"), 1),
    session(id("o"), 2),
    session(id("a"), 3, { parent: uri("p") }),
    session(id("b"), 4, { parent: uri("a"), background: [{ task: "work" }] }),
    session(id("h"), 5, { parent: uri("o"), unlisted: true }),
    session(id("i"), 6, { parent: uri("h") }),
    session(id("s"), 7, { parent: uri("o"), state: SessionState.RUNNING }),
  ];
  const snapshot = () => {
    const rows = nodeProjects(withNode, models(sessions), { network }).projects[0]!.conversations;
    const tree = fewerChildren(rows, current);
    const owner = tree.find((row) => row.id === current)!;
    const old = tree.find((row) => row.id === scopedId(key, id("o")))!;
    const shown = childFold(owner.children!, owner.summary!.current, current);
    const branch = owner.children!.find((row) => row.id === scopedId(key, id("a")))!;
    return {
      old: ids(old.children ?? []),
      shown: ids(shown),
      nested: ids(childFold(branch.children!, branch.summary!.current, current)),
      running: owner.summary!.running,
    };
  };
  expect(snapshot().old).toEqual([id("s"), id("i")]);

  sessions[4] = session(id("h"), 5, { parent: uri("p"), unlisted: true });
  const moved = { old: [], shown: [id("s"), id("i"), id("a")], nested: [] };
  for (const state of [SessionState.RUNNING, SessionState.IDLE, SessionState.RUNNING]) {
    sessions[6] = session(id("s"), 7, { parent: uri("p"), state });
    expect(snapshot()).toEqual({ ...moved, running: state === SessionState.RUNNING ? 1 : 0 });
  }
});

it("names the project of a conversation nested under a starter in another", () => {
  const node = "0b".repeat(16);
  const withNode = [{ entry: { key, node } }] as unknown as NodeClient[];
  const id = (letter: string) => `${letter.repeat(25)}a`;
  const under = { parent: sessionUri(network, node, id("p")) };
  const sessions = [
    session(id("p"), 1),
    session(id("s"), 2, under),
    session(id("o"), 3, { ...under, cwd: "/w/lib" }),
    session(id("b"), 4, { ...under, cwd: "/w/lib-fix", checkout: "/w/lib", branch: "fix" }),
    session(id("n"), 5, { ...under, scratch: true, cwd: "/scratch/x" }),
  ];
  const [top] = nodeProjects(withNode, models(sessions), { network }).projects[0]!.conversations;
  const username = "alpha";
  const home = session(id("h"), 6, { ...under, cwd: `/home/${username}` });
  const nested = nodeProjects(withNode, models([...sessions, home]), { network, masked: true })
    .projects.flatMap((p) => p.conversations)
    .flatMap((r) => r.children ?? []);
  expect(nested.find((r) => r.id === scopedId(key, id("h")))?.detail).toBe("***");
  const shown = Object.fromEntries(top!.children!.map((c) => [c.id.slice(65), c.detail]));
  expect(shown).toEqual({
    [id("n")]: "No project",
    [id("b")]: "lib · fix",
    [id("o")]: "lib",
    [id("s")]: undefined,
  });
});

it("masks subagent titles with their parent without changing the session", () => {
  const title = "Read user@example.invalid";
  const parent = session("parent", 1, { title, subagents: [{ call: "child", title }] });
  const views = nodeProjects(nodes, models([parent]), { network, masked: true });
  const row = views.projects[0]!.conversations[0]!;
  expect([row.title, row.children?.[0]?.title]).toEqual(["Read ***", "Read ***"]);
  expect(parent.subagents[0]?.title).toBe(title);
});

it("marks remote projects and loose conversations, not project conversations", () => {
  const other = "b".repeat(64);
  const remoteNode = "0c".repeat(16);
  const both = [
    { entry: { key, name: "here-box", node: "0b".repeat(16) } },
    { entry: { key: other, name: "remote-box", node: remoteNode } },
  ] as unknown as NodeClient[];
  const id = (letter: string) => `${letter.repeat(25)}a`;
  const remoteLooseId = id("r");
  const underRemoteLoose = { parent: sessionUri(network, remoteNode, remoteLooseId) };
  const state = new Map([
    [
      key,
      {
        sessions: [
          session("local-in-proj", 1),
          session("local-loose", 2, { scratch: true, cwd: "/scratch/l" }),
        ],
        history: [],
        projects: [create(ProjectSchema, { path: "/w/local-empty", addedMs: 1n })],
        usage: new Map(),
        requests: [],
      } as unknown as NodeModel,
    ],
    [
      other,
      {
        sessions: [
          session("remote-in-proj", 3),
          session(remoteLooseId, 4, { scratch: true, cwd: "/scratch/r" }),
          session(id("c"), 5, { ...underRemoteLoose, cwd: "/w/app" }),
          session(id("s"), 6, { ...underRemoteLoose, scratch: true, cwd: "/scratch/r2" }),
        ],
        history: [],
        projects: [create(ProjectSchema, { path: "/w/remote-empty", addedMs: 1n })],
        usage: new Map(),
        requests: [],
      } as unknown as NodeModel,
    ],
  ]);

  const views = nodeProjects(both, state, { network, here: key });
  const project = (nodeKey: string, path: string) =>
    views.projects.find((p) => p.id === scopedId(nodeKey, path))!;

  expect(project(key, "/w/app").mark).toBeUndefined();
  expect(project(key, "/w/local-empty").mark).toBeUndefined();
  expect(project(other, "/w/app").mark).toBeDefined();
  expect(project(other, "/w/remote-empty").mark).toBeDefined();

  // Conversations under a project inherit its Node and do not repeat the mark.
  expect(project(other, "/w/app").conversations[0]!.mark).toBeUndefined();

  // Loose conversations on another Node still carry their own mark; children
  // nested under them keep their project detail without repeating the mark.
  const loose = (nodeKey: string, rowId: string) =>
    views.loose.find((c) => c.id === scopedId(nodeKey, rowId))!;
  expect(loose(key, "local-loose").mark).toBeUndefined();
  const remoteLoose = loose(other, remoteLooseId);
  expect(remoteLoose.mark).toBeDefined();
  expect(remoteLoose.description).toBeUndefined();
  const children = Object.fromEntries(
    remoteLoose.children!.map((c) => [c.id.slice(65), { detail: c.detail, mark: c.mark }]),
  );
  expect(children).toEqual({
    [id("c")]: { detail: "app", mark: undefined },
    [id("s")]: { detail: undefined, mark: undefined },
  });
});
