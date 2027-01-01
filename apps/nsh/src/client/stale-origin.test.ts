import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { type CommandOutcome, type Remote, State } from "@openvandra/keywire/state";
import {
  AddProjectSchema,
  AnswerSchema,
  API,
  CreateSessionSchema,
  declared,
  ListDirectoriesSchema,
  ListWorktreesSchema,
  PastSessionSchema,
  PROJECTS,
  ProjectSchema,
  REQUESTS,
  RequestSchema,
  SESSIONS,
  SearchHitSchema,
  SearchResultsSchema,
  SessionSchema,
  SessionState,
  WorktreesSchema,
} from "@vandra/app";
import { Storage } from "nsh";
import { expect, test } from "nsh/test";
import { answering } from "../fixture-remote.ts";
import { pageMentions } from "../pageMentions.ts";
import { NativeClient } from "./client.ts";
import { Decoding } from "./decoding.ts";
import { NodeStore, outboxStorageKey } from "./node-store.ts";
import { hex } from "./outbox.ts";
import { searchProjects } from "./search-choices.ts";
import { toldOn } from "./told-mirror.ts";
import { WorktreeClient } from "./worktrees.ts";

type FakeMirrorRecord = {
  collection: string;
  closed: boolean;
  onChange?: (changes: {
    upserted: { id: string; version: bigint; data: Uint8Array; deleted: boolean }[];
    removed: string[];
  }) => void;
  rows: Map<string, { id: string; version: bigint; data: Uint8Array; deleted: boolean }>;
  synced: boolean;
  live: boolean;
};

type FakeNode = {
  key: Uint8Array<ArrayBuffer>;
  keyHex: string;
  nodeId: Uint8Array<ArrayBuffer>;
  name: string;
  connected: boolean;
  closed: boolean;
  mirrorsOpened: FakeMirrorRecord[];
  commands: { name: string; payload: Uint8Array }[];
  queries: { name: string; args: Uint8Array }[];
  resumeCalls: { name: string; payload: Uint8Array }[];
  collections: Map<
    string,
    Map<string, { id: string; version: bigint; data: Uint8Array; deleted: boolean }>
  >;
  watchers: Set<(state: string) => void>;
  remote: Remote;
  put: (collection: string, id: string, data: Uint8Array) => void;
};

function makeFakeNode(fill: number, name: string): FakeNode {
  const key = new Uint8Array(32).fill(fill);
  const nodeId = new Uint8Array(32).fill(fill + 40);
  let seq = 1n;
  const fake: FakeNode = {
    key,
    keyHex: hex(key),
    nodeId,
    name,
    connected: true,
    closed: false,
    mirrorsOpened: [],
    commands: [],
    queries: [],
    resumeCalls: [],
    collections: new Map(),
    watchers: new Set(),
    remote: undefined as unknown as Remote,
    put(collection, id, data) {
      let col = fake.collections.get(collection);
      if (!col) {
        col = new Map();
        fake.collections.set(collection, col);
      }
      const row = { id, version: seq++, data, deleted: false };
      col.set(id, row);
      for (const m of fake.mirrorsOpened) {
        if (!m.closed && m.collection === collection) {
          m.rows.set(id, row);
          m.synced = true;
          m.live = true;
          m.onChange?.({ upserted: [row], removed: [] });
        }
      }
    },
  };

  fake.remote = {
    get state() {
      return fake.closed ? "closed" : fake.connected ? "connected" : "waiting";
    },
    watch(fn: (state: string) => void) {
      fake.watchers.add(fn);
      fn(fake.closed ? "closed" : fake.connected ? "connected" : "waiting");
      return () => {
        fake.watchers.delete(fn);
      };
    },
    watchPending() {
      return () => {};
    },
    mirror(collection: string, onChange?: FakeMirrorRecord["onChange"]) {
      const initial = new Map(fake.collections.get(collection) ?? []);
      const rec: FakeMirrorRecord = {
        collection,
        closed: false,
        onChange,
        rows: initial,
        synced: false,
        live: false,
      };
      fake.mirrorsOpened.push(rec);
      const mirror = {
        get synced() {
          return rec.synced;
        },
        get live() {
          return rec.live;
        },
        get size() {
          return rec.rows.size;
        },
        get(id: string) {
          return rec.rows.get(id);
        },
        rows() {
          return rec.rows.values();
        },
        copy() {
          return undefined;
        },
        close() {
          rec.closed = true;
        },
      };
      queueMicrotask(() => {
        if (rec.closed) return;
        rec.synced = true;
        rec.live = true;
        onChange?.({ upserted: [...rec.rows.values()], removed: [] });
      });
      return mirror;
    },
    log() {
      return { close() {} };
    },
    async query(name: string, args: Uint8Array) {
      fake.queries.push({ name, args });
      return new Uint8Array();
    },
    async command(name: string, payload: Uint8Array = new Uint8Array()): Promise<CommandOutcome> {
      fake.commands.push({ name, payload });
      return { accepted: true, result: new Uint8Array() };
    },
    async openChannel() {
      return {
        async send() {},
        recv: () => new Promise<Uint8Array | null>(() => {}),
        abandon() {},
      };
    },
    async writeBlob(): Promise<string> {
      return "blob-1";
    },
    async resume(pending: { name: string; payload: Uint8Array }): Promise<CommandOutcome> {
      fake.resumeCalls.push({ name: pending.name, payload: pending.payload });
      return { accepted: true, result: new Uint8Array() };
    },
    withdraw() {},
    close() {
      if (fake.closed) return;
      fake.closed = true;
      for (const m of fake.mirrorsOpened) m.closed = true;
      for (const w of [...fake.watchers]) w("closed");
    },
  } as unknown as Remote;

  return fake;
}

function installFakeCluster(nodes: FakeNode[], ownKeyFill = 77) {
  const openState = State.open;
  const openKept = KeptDevice.open;
  const ownPublicKey = new Uint8Array(32).fill(ownKeyFill);
  const rosterWatchers = new Set<() => void>();

  const device = {
    node: nodes[0]!.key,
    network: new Uint8Array(32).fill(91),
    url: undefined,
    keypair: { publicKey: ownPublicKey },
    roster: {
      owners: () =>
        nodes.map((node) => ({
          noiseKey: node.key,
          nodeId: node.nodeId,
          name: node.name,
          meta: new TextEncoder().encode("linux"),
          relays: [],
          conflict: false,
        })),
      admitted: (k: Uint8Array) => {
        const hit = nodes.find((n) => hex(n.key) === hex(k));
        return hit ? { name: hit.name } : undefined;
      },
      networkName: () => "SampleNet",
    },
    watchRoster: (fn: () => void) => {
      rosterWatchers.add(fn);
      return () => rosterWatchers.delete(fn);
    },
    client: () => ({
      watch: (fn: (peers: unknown[]) => void) => {
        fn(nodes.map((n) => ({ key: n.key, rtt: 10 })));
        return () => {};
      },
      connect: async () => {},
      close: () => {},
    }),
  };

  Object.assign(KeptDevice, { open: async () => device });
  Object.assign(State, {
    open: async () => ({
      extension: () => ({}),
      node: (k: Uint8Array) => {
        const hit = nodes.find((n) => n.keyHex === hex(k));
        if (!hit) throw new Error(`Unknown node ${hex(k)}`);
        return hit.remote;
      },
      close: async () => {},
    }),
  });

  return {
    ownKey: hex(ownPublicKey),
    restore() {
      Object.assign(State, { open: openState });
      Object.assign(KeptDevice, { open: openKept });
    },
  };
}

const flush = () => new Promise((resolve) => setTimeout(resolve, 20));

test("sendTo, rewindForEdit, and unqueue reject stale originNode/originSession and never write to the new Node", async () => {
  const nodeA = makeFakeNode(11, "Node A");
  const nodeB = makeFakeNode(12, "Node B");
  nodeA.put(
    SESSIONS,
    "sess-a",
    toBinary(
      SessionSchema,
      create(SessionSchema, { id: "sess-a", title: "A", state: SessionState.IDLE }),
    ),
  );
  nodeB.put(
    SESSIONS,
    "sess-b",
    toBinary(
      SessionSchema,
      create(SessionSchema, { id: "sess-b", title: "B", state: SessionState.IDLE }),
    ),
  );

  const cluster = installFakeCluster([nodeA, nodeB]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await toldOn();
    await toldOn();
    expect(client.snapshot.nodeId).toBe(nodeA.keyHex);
    client.open("sess-a");

    await client.selectNode(nodeB.keyHex);
    await toldOn();
    client.open("sess-b");
    expect(client.snapshot.nodeId).toBe(nodeB.keyHex);

    let sendErr = "";
    try {
      await client.sendTo("sess-a", "edited text", [], false, nodeA.keyHex);
    } catch (e) {
      sendErr = String(e);
    }
    expect(sendErr).toContain("Node changed");

    let rewindErr = "";
    try {
      await client.rewindForEdit("item-1", nodeA.keyHex, "sess-a");
    } catch (e) {
      rewindErr = String(e);
    }
    expect(rewindErr).toContain("Node changed");

    let unqueueErr = "";
    try {
      await client.unqueue(1n, false, nodeA.keyHex, "sess-a");
    } catch (e) {
      unqueueErr = String(e);
    }
    expect(unqueueErr).toContain("Node changed");

    let wrongSessionUnqueueErr = "";
    try {
      await client.unqueue(2n, false, nodeB.keyHex, "sess-a");
    } catch (e) {
      wrongSessionUnqueueErr = String(e);
    }
    expect(wrongSessionUnqueueErr).toContain("conversation changed");

    expect(nodeB.commands.length).toBe(0);
    expect(nodeB.resumeCalls.length).toBe(0);
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("a history project keeps its trailing space through session creation", async () => {
  const node = makeFakeNode(23, "Synthetic machine");
  const path = "/synthetic/app ";
  const rows = searchProjects([
    {
      key: node.keyHex,
      name: node.name,
      projects: [create(ProjectSchema, { path: "/synthetic/app" })],
      sessions: [],
      history: [create(PastSessionSchema, { cwd: path })],
    },
  ]);
  const history = rows.find((row) => !row.listed)!;
  const cluster = installFakeCluster([node]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await toldOn();
    await toldOn();
    const added = await client.addProject(history.path, history.node.key);
    const command = node.commands.find((entry) => entry.name === "project.add")!;
    const query = node.queries.find((entry) => entry.name === declared(API.fileList).name)!;
    expect(fromBinary(AddProjectSchema, command.payload).path).toBe(path);
    expect(fromBinary(ListDirectoriesSchema, query.args).path).toBe(path);
    await client.creation.create(added, "synthetic-agent", {});
    const request = node.commands.find((entry) => entry.name === "session.create")!;
    expect(fromBinary(CreateSessionSchema, request.payload).cwd).toBe(path);
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("renameSession, addProject, and fork reject stale originNode after switching Nodes", async () => {
  const nodeA = makeFakeNode(21, "Node A");
  const nodeB = makeFakeNode(22, "Node B");
  nodeA.put(
    SESSIONS,
    "sess-a",
    toBinary(
      SessionSchema,
      create(SessionSchema, { id: "sess-a", title: "A", state: SessionState.IDLE }),
    ),
  );
  nodeB.put(
    SESSIONS,
    "sess-b",
    toBinary(
      SessionSchema,
      create(SessionSchema, { id: "sess-b", title: "B", state: SessionState.IDLE }),
    ),
  );

  const cluster = installFakeCluster([nodeA, nodeB]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await toldOn();
    await toldOn();
    await client.selectNode(nodeB.keyHex);
    await toldOn();

    let renameErr = "";
    try {
      await client.renameSession("sess-a", "Renamed on A", nodeA.keyHex);
    } catch (e) {
      renameErr = String(e);
    }
    expect(renameErr).toContain("Node changed");

    let projectErr = "";
    try {
      await client.addProject("/work/a/repo", nodeA.keyHex);
    } catch (e) {
      projectErr = String(e);
    }
    expect(projectErr).toContain("Node changed");

    let forkErr = "";
    try {
      await client.fork("agent-msg-1", nodeA.keyHex);
    } catch (e) {
      forkErr = String(e);
    }
    expect(forkErr).toContain("Node changed");

    let unarchiveErr = "";
    try {
      await client.unarchiveSession("sess-a", nodeA.keyHex);
    } catch (e) {
      unarchiveErr = String(e);
    }
    expect(unarchiveErr).toContain("Node changed");

    expect(nodeB.commands.length).toBe(0);

    await client.unarchiveSession("sess-b", nodeB.keyHex);
    expect(nodeB.commands.map((c) => c.name)).toEqual(["session.unarchive"]);
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("NodeHomeIndex immediately reflects added and answered REQUESTS in O(delta) without scanning all sessions", async () => {
  const fake = makeFakeNode(31, "Home Node");
  fake.put(
    PROJECTS,
    "/work/app",
    toBinary(ProjectSchema, create(ProjectSchema, { path: "/work/app", addedMs: 1000n })),
  );
  for (let i = 0; i < 200; i++) {
    fake.put(
      SESSIONS,
      `s-${i}`,
      toBinary(
        SessionSchema,
        create(SessionSchema, {
          id: `s-${i}`,
          title: `Session ${i}`,
          cwd: i === 42 ? "/work/app" : "",
          scratch: i !== 42,
          state: SessionState.IDLE,
          createdMs: BigInt(1000 + i),
        }),
      ),
    );
  }

  const node = new NodeStore({
    key: fake.keyHex,
    noiseKey: fake.key,
    resourceId: "res-home",
    name: fake.name,
    os: "linux",
    relays: [],
    remote: fake.remote,
    decoding: new Decoding(),
    ownKey: "own",
    activeGraceMs: 60_000,
  });
  const waitFor = async (check: () => boolean, timeoutMs = 2000) => {
    const deadline = Date.now() + timeoutMs;
    while (!check() && Date.now() < deadline) {
      await new Promise((resolve) => setTimeout(resolve, 10));
    }
  };
  try {
    node.activate();
    await node.sessions.settled();
    await node.projects.settled();
    const idx = node.home(10_000);
    expect(idx.row("s-42")).toBeDefined();
    expect(idx.pressingIds).toEqual([]);
    expect(idx.project("/work/app")?.status).toBeUndefined();

    idx.recomputeSessionCount = 0;
    const pressingEvents: (readonly string[])[] = [];
    idx.watchPressing((ids) => pressingEvents.push(ids));

    // Add an unanswered approval request for s-42.
    fake.put(
      REQUESTS,
      "req-42",
      toBinary(RequestSchema, create(RequestSchema, { id: "req-42", sessionId: "s-42" })),
    );
    await waitFor(() => idx.pressingIds.includes("s-42"));
    expect(idx.pressingIds).toEqual(["s-42"]);
    expect(idx.row("s-42")?.status).toBe("waiting");
    expect(idx.project("/work/app")?.status).toBe("waiting");
    expect(idx.recomputeSessionCount).toBe(1);
    expect(pressingEvents.length).toBe(1);

    // Answer the request: s-42 leaves pressing immediately with 1 more O(delta) recompute.
    fake.put(
      REQUESTS,
      "req-42",
      toBinary(
        RequestSchema,
        create(RequestSchema, {
          id: "req-42",
          sessionId: "s-42",
          answer: create(AnswerSchema, { optionId: "allow" }),
        }),
      ),
    );
    await waitFor(() => idx.pressingIds.length === 0);
    expect(idx.pressingIds).toEqual([]);
    expect(idx.row("s-42")?.status).toBeUndefined();
    expect(idx.project("/work/app")?.status).toBeUndefined();
    expect(idx.recomputeSessionCount).toBe(2);
    expect(pressingEvents.length).toBe(2);
  } finally {
    node.close();
  }
});

test("WorktreeClient clears path on Node switch without querying new Node, and pageMentions rejects stale-Node results", async () => {
  const askedA: string[] = [];
  const askedB: string[] = [];
  const makeRemote = (log: string[], branch: string) =>
    ({
      ...answering(async (_name, args) => {
        const { path } = fromBinary(ListWorktreesSchema, args);
        log.push(path);
        return toBinary(
          WorktreesSchema,
          create(WorktreesSchema, {
            checkouts: [{ path, branch }],
            branches: ["main"],
            main: "main",
          }),
        );
      }),
    }) as unknown as Remote;

  const remoteA = makeRemote(askedA, "feat-a");
  const remoteB = makeRemote(askedB, "feat-b");
  const wt = new WorktreeClient();
  wt.attach(remoteA, "node-a");
  await wt.select("/node-a/repo");
  expect(wt.snapshot.path).toBe("/node-a/repo");
  expect(wt.snapshot.checkouts.length).toBe(1);
  expect(askedA).toEqual(["/node-a/repo"]);

  // Brief disconnect + reconnect to the same Node retains checkouts.
  wt.attach(undefined);
  wt.attach(remoteA, "node-a");
  expect(wt.snapshot.path).toBe("/node-a/repo");
  expect(wt.snapshot.checkouts.length).toBe(1);

  // Switching to Node B clears path & checkouts and does NOT query Node B with Node A's path.
  wt.attach(remoteB, "node-b");
  await flush();
  expect(wt.snapshot.path).toBe("");
  expect(wt.snapshot.checkouts).toEqual([]);
  expect(askedB).toEqual([]);

  // pageMentions.found() rejects answers from a previous Node.
  let currentNode = "node-a";
  const fakeClient = {
    get snapshot() {
      return { nodeId: currentNode };
    },
    machineSearch: {
      ask: async () => [
        {
          key: "node-a",
          out: create(SearchResultsSchema, {
            hits: [
              create(SearchHitSchema, {
                agent: "claude",
                native: "nat-a",
                atMs: 1000n,
                match: "needle",
                matches: 1,
              }),
            ],
          }),
        },
      ],
    },
  } as unknown as NativeClient;
  const mentions = pageMentions(fakeClient);
  mentions.search("needle");
  await new Promise((resolve) => setTimeout(resolve, 260));
  const sessions = [
    create(SessionSchema, { id: "s-a", title: "Session A", agent: "claude", native: "nat-a" }),
  ];
  expect(mentions.found("needle", sessions, [])?.rows.length).toBe(1);
  currentNode = "node-b";
  expect(mentions.found("needle", sessions, [])).toBeUndefined();
});

test("forget() clears persisted outbox Storage for never-activated Nodes in the Network", async () => {
  const nodeA = makeFakeNode(51, "Node A");
  const nodeB = makeFakeNode(52, "Node B");
  const cluster = installFakeCluster([nodeA, nodeB], 89);
  const keyA = outboxStorageKey(cluster.ownKey, nodeA.keyHex);
  const keyB = outboxStorageKey(cluster.ownKey, nodeB.keyHex);
  const seeded = JSON.stringify([
    {
      name: "session.send",
      id: "0123456789abcdef0123456789abcdef",
      payload: "",
      sinceMs: 1000,
      atMs: 1000,
      status: "pending",
      error: "",
    },
  ]);
  await Storage.setItem(keyA, seeded);
  await Storage.setItem(keyB, seeded);

  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await toldOn();
    await toldOn();
    // Stay strictly on Node A; Node B is never activated so nodeB.outbox stays undefined.
    expect(client.snapshot.nodeId).toBe(nodeA.keyHex);
    expect(client.network?.node(nodeB.keyHex)?.outbox).toBeUndefined();

    await client.forget();
    expect(await Storage.getItem(keyA)).toBeNull();
    expect(await Storage.getItem(keyB)).toBeNull();
  } finally {
    await client.close();
    cluster.restore();
  }
});
