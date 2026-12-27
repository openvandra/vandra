import { create, type DescFile, fromBinary, toBinary } from "@bufbuild/protobuf";
import { FileDescriptorSetSchema } from "@bufbuild/protobuf/wkt";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { type CommandOutcome, Failure, type Remote, State } from "@openvandra/keywire/state";
import {
  AGENTS,
  AgentSchema,
  AnswerRequestSchema,
  AnswerSecretSchema,
  API,
  CONNECTIONS,
  EXIT_ENGINES,
  EXIT_PARTICIPATION,
  ExitEnginesSchema,
  ExitParticipationSchema,
  LIMITS,
  PRICES,
  PROJECTS,
  PROVIDERS,
  PricesSchema,
  ProjectSchema,
  ProviderKind,
  ProviderLimitsSchema,
  ProviderSchema,
  REQUESTS,
  RequestSchema,
  SESSIONS,
  SendMessageSchema,
  SessionSchema,
  SessionState,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { localSendsFor } from "../local-sends.ts";
import { NativeClient } from "./client.ts";
import { nameOf } from "./interface.ts";
import { hex } from "./outbox.ts";
import { toldOn } from "./told-mirror.ts";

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
  mirrorOpenCounts: Map<string, number>;
  commands: { name: string; payload: Uint8Array }[];
  queries: { name: string; args: Uint8Array }[];
  channels: { name: string; ended: boolean }[];
  blobUploads: { prefix: string; name: string }[];
  commandHandler?: (name: string, payload: Uint8Array) => Promise<CommandOutcome>;
  queryHandler?: (name: string, args: Uint8Array) => Promise<Uint8Array>;
  blobHandler?: (prefix: string, file: Blob) => Promise<string>;
  channelHandler?: (
    name: string,
    payload: Uint8Array,
  ) => Promise<{
    send: (data: Uint8Array) => Promise<void>;
    recv: () => Promise<Uint8Array | null>;
    abandon: () => void;
  }>;
  resumeCalls: { name: string; payload: Uint8Array }[];
  collections: Map<
    string,
    Map<string, { id: string; version: bigint; data: Uint8Array; deleted: boolean }>
  >;
  watchers: Set<(state: string) => void>;
  remote: Remote;
  put: (collection: string, id: string, data: Uint8Array) => void;
  setConnected: (connected: boolean) => void;
};

function makeFakeNode(fill: number, name: string): FakeNode {
  const key = new Uint8Array(32).fill(fill);
  const nodeId = new Uint8Array(32).fill(fill + 40);
  const fake: FakeNode = {
    key,
    keyHex: hex(key),
    nodeId,
    name,
    connected: true,
    closed: false,
    mirrorsOpened: [],
    mirrorOpenCounts: new Map(),
    commands: [],
    queries: [],
    channels: [],
    blobUploads: [],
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
      const row = { id, version: BigInt(Date.now()), data, deleted: false };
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
    setConnected(connected) {
      fake.connected = connected;
      const state = fake.closed ? "closed" : connected ? "connected" : "waiting";
      for (const w of [...fake.watchers]) w(state);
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
      fake.mirrorOpenCounts.set(collection, (fake.mirrorOpenCounts.get(collection) ?? 0) + 1);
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
      if (fake.queryHandler) return fake.queryHandler(name, args);
      return new Uint8Array();
    },
    async command(name: string, payload: Uint8Array = new Uint8Array()): Promise<CommandOutcome> {
      fake.commands.push({ name, payload });
      if (fake.commandHandler) return fake.commandHandler(name, payload);
      return { accepted: true, result: new Uint8Array() };
    },
    async openChannel(name: string, payload: Uint8Array = new Uint8Array()) {
      const record = { name, ended: false };
      fake.channels.push(record);
      if (fake.channelHandler) return fake.channelHandler(name, payload);
      return {
        async send() {},
        recv: () => new Promise<Uint8Array | null>(() => {}),
        abandon() {
          record.ended = true;
        },
      };
    },
    async writeBlob(prefix: string, file: Blob): Promise<string> {
      const name = "name" in file && typeof file.name === "string" ? file.name : "blob";
      fake.blobUploads.push({ prefix, name });
      if (fake.blobHandler) return fake.blobHandler(prefix, file);
      return `blob-${fake.keyHex.slice(0, 6)}-${fake.blobUploads.length}`;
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

function installFakeCluster(nodes: FakeNode[], systems: string[] = []) {
  const openState = State.open;
  const openKept = KeptDevice.open;
  let stateOpenCount = 0;
  let clientOpenCount = 0;
  let rosterEntries = nodes.map((n) => ({ node: n, conflict: false }));
  const rosterWatchers = new Set<() => void>();

  const device = {
    node: nodes[0]!.key,
    network: new Uint8Array(32).fill(99),
    url: undefined,
    keypair: { publicKey: new Uint8Array(32).fill(88) },
    roster: {
      owners: () =>
        rosterEntries.map(({ node, conflict }, index) => ({
          noiseKey: node.key,
          nodeId: node.nodeId,
          name: node.name,
          meta: new TextEncoder().encode(systems[index] ?? "linux"),
          relays: [],
          conflict,
        })),
      admitted: (k: Uint8Array) => {
        const hit = rosterEntries.find((e) => hex(e.node.key) === hex(k));
        return hit ? { name: hit.node.name } : undefined;
      },
      networkName: () => "TestNet",
    },
    watchRoster: (fn: () => void) => {
      rosterWatchers.add(fn);
      return () => rosterWatchers.delete(fn);
    },
    client: () => {
      clientOpenCount++;
      return {
        watch: (fn: (peers: unknown[]) => void) => {
          fn(nodes.map((n) => ({ key: n.key, rtt: 10 })));
          return () => {};
        },
        connect: async () => {},
        close: () => {},
      };
    },
  };

  Object.assign(KeptDevice, { open: async () => device });
  Object.assign(State, {
    open: async () => {
      stateOpenCount++;
      return {
        extension: () => ({}),
        node: (k: Uint8Array) => {
          const hit = nodes.find((n) => n.keyHex === hex(k));
          if (!hit) throw new Error(`Unknown node ${hex(k)}`);
          return hit.remote;
        },
        close: async () => {},
      };
    },
  });

  return {
    get stateOpenCount() {
      return stateOpenCount;
    },
    get clientOpenCount() {
      return clientOpenCount;
    },
    updateRoster(next: { node: FakeNode; conflict?: boolean }[]) {
      rosterEntries = next.map((e) => ({ node: e.node, conflict: Boolean(e.conflict) }));
      for (const fn of [...rosterWatchers]) fn();
    },
    restore() {
      Object.assign(State, { open: openState });
      Object.assign(KeptDevice, { open: openKept });
    },
  };
}

function seedOffer(node: FakeNode, usedFraction?: number) {
  node.put(
    EXIT_ENGINES,
    "far",
    toBinary(
      ExitEnginesSchema,
      create(ExitEnginesSchema, {
        exitId: "far",
        fetchedMs: BigInt(Date.now()),
        engines: {
          limits: [
            { provider: "other", windows: [{ agent: "claude", usedFraction: 0.91 }] },
            {
              provider: "home:claude",
              windows:
                usedFraction === undefined
                  ? []
                  : [{ id: "seven_day", label: "Week", agent: "claude", usedFraction }],
            },
          ],
        },
      }),
    ),
  );
}

function seedPlans(node: FakeNode, fraction?: number) {
  node.put(
    EXIT_PARTICIPATION,
    "node",
    toBinary(ExitParticipationSchema, create(ExitParticipationSchema, { off: false })),
  );
  for (const provider of [
    create(ProviderSchema, { id: "a", name: "Account A", kind: ProviderKind.ACCOUNT }),
    create(ProviderSchema, {
      id: "b",
      name: "claude (Exit)",
      kind: ProviderKind.BRIDGE,
      engine: "claude",
      exitId: "far",
    }),
  ]) {
    node.put(PROVIDERS, provider.id, toBinary(ProviderSchema, provider));
  }
  node.put(
    LIMITS,
    "a",
    toBinary(
      ProviderLimitsSchema,
      create(ProviderLimitsSchema, {
        provider: "a",
        windows: [{ id: "seven_day", label: "Week", agent: "claude", usedFraction: 0.59 }],
      }),
    ),
  );
  seedOffer(node, fraction);
}

test("Exit plans follow the borrowed provider and disappear with the offer's readings", async () => {
  const node = makeFakeNode(1, "Local");
  seedPlans(node, 0.23);
  const cluster = installFakeCluster([node]);
  const client = new NativeClient(memoryDeviceStore());
  const fraction = (id: string) => client.snapshot.limits?.get(id)?.windows[0]?.usedFraction;
  try {
    await client.restore();
    await toldOn();
    expect(fraction("a")).toBe(0.59);
    expect(fraction("b")).toBe(0.23);
    seedOffer(node);
    await toldOn();
    expect(fraction("b")).toBeUndefined();
    expect(fraction("a")).toBe(0.59);
    expect(fraction("home:claude")).toBeUndefined();

    const named = create(ProviderSchema, {
      id: "named",
      kind: ProviderKind.BRIDGE,
      exitId: "far",
      engine: "claude",
      engineProvider: "other",
    });
    node.put(PROVIDERS, named.id, toBinary(ProviderSchema, named));
    await toldOn();
    expect(fraction("named")).toBe(0.91);
    expect(fraction("b")).toBeUndefined();
    node.put(
      EXIT_PARTICIPATION,
      "node",
      toBinary(ExitParticipationSchema, create(ExitParticipationSchema, { off: true })),
    );
    await toldOn();
    expect(fraction("named")).toBeUndefined();
    expect(fraction("a")).toBe(0.59);
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("switch keeps State/Client alive, opens exactly one mirror per base collection (including mentions), and retains desktop active collections for grace period", async () => {
  const nodeA = makeFakeNode(1, "Node A");
  const nodeB = makeFakeNode(2, "Node B");
  nodeA.put(
    SESSIONS,
    "sess-a1",
    toBinary(
      SessionSchema,
      create(SessionSchema, { id: "sess-a1", title: "A1", state: SessionState.IDLE }),
    ),
  );
  nodeA.put(
    PROJECTS,
    "/a/proj",
    toBinary(ProjectSchema, create(ProjectSchema, { path: "/a/proj" })),
  );
  nodeA.put(
    AGENTS,
    "claude",
    toBinary(AgentSchema, create(AgentSchema, { id: "claude", name: "Claude" })),
  );
  nodeA.put(
    PROVIDERS,
    "p-a",
    toBinary(ProviderSchema, create(ProviderSchema, { id: "p-a", name: "ProvA" })),
  );
  nodeA.put(
    LIMITS,
    "p-a",
    toBinary(ProviderLimitsSchema, create(ProviderLimitsSchema, { provider: "p-a" })),
  );
  nodeA.put(PRICES, PRICES, toBinary(PricesSchema, create(PricesSchema, { source: "catalog" })));

  nodeB.put(
    SESSIONS,
    "sess-b1",
    toBinary(
      SessionSchema,
      create(SessionSchema, { id: "sess-b1", title: "B1", state: SessionState.IDLE }),
    ),
  );
  nodeB.put(
    PROJECTS,
    "/b/proj",
    toBinary(ProjectSchema, create(ProjectSchema, { path: "/b/proj" })),
  );
  // Node B intentionally has no providers/limits/routers yet to test zero stale bleed-through.

  const cluster = installFakeCluster([nodeA, nodeB]);
  const client = new NativeClient(memoryDeviceStore(), undefined, { activeGraceMs: 120 });
  try {
    await client.restore();
    await toldOn();
    await toldOn();
    expect(cluster.stateOpenCount).toBe(1);
    expect(cluster.clientOpenCount).toBe(1);
    expect(client.snapshot.sessions.map((s) => s.id)).toEqual(["sess-a1"]);
    expect(client.snapshot.providers.map((p) => p.id)).toEqual(["p-a"]);
    expect(client.snapshot.limits?.has("p-a")).toBe(true);
    expect(client.snapshot.prices?.source).toBe("catalog");

    // Opening @mentions must reuse the resident SESSIONS stores without opening a second mirror.
    await client.mentions.open();
    expect(nodeA.mirrorOpenCounts.get(SESSIONS)).toBe(1);
    expect(nodeB.mirrorOpenCounts.get(SESSIONS)).toBe(1);
    expect(nodeA.mirrorOpenCounts.get(PROJECTS)).toBe(1);
    expect(nodeB.mirrorOpenCounts.get(PROJECTS)).toBe(1);
    expect(nodeA.mirrorOpenCounts.get(REQUESTS)).toBe(1);
    expect(nodeB.mirrorOpenCounts.get(REQUESTS)).toBe(1);
    expect(nodeA.mirrorOpenCounts.get(CONNECTIONS)).toBe(1);
    expect(nodeB.mirrorOpenCounts.get(CONNECTIONS)).toBe(1);
    expect(client.mentions.nodes.flatMap((n) => n.sessions.map((s) => s.id)).sort()).toEqual([
      "sess-a1",
      "sess-b1",
    ]);

    const aSessionsStore = client.network!.node(nodeA.keyHex)!.sessions;
    const bSessionsStore = client.network!.node(nodeB.keyHex)!.sessions;
    const aAgentsStore = client.network!.node(nodeA.keyHex)!.activeCollections!.agents;
    const decodesBeforeSwitch = aSessionsStore.decodeCount + bSessionsStore.decodeCount;
    const agentsDecodesBefore = aAgentsStore.decodeCount;

    // Switch A -> B: immediate pointer swap, zero reconnects, zero stale values from A.
    await client.selectNode(nodeB.keyHex);
    expect(cluster.stateOpenCount).toBe(1);
    expect(cluster.clientOpenCount).toBe(1);
    expect(client.snapshot.nodeId).toBe(nodeB.keyHex);
    expect(client.snapshot.sessions.map((s) => s.id)).toEqual(["sess-b1"]);
    expect(client.snapshot.projects.map((p) => p.path)).toEqual(["/b/proj"]);
    expect(client.snapshot.providers).toEqual([]);
    expect(client.snapshot.limits).toBeUndefined();
    expect(client.snapshot.prices).toBeUndefined();
    expect(aSessionsStore.decodeCount + bSessionsStore.decodeCount).toBe(decodesBeforeSwitch);

    // Switch back B -> A within 120ms grace window: active collections stay warm, 0 re-open / 0 re-decode.
    await client.selectNode(nodeA.keyHex);
    expect(client.snapshot.nodeId).toBe(nodeA.keyHex);
    expect(client.snapshot.providers.map((p) => p.id)).toEqual(["p-a"]);
    expect(nodeA.mirrorOpenCounts.get(AGENTS)).toBe(1);
    expect(aAgentsStore.decodeCount).toBe(agentsDecodesBefore);
    expect(aSessionsStore.decodeCount + bSessionsStore.decodeCount).toBe(decodesBeforeSwitch);

    // Switch A -> B and wait past grace period (120ms): A's active collections close, base collections stay open.
    await client.selectNode(nodeB.keyHex);
    await new Promise((r) => setTimeout(r, 180));
    expect(client.network!.node(nodeA.keyHex)!.activeCollections).toBeUndefined();
    expect(client.network!.node(nodeA.keyHex)!.sessions.closed).toBe(false);
    expect(nodeA.mirrorOpenCounts.get(SESSIONS)).toBe(1);
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("T-Switch-Secret: answerSecret stays locked to originating Node across mid-flight switch and never leaks plaintext", async () => {
  const nodeA = makeFakeNode(11, "Node A");
  const nodeB = makeFakeNode(12, "Node B");
  const reqA = "req-secret-a";
  nodeA.put(
    REQUESTS,
    reqA,
    toBinary(
      RequestSchema,
      create(RequestSchema, {
        id: reqA,
        sessionId: "sess-a",
        kind: {
          case: "secret",
          value: {
            fields: [{ name: "token", label: "API Token" }],
          },
        },
      }),
    ),
  );

  let releaseSecretA!: () => void;
  const secretEnteredA = new Promise<void>((resolve) => {
    nodeA.commandHandler = async (name) => {
      if (name === nameOf(API.requestAnswerSecret)) {
        resolve();
        await new Promise<void>((done) => {
          releaseSecretA = done;
        });
      }
      return { accepted: true, result: new Uint8Array() };
    };
  });

  const cluster = installFakeCluster([nodeA, nodeB]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await toldOn();
    await toldOn();

    // Start answering secret on Node A; switch to Node B while RPC is in flight.
    const pending = client.answerSecret(reqA, { token: "s3cr3t" });
    await secretEnteredA;
    await client.selectNode(nodeB.keyHex);

    // Calling answerSecret(reqA) while on Node B must be rejected (Node B does not own reqA).
    await expect(client.answerSecret(reqA, { token: "s3cr3t" })).rejects.toThrow();

    releaseSecretA();
    await pending;

    // Command went exclusively to Node A; Node B received zero commands.
    expect(nodeA.commands.map((c) => c.name)).toEqual([nameOf(API.requestAnswerSecret)]);
    expect(nodeB.commands).toEqual([]);
    const decoded = fromBinary(AnswerSecretSchema, nodeA.commands[0]!.payload);
    expect(decoded.values.some((entry) => entry.name === "token" && entry.value === "s3cr3t")).toBe(
      true,
    );
    // Plaintext never enters outbox or snapshot.
    expect(JSON.stringify(client.snapshot.unsent)).not.toContain("s3cr3t");
    expect(JSON.stringify(client.snapshot.error)).not.toContain("s3cr3t");
  } finally {
    releaseSecretA?.();
    await client.close();
    cluster.restore();
  }
});

test("T-Switch-Approval: approval RPCs and stillAsked stay strictly locked to their originating Node", async () => {
  const nodeA = makeFakeNode(21, "Node A");
  const nodeB = makeFakeNode(22, "Node B");
  const reqA = "req-perm-a";
  const reqB = "req-perm-b";
  nodeA.put(
    REQUESTS,
    reqA,
    toBinary(
      RequestSchema,
      create(RequestSchema, {
        id: reqA,
        sessionId: "sess-a",
        kind: {
          case: "permission",
          value: {
            tool: "Shell",
            options: [{ id: "allow", label: "Allow" }],
          },
        },
      }),
    ),
  );
  nodeB.put(
    REQUESTS,
    reqB,
    toBinary(
      RequestSchema,
      create(RequestSchema, {
        id: reqB,
        sessionId: "sess-b",
        kind: {
          case: "permission",
          value: {
            tool: "Shell",
            options: [{ id: "deny", label: "Deny" }],
          },
        },
      }),
    ),
  );

  let releaseAnswerA!: () => void;
  const answerEnteredA = new Promise<void>((resolve) => {
    nodeA.commandHandler = async (name) => {
      if (name === nameOf(API.requestAnswer)) {
        resolve();
        await new Promise<void>((done) => {
          releaseAnswerA = done;
        });
      }
      return { accepted: true, result: new Uint8Array() };
    };
  });

  const cluster = installFakeCluster([nodeA, nodeB]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await toldOn();
    await toldOn();

    // 1. Concurrent approval on A (in-flight) -> switch to B -> approval on B.
    const ansA = client.answer(reqA, "allow");
    await answerEnteredA;
    await client.selectNode(nodeB.keyHex);
    await client.answer(reqB, "deny");
    releaseAnswerA();
    await ansA;

    expect(nodeA.commands.map((c) => c.name)).toEqual([nameOf(API.requestAnswer)]);
    expect(fromBinary(AnswerRequestSchema, nodeA.commands[0]!.payload).requestId).toBe(reqA);
    expect(nodeB.commands.map((c) => c.name)).toEqual([nameOf(API.requestAnswer)]);
    expect(fromBinary(AnswerRequestSchema, nodeB.commands[0]!.payload).requestId).toBe(reqB);

    // 2. stillAsked on offline Node A -> switch to online Node B -> Node B is NEVER probed for reqA.
    await client.selectNode(nodeA.keyHex);
    nodeA.setConnected(false);
    const reqMirrorsOnBBefore = nodeB.mirrorOpenCounts.get(REQUESTS) ?? 0;
    const reqMirrorsOnABefore = nodeA.mirrorOpenCounts.get(REQUESTS) ?? 0;
    let fired = 0;
    const stop = client.stillAsked(reqA, () => {
      fired++;
    });
    await client.selectNode(nodeB.keyHex);
    await toldOn();
    expect(nodeB.mirrorOpenCounts.get(REQUESTS) ?? 0).toBe(reqMirrorsOnBBefore);
    expect(fired).toBe(0);

    // Reconnecting Node A triggers stillAsked on Node A alone.
    nodeA.setConnected(true);
    await toldOn();
    expect(nodeA.mirrorOpenCounts.get(REQUESTS) ?? 0).toBe(reqMirrorsOnABefore + 1);
    expect(nodeB.mirrorOpenCounts.get(REQUESTS) ?? 0).toBe(reqMirrorsOnBBefore);
    expect(fired).toBe(1);
    stop();
  } finally {
    releaseAnswerA?.();
    await client.close();
    cluster.restore();
  }
});

test("T-Switch-Attachment: mid-upload switch keeps uploads and outbox send on originating Node without blocking the new Node", async () => {
  const nodeA = makeFakeNode(31, "Node A");
  const nodeB = makeFakeNode(32, "Node B");
  nodeA.put(
    SESSIONS,
    "sess-a",
    toBinary(
      SessionSchema,
      create(SessionSchema, { id: "sess-a", agent: "claude", state: SessionState.IDLE }),
    ),
  );
  nodeB.put(
    SESSIONS,
    "sess-b",
    toBinary(
      SessionSchema,
      create(SessionSchema, { id: "sess-b", agent: "claude", state: SessionState.IDLE }),
    ),
  );

  let releaseUploadA!: () => void;
  let uploadCountA = 0;
  const uploadAEntered = new Promise<void>((resolve) => {
    nodeA.blobHandler = async (_prefix, file) => {
      uploadCountA++;
      if (uploadCountA === 1) {
        resolve();
        await new Promise<void>((done) => {
          releaseUploadA = done;
        });
      }
      const name = "name" in file && typeof file.name === "string" ? file.name : "blob";
      return `blob-a-${name}`;
    };
  });

  const cluster = installFakeCluster([nodeA, nodeB]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await toldOn();
    await toldOn();

    const fileA1 = new File(["hello-a1"], "a1.txt", { type: "text/plain" });
    const fileA2 = new File(["hello-a2"], "a2.txt", { type: "text/plain" });
    const fileB1 = new File(["hello-b1"], "b1.txt", { type: "text/plain" });

    // Start upload on Node A (blocks on first file).
    const sendA = client.sendTo("sess-a", "from A", [fileA1, fileA2], false, nodeA.keyHex);
    await uploadAEntered;

    // Switch to Node B while A is still uploading and immediately send a file on B.
    await client.selectNode(nodeB.keyHex);
    await client.sendTo("sess-b", "from B", [fileB1], false, nodeB.keyHex);

    // Release Node A's first file upload; A finishes both files and submits to A's outbox only.
    releaseUploadA();
    await sendA;

    expect(client.network!.node(nodeA.keyHex)!.uploading).toBe(false);
    expect(client.network!.node(nodeB.keyHex)!.uploading).toBe(false);
    expect(nodeA.blobUploads.map((u) => u.name)).toEqual(["a1.txt", "a2.txt"]);
    expect(nodeB.blobUploads.map((u) => u.name)).toEqual(["b1.txt"]);
    expect(nodeA.resumeCalls).toHaveLength(1);
    expect(nodeB.resumeCalls).toHaveLength(1);
  } finally {
    releaseUploadA?.();
    await client.close();
    cluster.restore();
  }
});

test("two queued sends finish once on the original Node after switching mid-upload", async () => {
  const a = makeFakeNode(33, "Node A");
  const b = makeFakeNode(34, "Node B");
  for (const node of [a, b])
    node.put(SESSIONS, "shared", toBinary(SessionSchema, create(SessionSchema, { id: "shared" })));
  const cluster = installFakeCluster([a, b]);
  const client = new NativeClient(memoryDeviceStore());
  let release!: () => void;
  const held = new Promise<void>((resolve) => {
    release = resolve;
  });
  const started = new Promise<void>((resolve) => {
    a.blobHandler = async () => {
      resolve();
      await held;
      return "blob-a";
    };
  });
  try {
    await client.restore();
    await toldOn();
    client.open("shared");
    const queue = localSendsFor(client);
    const network = client.snapshot.networkId;
    const enqueue = (text: string, files: File[]) => {
      return queue.enqueue({
        network,
        node: a.keyHex,
        session: "shared",
        text,
        files,
        parts: [{ text }],
        attachments: new Map(),
        steer: false,
        talk: false,
        send: (entry, owns) =>
          client.sendTo(
            entry.session,
            entry.text,
            entry.files,
            entry.steer,
            entry.node,
            undefined,
            entry.id,
            owns,
          ),
      });
    };
    const first = enqueue("first", [new File(["a"], "a.txt")]);
    await started;
    const second = enqueue("edited", []);
    await client.selectNode(b.keyHex, "shared");
    release();
    for (let i = 0; i < 20 && a.resumeCalls.length < 2; i++) await toldOn();
    const sends = a.resumeCalls.map((c) => fromBinary(SendMessageSchema, c.payload));
    expect(sends.map((m) => [m.sessionId, m.text, m.sentId])).toEqual([
      ["shared", "first", first.id],
      ["shared", "edited", second.id],
    ]);
    expect(queue.forScope(network, a.keyHex, "shared")).toEqual([]);
    expect(b.resumeCalls).toEqual([]);
    expect(b.blobUploads).toEqual([]);
    await expect(
      client.sendTo("shared", "stale", [], false, a.keyHex, undefined, second.id),
    ).rejects.toThrow();
    await expect(
      client.sendTo("shared", "forged", [], false, a.keyHex, undefined, second.id, () => true),
    ).rejects.toThrow();
    expect(a.resumeCalls).toHaveLength(2);
  } finally {
    release();
    await client.close();
    cluster.restore();
  }
});

for (const when of ["during", "after"] as const)
  test(`a switch ${when} creation delivers the first message once to its original Node`, async () => {
    const a = makeFakeNode(35, "Node A");
    const b = makeFakeNode(36, "Node B");
    const cluster = installFakeCluster([a, b]);
    const client = new NativeClient(memoryDeviceStore());
    let release!: () => void;
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const started = new Promise<void>((resolve) => {
      a.commandHandler = async () => {
        resolve();
        await held;
        return { accepted: true, result: new Uint8Array() };
      };
    });
    try {
      await client.restore();
      await toldOn();
      const owns = localSendsFor(client).ownership(client.snapshot.networkId, a.keyHex);
      const creating = client.creation.create("/project", "claude", {});
      const expected = client.creation.snapshot.session;
      await started;
      if (when === "during") await client.selectNode(b.keyHex);
      release();
      const id = await creating;
      if (when === "after") await client.selectNode(b.keyHex);
      await client.sendTo(id, "first", [], false, a.keyHex, undefined, undefined, owns);
      await expect(
        client.sendTo(id, "replay", [], false, a.keyHex, undefined, undefined, owns),
      ).rejects.toThrow();
      await toldOn();
      expect(id).toBe(expected);
      expect(a.commands).toHaveLength(1);
      expect(a.resumeCalls).toHaveLength(1);
      const sent = fromBinary(SendMessageSchema, a.resumeCalls[0]!.payload);
      expect([sent.sessionId, sent.text]).toEqual([id, "first"]);
      expect(b.commands).toEqual([]);
      expect(b.resumeCalls).toEqual([]);
      expect(client.snapshot.nodeId).toBe(b.keyHex);
      expect(client.creation.snapshot.session).toBe(undefined);
    } finally {
      release();
      await client.close();
      cluster.restore();
    }
  });

test("T-Switch-Terminal: switching closes old Node terminals, auto-ends pending opens, and keeps per-Node 2-slot budgets independent", async () => {
  const nodeA = makeFakeNode(41, "Node A");
  const nodeB = makeFakeNode(42, "Node B");
  nodeA.put(
    SESSIONS,
    "sess-a",
    toBinary(SessionSchema, create(SessionSchema, { id: "sess-a", state: SessionState.IDLE })),
  );
  nodeB.put(
    SESSIONS,
    "sess-b",
    toBinary(SessionSchema, create(SessionSchema, { id: "sess-b", state: SessionState.IDLE })),
  );

  let releaseTermA!: () => void;
  const termAEntered = new Promise<void>((resolve) => {
    nodeA.channelHandler = async () => {
      resolve();
      await new Promise<void>((done) => {
        releaseTermA = done;
      });
      const rec = nodeA.channels[nodeA.channels.length - 1]!;
      return {
        async send() {},
        recv: () => new Promise<Uint8Array | null>(() => {}),
        abandon() {
          rec.ended = true;
        },
      };
    };
  });

  const cluster = installFakeCluster([nodeA, nodeB]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await toldOn();
    await toldOn();

    // Case 1: pending terminal open on A -> switch to B -> B opens 2 terminals immediately;
    // when A's pending open resolves, it auto-ends and rejects without touching B.
    client.open("sess-a");
    const openingA = client.workspaceTerminal("sess-a", "term-a", true);
    await termAEntered;

    await client.selectNode(nodeB.keyHex);
    client.open("sess-b");
    const termB1 = await client.workspaceTerminal("sess-b", "term-b1", true);
    const termB2 = await client.workspaceTerminal("sess-b", "term-b2", true);
    expect(nodeB.channels).toHaveLength(2);
    expect(nodeB.channels.every((c) => !c.ended)).toBe(true);

    releaseTermA();
    await expect(openingA).rejects.toThrow("selected Node or conversation changed");
    expect(nodeA.channels[0]!.ended).toBe(true);
    expect(client.network!.node(nodeA.keyHex)!.terminalOpening).toBe(0);

    // Case 2: switching away from B (which has 2 open terminals) ends both and frees slots on A.
    nodeA.channelHandler = undefined;
    await client.selectNode(nodeA.keyHex);
    expect(nodeB.channels.every((c) => c.ended)).toBe(true);
    client.open("sess-a");
    const termA2 = await client.workspaceTerminal("sess-a", "term-a2", true);
    termA2.end();
    termB1.end();
    termB2.end();
  } finally {
    releaseTermA?.();
    await client.close();
    cluster.restore();
  }
});

test("WriteGuard uses each Node's own probe result across switches and removed/conflicted Nodes close their remote", async () => {
  const nodeA = makeFakeNode(51, "Node A");
  const nodeB = makeFakeNode(52, "Node B");
  // Node B does not serve api.catalogue so its WriteGuard becomes "refused".
  nodeB.queryHandler = async (name) => {
    if (name === nameOf(API.apiCatalogue)) {
      throw new Failure("not_found", `no query named "${name}"`);
    }
    return new Uint8Array();
  };
  // Node A serves an incompatible query error? No, make Node A keep checking while B refuses.
  nodeA.queryHandler = async (name) => {
    if (name === nameOf(API.apiCatalogue)) {
      return new Promise<Uint8Array>(() => {});
    }
    return new Uint8Array();
  };

  const cluster = installFakeCluster([nodeA, nodeB]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await toldOn();
    client.showSettings(true);
    expect(client.snapshot.writes).toBe("checking");
    expect(client.writesFor()).toBe("checking");

    // Switch to Node B: B probes its own catalogue and becomes "refused".
    await client.selectNode(nodeB.keyHex);
    for (let i = 0; i < 40 && client.snapshot.writes !== "refused"; i++) await toldOn();
    expect(client.snapshot.writes).toBe("refused");
    expect(client.writesFor()).toBe("refused");

    // Switch back to Node A: A's own WriteGuard status is "checking", NOT B's "refused".
    await client.selectNode(nodeA.keyHex);
    expect(client.snapshot.writes).toBe("checking");
    expect(client.writesFor()).toBe("checking");

    // Remove Node B from roster -> Node B's remote is closed and removed from NetworkStore.
    cluster.updateRoster([{ node: nodeA, conflict: false }]);
    expect(nodeB.closed).toBe(true);
    expect(client.network!.node(nodeB.keyHex)).toBeUndefined();
    await expect(client.selectNode(nodeB.keyHex)).rejects.toThrow("no longer in the Network");
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("the roster decodes modern owner systems, legacy names and damaged metadata", async () => {
  const systems = [
    '{"os":"macos"}',
    '{"os":"windows"}',
    '{"os":"linux"}',
    "  ios  ",
    '{"os":3}',
    '{"os":',
  ];
  const nodes = systems.map((_, i) => makeFakeNode(i + 1, "Host" + i));
  const cluster = installFakeCluster(nodes, systems);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await toldOn();
    expect(client.snapshot.nodeOS).toBe("macos");
    expect(
      nodes.map((node) => client.snapshot.topology.find((m) => m.name === node.name)?.os),
    ).toEqual(["macos", "windows", "linux", "ios", "", ""]);
  } finally {
    await client.close();
    cluster.restore();
  }
});

for (const surface of ["pairing", "sharing"]) {
  test(surface + " decisions survive a switch but cannot resurface after removal", async () => {
    const first = makeFakeNode(1, "First");
    const second = makeFakeNode(2, "Second");
    const files = new Map<string, DescFile>();
    function add(file: DescFile) {
      if (files.has(file.name)) return;
      files.set(file.name, file);
      file.dependencies.forEach(add);
    }
    add(API.apiCatalogue.parent.file);
    const catalogue = toBinary(
      FileDescriptorSetSchema,
      create(FileDescriptorSetSchema, {
        file: Array.from(files.values(), (file) => file.proto),
      }),
    );
    second.queryHandler = async (name) =>
      name === nameOf(API.apiCatalogue) ? catalogue : new Uint8Array();
    const cluster = installFakeCluster([first, second]);
    const client = new NativeClient(memoryDeviceStore());
    const decisions = () =>
      surface === "pairing"
        ? client.networkSettings.snapshot.commands
        : client.sharing.snapshot.commands;
    try {
      await client.restore();
      await toldOn();
      await client.selectNode(second.keyHex);
      if (surface === "pairing") await client.networkSettings.answerPairing("request", true);
      else await client.sharing.answer("request", false);
      expect(decisions().get("request")?.phase).toBe("accepted");
      await client.selectNode(first.keyHex);
      expect(decisions().size).toBe(0);
      await client.selectNode(second.keyHex);
      expect(decisions().get("request")?.phase).toBe("accepted");
      await client.selectNode(first.keyHex);
      cluster.updateRoster([{ node: first }]);
      const replacement = makeFakeNode(2, "Replacement");
      cluster.updateRoster([{ node: first }, { node: replacement }]);
      await client.selectNode(replacement.keyHex);
      expect(client.snapshot.nodeId).toBe(replacement.keyHex);
      expect(decisions().size).toBe(0);
      expect(replacement.commands.length).toBe(0);
    } finally {
      await client.close();
      cluster.restore();
    }
  });
}
