import { create, toBinary } from "@bufbuild/protobuf";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import {
  Failure,
  type LogRange,
  type Remote,
  type Row,
  type RowChanges,
  State,
} from "@openvandra/keywire/state";
import {
  AGENTS,
  AgentSchema,
  HourUsageSchema,
  ImageSchema,
  type Item,
  ItemSchema,
  LiveEntrySchema,
  liveLog,
  PROJECTS,
  ProjectSchema,
  QueueIndexSchema,
  queueCollection,
  SESSIONS,
  SentMessageSchema,
  SessionSchema,
  SessionState,
  TurnSchema,
  transcriptLog,
  turnsCollection,
  USAGE_HOURS,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { needsEarlierCardHistory } from "../a2ui/transcript.ts";
import { turnRecordsForItems } from "../views/turnTiming.ts";
import { NativeClient } from "./client.ts";
import { hex } from "./outbox.ts";
import { LiveHandoff } from "./transcript.ts";

const flush = (ms = 20) => new Promise<void>((resolve) => setTimeout(resolve, ms));

const makeKey = (seed: number) => Uint8Array.from({ length: 32 }, (_, i) => (seed + i) & 255);
const encodeItem = (item: Item) => toBinary(ItemSchema, item);
const userItem = (id: string, text = id) =>
  create(ItemSchema, { id, kind: { case: "user", value: { text } } });
const agentItem = (id: string, text = id) =>
  create(ItemSchema, { id, kind: { case: "agent", value: { text } } });
const imageUserItem = (id: string, blob: string, size = 1024n) =>
  create(ItemSchema, {
    id,
    kind: {
      case: "user",
      value: {
        text: `image ${id}`,
        images: [create(ImageSchema, { blob, mediaType: "image/png", size })],
      },
    },
  });

const pngBytes = (size: number) => {
  const buf = new Uint8Array(Math.max(8, size));
  buf[0] = 0x89;
  buf[1] = 0x50;
  buf[2] = 0x4e;
  buf[3] = 0x47;
  for (let i = 4; i < buf.length; i++) buf[i] = (i * 31) & 255;
  return buf;
};

type LogEntrySet = { epoch: Uint8Array; entries: Uint8Array[] };
type ActiveLogSub = {
  name: string;
  closed: boolean;
  error?: Error;
  from?: { epoch: Uint8Array; offset: bigint };
  handler: {
    reset?: (offset: bigint, epoch: Uint8Array) => void;
    entries: (offset: bigint, entries: Uint8Array[], synced: boolean) => void;
  };
};

class SwitchTestNode {
  readonly noiseKey: Uint8Array<ArrayBuffer>;
  readonly nodeId: Uint8Array<ArrayBuffer>;
  readonly keyHex: string;
  readonly collections = new Map<string, Map<string, Row>>();
  readonly logs = new Map<string, LogEntrySet>();
  readonly blobs = new Map<string, Uint8Array>();
  readonly logSubs: ActiveLogSub[] = [];
  readonly readLogCalls: { name: string; before: bigint; limit: number }[] = [];
  readonly remote: Remote;

  silent = false;
  synchronousSession = "";
  readLogHandler?: (
    name: string,
    epoch: Uint8Array,
    before: bigint,
    limit: number,
  ) => Promise<LogRange>;
  logHandlerOverride?: (sub: ActiveLogSub) => boolean;

  #seq = 1n;
  #state: "connected" | "waiting" | "closed" = "connected";
  #watchers = new Set<(state: string) => void>();
  #mirrors = new Set<{
    collection: string;
    closed: boolean;
    synced: boolean;
    live: boolean;
    error?: Error;
    onChange?: (changes: RowChanges) => void;
  }>();

  constructor(
    seed: number,
    readonly name: string,
  ) {
    this.noiseKey = makeKey(seed);
    this.nodeId = makeKey(seed + 100);
    this.keyHex = hex(this.noiseKey);
    this.put(
      AGENTS,
      "claude",
      toBinary(AgentSchema, create(AgentSchema, { id: "claude", name: "Claude" })),
    );
    this.put(
      PROJECTS,
      `/work/sam/code/${name}`,
      toBinary(ProjectSchema, create(ProjectSchema, { path: `/work/sam/code/${name}` })),
    );

    const self = this;
    this.remote = {
      get state() {
        return self.#state;
      },
      get key() {
        return self.noiseKey;
      },
      watch(fn: (state: string) => void) {
        self.#watchers.add(fn);
        fn(self.#state);
        return () => self.#watchers.delete(fn);
      },
      watchPending: () => () => {},
      mirror(collection: string, onChange?: (changes: RowChanges) => void) {
        const entry = {
          collection,
          closed: false,
          synced: false,
          live: false,
          error: undefined as Error | undefined,
          onChange,
        };
        self.#mirrors.add(entry);
        const rows = () => self.collections.get(collection) ?? new Map<string, Row>();
        const publish = () => {
          if (entry.closed || self.silent || self.#state !== "connected") return;
          entry.synced = true;
          entry.live = true;
          onChange?.({ upserted: [...rows().values()], removed: [] });
        };
        if (collection === queueCollection(self.synchronousSession)) publish();
        else queueMicrotask(publish);
        return {
          get synced() {
            return entry.synced;
          },
          get live() {
            return entry.live;
          },
          get error() {
            return entry.error;
          },
          get size() {
            return rows().size;
          },
          get(id: string) {
            return rows().get(id);
          },
          rows() {
            return rows().values();
          },
          copy: () => undefined,
          close() {
            entry.closed = true;
            self.#mirrors.delete(entry);
          },
        };
      },
      log(
        name: string,
        handler: {
          reset?: (offset: bigint, epoch: Uint8Array) => void;
          entries: (offset: bigint, entries: Uint8Array[], synced: boolean) => void;
        },
        opts?: { tail?: number; from?: { epoch: Uint8Array; offset: bigint } },
      ) {
        const sub: ActiveLogSub = {
          name,
          closed: false,
          from: opts?.from,
          handler,
        };
        self.logSubs.push(sub);
        const handle = {
          get error() {
            return sub.error;
          },
          close() {
            sub.closed = true;
          },
        };
        const publish = () => {
          if (sub.closed || self.silent || self.#state !== "connected") return;
          if (self.logHandlerOverride?.(sub)) return;
          const stored = self.logs.get(name);
          if (!stored) {
            handler.reset?.(0n, new Uint8Array([1]));
            handler.entries(0n, [], true);
            return;
          }
          const tail = opts?.tail ?? 100;
          const sameEpoch =
            opts?.from &&
            opts.from.epoch.length === stored.epoch.length &&
            opts.from.epoch.every((b, i) => b === stored.epoch[i]);
          if (sameEpoch && opts?.from) {
            const fromOffset = Number(opts.from.offset);
            if (fromOffset >= 0 && fromOffset <= stored.entries.length) {
              const delta = stored.entries.slice(fromOffset);
              if (delta.length <= tail) {
                handler.entries(opts.from.offset, delta, true);
                return;
              }
            }
          }
          const start = Math.max(0, stored.entries.length - tail);
          handler.reset?.(BigInt(start), stored.epoch);
          handler.entries(BigInt(start), stored.entries.slice(start), true);
        };
        const id = self.synchronousSession;
        if (name === transcriptLog(id) || name === liveLog(id)) publish();
        else queueMicrotask(publish);
        return handle;
      },
      async readLog(
        name: string,
        epoch: Uint8Array,
        before: bigint,
        limit: number,
      ): Promise<LogRange> {
        self.readLogCalls.push({ name, before, limit });
        if (self.readLogHandler) return self.readLogHandler(name, epoch, before, limit);
        if (self.silent) return new Promise<LogRange>(() => {});
        const stored = self.logs.get(name);
        if (!stored) return { epoch, offset: 0n, entries: [] };
        const end = Number(before);
        const start = Math.max(0, end - limit);
        return {
          epoch: stored.epoch,
          offset: BigInt(start),
          entries: stored.entries.slice(start, end),
        };
      },
      async readBlob(blob: string) {
        if (self.silent) return new Promise(() => {});
        const data = self.blobs.get(blob);
        if (!data) throw new Error("Blob not found");
        return {
          size: data.byteLength,
          stream: new ReadableStream<Uint8Array>({
            start(controller) {
              controller.enqueue(data);
              controller.close();
            },
          }),
        };
      },
      query: async () => new Uint8Array(),
      command: async () => ({ accepted: true, result: new Uint8Array() }),
      openChannel: async () => ({
        async send() {},
        recv: () => new Promise<Uint8Array | null>(() => {}),
        abandon() {},
      }),
      outcome: async () => ({ state: "unknown" as const, message: "" }),
      withdraw() {},
      close() {
        self.setState("closed");
      },
    } as unknown as Remote;
  }

  setState(next: "connected" | "waiting" | "closed") {
    if (this.#state === next) return;
    this.#state = next;
    for (const watcher of [...this.#watchers]) watcher(next);
  }

  put(collection: string, id: string, data: Uint8Array) {
    let col = this.collections.get(collection);
    if (!col) {
      col = new Map();
      this.collections.set(collection, col);
    }
    const row: Row = { id, version: this.#seq++, data, deleted: false };
    col.set(id, row);
    for (const m of this.#mirrors) {
      if (!m.closed && m.collection === collection && m.synced) {
        m.onChange?.({ upserted: [row], removed: [] });
      }
    }
  }

  remove(collection: string, id: string) {
    this.collections.get(collection)?.delete(id);
    for (const m of this.#mirrors) {
      if (!m.closed && m.collection === collection && m.synced) {
        m.onChange?.({ upserted: [], removed: [id] });
      }
    }
  }

  denyMirror(collection: string) {
    const mirror = [...this.#mirrors].find((m) => m.collection === collection && m.synced)!;
    mirror.error = new Failure("forbidden", "Access denied");
  }

  addReceipt(session: string) {
    this.put(
      queueCollection(session),
      "index",
      toBinary(QueueIndexSchema, create(QueueIndexSchema, { sent: [{ sentId: "receipt" }] })),
    );
  }

  addSession(id: string, title: string, entries: Item[], epoch = new Uint8Array([1])) {
    this.put(
      SESSIONS,
      id,
      toBinary(
        SessionSchema,
        create(SessionSchema, {
          id,
          title,
          agent: "claude",
          cwd: `/work/sam/code/${this.name}`,
          state: SessionState.IDLE,
        }),
      ),
    );
    this.logs.set(transcriptLog(id), {
      epoch,
      entries: entries.map(encodeItem),
    });
  }
}

function installNodes(nodes: SwitchTestNode[], networkSeed = 70) {
  const origState = State.open;
  const origKept = KeptDevice.open;
  let activeNodes = [...nodes];
  const rosterWatchers = new Set<() => void>();
  const networkId = makeKey(networkSeed);
  const keypair = { publicKey: makeKey(networkSeed + 10) };

  let standingChanged: ((state: { standing: string }) => void) | undefined;
  const device = {
    watch(fn: (state: { standing: string }) => void) {
      standingChanged = fn;
      return () => {
        standingChanged = undefined;
      };
    },
    get node() {
      return activeNodes[0]!.noiseKey;
    },
    network: networkId,
    url: undefined,
    keypair,
    roster: {
      owners: () =>
        activeNodes.map((n) => ({
          noiseKey: n.noiseKey,
          nodeId: n.nodeId,
          name: n.name,
          meta: new TextEncoder().encode("linux"),
          relays: [],
          conflict: false,
        })),
      admitted: (noiseKey: Uint8Array) => {
        const found = activeNodes.find((n) => hex(n.noiseKey) === hex(noiseKey));
        return found ? { name: found.name } : undefined;
      },
      networkName: () => "Synthetic",
    },
    watchRoster(fn: () => void) {
      rosterWatchers.add(fn);
      return () => rosterWatchers.delete(fn);
    },
    client: () => ({
      watch: (fn: (peers: unknown[]) => void) => {
        fn(activeNodes.map((n) => ({ key: n.noiseKey, rtt: 10 })));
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
      node: (noiseKey: Uint8Array) => {
        const key = hex(noiseKey);
        const found = activeNodes.find((n) => n.keyHex === key)!;
        found.setState("connected");
        return found.remote;
      },
      close: async () => {},
    }),
  });

  return {
    revoke() {
      standingChanged?.({ standing: "expired" });
    },
    setRoster(next: SwitchTestNode[]) {
      activeNodes = [...next];
      for (const fn of [...rosterWatchers]) fn();
    },
    setRosterSilent(next: SwitchTestNode[]) {
      activeNodes = [...next];
    },
    restore() {
      State.open = origState;
      KeptDevice.open = origKept;
    },
  };
}

test("losing network access releases the live handoff even without another open", async () => {
  const node = new SwitchTestNode(1, "studio");
  node.addSession("open", "Open", [userItem("prompt")]);
  const whole = create(LiveEntrySchema, {
    change: { case: "whole", value: agentItem("stream", "A live reply") },
  });
  node.logs.set(liveLog("open"), {
    epoch: new Uint8Array([1]),
    entries: [toBinary(LiveEntrySchema, whole)],
  });
  const harness = installNodes([node]);
  const client = new NativeClient(memoryDeviceStore());
  const visible = LiveHandoff.prototype.visible;
  const seen = new Set<LiveHandoff>();
  LiveHandoff.prototype.visible = function (previous) {
    seen.add(this);
    return visible.call(this, previous);
  };
  try {
    await client.restore();
    await flush();
    client.open("open");
    await flush();
    const live = seen.values().next().value;
    if (!live) throw new Error("No live subscription");
    const reply = live.incoming.find((item) => item.id === "stream");
    expect(reply?.id).toBe("stream");
    expect(client.snapshot.items.some((item) => item.id === "stream")).toBe(true);
    harness.revoke();
    await flush();
    expect(client.snapshot.items).toHaveLength(0);
    expect(client.snapshot.networkId).toBe("");
    expect(live.incoming).toHaveLength(0);
    expect(live.syncing).toBe(false);
  } finally {
    LiveHandoff.prototype.visible = visible;
    await client.close();
    harness.restore();
  }
});

test("switching A -> B -> A while Node never replies keeps A content and loaded images immediately", async () => {
  const node = new SwitchTestNode(1, "studio");
  node.blobs.set("img-a", pngBytes(128));
  node.addSession("sess-a", "Session A", [
    imageUserItem("a-u1", "img-a", 128n),
    agentItem("a-a1", "Reply from A"),
  ]);
  node.addSession("sess-b", "Session B", [
    userItem("b-u1", "Hello from B"),
    agentItem("b-a1", "Reply from B"),
  ]);
  const harness = installNodes([node]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();

    client.open("sess-a");
    await flush();
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["a-u1", "a-a1"]);
    await client.loadImage("img-a");
    expect(client.snapshot.media["img-a"]?.status).toBe("loaded");
    const cachedSrc = client.snapshot.media["img-a"]?.src;
    expect(cachedSrc).toBeDefined();
    const anchor = { atEnd: false as const, id: "a-u1", offset: 42 };
    (
      client as { setScrollPosition?: (node: string, id: string, pos: typeof anchor) => void }
    ).setScrollPosition?.(node.keyHex, "sess-a", anchor);

    // Queue receipts and transcript images must have the same cache scope.
    const receipt = create(SentMessageSchema, { sentId: "photo-a", sender: "mine", turn: "01" });
    const queueStarting = create(QueueIndexSchema, {
      starting: { text: "Selected: Deploy", sentId: "ui-starting" },
    }).starting;
    Object.assign(client.snapshot, { sent: [receipt], queueStarting });
    // Node now stops answering forever while remaining connected.
    node.silent = true;

    // Re-selecting already-open A while silent must keep text, loaded image, and scroll anchor.
    client.open("sess-a");
    expect(client.snapshot.selected).toBe("sess-a");
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["a-u1", "a-a1"]);
    expect(client.snapshot.media["img-a"]?.status).toBe("loaded");
    expect(client.snapshot.media["img-a"]?.src).toBe(cachedSrc);
    expect(client.snapshot.scrollPosition).toEqual(anchor);

    // Open uncached B: immediately selects B with empty items and catchingUp=true.
    client.open("sess-b");
    expect(client.snapshot.selected).toBe("sess-b");
    expect(client.snapshot.sent).toBe(undefined);
    expect(client.snapshot.queueStarting).toBeUndefined();
    expect(client.snapshot.items).toEqual([]);
    expect(client.snapshot.catchingUp).toBe(true);

    // Switch back to A while Node never replies: A's items, loaded image, and scroll anchor appear synchronously.
    client.open("sess-a");
    expect(client.snapshot.selected).toBe("sess-a");
    expect(client.snapshot.sent?.[0]?.sentId).toBe("photo-a");
    expect(client.snapshot.queueStarting?.text).toBe("Selected: Deploy");
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["a-u1", "a-a1"]);
    expect(client.snapshot.media["img-a"]?.status).toBe("loaded");
    expect(client.snapshot.media["img-a"]?.src).toBe(cachedSrc);
    expect(client.snapshot.scrollPosition).toEqual(anchor);
    expect(client.snapshot.catchingUp).toBe(true);

    // Re-selecting A again after returning while still silent preserves everything.
    client.open("sess-a");
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["a-u1", "a-a1"]);
    expect(client.snapshot.media["img-a"]?.status).toBe("loaded");
    expect(client.snapshot.media["img-a"]?.src).toBe(cachedSrc);
    expect(client.snapshot.scrollPosition).toEqual(anchor);

    // When Node resumes replying with a new message, incremental catch-up appends without clearing.
    node.silent = false;
    const stored = node.logs.get(transcriptLog("sess-a"))!;
    stored.entries.push(encodeItem(agentItem("a-a2", "New reply while away")));
    const lastSub = node.logSubs.findLast((s) => !s.closed && s.name === transcriptLog("sess-a"))!;
    const liveSub = node.logSubs.findLast((s) => !s.closed && s.name === liveLog("sess-a"))!;
    expect(lastSub.from?.offset).toBe(2n);
    lastSub.handler.entries(2n, [stored.entries[2]!], true);
    liveSub.handler.entries(0n, [], true);
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["a-u1", "a-a1", "a-a2"]);
    expect(client.snapshot.catchingUp).toBe(false);
  } finally {
    await client.close();
    harness.restore();
  }
});

test("disconnect keeps shown conversation and lists intact, clears catchingUp, and switches cached sessions offline", async () => {
  const node = new SwitchTestNode(2, "studio");
  node.addSession("sess-a", "Session A", [userItem("a-1"), agentItem("a-2")]);
  node.addSession("sess-b", "Session B", [userItem("b-1"), agentItem("b-2")]);
  const harness = installNodes([node]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();

    client.open("sess-a");
    await flush();
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["a-1", "a-2"]);

    client.open("sess-b");
    await flush();
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["b-1", "b-2"]);

    // Disconnect while viewing B.
    node.setState("waiting");
    await flush();
    expect(client.snapshot.connected).toBe(false);
    expect(client.snapshot.catchingUp).toBe(false);
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["b-1", "b-2"]);
    expect(client.snapshot.sessions).toHaveLength(2);
    expect(client.snapshot.projects).toHaveLength(1);

    // Switch back to cached A while offline: A's items appear immediately and catchingUp stays false.
    client.open("sess-a");
    expect(client.snapshot.selected).toBe("sess-a");
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["a-1", "a-2"]);
    expect(client.snapshot.catchingUp).toBe(false);
    expect(client.snapshot.sessions).toHaveLength(2);
  } finally {
    await client.close();
    harness.restore();
  }
});

test("late results after switching away never contaminate active session across A -> B -> A or cross-node same id", async () => {
  const nodeA = new SwitchTestNode(3, "studio");
  const nodeB = new SwitchTestNode(4, "linux-box");
  nodeA.addSession("shared-id", "A shared", [userItem("na-1"), agentItem("na-2")]);
  nodeA.addSession("other", "A other", [userItem("other-1")]);
  nodeB.addSession("shared-id", "B shared", [userItem("nb-1"), agentItem("nb-2")]);
  const harness = installNodes([nodeA, nodeB]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();

    // Open shared-id on Node A (openSeq 1), then switch to other (openSeq 2), then back (openSeq 3).
    client.open("shared-id");
    await flush();
    const firstSub = nodeA.logSubs.find((s) => s.name === transcriptLog("shared-id"))!;
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["na-1", "na-2"]);

    client.open("other");
    await flush();
    const otherSub = nodeA.logSubs.find((s) => s.name === transcriptLog("other"))!;

    client.open("shared-id");
    await flush();
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["na-1", "na-2"]);

    // Late arrival from firstSub (openSeq 1 of the SAME session!) and otherSub (openSeq 2) must be ignored.
    firstSub.handler.reset?.(0n, new Uint8Array([99]));
    firstSub.handler.entries(0n, [encodeItem(agentItem("stale-open1"))], true);
    otherSub.handler.entries(1n, [encodeItem(agentItem("stale-other"))], true);
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["na-1", "na-2"]);

    // Cross-node isolation: switching to Node B and opening the SAME session id while Node B is silent
    // must NOT show Node A's cached content.
    nodeB.silent = true;
    await client.selectNode(nodeB.keyHex);
    client.open("shared-id");
    expect(client.snapshot.nodeId).toBe(nodeB.keyHex);
    expect(client.snapshot.items).toEqual([]);
  } finally {
    await client.close();
    harness.restore();
  }
});

test("catch-up handles middle gaps, rewind, compaction, session deletion, and access loss authoritatively", async () => {
  const node = new SwitchTestNode(5, "studio");
  const epoch1 = new Uint8Array([1]);
  const epoch2 = new Uint8Array([2]);
  const epoch3 = new Uint8Array([3]);

  node.addSession("s-gap", "Gap", [userItem("g-0"), agentItem("g-1")], epoch1);
  node.addSession(
    "s-rewind",
    "Rewind",
    [userItem("r-0"), agentItem("r-1"), agentItem("r-2")],
    epoch1,
  );
  node.addSession("s-compact", "Compact", [userItem("c-0"), agentItem("c-1")], epoch1);
  node.addSession("s-del", "Deleted", [userItem("d-0"), agentItem("d-1")], epoch1);
  node.addSession("s-perm", "Permission", [userItem("p-0"), agentItem("p-1")], epoch1);
  node.addSession("s-park", "Park", [userItem("k-0")], epoch1);

  const harness = installNodes([node]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();

    // Warm all caches first.
    for (const id of ["s-gap", "s-rewind", "s-compact", "s-del", "s-perm", "s-park"]) {
      client.open(id);
      await flush();
    }

    // 1. Middle gap without reset: server sends offset 5 when client has offset 2 -> client falls back to fresh tail resync.
    let gapFirst = true;
    node.logs.set(transcriptLog("s-gap"), {
      epoch: epoch1,
      entries: [
        encodeItem(userItem("g-0")),
        encodeItem(agentItem("g-1")),
        encodeItem(agentItem("g-2")),
        encodeItem(agentItem("g-3")),
        encodeItem(agentItem("g-4")),
        encodeItem(agentItem("g-5")),
      ],
    });
    node.logHandlerOverride = (sub) => {
      if (sub.name === transcriptLog("s-gap") && gapFirst && sub.from) {
        gapFirst = false;
        // Deliver a non-contiguous gap without calling reset.
        sub.handler.entries(5n, [encodeItem(agentItem("g-5"))], true);
        return true;
      }
      return false;
    };
    client.open("s-gap");
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["g-0", "g-1"]);
    await flush(40);
    expect(client.snapshot.error).toBe("");
    expect(client.snapshot.items.map((i) => i.id)).toEqual([
      "g-0",
      "g-1",
      "g-2",
      "g-3",
      "g-4",
      "g-5",
    ]);
    node.logHandlerOverride = undefined;

    // 2. Rewind: new epoch with truncated history replaces cached items so old post-rewind items vanish.
    node.logs.set(transcriptLog("s-rewind"), {
      epoch: epoch2,
      entries: [encodeItem(userItem("r-0"))],
    });
    node.put(
      turnsCollection("s-rewind"),
      "t-old",
      toBinary(
        TurnSchema,
        create(TurnSchema, { id: "t-old", epoch: epoch1, start: 0n, rewound: true }),
      ),
    );
    client.open("s-rewind");
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["r-0", "r-1", "r-2"]);
    await flush();
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["r-0"]);

    // 3. Compaction: new epoch starting with compaction summary replaces old items.
    const compacted = create(ItemSchema, {
      id: "c-summary",
      kind: { case: "compaction", value: { summary: "Compacted summary" } },
    });
    node.logs.set(transcriptLog("s-compact"), {
      epoch: epoch3,
      entries: [encodeItem(compacted), encodeItem(agentItem("c-after"))],
    });
    client.open("s-compact");
    await flush();
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["c-summary", "c-after"]);

    // 4. Session deleted while cached (not open): evicted immediately so reopening never shows old items.
    node.remove(SESSIONS, "s-del");
    await flush();
    node.silent = true;
    client.open("s-del");
    expect(client.snapshot.items).toEqual([]);
    node.silent = false;

    // 5. Access lost / permission error on open cached session: immediately clears cached items and surfaces error.
    node.logHandlerOverride = (sub) => {
      if (sub.name === transcriptLog("s-perm")) {
        sub.error = new Error("permission denied");
        return true;
      }
      return false;
    };
    client.open("s-perm");
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["p-0", "p-1"]);
    await flush(180);
    expect(client.snapshot.items).toEqual([]);
    expect(client.snapshot.error).toContain("permission denied");
    node.logHandlerOverride = undefined;
  } finally {
    await client.close();
    harness.restore();
  }
});

test("evicts least-recently-used sessions by count limit and by total byte limit including images", async () => {
  // Part A: Count limit (default 16 cached sessions; opening 18 evicts the least-recently-used).
  const node = new SwitchTestNode(6, "studio");
  for (let i = 1; i <= 18; i++) {
    node.addSession(`s-${i}`, `Session ${i}`, [userItem(`u-${i}`), agentItem(`a-${i}`)]);
  }
  const harness = installNodes([node]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();

    // Open s-1..s-17, touching s-1 again before s-17 so s-2 becomes the LRU victim.
    for (let i = 1; i <= 16; i++) {
      client.open(`s-${i}`);
      await flush(10);
    }
    // Re-open s-1 to bump its recency, then open s-17 and s-18 (evicting s-2).
    client.open("s-1");
    await flush(10);
    client.open("s-17");
    await flush(10);
    client.open("s-18");
    await flush(10);

    // Silence Node: s-2 should have been evicted while s-1 (touched) and s-17 remain cached.
    node.silent = true;
    client.open("s-2");
    expect(client.snapshot.items).toEqual([]);
    client.open("s-1");
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["u-1", "a-1"]);
    client.open("s-17");
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["u-17", "a-17"]);
  } finally {
    await client.close();
    harness.restore();
  }

  // Part B: Byte limit including loaded images evicts older sessions even when count is well below 16.
  const imgNode = new SwitchTestNode(7, "studio");
  imgNode.blobs.set("big-1", pngBytes(60_000));
  imgNode.blobs.set("big-2", pngBytes(60_000));
  imgNode.addSession("img-s1", "Img 1", [imageUserItem("i1", "big-1", 60_000n)]);
  imgNode.addSession("img-s2", "Img 2", [imageUserItem("i2", "big-2", 60_000n)]);
  imgNode.addSession("img-s3", "Img 3", [userItem("i3")]);
  const imgHarness = installNodes([imgNode], 75);
  const byteClient = new NativeClient(memoryDeviceStore(), undefined, {
    sessionCache: { maxSessions: 16, maxBytes: 120_000 },
  } as never);
  try {
    await byteClient.restore();
    await flush();

    byteClient.open("img-s1");
    await flush();
    await byteClient.loadImage("big-1");
    expect(byteClient.snapshot.media["big-1"]?.status).toBe("loaded");

    byteClient.open("img-s2");
    await flush();
    await byteClient.loadImage("big-2");
    expect(byteClient.snapshot.media["big-2"]?.status).toBe("loaded");

    // Parking img-s2 (~80KB base64) alongside img-s1 (~80KB base64) exceeds 120KB budget -> img-s1 evicted.
    byteClient.open("img-s3");
    await flush();

    imgNode.silent = true;
    byteClient.open("img-s1");
    expect(byteClient.snapshot.items).toEqual([]);
    byteClient.open("img-s2");
    expect(byteClient.snapshot.items.map((i) => i.id)).toEqual(["i2"]);
    expect(byteClient.snapshot.media["big-2"]?.status).toBe("loaded");
  } finally {
    await byteClient.close();
    imgHarness.restore();
  }
});

test("forgetting network, closing client, and removing a node from roster immediately clear corresponding caches", async () => {
  const nodeA = new SwitchTestNode(8, "studio");
  const nodeB = new SwitchTestNode(9, "linux-box");
  nodeA.addSession("a1", "A1", [userItem("au1"), agentItem("aa1")]);
  nodeA.addSession("a2", "A2", [userItem("au2")]);
  nodeB.addSession("b1", "B1", [userItem("bu1"), agentItem("ba1")]);
  const harness = installNodes([nodeA, nodeB], 80);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();

    client.open("a1");
    await flush();
    await client.selectNode(nodeB.keyHex);
    client.open("b1");
    await flush();
    await client.selectNode(nodeA.keyHex);
    client.open("a2");
    await flush();

    // Remove Node B from roster -> Node B cache is cleared immediately, Node A cache stays.
    harness.setRoster([nodeA]);
    await flush();
    harness.setRoster([nodeA, nodeB]);
    await flush();
    nodeB.silent = true;
    await client.selectNode(nodeB.keyHex);
    client.open("b1");
    expect(client.snapshot.items).toEqual([]);
    nodeB.silent = false;

    // Node A's a1 is still cached before forget().
    nodeA.silent = true;
    await client.selectNode(nodeA.keyHex);
    client.open("a1");
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["au1", "aa1"]);
    nodeA.silent = false;

    // Forgetting the Network clears all cached sessions immediately.
    await client.forget();
    expect(client.snapshot.phase).toBe("unpaired");
    expect(client.snapshot.items).toEqual([]);

    // Re-restore with silent Node -> a1 is no longer in cache.
    await client.restore();
    await flush();
    nodeA.silent = true;
    client.open("a1");
    expect(client.snapshot.items).toEqual([]);
  } finally {
    await client.close();
    harness.restore();
  }
});

test("machine switch A -> B -> A preserves shown content and atomic cross-machine open avoids blank flash", async () => {
  const nodeA = new SwitchTestNode(10, "studio");
  const nodeB = new SwitchTestNode(11, "linux-box");
  nodeA.addSession("a1", "A1", [userItem("au1"), agentItem("aa1")]);
  nodeB.addSession("b1", "B1", [userItem("bu1"), agentItem("ba1")]);
  const harness = installNodes([nodeA, nodeB], 85);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();

    client.open("a1");
    await flush();
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["au1", "aa1"]);

    // Switch to Node B, load b1, then silence Node A and switch back to Node A + a1 atomically.
    const seenSelected: string[] = [];
    const unwatch = client.watch((s) => seenSelected.push(s.selected));
    seenSelected.length = 0;

    await (client.selectNode as (key: string, sessionId?: string) => Promise<void>)(
      nodeB.keyHex,
      "b1",
    );
    await flush();
    expect(client.snapshot.nodeId).toBe(nodeB.keyHex);
    expect(client.snapshot.selected).toBe("b1");
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["bu1", "ba1"]);

    nodeA.silent = true;
    await (client.selectNode as (key: string, sessionId?: string) => Promise<void>)(
      nodeA.keyHex,
      "a1",
    );
    unwatch();

    expect(client.snapshot.nodeId).toBe(nodeA.keyHex);
    expect(client.snapshot.selected).toBe("a1");
    expect(client.snapshot.sessions).toHaveLength(1);
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["au1", "aa1"]);
    // Atomic cross-machine session switch never flashes selected === "".
    expect(seenSelected.includes("")).toBe(false);
  } finally {
    await client.close();
    harness.restore();
  }
});

test("Live items clipping the start of a full page limit history without moving turn offsets", async () => {
  const node = new SwitchTestNode(18, "studio");
  node.addSession(
    "a",
    "Example",
    Array.from({ length: 1000 }, (_, i) => userItem(String(i))),
  );
  const harness = installNodes([node]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();
    client.open("a");
    await flush();
    for (let page = 0; page < 9; page++) expect(await client.loadEarlier()).toBe(true);
    const live = node.logSubs.findLast((s) => !s.closed && s.name === liveLog("a"))!.handler;
    const whole = (id: string) =>
      toBinary(
        LiveEntrySchema,
        create(LiveEntrySchema, { change: { case: "whole", value: agentItem(id) } }),
      );
    live.entries(0n, [whole("999")], true);
    expect(client.snapshot.historyLimited).toBe(false);
    live.entries(1n, [whole("next"), whole("latest")], true);
    const s = client.snapshot;
    expect(s.items[0]?.id).toBe("2");
    const turn = create(TurnSchema, { id: "01", start: 999n, epoch: s.transcriptEpoch });
    expect(turnRecordsForItems([turn], s.itemOffsets, s.transcriptEpoch).get("999")?.id).toBe(
      turn.id,
    );
    expect(s.transcriptBase).toBe(0n);
    const update = { anchorItemId: "update", cardKey: "update:form", index: 1, created: false };
    expect(needsEarlierCardHistory(update, s)).toBe(true);
    expect(s.historyLimited).toBe(true);
    live.reset?.(0n, new Uint8Array([2]));
    live.entries(0n, [], true);
    expect(client.snapshot.historyLimited).toBe(false);
    expect(client.snapshot.items[0]?.id).toBe("0");
    expect(needsEarlierCardHistory(update, client.snapshot)).toBe(false);
  } finally {
    await client.close();
    harness.restore();
  }
});

test("a cross-Node open accepts synchronous queue, live and transcript updates", async () => {
  const a = new SwitchTestNode(18, "studio");
  const b = new SwitchTestNode(19, "linux-box");
  a.addSession("old", "Old", [userItem("old-prompt")]);
  b.addSession("new", "New", [userItem("new-prompt")]);
  b.addReceipt("new");
  const live = create(LiveEntrySchema, { change: { case: "whole", value: agentItem("reply") } });
  b.logs.set(liveLog("new"), {
    epoch: new Uint8Array([1]),
    entries: [toBinary(LiveEntrySchema, live)],
  });
  b.synchronousSession = "new";
  const harness = installNodes([a, b]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();
    client.open("old");
    await flush();
    const seen: string[] = [];
    const unwatch = client.watch((s) => seen.push(s.selected));
    await client.selectNode(b.keyHex, "new");
    unwatch();
    expect(seen.includes("")).toBe(false);
    expect(client.snapshot.selected).toBe("new");
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["new-prompt", "reply"]);
    expect(client.snapshot.sent?.[0]?.sentId).toBe("receipt");
    expect(client.snapshot.catchingUp).toBe(false);
  } finally {
    await client.close();
    harness.restore();
  }
});

test("loadEarlier times out when Node never replies, unlocks loadingHistory, ignores late result, and retries cleanly", async () => {
  const node = new SwitchTestNode(12, "studio");
  const epoch = new Uint8Array([1]);
  const entries: Item[] = [];
  for (let i = 0; i < 120; i++) {
    entries.push(
      i % 2 === 0 ? userItem(`m-${i}`, `Prompt ${i}`) : agentItem(`m-${i}`, `Reply ${i}`),
    );
  }
  node.addSession("s-hist", "History", entries, epoch);
  const harness = installNodes([node], 90);
  const client = new NativeClient(memoryDeviceStore(), undefined, {
    earlierTimeoutMs: 120,
  } as never);
  try {
    await client.restore();
    await flush();

    client.open("s-hist");
    await flush();
    expect(client.snapshot.moreHistory).toBe(true);
    expect(client.snapshot.transcriptBase).toBe(20n);

    // First readLog hangs indefinitely until we resolve it late.
    let resolveLate!: (range: LogRange) => void;
    let calls = 0;
    node.readLogHandler = (_name, reqEpoch, before, limit) => {
      calls++;
      if (calls === 1) {
        return new Promise<LogRange>((resolve) => {
          resolveLate = resolve;
        });
      }
      const stored = node.logs.get(transcriptLog("s-hist"))!;
      const end = Number(before);
      const start = Math.max(0, end - limit);
      return Promise.resolve({
        epoch: reqEpoch,
        offset: BigInt(start),
        entries: stored.entries.slice(start, end),
      });
    };

    const timedOut = await Promise.race([
      client.loadEarlier().then((ok) => ({ settled: true, ok })),
      flush(350).then(() => ({ settled: false, ok: false })),
    ]);
    expect(timedOut.settled).toBe(true);
    expect(timedOut.ok).toBe(false);
    expect(client.snapshot.loadingHistory).toBe(false);
    expect(client.snapshot.moreHistory).toBe(true);
    expect(client.snapshot.error).not.toBe("");

    // Retry succeeds cleanly even if the timed-out first request resolves late.
    const retried = await client.loadEarlier();
    expect(retried).toBe(true);
    expect(client.snapshot.transcriptBase).toBe(0n);
    expect(client.snapshot.moreHistory).toBe(false);
    expect(client.snapshot.items[0]?.id).toBe("m-0");

    // Resolving the first timed-out promise late must not corrupt transcript or throw.
    resolveLate({
      epoch,
      offset: 0n,
      entries: node.logs.get(transcriptLog("s-hist"))!.entries.slice(0, 20),
    });
    await flush();
    expect(client.snapshot.transcriptBase).toBe(0n);
    expect(client.snapshot.items[0]?.id).toBe("m-0");
  } finally {
    await client.close();
    harness.restore();
  }
});

test("removing the foreground node never re-caches its open session and resume prunes absent nodes", async () => {
  const nodeA = new SwitchTestNode(13, "studio");
  const nodeB = new SwitchTestNode(14, "linux-box");
  nodeA.blobs.set("img-fg", pngBytes(1024));
  nodeA.addSession("a1", "Foreground A1", [
    imageUserItem("fg-u1", "img-fg", 1024n),
    agentItem("fg-a1", "Foreground reply"),
  ]);
  nodeB.addSession("b1", "B1", [userItem("b-u1"), agentItem("b-a1")]);
  const harness = installNodes([nodeA, nodeB], 95);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();

    // Actively read foreground A/a1 with a loaded image.
    client.open("a1");
    await flush();
    await client.loadImage("img-fg");
    expect(client.snapshot.nodeId).toBe(nodeA.keyHex);
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["fg-u1", "fg-a1"]);
    expect(client.snapshot.media["img-fg"]?.status).toBe("loaded");

    // Remove foreground Node A while A/a1 is open.
    harness.setRoster([nodeB]);
    await flush();
    expect(client.snapshot.nodeId).toBe(nodeB.keyHex);
    expect(client.snapshot.selected).toBe("");
    expect(client.snapshot.items).toEqual([]);

    // Re-add Node A with the same key while silent (session list not yet synced)
    // and open a1 immediately: neither old messages nor old media may return.
    nodeA.silent = true;
    harness.setRoster([nodeA, nodeB]);
    await flush();
    await client.selectNode(nodeA.keyHex);
    client.open("a1");
    expect(client.snapshot.items).toEqual([]);
    expect(client.snapshot.media).toEqual({});

    // Also verify resume() prunes cached entries for nodes absent from the new roster.
    nodeA.silent = false;
    client.open("a1");
    await flush();
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["fg-u1", "fg-a1"]);
    await client.selectNode(nodeB.keyHex, "b1");
    await flush();

    // Node A disappears while suspended (no live roster event) before resume()
    // builds a fresh NetworkStore: pruneNodes must drop A's cached session.
    harness.setRosterSilent([nodeB]);
    await client.resume();
    await flush();

    nodeA.silent = true;
    harness.setRoster([nodeA, nodeB]);
    await flush();
    await client.selectNode(nodeA.keyHex, "a1");
    expect(client.snapshot.items).toEqual([]);
    expect(client.snapshot.media).toEqual({});
  } finally {
    await client.close();
    harness.restore();
  }
});

test("permission error on active log prevents caching even when switching away on the same turn", async () => {
  const node = new SwitchTestNode(15, "studio");
  node.blobs.set("secret-img", pngBytes(1024));
  node.addSession("sess-a", "Session A", [
    imageUserItem("sa-u1", "secret-img", 1024n),
    agentItem("sa-a1", "Confidential reply"),
  ]);
  node.addSession("sess-b", "Session B", [userItem("sb-u1"), agentItem("sb-a1")]);
  const harness = installNodes([node], 98);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();

    client.open("sess-a");
    await flush();
    await client.loadImage("secret-img");
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["sa-u1", "sa-a1"]);
    expect(client.snapshot.media["secret-img"]?.status).toBe("loaded");

    // Subscription reports permission denied while sess-a is still listed,
    // and user switches to B in the exact same turn (before the 100ms poll runs).
    const activeSub = node.logSubs.findLast(
      (s) => !s.closed && s.name === transcriptLog("sess-a"),
    )!;
    activeSub.error = new Error("permission denied");
    client.open("sess-b");

    // Even if Node is silent when switching back to A, no stale items or media exist.
    node.silent = true;
    client.open("sess-a");
    expect(client.snapshot.items).toEqual([]);
    expect(client.snapshot.media).toEqual({});

    // Re-selecting A when sub.error is set also invalidates immediately instead of keeping view.
    node.silent = false;
    client.open("sess-a");
    await flush();
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["sa-u1", "sa-a1"]);
    const nextSub = node.logSubs.findLast((s) => !s.closed && s.name === transcriptLog("sess-a"))!;
    nextSub.error = new Error("permission denied");
    client.open("sess-a");
    expect(client.snapshot.items).toEqual([]);
    expect(client.snapshot.media).toEqual({});
    expect(client.snapshot.error).toContain("permission denied");
  } finally {
    await client.close();
    harness.restore();
  }
});

async function withSilentConversation(
  check: (client: NativeClient, node: SwitchTestNode) => Promise<void>,
) {
  const node = new SwitchTestNode(17, "studio");
  node.blobs.set("photo", pngBytes(128));
  node.addSession("a", "Session A", [imageUserItem("prompt", "photo", 128n), agentItem("reply")]);
  node.addReceipt("a");
  node.addSession("b", "Session B", [userItem("other")]);
  const harness = installNodes([node]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();
    client.open("a");
    await flush();
    await client.loadImage("photo");
    expect(client.snapshot.items.map((item) => item.id)).toEqual(["prompt", "reply"]);
    expect(client.snapshot.media.photo?.status).toBe("loaded");
    node.silent = true;
    await check(client, node);
  } finally {
    await client.close();
    harness.restore();
  }
}

test("a stale log check after a quick switch cannot stop watching the reopened session", async () => {
  await withSilentConversation(async (client, node) => {
    client.open("b");
    client.open("a");
    // Let both initial log checks finish before the error appears without any entries.
    await flush();
    expect(client.snapshot.items.map((item) => item.id)).toEqual(["prompt", "reply"]);
    expect(client.snapshot.media.photo?.status).toBe("loaded");
    const log = node.logSubs.findLast((s) => !s.closed && s.name === transcriptLog("a"))!;
    log.error = new Error("permission denied");
    await flush(180);
    expect(client.snapshot.items).toEqual([]);
    expect(client.snapshot.media).toEqual({});
    expect(client.snapshot.error).toContain("permission denied");
    expect(client.snapshot.sessionInvalidated).toBe(true);
    client.open("b");
    expect(client.snapshot.sessionInvalidated).toBe(false);
  });
});

test("resume before the next poll cannot retain or re-cache a denied session on the same Node", async () => {
  await withSilentConversation(async (client, node) => {
    const log = node.logSubs.findLast((s) => !s.closed && s.name === transcriptLog("a"))!;
    log.error = new Error("permission denied");
    await client.resume();
    await flush();
    expect(client.snapshot.nodeId).toBe(node.keyHex);
    expect(client.snapshot.items).toEqual([]);
    expect(client.snapshot.media).toEqual({});
    expect(client.snapshot.error).toContain("permission denied");
    client.open("b");
    client.open("a");
    expect(client.snapshot.items).toEqual([]);
    expect(client.snapshot.media).toEqual({});
  });
});

for (const source of ["queue", "live"] as const) {
  test(`a silent ${source} refusal after sync clears the open session and its cache`, async () => {
    await withSilentConversation(async (client, node) => {
      expect(client.snapshot.sent?.[0]?.sentId).toBe("receipt");
      if (source === "queue") node.denyMirror(queueCollection("a"));
      else {
        const log = node.logSubs.findLast((s) => !s.closed && s.name === liveLog("a"))!;
        log.error = new Failure("forbidden", "Access denied");
      }
      await flush(180);
      expect(client.snapshot.sent).toBe(undefined);
      expect(client.snapshot.queueEntries).toBe(undefined);
      expect(client.snapshot.items).toEqual([]);
      expect(client.snapshot.media).toEqual({});
      expect(client.snapshot.error).toContain("Access denied");
      client.open("b");
      client.open("a");
      expect(client.snapshot.sent).toBe(undefined);
      expect(client.snapshot.items).toEqual([]);
      expect(client.snapshot.media).toEqual({});
    });
  });
}

for (const action of ["resume", "retry", "reopen"] as const) {
  test(`a silent usage refusal cannot restore old hours on an immediate ${action}`, async () => {
    await withSilentConversation(async (client, node) => {
      node.silent = false;
      const hour = create(HourUsageSchema, { agent: "claude", cwd: "/private", hourMs: 3600000n });
      node.put(USAGE_HOURS, "hour", toBinary(HourUsageSchema, hour));
      client.watchUsage(true);
      await flush(60);
      expect(client.snapshot.hours?.[0]?.cwd).toBe("/private");
      node.silent = true;
      node.denyMirror(USAGE_HOURS);
      if (action === "resume") await client.resume();
      if (action === "retry") client.retryUsage();
      if (action === "reopen") {
        client.watchUsage(false);
        client.watchUsage(true);
      }
      expect(client.snapshot.hours).toBe(undefined);
      expect(client.snapshot.items.map((item) => item.id)).toEqual(["prompt", "reply"]);
    });
  });
}

test("evicts long multibyte text and multi-image sessions accurately under byte budget", async () => {
  const node = new SwitchTestNode(16, "studio");
  node.blobs.set("m1", pngBytes(24_000));
  node.blobs.set("m2", pngBytes(24_000));
  const longText = "\u4e2d\u6587\u6d4b\u8bd5".repeat(4_000);
  node.addSession("s-cjk", "CJK", [userItem("c1", longText), agentItem("c2", longText)]);
  node.addSession("s-imgs", "Multi Image", [
    imageUserItem("im1", "m1", 24_000n),
    imageUserItem("im2", "m2", 24_000n),
  ]);
  node.addSession("s-tail", "Tail", [userItem("t1")]);
  const harness = installNodes([node], 101);
  const client = new NativeClient(memoryDeviceStore(), undefined, {
    sessionCache: { maxSessions: 16, maxBytes: 110_000 },
  } as never);
  try {
    await client.restore();
    await flush();

    client.open("s-cjk");
    await flush();
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["c1", "c2"]);

    // Parking s-cjk (~96KB wire UTF-8) then parking s-imgs (~64KB base64 across 2 images)
    // exceeds 110KB budget and evicts s-cjk while preserving s-imgs and both loaded images.
    client.open("s-imgs");
    await flush();
    await client.loadImage("m1");
    await client.loadImage("m2");
    expect(client.snapshot.media.m1?.status).toBe("loaded");
    expect(client.snapshot.media.m2?.status).toBe("loaded");

    client.open("s-tail");
    await flush();

    node.silent = true;
    client.open("s-cjk");
    expect(client.snapshot.items).toEqual([]);
    client.open("s-imgs");
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["im1", "im2"]);
    expect(client.snapshot.media.m1?.status).toBe("loaded");
    expect(client.snapshot.media.m2?.status).toBe("loaded");
  } finally {
    await client.close();
    harness.restore();
  }
});

test("a viewport first seen offline resumes on reconnect and remains scoped to its session", async () => {
  const node = new SwitchTestNode(17, "studio");
  for (const id of ["a", "b"]) {
    node.blobs.set(id, pngBytes(128));
    node.addSession(id, id, [imageUserItem(`user-${id}`, id, 128n)]);
  }
  const harness = installNodes([node]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();
    client.open("a");
    await flush();
    node.setState("waiting");
    await flush();
    client.nearImages(["a"]);
    expect(client.snapshot.media.a?.src).toBeUndefined();
    node.setState("connected");
    await flush();
    expect(client.snapshot.media.a?.status).toBe("loaded");
    client.open("b");
    await flush();
    expect(client.snapshot.media.a).toBeUndefined();
    client.nearImages(["b"]);
    await flush();
    expect(client.snapshot.media.b?.status).toBe("loaded");
    client.open("a");
    expect(client.snapshot.media.a?.status).toBe("loaded");
    expect(client.snapshot.media.b).toBeUndefined();
  } finally {
    await client.close();
    harness.restore();
  }
});

test("a preview read does not publish a new conversation snapshot", async () => {
  const node = new SwitchTestNode(18, "studio");
  node.blobs.set("picture", pngBytes(128));
  node.addSession("photos", "Photos", [imageUserItem("one", "picture", 128n)]);
  const harness = installNodes([node]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();
    client.open("photos");
    await flush();
    let published = 0;
    const stop = client.watch(() => published++);
    await client.loadImage("picture");
    stop();
    expect(client.snapshot.media.picture.status).toBe("loaded");
    expect(published).toBe(1);
  } finally {
    await client.close();
    harness.restore();
  }
});

test("an offline press stays with its card, and an old view cannot read the next session", async () => {
  const node = new SwitchTestNode(19, "studio");
  node.blobs.set("shared-id", pngBytes(128));
  for (const id of ["a", "b"]) node.addSession(id, id, [imageUserItem(id, "shared-id", 6000000n)]);
  const harness = installNodes([node]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();
    client.open("a");
    await flush();
    node.setState("waiting");
    await flush();
    await client.loadImage("shared-id");
    expect(client.snapshot.media["shared-id"].status).toBe("unavailable");
    expect(client.snapshot.error).toBe("");
    node.setState("connected");
    await flush();
    const old = client.snapshot.media;
    client.open("b");
    await flush();
    await client.loadImage("shared-id", old);
    expect(client.snapshot.media["shared-id"].status).toBe("deferred");
    await client.loadImage("shared-id");
    expect(client.snapshot.media["shared-id"].status).toBe("loaded");
  } finally {
    await client.close();
    harness.restore();
  }
});

test("a failed attachment checks its last silent refusal before releasing handles", async () => {
  await withSilentConversation(async (client, node) => {
    const first = client.network;
    let denied = false;
    const stop = client.watchNetwork((network) => {
      if (!network || network === first) return;
      client.open("a");
      const log = node.logSubs.findLast((s) => !s.closed && s.name === transcriptLog("a"))!;
      // The initial subscription check runs in a microtask. The refusal
      // arrives after that check but before the failed attach unwinds.
      queueMicrotask(() => {
        log.error = new Failure("forbidden", "Access denied");
        denied = true;
      });
      throw new Error("Attachment failed before the next poll");
    });
    await client.resume();
    stop();
    expect(denied).toBe(true);
    expect(client.network).toBeUndefined();
    expect(client.snapshot.items).toEqual([]);
    expect(client.snapshot.media).toEqual({});
    expect(client.snapshot.sessionInvalidated).toBe(true);
    client.open("b");
    client.open("a");
    expect(client.snapshot.items).toEqual([]);
    expect(client.snapshot.media).toEqual({});
  });
});

test("waking after a denial at suspension does not resubscribe", async () => {
  await withSilentConversation(async (client, node) => {
    const log = node.logSubs.findLast((s) => !s.closed && s.name === transcriptLog("a"))!;
    log.error = new Failure("forbidden", "Access denied");
    client.suspend();
    expect(client.snapshot.sessionInvalidated).toBe(true);
    const subscriptions = node.logSubs.length;
    await client.resume();
    node.setState("waiting");
    node.setState("connected");
    await flush();
    expect(node.logSubs.length).toBe(subscriptions);
    expect(client.snapshot.sessionInvalidated).toBe(true);
    expect(client.snapshot.items).toEqual([]);
    expect(client.snapshot.media).toEqual({});
  });
});

test("replacement history finds an edit by its original item even after regrouping", async () => {
  const node = new SwitchTestNode(17, "studio");
  const edit = create(ItemSchema, {
    id: "edit",
    kind: { case: "toolCall", value: { callId: "call", tool: "edit" } },
  });
  node.addSession("first", "First", [agentItem("previous"), edit]);
  const harness = installNodes([node]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();
    client.open("first");
    await flush();
    const anchor = {
      atEnd: false as const,
      id: "previous",
      offset: 98,
      itemId: "edit",
      item: { id: "edit:1", offset: 12 },
    };
    client.setScrollPosition(node.keyHex, "first", anchor);
    const sub = node.logSubs.findLast((s) => !s.closed && s.name === transcriptLog("first"))!;
    const replace = (entry: Item) => {
      sub.handler.reset?.(0n, new Uint8Array([1]));
      sub.handler.entries(0n, [encodeItem(entry)], true);
    };
    replace(edit);
    expect(client.snapshot.scrollPosition).toEqual(anchor);
    replace(agentItem("previous"));
    expect(client.snapshot.scrollPosition).toEqual(anchor);
    replace(agentItem("unrelated"));
    expect(client.snapshot.scrollPosition).toBe(undefined);
  } finally {
    await client.close();
    harness.restore();
  }
});

test("a reset drops a cached reading position outside the new tail", async () => {
  const node = new SwitchTestNode(17, "studio");
  node.addSession("first", "First", [userItem("question"), agentItem("reply")]);
  node.addSession("second", "Second", []);
  const harness = installNodes([node]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();
    client.open("first");
    await flush();
    const anchor = { atEnd: false as const, id: "question", offset: 30 };
    client.setScrollPosition(node.keyHex, "first", anchor);
    client.open("second");
    client.open("first");
    await flush();
    expect(client.snapshot.scrollPosition).toEqual(anchor);
    const sub = node.logSubs.findLast((s) => !s.closed && s.name === transcriptLog("first"))!;
    const revision = client.snapshot.transcriptRevision;
    sub.handler.entries(2n, [encodeItem(agentItem("delta"))], true);
    expect(client.snapshot.scrollPosition).toEqual(anchor);
    expect(client.snapshot.transcriptRevision).toBe(revision);
    sub.handler.reset?.(300n, new Uint8Array([1]));
    sub.handler.entries(300n, [encodeItem(agentItem("replacement"))], true);
    expect(client.snapshot.items.map((item) => item.id)).toEqual(["replacement"]);
    expect(client.snapshot.scrollPosition).toBe(undefined);
    expect(client.snapshot.transcriptRevision).not.toBe(revision);

    // A rewrite may start with an empty batch and deliver new rows later.
    client.setScrollPosition(node.keyHex, "first", { ...anchor, id: "replacement" });
    client.open("first");
    expect(client.snapshot.scrollPosition?.atEnd).toBe(false);
    sub.handler.reset?.(0n, new Uint8Array([2]));
    sub.handler.entries(0n, [], true);
    expect(client.snapshot.scrollPosition).toBe(undefined);
    sub.handler.entries(0n, [encodeItem(agentItem("after-rewrite"))], true);
    expect(client.snapshot.items.map((item) => item.id)).toEqual(["after-rewrite"]);
    expect(client.snapshot.scrollPosition).toBe(undefined);
  } finally {
    await client.close();
    harness.restore();
  }
});

test("a reader in a later reset batch keeps the offset across a cache round trip", async () => {
  const node = new SwitchTestNode(19, "studio");
  node.addSession("first", "First", [userItem("reading"), agentItem("answer")]);
  node.addSession("other", "Other", []);
  const harness = installNodes([node]);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();
    client.open("first");
    await flush();
    const anchor = { atEnd: false as const, id: "reading", offset: 31 };
    client.setScrollPosition(node.keyHex, "first", anchor);
    client.open("first");
    const sub = node.logSubs.findLast((s) => !s.closed && s.name === transcriptLog("first"))!;
    const live = node.logSubs.findLast((s) => !s.closed && s.name === liveLog("first"))!;
    const revision = client.snapshot.transcriptRevision;
    expect(client.replyHistoryReady).toBe(true);
    sub.handler.reset?.(20n, new Uint8Array([1]));
    expect(client.snapshot.replyHistoryReady).toBe(false);
    live.handler.entries(0n, [], true);
    expect(client.snapshot.transcriptRevision).toBe(revision);
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["reading", "answer"]);
    sub.handler.entries(20n, [encodeItem(userItem("early"))], false);
    await flush();
    expect(client.snapshot.transcriptRevision).toBe(revision);
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["reading", "answer"]);
    expect(client.snapshot.scrollPosition).toEqual(anchor);
    expect(client.replyHistoryReady).toBe(false);
    sub.handler.entries(21n, [encodeItem(userItem("reading")), encodeItem(agentItem("end"))], true);
    expect(client.snapshot.replyHistoryReady).toBe(true);

    // A reused connection can deliver history first, without resetting either log.
    node.setState("waiting");
    await flush();
    node.setState("connected");
    await flush();
    sub.handler.entries(23n, [], true);
    expect(client.snapshot.replyHistoryReady).toBe(false);
    live.handler.entries(0n, [], true);
    expect(client.replyHistoryReady).toBe(true);
    expect(client.snapshot.transcriptRevision).not.toBe(revision);
    expect(client.snapshot.items.map((i) => i.id)).toEqual(["early", "reading", "end"]);
    expect(client.snapshot.scrollPosition).toEqual(anchor);
    client.open("other");
    client.open("first");
    expect(client.snapshot.scrollPosition).toEqual(anchor);
  } finally {
    await client.close();
    harness.restore();
  }
});
