import { create, toBinary } from "@bufbuild/protobuf";
import type { Remote, RowChanges } from "@openvandra/keywire/state";
import {
  PROJECTS,
  ProjectSchema,
  REQUESTS,
  RequestSchema,
  SESSIONS,
  SessionSchema,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { Decoding } from "./decoding.ts";
import type { NetworkStore } from "./network-store.ts";
import { SidebarCatalog, type SidebarNode } from "./sidebar-catalog.ts";
import { sidebarNavigation, startSidebarDraft, watchSidebarNodes } from "./sidebar-navigation.ts";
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
