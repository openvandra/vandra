import { create, toBinary } from "@bufbuild/protobuf";
import { Failure, type Remote, type RowChanges } from "@openvandra/keywire/state";
import {
  BackgroundTaskSchema,
  decodeRequest,
  decodeSession,
  PROJECTS,
  ProjectSchema,
  REQUESTS,
  type Request,
  RequestSchema,
  RetrySchema,
  SESSIONS,
  type Session,
  SessionSchema,
  SessionState,
  TurnOutcomeSchema,
  TurnStatus,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { NativeClient } from "./client.ts";
import { CollectionStore } from "./collection-store.ts";
import { Decoding } from "./decoding.ts";
import { Drafts } from "./drafts.ts";
import { listedSessions } from "./listed-sessions.ts";
import type { NetworkStore } from "./network-store.ts";
import { SidebarCatalog, type SidebarNode } from "./sidebar-catalog.ts";
import {
  connectedSidebarNodes,
  sidebarNavigation,
  startSidebarDraft,
  syncSidebarSeen,
  watchSidebarNodes,
} from "./sidebar-navigation.ts";
import { SidebarSeenStore } from "./sidebar-seen.ts";
import { toldMirror, toldOn } from "./told-mirror.ts";

test("a returning Node can change a session back to its pre-disconnect title", () => {
  let rebind!: () => void;
  let changed!: (ids: string[]) => void;
  const unused = () => () => {};
  const session = (title: string) => create(SessionSchema, { id: "row", title });
  let rows = new Map([["row", session("First")]]);
  const net = {
    nodeKeys: ["node"],
    watchNodeOrder(fn: () => void) {
      rebind = fn;
      fn();
      return () => {};
    },
    node: () => ({
      sessions: {
        entries: rows,
        synced: true,
        watchMeta: unused,
        get: rows.get.bind(rows),
        watchChangedIds(fn: typeof changed) {
          changed = fn;
          return () => {};
        },
      },
      projects: { watchList: unused },
      requests: { watchList: unused },
      connection: { watchField: unused },
    }),
  } as unknown as NetworkStore;
  const seen: string[] = [];
  const read = () => seen.push(rows.get("row")!.title);
  const stop = watchSidebarNodes(net, read, read);
  rows = new Map([["row", session("Second")]]);
  rebind();
  rows.set("row", session("First"));
  changed(["row"]);
  changed(["row"]);
  stop();
  expect(seen).toEqual(["First", "Second", "First"]);
});

test("a sidebar draft opens on the project's Node with its original path", async () => {
  const path = "/synthetic/a:b";
  const tree = sidebarNavigation(
    ["one", "two"].map((key) => ({
      key,
      resource: key,
      name: key,
      projects: [create(ProjectSchema, { path })],
      sessions: [],
      requests: [],
    })),
    "one",
  );
  let current = "one";
  const opened: [string, string | undefined][] = [];
  const start = (id?: string, wanted = true) =>
    startSidebarDraft(
      tree,
      id,
      async (node, then) => {
        await Promise.resolve();
        current = node;
        await then(() => wanted);
      },
      (project) => opened.push([current, project]),
    );
  await start(`two:${path}`);
  await start();
  await start(path, false);
  await start("missing");
  await start(path);
  expect(opened).toEqual([
    ["two", path],
    ["two", undefined],
    ["one", path],
  ]);
});

test("sidebar retains complete catalogs, missing directories and separate Node ownership", async () => {
  let nodes: SidebarNode[] = [];
  let closed = 0;
  const mirrors: ReturnType<typeof toldMirror>[] = [];
  const decoding = new Decoding();
  const ready: Promise<void>[] = [];
  const catalog = new SidebarCatalog(
    (value) => {
      nodes = value;
    },
    {
      register: decoding.register.bind(decoding),
      follow(remote, collection, decode, changed, options) {
        const rows = decoding.follow(remote, collection, decode, changed, options);
        ready.push(rows.settled());
        return rows;
      },
    },
  );
  const sessions = Array.from({ length: 620 }, (_, i) => ({
    id: `session-${i}`,
    data: toBinary(
      SessionSchema,
      create(SessionSchema, {
        id: `session-${i}`,
        cwd: "/synthetic/project",
        removed: i % 2 === 0,
        unlisted: i === 0,
      }),
    ),
  }));
  const project = {
    id: "/synthetic/project",
    data: toBinary(ProjectSchema, create(ProjectSchema, { path: "/synthetic/project" })),
  };
  const remote = () =>
    ({
      mirror(...asked: Parameters<Remote["mirror"]>) {
        const told = toldMirror(
          asked[0] === SESSIONS ? sessions : asked[0] === PROJECTS ? [project] : [],
        );
        mirrors.push(told);
        const mirror = told.open(...asked);
        mirror.close = () => {
          closed++;
        };
        return mirror;
      },
    }) as Remote;
  const owners = ["one", "two"].map((key) => ({ key, resource: key, name: `Synthetic ${key}` }));
  catalog.sync(owners, remote);
  await Promise.all(ready);
  const nav = sidebarNavigation(nodes, "one");
  expect(nav.projects.map((project) => project.conversations.length)).toEqual([619, 619]);
  expect(nav.targets.get("two:session-618")).toEqual({ node: "two", id: "session-618" });
  catalog.sync([owners[0]], remote);
  for (const { say } of mirrors.slice(3)) say([project]);
  await toldOn();
  expect(nodes.length).toBe(1);
  expect(closed).toBe(3);
  const last = nodes;
  catalog.close();
  for (const { say } of mirrors) say([project]);
  await toldOn();
  expect(nodes).toBe(last);
  expect(closed).toBe(6);
});

test("children nest under their parent across projects, forks remain listed", () => {
  const parent = "fausukzmfuxc6mbrgiztinjwg4";
  const child = create(SessionSchema, {
    id: "child",
    cwd: "/synthetic/child",
    parent: `vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/${parent}/sessions/${parent}`,
  });
  const node: SidebarNode = {
    key: "one",
    resource: "28292a2b2c2d2e2f3031323334353637",
    name: "Synthetic",
    projects: [],
    requests: [],
    sessions: [
      create(SessionSchema, { id: parent, cwd: "/synthetic/parent" }),
      child,
      create(SessionSchema, { id: "fork", cwd: "/synthetic/parent" }),
    ],
  };
  const nav = sidebarNavigation([node], "one");
  expect(nav.projects.length).toBe(1);
  expect(
    nav.projects[0].conversations.find((row) => row.id === parent)?.children?.map((row) => row.id),
  ).toEqual(["child"]);
  expect(nav.projects[0].conversations.some((row) => row.id === "fork")).toBe(true);
  for (const sessions of [
    [child],
    [child, create(SessionSchema, { id: parent, unlisted: true })],
  ]) {
    const detached = sidebarNavigation([{ ...node, sessions }], "one", nav);
    expect(detached.projects[0]!.conversations.map((row) => row.id)).toEqual(["child"]);
    expect(detached.targets.get("child")).toEqual({ node: "one", id: "child" });
  }
});

test("updating a hidden child in a 3700-row sidebar replaces only its ancestor path", () => {
  const parent = "fausukzmfuxc6mbrgiztinjwg4";
  const resource = "28292a2b2c2d2e2f3031323334353637";
  const sessions = [
    create(SessionSchema, { id: parent }),
    ...Array.from({ length: 3699 }, (_, i) =>
      create(SessionSchema, {
        id: `child-${i}`,
        parent: `vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/${parent}/sessions/${parent}`,
      }),
    ),
  ];
  const node = { key: "one", resource, name: "Example", sessions, projects: [], requests: [] };
  const first = sidebarNavigation([node], node.key);
  const next = sessions.slice();
  next[42] = { ...next[42]!, stoppedMs: 333n };
  const second = sidebarNavigation([{ ...node, sessions: next }], node.key, first);
  const before = new Set(first.loose[0]!.children);
  const children = second.loose[0]!.children!;
  expect(children[0]!.stoppedMs).toBe(333);
  expect(children.filter((child) => before.has(child))).toHaveLength(3698);
  expect(second.targets === first.targets).toBe(true);
  expect(second.agents === first.agents).toBe(true);
});

type RawRow = { id: string; data: Uint8Array };

function batchedMirror() {
  const mirror = { synced: false, closed: false, close: () => {} };
  let told: ((changes: RowChanges) => void) | undefined;
  mirror.close = () => {
    mirror.closed = true;
  };
  const open: Remote["mirror"] = (_, changed) => {
    told = changed;
    return mirror as unknown as ReturnType<Remote["mirror"]>;
  };
  const send = (upserted: readonly RawRow[], synced = false, removed: string[] = []) => {
    if (mirror.closed) return;
    mirror.synced = synced;
    told?.({ upserted, removed } as RowChanges);
  };
  return { open, send, mirror };
}

const makeSessions = (from: number, count: number): RawRow[] =>
  Array.from({ length: count }, (_, offset) => {
    const index = from + offset;
    return {
      id: `session-${index}`,
      data: toBinary(
        SessionSchema,
        create(SessionSchema, { id: `session-${index}`, cwd: "/synthetic/project" }),
      ),
    };
  });

const makeProjects = (from: number, count: number): RawRow[] =>
  Array.from({ length: count }, (_, offset) => {
    const index = from + offset;
    const path = `/synthetic/project-${index}`;
    return {
      id: path,
      data: toBinary(ProjectSchema, create(ProjectSchema, { path })),
    };
  });

const makeRequests = (from: number, count: number): RawRow[] =>
  Array.from({ length: count }, (_, offset) => {
    const index = from + offset;
    return {
      id: `request-${index}`,
      data: toBinary(
        RequestSchema,
        create(RequestSchema, {
          id: `request-${index}`,
          sessionId: `session-${index}`,
          kind: { case: "permission", value: { tool: "Synthetic" } },
        }),
      ),
    };
  });

async function waitFor(check: () => boolean) {
  for (let i = 0; i < 200; i++) {
    if (check()) return;
    await toldOn();
  }
  expect(check()).toBe(true);
}

test("retained sidebar collections wait for synced across 40-row batches, survive interrupted syncs, and drop deleted rows once synced", async () => {
  let current: SidebarNode[] = [];
  const history: { sessions: number; projects: number; requests: number }[] = [];
  const catalog = new SidebarCatalog((value) => {
    current = value;
    const one = value[0];
    if (one)
      history.push({
        sessions: one.sessions.length,
        projects: one.projects.length,
        requests: one.requests.length,
      });
  });
  const owner = { key: "one", resource: "one", name: "Synthetic one" };
  let active: Record<string, ReturnType<typeof batchedMirror>> = {};
  const remote = () =>
    ({
      mirror(...asked: Parameters<Remote["mirror"]>) {
        const entry = batchedMirror();
        active[asked[0]] = entry;
        return entry.open(...asked);
      },
    }) as Remote;

  // 1. Cold start (no kept lists yet): batches display progressively as they arrive.
  const allSessions = makeSessions(0, 2400);
  const allProjects = makeProjects(0, 120);
  catalog.sync([owner], remote);

  active[SESSIONS]!.send(allSessions.slice(0, 40), false);
  active[PROJECTS]!.send(allProjects.slice(0, 40), false);
  active[REQUESTS]!.send([], true);
  await waitFor(() => current[0]?.sessions.length === 40 && current[0]?.projects.length === 40);
  expect(current[0]!.requests).toHaveLength(0);

  for (let i = 40; i < allSessions.length; i += 40)
    active[SESSIONS]!.send(allSessions.slice(i, i + 40), i + 40 >= allSessions.length);
  for (let i = 40; i < allProjects.length; i += 40)
    active[PROJECTS]!.send(allProjects.slice(i, i + 40), i + 40 >= allProjects.length);
  await waitFor(() => current[0]?.sessions.length === 2400 && current[0]?.projects.length === 120);

  // 2. Reconnect #1: sessions (2400) and projects (120) hold their retained lists while
  //    requests (previously empty) still streams progressively; then interrupt mid-sync.
  history.length = 0;
  catalog.close();
  expect(current[0]!.sessions).toHaveLength(2400);
  expect(current[0]!.projects).toHaveLength(120);

  active = {};
  catalog.sync([owner], remote);
  const allRequests = makeRequests(0, 80);

  for (let i = 0; i < 400; i += 40) active[SESSIONS]!.send(allSessions.slice(i, i + 40), false);
  active[PROJECTS]!.send(allProjects.slice(0, 40), false);
  active[REQUESTS]!.send(allRequests.slice(0, 40), false);
  await waitFor(() => current[0]?.requests.length === 40);
  // Kept collections must not dip while unsynced; empty collection streams immediately.
  expect(current[0]!.sessions).toHaveLength(2400);
  expect(current[0]!.projects).toHaveLength(120);

  active[REQUESTS]!.send(allRequests.slice(40, 80), true);
  await waitFor(() => current[0]?.requests.length === 80);
  expect(current[0]!.sessions).toHaveLength(2400);
  expect(current[0]!.projects).toHaveLength(120);

  // Interrupt before sessions or projects sync: retained lists stay intact.
  catalog.close();
  active[SESSIONS]!.send(allSessions.slice(400, 440), false);
  await toldOn();
  expect(current[0]!.sessions).toHaveLength(2400);
  expect(current[0]!.projects).toHaveLength(120);
  expect(current[0]!.requests).toHaveLength(80);
  expect(history.every((entry) => entry.sessions === 2400 && entry.projects === 120)).toBe(true);

  // 3. Reconnect #2: complete sync with 40-row batches and deletions across all three collections.
  history.length = 0;
  active = {};
  catalog.sync([owner], remote);
  const remainingSessions = allSessions.slice(40); // 2360 rows (session-0..39 deleted)
  const remainingProjects = allProjects.slice(20); // 100 rows (project-0..19 deleted)
  const remainingRequests = allRequests.slice(20); // 60 rows (request-0..19 deleted)

  // Projects finishes first while sessions and requests are still unsynced.
  for (let i = 0; i < 400; i += 40)
    active[SESSIONS]!.send(remainingSessions.slice(i, i + 40), false);
  active[REQUESTS]!.send(remainingRequests.slice(0, 40), false);
  for (let i = 0; i < remainingProjects.length; i += 40)
    active[PROJECTS]!.send(remainingProjects.slice(i, i + 40), i + 40 >= remainingProjects.length);
  await waitFor(() => current[0]?.projects.length === 100);
  expect(current[0]!.sessions).toHaveLength(2400);
  expect(current[0]!.requests).toHaveLength(80);
  expect(current[0]!.projects.some((p) => p.path === "/synthetic/project-0")).toBe(false);

  // Requests finishes next while sessions still holds 2400.
  active[REQUESTS]!.send(remainingRequests.slice(40), true);
  await waitFor(() => current[0]?.requests.length === 60);
  expect(current[0]!.sessions).toHaveLength(2400);
  expect(current[0]!.requests.some((request) => request.id === "request-0")).toBe(false);

  // Sessions sends remaining 40-row batches; count stays 2400 until final synced batch.
  for (let i = 400; i < remainingSessions.length - 40; i += 40) {
    active[SESSIONS]!.send(remainingSessions.slice(i, i + 40), false);
    if (i === 400 || i === 1200 || i === remainingSessions.length - 80) await toldOn();
  }
  expect(current[0]!.sessions).toHaveLength(2400);

  active[SESSIONS]!.send(remainingSessions.slice(-40), true);
  await waitFor(() => current[0]?.sessions.length === 2360);
  expect(current[0]!.sessions.some((session) => session.id === "session-0")).toBe(false);
  expect(current[0]!.sessions.some((session) => session.id === "session-39")).toBe(false);
  expect(current[0]!.sessions.some((session) => session.id === "session-40")).toBe(true);

  // Verify no collection ever dipped and climbed back during reconnect #2.
  const noDipAndRise = (counts: number[], before: number, after: number) => {
    let switched = false;
    for (const count of counts) {
      if (!switched) {
        if (count === after) switched = true;
        else expect(count).toBe(before);
      } else {
        expect(count).toBe(after);
      }
    }
    expect(switched).toBe(true);
  };
  noDipAndRise(
    history.map((entry) => entry.sessions),
    2400,
    2360,
  );
  noDipAndRise(
    history.map((entry) => entry.projects),
    120,
    100,
  );
  noDipAndRise(
    history.map((entry) => entry.requests),
    80,
    60,
  );

  // 4. Server clearing all rows (synced empty) clears kept list; next reconnect streams again.
  catalog.close();
  active = {};
  catalog.sync([owner], remote);
  active[SESSIONS]!.send([], true);
  await waitFor(() => current[0]?.sessions.length === 0);

  catalog.close();
  active = {};
  catalog.sync([owner], remote);
  active[SESSIONS]!.send(allSessions.slice(0, 40), false);
  await waitFor(() => current[0]?.sessions.length === 40);
  catalog.reset();
});

test("sidebar lists publish a complete mirror, keep it through partial resets and clear on denial", async () => {
  const mount = (held?: CollectionStore<Session>) => {
    const stream = batchedMirror();
    const store = new CollectionStore<Session>(
      { mirror: stream.open } as Remote,
      SESSIONS,
      decodeSession,
      undefined,
      undefined,
      undefined,
      held,
    );
    return { stream, store };
  };
  const { stream, store } = mount();
  const all = makeSessions(0, 80);
  stream.send(all.slice(0, 40));
  await waitFor(() => store.size === 40);
  expect(store.completeList).toHaveLength(0);
  stream.send(all.slice(40), true);
  await waitFor(() => store.synced);
  const live = store.completeList;
  expect(live).toHaveLength(80);
  stream.send(
    [],
    false,
    all.map((row) => row.id),
  );
  await waitFor(() => store.size === 0);
  expect(store.completeList).toBe(live);
  stream.send(all.slice(0, 40));
  await waitFor(() => store.size === 40);
  expect(store.completeList).toBe(live);
  store.close(true);
  const next = mount(store);
  try {
    next.stream.send(all.slice(40), false);
    await waitFor(() => next.store.size === 80);
    expect(next.store.completeList).toBe(live);
    next.stream.send([], true);
    await waitFor(() => next.store.synced);
    expect(next.store.completeList).toHaveLength(40);
    Object.assign(next.stream.mirror, {
      synced: false,
      error: new Failure("permission_denied", "Unavailable"),
    });
    next.store.checkAccess();
    expect(next.store.completeList).toHaveLength(0);
  } finally {
    next.store.close();
  }
});

test("sidebar change listeners see the complete projection when decoding spans frames", async () => {
  const stream = batchedMirror();
  const store = new CollectionStore<Session>(
    { mirror: stream.open } as Remote,
    SESSIONS,
    decodeSession,
  );
  try {
    const rows = makeSessions(0, 2);
    stream.send(rows, true);
    await store.settled();
    const live = store.completeList;
    const seen: string[][] = [];
    store.watchChangedIds((ids) => {
      if (ids.includes("session-0")) seen.push(store.completeList.map((s) => s.id));
    });
    // Force a yield after the removal. The next row only changes usage time.
    const work = store.work.bind(store);
    let split = false;
    store.work = (until, errors) => {
      if (!split) {
        split = true;
        expect(store.allDecoded).toBe(false);
        expect(store.completeReady).toBe(true);
        expect(store.completeList).toBe(live);
        const session = decodeSession(rows[1].data);
        session.activeMs = 42n;
        stream.send([{ id: session.id, data: toBinary(SessionSchema, session) }], true);
        return false;
      }
      return work(until, errors);
    };
    stream.send([], true, ["session-0"]);
    await store.settled();
    expect(split).toBe(true);
    expect(store.completeReady).toBe(true);
    expect(seen).toEqual([["session-1"]]);
    expect(store.completeList[0].activeMs).toBe(42n);
  } finally {
    store.close();
  }
});

test("children re-attach through archived intermediate parents and parent cycles never drop rows", () => {
  // Parent links only parse real session ids.
  const [gpId, midId, gcId, cycleIdA, cycleIdB, leafId] = [..."bcdefg"].map(
    (letter) => `${"a".repeat(24)}${letter}a`,
  ) as [string, string, string, string, string, string];
  const nodeKey = "a".repeat(26);
  const resource = "00".repeat(16);
  const uri = (id: string) =>
    `vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/${nodeKey}/sessions/${id}`;
  const cwd = "/synthetic/app";
  const grandparent = create(SessionSchema, { id: gpId, cwd, createdMs: 10n });
  const archivedMid = create(SessionSchema, {
    id: midId,
    cwd,
    createdMs: 9n,
    unlisted: true,
    parent: uri(gpId),
  });
  const grandchild = create(SessionSchema, {
    id: gcId,
    cwd,
    createdMs: 8n,
    parent: uri(midId),
  });
  const cycleA = create(SessionSchema, {
    id: cycleIdA,
    cwd,
    createdMs: 7n,
    parent: uri(cycleIdB),
  });
  const cycleB = create(SessionSchema, {
    id: cycleIdB,
    cwd,
    createdMs: 6n,
    parent: uri(cycleIdA),
  });
  const cycleLeaf = create(SessionSchema, {
    id: leafId,
    cwd,
    createdMs: 5n,
    parent: uri(cycleIdB),
  });
  const node: SidebarNode = {
    key: "one",
    resource,
    name: "Synthetic",
    projects: [],
    requests: [],
    sessions: [grandparent, archivedMid, grandchild, cycleA, cycleB, cycleLeaf],
  };

  const nav = sidebarNavigation([node], "one");
  const top = nav.projects[0]!.conversations;
  expect(top.map((r) => r.id)).toEqual([gpId, cycleIdA]);
  expect(top[0]!.children?.map((r) => r.id)).toEqual([gcId]);
  expect(top[1]!.children?.map((r) => r.id)).toEqual([cycleIdB]);
  expect(top[1]!.children![0]!.children?.map((r) => r.id)).toEqual([leafId]);

  // Incremental update on grandchild stays nested under grandparent.
  const updated = node.sessions.map((s) => (s.id === gcId ? { ...s, stoppedMs: 50n } : s));
  const after = sidebarNavigation([{ ...node, sessions: updated }], "one", nav);
  expect(after.projects[0]!.conversations[0]!.children?.map((r) => r.id)).toEqual([gcId]);
  expect(after.projects[0]!.conversations[0]!.children![0]!.stoppedMs).toBe(50);

  // Restoring the archived intermediate restores the three-level hierarchy.
  const restored = node.sessions.map((s) => (s.id === midId ? { ...s, unlisted: false } : s));
  const reopened = sidebarNavigation([{ ...node, sessions: restored }], "one", after);
  expect(reopened.projects[0]!.conversations[0]!.children?.map((r) => r.id)).toEqual([midId]);
  expect(reopened.projects[0]!.conversations[0]!.children![0]!.children?.map((r) => r.id)).toEqual([
    gcId,
  ]);
});

const B32 = "abcdefghijklmnopqrstuvwxyz234567";
function realId(index: number): string {
  let n = index + 1;
  let body = "";
  for (let i = 0; i < 25; i++) {
    body = B32[n & 31]! + body;
    n = Math.floor(n / 32);
  }
  return `${body}a`;
}

test("switching primary node across reconnect preserves unread badges and detects new replies", () => {
  const [a0Id, s1Id, s2Id] = [realId(1), realId(2), realId(3)];
  const s1Running = create(SessionSchema, { id: s1Id, cwd: "/synthetic/a", stoppedMs: 10n });
  const s2Running = create(SessionSchema, { id: s2Id, cwd: "/synthetic/a", stoppedMs: 10n });
  const nodeA: SidebarNode = {
    key: "node-a",
    resource: "0102030405060708090a0b0c0d0e0f10",
    name: "Node A",
    projects: [],
    requests: [],
    sessions: [create(SessionSchema, { id: a0Id, cwd: "/synthetic/a" })],
  };
  const nodeB: SidebarNode = {
    key: "node-b",
    resource: "1112131415161718191a1b1c1d1e1f20",
    name: "Node B",
    projects: [],
    requests: [],
    sessions: [s1Running, s2Running],
  };
  const store = new SidebarSeenStore();
  const seen = { store, network: "net-1", activeWindow: true };

  syncSidebarSeen([nodeA, nodeB], "node-a", undefined, seen);
  let nav = sidebarNavigation([nodeA, nodeB], "node-a", undefined, undefined, seen);
  const s1Done = create(SessionSchema, {
    ...s1Running,
    stoppedMs: 20n,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
  });
  syncSidebarSeen([nodeA, { ...nodeB, sessions: [s1Done, s2Running] }], "node-a", undefined, seen);
  nav = sidebarNavigation(
    [nodeA, { ...nodeB, sessions: [s1Done, s2Running] }],
    "node-a",
    nav,
    undefined,
    seen,
  );
  const bProj = nav.projects.find((p) => p.id === "node-b:/synthetic/a")!;
  expect(bProj.conversations.find((r) => r.id === `node-b:${s1Id}`)?.status).toBe("unread");

  // Reconnect with node-b as primary while s2 also finishes a reply.
  const s2Done = create(SessionSchema, {
    ...s2Running,
    stoppedMs: 30n,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
  });
  syncSidebarSeen([nodeA, { ...nodeB, sessions: [s1Done, s2Done] }], "node-b", undefined, seen);
  nav = sidebarNavigation(
    [nodeA, { ...nodeB, sessions: [s1Done, s2Done] }],
    "node-b",
    nav,
    undefined,
    seen,
  );
  const promoted = nav.projects.find((p) => p.id === "/synthetic/a")!;
  expect(promoted.conversations.find((r) => r.id === s1Id)?.status).toBe("unread");
  expect(promoted.conversations.find((r) => r.id === s2Id)?.status).toBe("unread");

  // Selecting s1 clears only s1's unread badge.
  syncSidebarSeen([nodeA, { ...nodeB, sessions: [s1Done, s2Done] }], "node-b", s1Id, seen);
  nav = sidebarNavigation(
    [nodeA, { ...nodeB, sessions: [s1Done, s2Done] }],
    "node-b",
    nav,
    s1Id,
    seen,
  );
  const afterRead = nav.projects.find((p) => p.id === "/synthetic/a")!;
  expect(afterRead.conversations.find((r) => r.id === s1Id)?.status).toBeUndefined();
  expect(afterRead.conversations.find((r) => r.id === s2Id)?.status).toBe("unread");
});

test("reconnecting request collection keeps waiting status until synced and clears removed requests after sync", async () => {
  const mount = (held?: CollectionStore<Request>) => {
    const stream = batchedMirror();
    const store = new CollectionStore(
      { mirror: stream.open } as Remote,
      REQUESTS,
      decodeRequest,
      undefined,
      undefined,
      undefined,
      held,
    );
    return { stream, store };
  };
  const session = create(SessionSchema, { id: "session-0", cwd: "/synthetic/app" });
  const req0 = makeRequests(0, 1);
  const first = mount();
  first.stream.send(req0, true);
  await waitFor(() => first.store.synced);
  let nav = sidebarNavigation(
    [
      {
        key: "local",
        resource: "",
        name: "Local",
        sessions: [session],
        projects: [],
        requests: first.store.completeList,
      },
    ],
    "local",
  );
  expect(nav.projects[0]!.conversations[0]!.status).toBe("waiting");

  // Reconnect: before sync finishes, completeList retains req0 even if mirror hasn't re-sent it.
  first.store.close(true);
  const next = mount(first.store);
  try {
    next.stream.send([], false);
    await toldOn();
    nav = sidebarNavigation(
      [
        {
          key: "local",
          resource: "",
          name: "Local",
          sessions: [session],
          projects: [],
          requests: next.store.completeList,
        },
      ],
      "local",
      nav,
    );
    expect(nav.projects[0]!.conversations[0]!.status).toBe("waiting");

    // Once synced with empty requests, waiting status clears cleanly.
    next.stream.send([], true);
    await waitFor(() => next.store.synced);
    nav = sidebarNavigation(
      [
        {
          key: "local",
          resource: "",
          name: "Local",
          sessions: [session],
          projects: [],
          requests: next.store.completeList,
        },
      ],
      "local",
      nav,
    );
    expect(nav.projects[0]!.conversations[0]!.status).toBeUndefined();
  } finally {
    next.store.close();
  }
});

test("only a complete list seeds the machine, including archived replies", () => {
  const store = new SidebarSeenStore();

  const cwd = "/synthetic/app";
  const [s1, s2] = [realId(10), realId(11)];
  const node: SidebarNode = {
    key: "node-a",
    resource: "0102030405060708090a0b0c0d0e0f10",
    name: "Node A",
    projects: [],
    requests: [],
    sessionsReady: true,
    sessions: [
      create(SessionSchema, {
        id: s1,
        cwd,
        stoppedMs: 500n,
        lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
      }),
      create(SessionSchema, {
        id: s2,
        cwd,
        unlisted: true,
        stoppedMs: 9_500_000n,
        lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.INTERRUPTED }),
      }),
    ],
  };
  const seen = { store, network: "net-1", activeWindow: true };

  // Pure compute must not mutate store.
  let nav = sidebarNavigation([node], "node-a", undefined, undefined, seen);
  expect(store.machine("net-1", "node-a")).toBeUndefined();

  // Partial batch before sessionsReady does not seed upto.
  syncSidebarSeen([{ ...node, sessionsReady: false }], "node-a", undefined, seen);
  expect(store.machine("net-1", "node-a")).toBeUndefined();

  // Complete list seeds upto to max stoppedMs and leaves all rows read.
  syncSidebarSeen([node], "node-a", undefined, seen);
  nav = sidebarNavigation([node], "node-a", nav, undefined, seen);
  expect(store.machine("net-1", "node-a")?.upto).toBe(9_500_000);
  expect(store.machine("net-1", "node-a")?.unread.size).toBe(0);
  for (const row of nav.projects[0]!.conversations) expect(row.status).toBeUndefined();
  const restored = create(SessionSchema, { ...node.sessions[1]!, unlisted: false });
  node.sessions = [node.sessions[0]!, restored];
  syncSidebarSeen([node], "node-a", undefined, seen);
  expect(store.isUnread("net-1", "node-a", s2)).toBe(false);
  const later = create(SessionSchema, { ...restored, unlisted: true, stoppedMs: 10_000_000n });
  node.sessions = [node.sessions[0]!, later];
  syncSidebarSeen([node], "node-a", undefined, seen);
  expect(store.machine("net-1", "node-a")?.upto).toBe(10_000_000);
});

test("replies arriving while closed are unread until opened in the foreground", async () => {
  const storage = seenDisk();
  const store1 = new SidebarSeenStore(storage);
  await store1.loaded;

  const cwd = "/synthetic/app";
  const [sOld, sOffline, sOpenInactive, sOpenActive] = [
    realId(20),
    realId(21),
    realId(22),
    realId(23),
  ];
  const baseSessions = [
    create(SessionSchema, {
      id: sOld,
      cwd,
      stoppedMs: 100n,
      lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
    }),
    create(SessionSchema, { id: sOffline, cwd, stoppedMs: 0n }),
    create(SessionSchema, { id: sOpenInactive, cwd, stoppedMs: 0n }),
    create(SessionSchema, { id: sOpenActive, cwd, stoppedMs: 0n }),
  ];
  const node: SidebarNode = {
    key: "node-a",
    resource: "0102030405060708090a0b0c0d0e0f10",
    name: "Node A",
    projects: [],
    requests: [],
    sessionsReady: true,
    sessions: baseSessions,
  };
  const seen1 = (activeWindow = true) => ({ store: store1, network: "net-1", activeWindow });

  syncSidebarSeen([node], "node-a", undefined, seen1(true));
  expect(store1.machine("net-1", "node-a")?.upto).toBe(100);
  await store1.flush();

  // Simulate app restart after sOffline completed while closed, and two others completed live.
  const store2 = new SidebarSeenStore(storage);
  await store2.loaded;
  const seen2 = (activeWindow = true) => ({ store: store2, network: "net-1", activeWindow });

  const afterSessions = [
    baseSessions[0]!,
    create(SessionSchema, {
      id: sOffline,
      cwd,
      stoppedMs: 200n,
      lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
    }),
    create(SessionSchema, {
      id: sOpenInactive,
      cwd,
      stoppedMs: 210n,
      lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.INTERRUPTED }),
    }),
    create(SessionSchema, {
      id: sOpenActive,
      cwd,
      stoppedMs: 220n,
      lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
    }),
  ];

  // Window inactive: sOpenInactive is selected but must still enter unread.
  syncSidebarSeen([{ ...node, sessions: afterSessions }], "node-a", sOpenInactive, seen2(false));
  let nav = sidebarNavigation(
    [{ ...node, sessions: afterSessions }],
    "node-a",
    undefined,
    sOpenInactive,
    seen2(false),
  );
  const statusOf = (id: string) => nav.projects[0]!.conversations.find((r) => r.id === id)?.status;
  expect(statusOf(sOld)).toBeUndefined();
  expect(statusOf(sOffline)).toBe("unread");
  expect(statusOf(sOpenInactive)).toBe("unread");
  expect(statusOf(sOpenActive)).toBe("unread");
  expect(store2.machine("net-1", "node-a")?.upto).toBe(220);

  // Returning to foreground clears the currently open session.
  syncSidebarSeen([{ ...node, sessions: afterSessions }], "node-a", sOpenInactive, seen2(true));
  nav = sidebarNavigation(
    [{ ...node, sessions: afterSessions }],
    "node-a",
    nav,
    sOpenInactive,
    seen2(true),
  );
  expect(statusOf(sOpenInactive)).toBeUndefined();
  expect(statusOf(sOffline)).toBe("unread");
});

test("viewed failures resurface after a run and stale reply marks disappear", () => {
  const parent = "fausukzmfuxc6mbrgiztinjwg4";
  const childFail = realId(30);
  const childReply = realId(31);
  const resource = "28292a2b2c2d2e2f3031323334353637";
  const uri = `vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/${parent}/sessions/${parent}`;
  const cwd = "/synthetic/app";

  const store = new SidebarSeenStore();
  const seen = { store, network: "net-1", activeWindow: true };
  const makeNode = (sessions: Session[]): SidebarNode => ({
    key: "local",
    resource,
    name: "Local",
    projects: [],
    requests: [],
    sessionsReady: true,
    sessions,
  });

  const parentSession = create(SessionSchema, { id: parent, cwd, stoppedMs: 10n });
  const fail1 = create(SessionSchema, {
    id: childFail,
    cwd,
    parent: uri,
    stoppedMs: 100n,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.FAILED }),
  });
  const replyStart = create(SessionSchema, { id: childReply, cwd, parent: uri, stoppedMs: 50n });

  let node = makeNode([parentSession, fail1, replyStart]);
  syncSidebarSeen([node], "local", undefined, seen);
  let nav = sidebarNavigation([node], "local", undefined, undefined, seen);
  const childRow = (id: string) =>
    nav.projects[0]!.conversations[0]!.children!.find((r) => r.id === id)!;
  expect(childRow(childFail).status).toBe("error");
  expect(childRow(childFail).localStatus).toBeUndefined();

  // Viewing the failed child marks localStatus=true while keeping status="error".
  syncSidebarSeen([node], "local", childFail, seen);
  nav = sidebarNavigation([node], "local", nav, childFail, seen);
  expect(childRow(childFail).status).toBe("error");
  expect(childRow(childFail).localStatus).toBe(true);

  // Leaving failed state (running) drops it from `failed`, so a new failure at the SAME stoppedMs resurfaces.
  const failRunning = create(SessionSchema, {
    ...fail1,
    state: SessionState.RUNNING,
  });
  node = makeNode([parentSession, failRunning, replyStart]);
  syncSidebarSeen([node], "local", parent, seen);
  expect(store.machine("net-1", "local")?.failed.has(childFail)).toBe(false);

  const failSameStop = create(SessionSchema, {
    ...fail1,
    state: SessionState.IDLE,
    stoppedMs: 100n,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.FAILED }),
  });
  node = makeNode([parentSession, failSameStop, replyStart]);
  syncSidebarSeen([node], "local", parent, seen);
  nav = sidebarNavigation([node], "local", nav, parent, seen);
  expect(childRow(childFail).status).toBe("error");
  expect(childRow(childFail).localStatus).toBeUndefined();

  // Unread clears when session runs again, is cancelled, is archived, or is deleted.
  const replyDone = create(SessionSchema, {
    ...replyStart,
    stoppedMs: 200n,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
  });
  node = makeNode([parentSession, failSameStop, replyDone]);
  syncSidebarSeen([node], "local", parent, seen);
  nav = sidebarNavigation([node], "local", nav, parent, seen);
  expect(childRow(childReply).status).toBe("unread");

  // Running clears unread.
  node = makeNode([
    parentSession,
    failSameStop,
    create(SessionSchema, { ...replyDone, state: SessionState.RUNNING }),
  ]);
  syncSidebarSeen([node], "local", parent, seen);
  expect(store.isUnread("net-1", "local", childReply)).toBe(false);

  // Re-trigger unread, then cancel clears unread.
  const replyDone2 = create(SessionSchema, {
    ...replyDone,
    stoppedMs: 300n,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
  });
  node = makeNode([parentSession, failSameStop, replyDone2]);
  syncSidebarSeen([node], "local", parent, seen);
  expect(store.isUnread("net-1", "local", childReply)).toBe(true);
  node = makeNode([
    parentSession,
    failSameStop,
    create(SessionSchema, {
      ...replyDone2,
      stoppedMs: 310n,
      lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.CANCELLED }),
    }),
  ]);
  syncSidebarSeen([node], "local", parent, seen);
  expect(store.isUnread("net-1", "local", childReply)).toBe(false);

  // Re-trigger unread, then archive clears unread.
  const replyDone3 = create(SessionSchema, {
    ...replyDone2,
    stoppedMs: 400n,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
  });
  node = makeNode([parentSession, failSameStop, replyDone3]);
  syncSidebarSeen([node], "local", parent, seen);
  expect(store.isUnread("net-1", "local", childReply)).toBe(true);
  node = makeNode([
    parentSession,
    failSameStop,
    create(SessionSchema, { ...replyDone3, unlisted: true }),
  ]);
  syncSidebarSeen([node], "local", parent, seen);
  expect(store.isUnread("net-1", "local", childReply)).toBe(false);

  // Re-trigger unread, then deletion removes it from unread.
  const replyDone4 = create(SessionSchema, {
    ...replyDone3,
    stoppedMs: 500n,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
  });
  node = makeNode([parentSession, failSameStop, replyDone4]);
  syncSidebarSeen([node], "local", parent, seen);
  expect(store.isUnread("net-1", "local", childReply)).toBe(true);
  node = makeNode([parentSession, failSameStop]);
  syncSidebarSeen([node], "local", parent, seen);
  expect(store.isUnread("net-1", "local", childReply)).toBe(false);
});

test("navigation only reads marks and gives pending requests priority", () => {
  const [sReply, sFail] = [realId(35), realId(36)];
  const cwd = "/synthetic/app";
  const store = new SidebarSeenStore();
  const seen = { store, network: "net-1", activeWindow: true };

  // Without syncing the store, advancing stoppedMs between frames does NOT synthesize unread.
  const startNode: SidebarNode = {
    key: "local",
    resource: "0102030405060708090a0b0c0d0e0f10",
    name: "Local",
    projects: [],
    requests: [],
    sessionsReady: true,
    sessions: [create(SessionSchema, { id: sReply, cwd, stoppedMs: 10n })],
  };
  let nav = sidebarNavigation([startNode], "local", undefined, undefined, seen);
  const doneSession = create(SessionSchema, {
    id: sReply,
    cwd,
    stoppedMs: 50n,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
  });
  nav = sidebarNavigation(
    [{ ...startNode, sessions: [doneSession] }],
    "local",
    nav,
    undefined,
    seen,
  );
  expect(nav.projects[0]!.conversations[0]!.status).toBeUndefined();
  expect(store.machine("net-1", "local")).toBeUndefined();

  // After syncing into store: unread hides behind waiting request and returns once request clears.
  syncSidebarSeen([startNode], "local", undefined, seen);
  const failSession = create(SessionSchema, {
    id: sFail,
    cwd,
    stoppedMs: 60n,
    lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.FAILED }),
  });
  const withBoth: SidebarNode = { ...startNode, sessions: [doneSession, failSession] };
  syncSidebarSeen([withBoth], "local", sFail, seen);
  const withReq: SidebarNode = {
    ...withBoth,
    requests: [create(RequestSchema, { id: "req-1", sessionId: sReply })],
  };
  nav = sidebarNavigation([withReq], "local", nav, undefined, seen);
  const rowOf = (id: string) => nav.projects[0]!.conversations.find((r) => r.id === id)!;
  expect(rowOf(sReply).status).toBe("waiting");
  expect(rowOf(sFail).status).toBe("error");
  expect(rowOf(sFail).localStatus).toBe(true);

  nav = sidebarNavigation([withBoth], "local", nav, undefined, seen);
  expect(rowOf(sReply).status).toBe("unread");
});

test("a late read recomputes against the stored watermark and preserves foreground views", async () => {
  const [sA, sB, sFail] = [realId(40), realId(41), realId(42)];
  const { store, finish } = delayedRead();
  const offline = reply(43, 180);
  const cwd = "/synthetic/app";
  const node: SidebarNode = {
    key: "node-a",
    resource: "0102030405060708090a0b0c0d0e0f10",
    name: "Node A",
    projects: [],
    requests: [],
    sessionsReady: true,
    sessions: [
      create(SessionSchema, {
        id: sA,
        cwd,
        stoppedMs: 200n,
        lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
      }),
      create(SessionSchema, {
        id: sB,
        cwd,
        stoppedMs: 210n,
        lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.COMPLETED }),
      }),
      create(SessionSchema, {
        id: sFail,
        cwd,
        stoppedMs: 150n,
        lastTurn: create(TurnOutcomeSchema, { status: TurnStatus.FAILED }),
      }),
      offline,
    ],
  };
  const seen = { store, network: "net-1", activeWindow: true };

  syncSidebarSeen([node], "node-a", sA, seen);
  syncSidebarSeen([node], "node-a", sB, seen);
  syncSidebarSeen([node], "node-a", sFail, seen);
  expect(store.machine("net-1", "node-a")?.upto).toBe(210);

  // A later reply to the viewed session must survive the merge.
  node.sessions = node.sessions.map((row) =>
    row.id === sB ? create(SessionSchema, { ...row, stoppedMs: 220n }) : row,
  );
  syncSidebarSeen([node], "node-a", undefined, seen);
  finish(JSON.stringify({ "net-1/node-a": { upto: 100, unread: [], failed: [] } }));
  await store.loaded;

  const nav = sidebarNavigation([node], "node-a", undefined, undefined, seen);
  const rowOf = (id: string) => nav.projects[0]!.conversations.find((r) => r.id === id)!;
  expect(store.isUnread("net-1", "node-a", offline.id)).toBe(true);
  expect(rowOf(sA).status).toBeUndefined();
  expect(rowOf(sB).status).toBe("unread");
  expect(rowOf(sFail).status).toBe("error");
  expect(rowOf(sFail).localStatus).toBe(true);
  expect(store.machine("net-1", "node-a")?.upto).toBe(220);
  await store.close();
});

test("closing flushes pending changes and blocks later writes", async () => {
  const writes: string[] = [];
  const store = new SidebarSeenStore({
    read: async () => null,
    write: async (value) => {
      writes.push(value);
    },
  });
  await store.loaded;
  store.sync([catalog([reply(1, 10)])], "one", undefined, "net");
  const updated = catalog([reply(1, 50)]);
  store.sync([updated], "one", undefined, "net");
  await store.close();
  expect(writes).toHaveLength(1);
  expect(JSON.parse(writes[0]!)["net/one"].unread).toEqual([[realId(1), 50]]);

  store.sync([updated], "one", realId(1), "net");
  await store.flush();
  await store.clear();
  expect(writes).toHaveLength(1);
});

function reply(index: number, time: number, status = TurnStatus.COMPLETED) {
  return create(SessionSchema, {
    id: realId(index),
    stoppedMs: BigInt(time),
    state: SessionState.IDLE,
    lastTurn: create(TurnOutcomeSchema, { status }),
  });
}

function catalog(sessions: Session[], key = "one"): SidebarNode {
  return {
    key,
    resource: key,
    name: key,
    sessions,
    sessionsReady: true,
    projects: [],
    requests: [],
  };
}

function seenDisk(initial: string | null = null) {
  const disk = {
    raw: initial,
    read: async (): Promise<string | null> => disk.raw,
    write: async (value: string) => {
      disk.raw = value;
    },
  };
  return disk;
}

function delayedRead() {
  let finish!: (value: string | null) => void;
  const reading = new Promise<string | null>((resolve) => {
    finish = resolve;
  });
  const disk = seenDisk();
  disk.read = () => reading;
  return { disk, finish, store: new SidebarSeenStore(disk) };
}

test("a first list and out-of-order replies received during a slow empty read survive reopening", async () => {
  const { store, disk, finish } = delayedRead();
  const first = catalog([reply(1, 100), reply(2, 10), reply(3, 30)]);
  const second = catalog([
    reply(1, 200),
    reply(2, 160, TurnStatus.INTERRUPTED),
    first.sessions[2]!,
  ]);
  const final = catalog([second.sessions[0]!, second.sessions[1]!, reply(3, 90)]);
  store.sync([first], "one", undefined, "net");
  store.sync([second], "one", realId(1), "net", false);
  store.sync([final], "one", undefined, "net");
  expect(store.machine("net", "one")?.unread.size).toBe(3);
  finish(null);
  await store.loaded;
  await store.close();
  const reopened = new SidebarSeenStore(seenDisk(disk.raw));
  await reopened.loaded;
  expect(reopened.machine("net", "one")?.upto).toBe(200);
  for (const session of final.sessions)
    expect(reopened.isUnread("net", "one", session.id)).toBe(true);
});

test("a complete list is offered while the next batch still decodes", async () => {
  const stream = batchedMirror();
  const store = new CollectionStore<Session>(
    { mirror: stream.open } as Remote,
    SESSIONS,
    decodeSession,
  );
  const seen = new SidebarSeenStore();
  const offer = () => {
    const node = { ...catalog(store.completeList), sessionsReady: store.completeReady };
    seen.sync([node], "one", undefined, "net");
  };
  const row = (stop: number) => ({
    id: realId(1),
    data: toBinary(SessionSchema, reply(1, stop)),
  });
  try {
    offer();
    expect(seen.machine("net", "one")).toBeUndefined();
    stream.send([row(100)], true);
    await store.settled();
    stream.send([row(200)], true);
    expect(store.allDecoded).toBe(false);
    offer();
    expect(seen.machine("net", "one")?.upto).toBe(100);
    await store.settled();
    offer();
    expect(seen.isUnread("net", "one", realId(1))).toBe(true);
  } finally {
    store.close();
  }
});

test("a reply restored from the archive during a slow read stays read", async () => {
  const { store, finish } = delayedRead();
  const archived = reply(1, 200);
  archived.unlisted = true;
  store.sync([catalog([archived])], "one", undefined, "net");
  store.sync([catalog([reply(1, 200)])], "one", undefined, "net");
  finish(JSON.stringify({ "net/one": { upto: 100, unread: [[realId(1), 200]], failed: [] } }));
  await store.loaded;
  expect(store.isUnread("net", "one", realId(1))).toBe(false);
  await store.close();
});

test("Nodes without a first list leave room for one that has it", () => {
  const store = new SidebarSeenStore();
  const waiting = Array.from({ length: 24 }, (_, index) => ({
    ...catalog([], `offline-${index}`),
    sessionsReady: false,
  }));
  store.sync([...waiting, catalog([reply(1, 100)], "last")], "last", undefined, "net");
  store.sync([...waiting, catalog([reply(1, 200)], "last")], "last", undefined, "net");
  expect(store.isUnread("net", "last", realId(1))).toBe(true);
});

test("equal-length membership changes retain the surviving row's marks and selection index", () => {
  const store = new SidebarSeenStore();
  const first = reply(1, 10);
  const kept = reply(2, 20);
  const last = reply(3, 10);
  const sync = (node: SidebarNode, selected?: string) => store.sync([node], "one", selected, "net");
  sync(catalog([first, reply(2, 10)]));
  sync(catalog([first, kept]));
  const moved = catalog([kept, last]);
  sync(moved);
  expect(store.isUnread("net", "one", kept.id)).toBe(true);
  sync(moved, kept.id);
  expect(store.isUnread("net", "one", kept.id)).toBe(false);
  const failure = reply(2, 30, TurnStatus.FAILED);
  sync(catalog([first, failure]), kept.id);
  sync(catalog([failure, last]));
  expect(store.isFailedSeen("net", "one", kept.id, 30)).toBe(true);
});

test("background work and waiting hide marks without consuming them or reviving a viewed failure", () => {
  const store = new SidebarSeenStore();
  const seen = { store, network: "net" };
  const failed = reply(2, 100, TurnStatus.FAILED);
  const done = reply(1, 200);
  const busy = create(SessionSchema, {
    ...done,
    background: [create(BackgroundTaskSchema, { task: "synthetic" })],
  });
  const held = create(SessionSchema, {
    id: failed.id,
    state: failed.state,
    stoppedMs: failed.stoppedMs,
    lastTurn: failed.lastTurn!,
    watches: [{ hold: true }],
  });
  const waiting = create(RequestSchema, { sessionId: failed.id });
  const initial = catalog([reply(1, 100), failed]);
  syncSidebarSeen([initial], "one", failed.id, seen);
  const covered = { ...catalog([busy, held]), requests: [waiting] };
  syncSidebarSeen([covered], "one", undefined, seen);
  let nav = sidebarNavigation([covered], "one", undefined, undefined, seen);
  expect(nav.loose.map((row) => row.status)).toEqual(["running", "waiting"]);
  syncSidebarSeen([catalog([busy, held])], "one", undefined, seen);
  const idle = catalog([done, failed]);
  syncSidebarSeen([idle], "one", undefined, seen);
  nav = sidebarNavigation([idle], "one", nav, undefined, seen);
  expect(nav.loose[0]!.status).toBe("unread");
  expect(nav.loose[1]!.localStatus).toBe(true);
  const cancelling = create(SessionSchema, { ...failed, state: SessionState.CANCELLING });
  syncSidebarSeen([catalog([done, cancelling])], "one", failed.id, seen);
  expect(store.isFailedSeen("net", "one", failed.id, 100)).toBe(false);
});

test("a failed write keeps local marks and the next change saves them before a queued clear", async () => {
  const disk = seenDisk();
  const writes: string[] = [];
  let failures = 0;
  let release!: () => void;
  const blocked = new Promise<void>((resolve) => {
    release = resolve;
  });
  const store = new SidebarSeenStore({
    read: disk.read,
    write: async (value) => {
      writes.push(value);
      if (writes.length === 1) {
        failures++;
        throw new Error("Synthetic write failure");
      }
      if (writes.length === 2) await blocked;
      await disk.write(value);
    },
  });
  await store.loaded;
  const failed = reply(1, 100, TurnStatus.FAILED);
  store.sync([catalog([failed])], "one", failed.id, "net");
  await store.flush();
  expect(failures).toBe(1);
  expect(disk.raw).toBe(null);
  expect(store.isFailedSeen("net", "one", failed.id, 100)).toBe(true);
  store.sync([catalog([failed, reply(2, 200)])], "one", undefined, "net");
  const saving = store.flush();
  await Promise.resolve();
  expect(writes).toHaveLength(2);
  expect(JSON.parse(writes[1]!)["net/one"]).toEqual({
    upto: 200,
    unread: [[realId(2), 200]],
    failed: [[failed.id, 100]],
  });
  const clearing = store.clear();
  await Promise.resolve();
  expect(writes).toHaveLength(2);
  release();
  await Promise.all([saving, clearing]);
  expect(disk.raw).toBe("{}");
});

test("a removed Node is filtered from a pending read even if the client closes immediately", async () => {
  const { store, disk, finish } = delayedRead();
  const kept = { upto: 100, unread: [[realId(1), 100]], failed: [] };
  store.clearNode("net", "two");
  store.pruneNodes("net", new Set(["one"]));
  store.pruneNodes("net", new Set(["one", "three"]));
  store.clearOtherNetworks("net");
  const closing = store.close();
  finish(JSON.stringify({ "net/one": kept, "net/two": kept, "net/three": kept, "old/one": kept }));
  await closing;
  expect(JSON.parse(disk.raw!)).toEqual({ "net/one": kept });
});

test("failed reads leave authorized marks on disk until a successful filtered merge", async () => {
  const kept = { upto: 200, unread: [[realId(1), 200]], failed: [[realId(2), 100]] };
  const original = JSON.stringify({ "net/one": kept, "net/two": kept, "old/one": kept });
  const disk = seenDisk(original);
  let reads = 0;
  disk.read = async () => {
    if (++reads <= 2) throw new Error("Synthetic read failure");
    return disk.raw;
  };
  const store = new SidebarSeenStore(disk);
  await store.loaded;
  store.clearOtherNetworks("net");
  await store.flush();
  expect(reads).toBe(2);
  expect(disk.raw).toBe(original);
  const node = catalog([reply(1, 200), reply(2, 100, TurnStatus.FAILED)]);
  store.sync([node], "one", undefined, "net");
  store.pruneNodes("net", new Set(["one"]));
  await store.close();
  expect(JSON.parse(disk.raw!)).toEqual({ "net/one": kept });
  const reopened = new SidebarSeenStore(disk);
  await reopened.loaded;
  reopened.sync([node], "one", undefined, "net");
  expect(reopened.isUnread("net", "one", realId(1))).toBe(true);
  expect(reopened.isFailedSeen("net", "one", realId(2), 100)).toBe(true);
});

test("forgetting with two retained Nodes discards the old snapshot before the clear notification", async () => {
  const { store, disk, finish } = delayedRead();
  const client = new NativeClient(undefined, new Drafts(), { sidebarSeen: store });
  const primary = catalog([reply(1, 100)]);
  const other = catalog([reply(2, 200)], "two");
  client.snapshot = {
    ...client.snapshot,
    phase: "paired",
    networkId: "net",
    nodeId: "one",
    sessions: primary.sessions,
    sessionsReady: true,
    sidebarNodes: [other],
  };
  store.sync([primary, other], "one", undefined, "net");
  const offered: number[] = [];
  const sync = () => {
    const { networkId, sidebarNodes } = client.snapshot;
    const live = connectedSidebarNodes(client.network, networkId, [primary, ...sidebarNodes]);
    offered.push(live.length);
    store.sync(live, "one", undefined, networkId);
  };
  store.watch(sync);
  disk.write = async (value) => {
    await toldOn();
    sync();
    disk.raw = value;
  };
  await client.forget();
  expect(offered).toEqual([0, 0]);
  expect(client.snapshot.networkId).toBe("");
  expect(client.snapshot.sidebarNodes).toEqual([]);
  expect(disk.raw).toBe("{}");
  finish(JSON.stringify({ "net/two": { upto: 200, unread: [], failed: [] } }));
  await store.loaded;
  expect(store.machine("net", "two")).toBeUndefined();
  await client.close();
});

test("denial before the next catalog frame cannot rebuild a cleared machine", () => {
  const store = new SidebarSeenStore();
  const retained = [catalog([reply(1, 100)]), catalog([reply(2, 100)], "two")];
  const first = { closed: false, inRoster: true, sessions: { closed: false } };
  const second = { closed: false, inRoster: true, sessions: { closed: false } };
  const network = {
    networkId: "net",
    closed: false,
    node: (key: string) => (key === "one" ? first : second),
  };
  const sync = () =>
    store.sync(connectedSidebarNodes(network, "net", retained), "one", undefined, "net");
  sync();
  store.watch(sync);
  second.sessions.closed = true;
  store.clearNode("net", "two");
  sync();
  expect(store.machine("net", "one")?.upto).toBe(100);
  expect(store.machine("net", "two")).toBeUndefined();
  expect(connectedSidebarNodes(network, "other", retained)).toEqual([]);
  network.closed = true;
  expect(connectedSidebarNodes(network, "net", retained)).toEqual([]);
});

test("reverse batches and a single eviction refresh the oldest badge in the same tree", () => {
  const store = new SidebarSeenStore();
  const seen = { store, network: "net" };
  const pending = reply(0, 0);
  const replies = Array.from({ length: 1001 }, (_, index) => reply(1001 - index, 1001 - index));
  const batch = catalog([pending, ...replies]);
  syncSidebarSeen([catalog([])], "one", undefined, seen);
  syncSidebarSeen([batch], "one", undefined, seen);
  const before = sidebarNavigation([batch], "one", undefined, undefined, seen);
  const status = (nav: typeof before, index: number) =>
    nav.loose.find((row) => row.id === realId(index))!.status;
  expect(store.machine("net", "one")?.unread.size).toBe(200);
  expect(status(before, 1001)).toBe("unread");
  expect(status(before, 802)).toBe("unread");
  expect(status(before, 801)).toBeUndefined();
  const updated = { ...batch, sessions: [reply(0, 1002), ...replies] };
  syncSidebarSeen([updated], "one", undefined, seen);
  const after = sidebarNavigation([updated], "one", before, undefined, seen);
  expect(store.lastChange).toBeUndefined();
  expect(status(after, 802)).toBeUndefined();
  expect(status(after, 803)).toBe("unread");
  expect(status(after, 0)).toBe("unread");
});

test("four busy Nodes cannot displace a fifth Node's only reply on disk", async () => {
  const disk = seenDisk();
  const store = new SidebarSeenStore(disk);
  await store.loaded;
  const base = 1_700_000_000_000;
  const replies = Array.from({ length: 950 }, (_, index) => reply(index, base + index));
  const failures = Array.from({ length: 950 }, (_, index) =>
    reply(1000 + index, base + index, TurnStatus.FAILED),
  );
  for (const key of ["one", "two", "three", "four"]) {
    store.sync([catalog([], key)], key, undefined, "net");
    const node = catalog([...replies, ...failures], key);
    for (const failure of failures.toReversed()) store.sync([node], key, failure.id, "net");
  }
  store.sync([catalog([], "five")], "five", undefined, "net");
  store.sync([catalog([reply(1, base + 1000)], "five")], "five", undefined, "net");
  await store.close();
  const reopened = new SidebarSeenStore(disk);
  await reopened.loaded;
  expect(reopened.isUnread("net", "five", realId(1))).toBe(true);
  for (const key of ["one", "two", "three", "four"]) {
    const record = reopened.machine("net", key)!;
    expect(record.unread.size).toBe(200);
    expect(record.failed.size).toBe(200);
    expect(record.failed.has(realId(1750))).toBe(true);
    expect(record.failed.has(realId(1749))).toBe(false);
    expect(record.unread.has(realId(949))).toBe(true);
  }
});

test("full records round-trip and the lowest offscreen watermark is evicted", async () => {
  const base = 1_700_000_000_000;
  const unread = Array.from({ length: 200 }, (_, index) => [realId(index), base + index]);
  const failed = Array.from({ length: 200 }, (_, index) => [realId(index + 200), base + index]);
  const data = Object.fromEntries(
    Array.from({ length: 24 }, (_, index) => [
      `net/${index}`,
      { upto: base + 200 + index, unread, failed },
    ]),
  );
  const disk = seenDisk(JSON.stringify(data));
  const store = new SidebarSeenStore(disk);
  await store.loaded;
  expect(store.machine("net", "0")?.failed.size).toBe(200);
  const retained = { ...catalog([], "0"), sessionsReady: false };
  store.sync([retained, catalog([], "new")], "0", undefined, "net");
  expect(store.machine("net", "1")).toBeUndefined();
  expect(store.machine("net", "0")?.unread.size).toBe(200);
  expect(store.machine("net", "new")?.upto).toBe(0);
  expect(store.lastChange).toBeUndefined();
  await store.close();
  const reopened = new SidebarSeenStore(disk);
  await reopened.loaded;
  expect(Object.keys(JSON.parse(disk.raw!))).toHaveLength(24);
  expect(reopened.machine("net", "0")?.failed.size).toBe(200);
  expect(reopened.machine("net", "1")).toBeUndefined();
});

test("malformed or oversized contents are replaced after a successful read", async () => {
  const record = JSON.stringify({ "net/one": { upto: 999, unread: [], failed: [] } });
  for (const raw of ["{broken", record + " ".repeat(512 * 1024)]) {
    const disk = seenDisk(raw);
    const store = new SidebarSeenStore(disk);
    await store.loaded;
    store.sync([catalog([reply(1, 10)])], "one", undefined, "net");
    await store.close();
    expect(JSON.parse(disk.raw!)["net/one"].upto).toBe(10);
  }
});

test("listedSessions detects retry, background tasks, and watch status changes", () => {
  const base = create(SessionSchema, { id: "s1", cwd: "/synthetic/app" });
  const prev = [base];
  const empty = new Set<string>();
  expect(listedSessions(prev, [create(SessionSchema, { ...base })], empty)).toBe(prev);
  expect(
    listedSessions(
      prev,
      [create(SessionSchema, { ...base, retry: create(RetrySchema, { attempt: 1 }) })],
      empty,
    ),
  ).not.toBe(prev);
  expect(
    listedSessions(
      prev,
      [
        create(SessionSchema, {
          ...base,
          background: [create(BackgroundTaskSchema, { task: "t1" })],
        }),
      ],
      empty,
    ),
  ).not.toBe(prev);
  expect(
    listedSessions(
      prev,
      [create(SessionSchema, { id: "s1", cwd: "/synthetic/app", watches: [{ hold: true }] })],
      empty,
    ),
  ).not.toBe(prev);
  expect(
    listedSessions(
      prev,
      [
        create(SessionSchema, {
          id: "s1",
          cwd: "/synthetic/app",
          watches: [{ attention: "Approve" }],
        }),
      ],
      empty,
    ),
  ).not.toBe(prev);
});
