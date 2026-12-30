import { create, toBinary } from "@bufbuild/protobuf";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { type CommandOutcome, type Remote, State } from "@openvandra/keywire/state";
import {
  AGENTS,
  AgentSchema,
  HourUsageSchema,
  REQUESTS,
  RequestSchema,
  SESSIONS,
  SessionSchema,
  SessionState,
  USAGE_HOURS,
} from "@vandra/app";
import { Storage } from "nsh";
import { expect, test } from "nsh/test";
import { openMade } from "../notifications.ts";
import { NativeClient } from "./client.ts";
import { outboxStorageKey } from "./node-store.ts";
import { hex, Outbox } from "./outbox.ts";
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
  commands: { name: string; payload: Uint8Array }[];
  commandHandler?: (name: string, payload: Uint8Array) => Promise<CommandOutcome>;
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
    async query() {
      return new Uint8Array();
    },
    async command(name: string, payload: Uint8Array = new Uint8Array()): Promise<CommandOutcome> {
      fake.commands.push({ name, payload });
      if (fake.commandHandler) return fake.commandHandler(name, payload);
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
    async resume(): Promise<CommandOutcome> {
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

function installCluster(nodes: FakeNode[], ownKeyFill = 66) {
  const openState = State.open;
  const openKept = KeptDevice.open;
  const ownPublicKey = new Uint8Array(32).fill(ownKeyFill);

  const device = {
    node: nodes[0]!.key,
    network: new Uint8Array(32).fill(95),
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
      networkName: () => "PairedNet",
    },
    watchRoster: () => () => {},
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

function seedTwoNodes(baseFill: number) {
  const nodeA = makeFakeNode(baseFill, "Node A");
  const nodeB = makeFakeNode(baseFill + 1, "Node B");
  for (const [node, sid] of [
    [nodeA, "sess-a"],
    [nodeB, "sess-b"],
  ] as const) {
    node.put(
      SESSIONS,
      sid,
      toBinary(
        SessionSchema,
        create(SessionSchema, { id: sid, title: sid, agent: "claude", state: SessionState.IDLE }),
      ),
    );
    node.put(
      AGENTS,
      "claude",
      toBinary(AgentSchema, create(AgentSchema, { id: "claude", name: "Claude", fork: true })),
    );
    node.put(
      REQUESTS,
      "req-perm",
      toBinary(
        RequestSchema,
        create(RequestSchema, {
          id: "req-perm",
          sessionId: sid,
          kind: {
            case: "permission",
            value: { tool: "bash", options: [{ id: "allow", label: "Allow" }] },
          },
        }),
      ),
    );
    node.put(
      REQUESTS,
      "req-q",
      toBinary(
        RequestSchema,
        create(RequestSchema, {
          id: "req-q",
          sessionId: sid,
          kind: {
            case: "questions",
            value: { questions: [{ id: "q1", other: true }] },
          },
        }),
      ),
    );
    node.put(
      REQUESTS,
      "req-secret",
      toBinary(
        RequestSchema,
        create(RequestSchema, {
          id: "req-secret",
          sessionId: sid,
          kind: {
            case: "secret",
            value: { fields: [{ name: "token", label: "Token" }] },
          },
        }),
      ),
    );
    node.put(
      REQUESTS,
      "req-start",
      toBinary(
        RequestSchema,
        create(RequestSchema, {
          id: "req-start",
          sessionId: sid,
          kind: {
            case: "start",
            value: { choice: { agent: "claude" } },
          },
        }),
      ),
    );
  }
  return { nodeA, nodeB };
}

for (const [label, runOp] of [
  [
    "unqueue(run=true)",
    (c: NativeClient, node: string, session: string) => c.unqueue(1n, true, node, session),
  ],
  [
    "editQueued",
    (c: NativeClient, node: string, session: string) => c.editQueued(1n, "edited", node, session),
  ],
  [
    "reorderQueue",
    (c: NativeClient, node: string, session: string) => c.reorderQueue([2n, 1n], node, session),
  ],
  [
    "answer(permission)",
    (c: NativeClient, node: string, session: string) =>
      c.answer("req-perm", "allow", node, session),
  ],
  [
    "answerQuestions",
    (c: NativeClient, node: string, session: string) =>
      c.answerQuestions("req-q", [{ questionId: "q1", choices: [], text: "yes" }], node, session),
  ],
  [
    "answerSecret",
    (c: NativeClient, node: string, session: string) =>
      c.answerSecret("req-secret", { token: "val" }, node, session),
  ],
  [
    "answerStart",
    (c: NativeClient, node: string, session: string) =>
      c.answerStart("req-start", null, false, node, session),
  ],
] as const) {
  test(`(${label}): rejects after Node or session switch and sends zero commands to the other Node`, async () => {
    const { nodeA, nodeB } = seedTwoNodes(10);
    const cluster = installCluster([nodeA, nodeB]);
    const client = new NativeClient(memoryDeviceStore());
    try {
      await client.restore();
      await toldOn();
      await toldOn();
      client.open("sess-a");
      const originNode = client.snapshot.nodeId;
      const originSession = client.snapshot.selected;

      // Switch to Node B and open sess-b (which also has matching request IDs!).
      await client.selectNode(nodeB.keyHex);
      await toldOn();
      client.open("sess-b");

      await expect(runOp(client, originNode, originSession)).rejects.toThrow();
      expect(nodeB.commands).toEqual([]);
      expect(nodeA.commands).toEqual([]);

      // Also test same-Node session switch: captured originSession on Node B must reject once session changes.
      const originNodeB = client.snapshot.nodeId;
      const originSessionB = client.snapshot.selected;
      client.open("");
      await expect(runOp(client, originNodeB, originSessionB)).rejects.toThrow();
      expect(nodeB.commands).toEqual([]);
    } finally {
      await client.close();
      cluster.restore();
    }
  });
}

test("openMade after fork or creation check does not open a session after switching Nodes", async () => {
  const { nodeA, nodeB } = seedTwoNodes(30);
  let resolveFork!: (id: string) => void;
  const pendingFork = new Promise<string>((resolve) => {
    resolveFork = resolve;
  });

  const cluster = installCluster([nodeA, nodeB]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await toldOn();
    await toldOn();
    const originNode = client.snapshot.nodeId;
    const opened: string[] = [];
    const watching = openMade(pendingFork, (id) => {
      if (client.snapshot.nodeId === originNode) {
        opened.push(id);
        client.open(id);
      }
    });

    await client.selectNode(nodeB.keyHex);
    await toldOn();
    resolveFork("forked-on-a");
    await watching;

    expect(opened).toEqual([]);
    expect(client.snapshot.selected).toBe("");
    await expect(client.fork("agent-1", originNode)).rejects.toThrow("Node changed");
    expect(nodeB.commands).toEqual([]);
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("resuming the same Node keeps shown hours without flashing loading; switching Nodes clears hours", async () => {
  const nodeA = makeFakeNode(41, "Node A");
  const nodeB = makeFakeNode(42, "Node B");
  nodeA.put(
    USAGE_HOURS,
    "h1",
    toBinary(
      HourUsageSchema,
      create(HourUsageSchema, {
        hourMs: BigInt(Date.now()),
        agent: "claude",
        cwd: "/work/app",
        usage: { model: "synthetic", requests: 1n, cost: 0.1, tokens: { input: 100n } },
      }),
    ),
  );
  const cluster = installCluster([nodeA, nodeB]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await toldOn();
    await toldOn();

    client.watchUsage(true);
    await toldOn();
    await toldOn();
    expect(client.snapshot.hours?.length).toBe(1);
    expect(client.snapshot.hoursStatus).toBe("ready");

    const dropped: boolean[] = [];
    const unwatch = client.watch((s) => {
      if (s.hours === undefined) dropped.push(true);
    });
    await client.resume();
    await toldOn();
    await toldOn();
    unwatch();
    expect(dropped).toEqual([]);
    expect(client.snapshot.hours?.length).toBe(1);

    // Switching to Node B MUST clear Node A's hours.
    await client.selectNode(nodeB.keyHex);
    expect(client.snapshot.hours).toBeUndefined();
  } finally {
    await client.close();
    cluster.restore();
  }
});

test("forget() blocks writes via #lockNode, forbids new outboxes, stops Outbox.#persist after close, and drains #tail before deleting storage", async () => {
  // Part A: Outbox.#persist ignores writes after close() (except clear()) and drain() waits for #tail.
  let releaseWrite!: () => void;
  let writeCalls = 0;
  let lastWritten = "";
  const slowRemote = {
    resume: async (): Promise<CommandOutcome> => ({ accepted: true, result: new Uint8Array() }),
    watchPending: () => () => {},
    withdraw: () => {},
  };
  const outbox = new Outbox(
    slowRemote,
    {
      read: async () => null,
      write: async (val) => {
        writeCalls++;
        lastWritten = val;
        if (writeCalls === 1) {
          await new Promise<void>((resolve) => {
            releaseWrite = resolve;
          });
        }
      },
    },
    "own",
    () => {},
  );
  await outbox.start();
  const sending = outbox.send("sess-1", "hello", [], false);
  await new Promise((r) => setTimeout(r, 10));
  expect(writeCalls).toBe(1);

  outbox.close();
  let drained = false;
  const draining = outbox.drain().then(() => {
    drained = true;
  });
  await new Promise((r) => setTimeout(r, 10));
  expect(drained).toBe(false);

  releaseWrite();
  await draining;
  expect(drained).toBe(true);
  await sending.catch(() => {});
  // After close(), clear() is still allowed to persist "[]".
  await outbox.clear();
  expect(lastWritten).toBe("[]");

  // Part A2: queueing a second send() while the first storage.write is blocked, then calling close()
  // and releasing the first write, must reject the second send() with zero second storage.write.
  let releaseFirst!: () => void;
  let secondWrites = 0;
  const outbox2 = new Outbox(
    slowRemote,
    {
      read: async () => null,
      write: async () => {
        secondWrites++;
        if (secondWrites === 1) {
          await new Promise<void>((resolve) => {
            releaseFirst = resolve;
          });
        }
      },
    },
    "own",
    () => {},
  );
  await outbox2.start();
  const firstSend = outbox2.send("sess-1", "first", [], false);
  await new Promise((r) => setTimeout(r, 10));
  expect(secondWrites).toBe(1);

  const secondSend = outbox2.send("sess-1", "second-must-fail", [], false);
  outbox2.close();
  releaseFirst();
  await firstSend;
  await expect(secondSend).rejects.toThrow("Outbox is closed");
  expect(secondWrites).toBe(1);
  expect(outbox2.list().map((m) => m.text)).toEqual(["first"]);
  await outbox2.settle("sess-1", []);
  await outbox2.drain();

  // Part A3: if an earlier queued write (W1) already serialized and persisted M2 before close(),
  // M2's own send() (W2) must resolve instead of falsely throwing "Outbox is closed", with no extra write.
  let releaseW0!: () => void;
  let releaseW1!: () => void;
  let w1Entered!: () => void;
  const w1Started = new Promise<void>((resolve) => {
    w1Entered = resolve;
  });
  let queuedWrites = 0;
  let queuedSnapshot = "";
  const outbox3 = new Outbox(
    slowRemote,
    {
      read: async () => null,
      write: async (val) => {
        queuedWrites++;
        queuedSnapshot = val;
        if (queuedWrites === 1) {
          await new Promise<void>((resolve) => {
            releaseW0 = resolve;
          });
        } else if (queuedWrites === 2) {
          w1Entered();
          await new Promise<void>((resolve) => {
            releaseW1 = resolve;
          });
        }
      },
    },
    "own",
    () => {},
  );
  await outbox3.start();
  const sendM0 = outbox3.send("sess-1", "M0", [], false);
  await new Promise((r) => setTimeout(r, 10));
  expect(queuedWrites).toBe(1);

  const sendM1 = outbox3.send("sess-1", "M1", [], false);
  const sendM2 = outbox3.send("sess-1", "M2", [], false);
  releaseW0();
  await w1Started;
  outbox3.close();
  releaseW1();

  await sendM0;
  await sendM1;
  await sendM2;
  expect(queuedWrites).toBe(2);
  const savedRows = JSON.parse(queuedSnapshot) as { payload: string }[];
  expect(savedRows.length).toBe(3);
  expect(outbox3.list().filter((m) => m.text === "M2").length).toBe(1);
  await outbox3.drain();

  // Part B: client.forget() blocks #lockNode and forbidOutbox while forgetting (before #release()),
  // waits for in-flight ensureOutbox(), and removes all known node outbox keys including never-activated ones.
  const nodeA = makeFakeNode(55, "Node A");
  const nodeB = makeFakeNode(56, "Node B");
  const nodeC = makeFakeNode(57, "Node C");
  const cluster = installCluster([nodeA, nodeB, nodeC], 73);
  const keyA = outboxStorageKey(cluster.ownKey, nodeA.keyHex);
  const keyB = outboxStorageKey(cluster.ownKey, nodeB.keyHex);
  const keyC = outboxStorageKey(cluster.ownKey, nodeC.keyHex);
  await Storage.setItem(keyA, "[]");
  await Storage.setItem(keyB, "[]");
  await Storage.setItem(keyC, "[]");

  const client = new NativeClient(memoryDeviceStore());
  let releaseSettle!: () => void;
  try {
    await client.restore();
    await toldOn();
    await toldOn();

    // Pause forget() right after forbidOutbox() and before #release() while #network is still live.
    const nodeBStore = client.network!.node(nodeB.keyHex)!;
    const origSettle = nodeBStore.settleOutbox.bind(nodeBStore);
    let settleEntered!: () => void;
    const entered = new Promise<void>((resolve) => {
      settleEntered = resolve;
    });
    nodeBStore.settleOutbox = async () => {
      settleEntered();
      await new Promise<void>((resolve) => {
        releaseSettle = resolve;
      });
      return origSettle();
    };

    const forgetting = client.forget();
    await entered;

    // While #forgetting is true and #network is still connected, #lockNode must reject writes.
    await expect(client.addProject("/tmp/should-fail")).rejects.toThrow("disconnected");
    expect(nodeA.commands).toEqual([]);
    // Starting a brand-new outbox on Node C must also be blocked immediately.
    await expect(client.network!.node(nodeC.keyHex)!.ensureOutbox()).rejects.toThrow("closed");

    releaseSettle();
    await forgetting;

    expect(await Storage.getItem(keyA)).toBeNull();
    expect(await Storage.getItem(keyB)).toBeNull();
    expect(await Storage.getItem(keyC)).toBeNull();
  } finally {
    releaseSettle?.();
    await client.close();
    cluster.restore();
  }
});
