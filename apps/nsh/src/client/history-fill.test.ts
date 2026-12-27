import { create, toBinary } from "@bufbuild/protobuf";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { type LogRange, type Remote, State } from "@openvandra/keywire/state";
import {
  AGENTS,
  AgentSchema,
  ItemSchema,
  SESSIONS,
  SessionSchema,
  SessionState,
  SharedSchema,
  SharedSessionSchema,
  ShareLevel,
  TurnSchema,
  transcriptLog,
  turnsCollection,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { shareId } from "../../../web/src/sessions/guestModel.ts";
import { NativeClient } from "./client.ts";
import { NativeGuest } from "./guest.ts";
import { decideHistoryFill, itemStartsTurn, startsAtTurnBoundary } from "./history-fill.ts";
import { hex } from "./outbox.ts";
import { Transcript } from "./transcript.ts";

const userItem = (id: string, text = id, attachedTo = "") =>
  create(ItemSchema, { id, kind: { case: "user", value: { text, attachedTo } } });
const agentItem = (id: string, text = id) =>
  create(ItemSchema, { id, kind: { case: "agent", value: { text } } });
const toolCallItem = (id: string, callId = id) =>
  create(ItemSchema, { id, kind: { case: "toolCall", value: { callId, tool: "bash" } } });
const compactionItem = (id: string) =>
  create(ItemSchema, { id, kind: { case: "compaction", value: { summary: "compacted" } } });
const encode = (item: ReturnType<typeof agentItem>) => toBinary(ItemSchema, item);

type FakeLogEntry = {
  epoch: Uint8Array;
  entries: Uint8Array[];
};

function makeFakeRemote(logs: Map<string, FakeLogEntry>) {
  const watchers = new Set<(state: string) => void>();
  let state: "connected" | "waiting" | "closed" = "connected";
  const collections = new Map<
    string,
    Map<string, { id: string; version: bigint; data: Uint8Array; deleted: boolean }>
  >();
  let seq = 1n;
  let readHandler:
    | ((name: string, epoch: Uint8Array, before: bigint, limit: number) => Promise<LogRange>)
    | undefined;
  const reads: { name: string; before: bigint; limit: number }[] = [];

  const put = (collection: string, id: string, data: Uint8Array) => {
    let col = collections.get(collection);
    if (!col) {
      col = new Map();
      collections.set(collection, col);
    }
    col.set(id, { id, version: seq++, data, deleted: false });
  };

  const setState = (next: "connected" | "waiting" | "closed") => {
    state = next;
    for (const fn of [...watchers]) fn(next);
  };

  const remote = {
    get state() {
      return state;
    },
    watch(fn: (s: string) => void) {
      watchers.add(fn);
      fn(state);
      return () => {
        watchers.delete(fn);
      };
    },
    watchPending() {
      return () => {};
    },
    mirror(
      collection: string,
      onChange?: (changes: {
        upserted: { id: string; version: bigint; data: Uint8Array; deleted: boolean }[];
        removed: string[];
      }) => void,
    ) {
      const rows = new Map(collections.get(collection) ?? []);
      let synced = false;
      let closed = false;
      const mirror = {
        get synced() {
          return synced;
        },
        get live() {
          return synced;
        },
        get size() {
          return rows.size;
        },
        get(id: string) {
          return rows.get(id);
        },
        rows() {
          return rows.values();
        },
        copy() {
          return undefined;
        },
        close() {
          closed = true;
        },
      };
      queueMicrotask(() => {
        if (closed) return;
        synced = true;
        onChange?.({ upserted: [...rows.values()], removed: [] });
      });
      return mirror;
    },
    log(
      name: string,
      handler: {
        reset?: (offset: bigint, epoch: Uint8Array) => void;
        entries: (offset: bigint, entries: Uint8Array[], synced: boolean) => void;
      },
      opts?: { tail?: number },
    ) {
      let closed = false;
      queueMicrotask(() => {
        if (closed) return;
        const log = logs.get(name);
        if (!log) {
          handler.reset?.(0n, new Uint8Array([1]));
          handler.entries(0n, [], true);
          return;
        }
        const tail = opts?.tail ?? 100;
        const start = Math.max(0, log.entries.length - tail);
        handler.reset?.(BigInt(start), log.epoch);
        handler.entries(BigInt(start), log.entries.slice(start), true);
      });
      return {
        close() {
          closed = true;
        },
      };
    },
    async readLog(
      name: string,
      epoch: Uint8Array,
      before: bigint,
      limit: number,
    ): Promise<LogRange> {
      reads.push({ name, before, limit });
      if (readHandler) return readHandler(name, epoch, before, limit);
      const log = logs.get(name);
      if (!log) return { epoch, offset: 0n, entries: [] };
      const end = Number(before);
      const start = Math.max(0, end - limit);
      return {
        epoch: log.epoch,
        offset: BigInt(start),
        entries: log.entries.slice(start, end),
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
      setState("closed");
    },
  } as unknown as Remote;

  return {
    remote,
    put,
    reads,
    setState,
    setReadHandler(fn: typeof readHandler) {
      readHandler = fn;
    },
  };
}

const flush = () => new Promise<void>((resolve) => setTimeout(resolve, 20));

test("itemStartsTurn recognizes user, compaction, and woken turns while ignoring steers and wrong epochs", () => {
  const epoch = new Uint8Array([1, 2]);
  const otherEpoch = new Uint8Array([9, 9]);
  const woken = create(TurnSchema, { id: "t-woken", woken: true, epoch, start: 50n, end: 120n });
  const rewound = create(TurnSchema, {
    id: "t-rewound",
    woken: true,
    rewound: true,
    epoch,
    start: 60n,
  });
  const wrongEpoch = create(TurnSchema, {
    id: "t-other",
    woken: true,
    epoch: otherEpoch,
    start: 70n,
  });
  const turns = [woken, rewound, wrongEpoch];

  expect(itemStartsTurn(userItem("u1"), 10n, turns, epoch)).toBe(true);
  expect(itemStartsTurn(userItem("steer", "follow up", "call-1"), 11n, turns, epoch)).toBe(false);
  expect(itemStartsTurn(compactionItem("c1"), 12n, turns, epoch)).toBe(true);
  expect(itemStartsTurn(toolCallItem("tc50"), 50n, turns, epoch)).toBe(true);
  expect(itemStartsTurn(toolCallItem("tc51"), 51n, turns, epoch)).toBe(false);
  expect(itemStartsTurn(toolCallItem("tc60"), 60n, turns, epoch)).toBe(false);
  expect(itemStartsTurn(toolCallItem("tc70"), 70n, turns, epoch)).toBe(false);

  expect(
    startsAtTurnBoundary(
      [toolCallItem("tc50"), agentItem("a51")],
      new Map([
        ["tc50", 50n],
        ["a51", 51n],
      ]),
      50n,
      turns,
      epoch,
    ),
  ).toBe(true);
  expect(
    startsAtTurnBoundary([toolCallItem("tc51")], new Map([["tc51", 51n]]), 51n, turns, epoch),
  ).toBe(false);
});

test("decideHistoryFill enforces turn boundary, viewport fill, and stop guards", () => {
  const base = {
    catchingUp: false,
    connected: true,
    moreHistory: true,
    loadingHistory: false,
    historyLimited: false,
    turnsReady: true,
    inFlight: false,
    autoStopped: false,
    atTurnBoundary: true,
    underfilled: true,
  };
  expect(decideHistoryFill(base)).toBe(true);
  expect(decideHistoryFill({ ...base, atTurnBoundary: false, underfilled: false })).toBe(true);
  expect(decideHistoryFill({ ...base, underfilled: false })).toBe(false);
  expect(decideHistoryFill({ ...base, catchingUp: true })).toBe(false);
  expect(decideHistoryFill({ ...base, connected: false })).toBe(false);
  expect(decideHistoryFill({ ...base, moreHistory: false })).toBe(false);
  expect(decideHistoryFill({ ...base, loadingHistory: true })).toBe(false);
  expect(decideHistoryFill({ ...base, historyLimited: true })).toBe(false);
  expect(decideHistoryFill({ ...base, turnsReady: false })).toBe(false);
  expect(decideHistoryFill({ ...base, inFlight: true })).toBe(false);
  expect(decideHistoryFill({ ...base, autoStopped: true })).toBe(false);
});

test("Transcript.earlier aligns to turn boundary, cancels cleanly on reset, and stops at 1000 items", async () => {
  const epoch = new Uint8Array([3]);
  const history = new Transcript();
  history.reset(150n, epoch);
  history.append(150n, [encode(agentItem("a150"))]);

  // Page 50..149 has a partial earlier turn in 50..119 and a user message at 120.
  const page = Array.from({ length: 100 }, (_, i) =>
    i === 70 ? encode(userItem("u120")) : encode(toolCallItem(`tc${50 + i}`)),
  );
  const loaded = await history.earlier(
    async () => ({ epoch, offset: 50n, entries: page }),
    (item) => item.kind.case === "user",
  );
  expect(loaded).toBe(true);
  expect(history.base).toBe(120n);
  expect(history.items([])[0].id).toBe("u120");

  // Resetting mid-load clears loading immediately and ignores the stale completion.
  let releaseOld!: () => void;
  const stale = history.earlier(async () => {
    await new Promise<void>((resolve) => {
      releaseOld = resolve;
    });
    return {
      epoch,
      offset: 20n,
      entries: Array.from({ length: 100 }, (_, i) => encode(agentItem(`old-${i}`))),
    };
  });
  expect(history.loading).toBe(true);
  history.reset(200n, new Uint8Array([4]));
  expect(history.loading).toBe(false);

  let releaseNew!: () => void;
  const fresh = history.earlier(async () => {
    await new Promise<void>((resolve) => {
      releaseNew = resolve;
    });
    return {
      epoch: new Uint8Array([4]),
      offset: 199n,
      entries: [encode(userItem("fresh-u"))],
    };
  });
  expect(history.loading).toBe(true);
  releaseOld();
  expect(await stale).toBe(false);
  expect(history.loading).toBe(true);
  releaseNew();
  expect(await fresh).toBe(true);
  expect(history.loading).toBe(false);
  expect(history.items([]).map((item) => item.id)).toEqual(["fresh-u"]);

  // Hitting MAX_ITEMS (1000) sets limited=true and more=false.
  history.reset(1100n, epoch);
  history.append(
    1100n,
    Array.from({ length: 100 }, (_, i) => encode(toolCallItem(`tail-${i}`))),
  );
  for (let p = 0; p < 9; p++) {
    const ok = await history.earlier(async (_ep, before, limit) => {
      const start = before - BigInt(limit);
      return {
        epoch,
        offset: start,
        entries: Array.from({ length: limit }, (_, i) => encode(toolCallItem(`p${p}-${i}`))),
      };
    });
    expect(ok).toBe(true);
  }
  expect(history.items([]).length).toBe(1000);
  expect(history.more).toBe(true);
  const capped = await history.earlier(async (_ep, before, limit) => ({
    epoch,
    offset: before - BigInt(limit),
    entries: Array.from({ length: limit }, (_, i) => encode(toolCallItem(`extra-${i}`))),
  }));
  expect(capped).toBe(false);
  expect(history.limited).toBe(true);
  expect(history.more).toBe(false);
});

test("NativeClient.loadEarlier isolates session switches and disconnects mid-load", async () => {
  const epoch1 = new Uint8Array([11]);
  const epoch2 = new Uint8Array([22]);
  const makeEntries = (prefix: string) => [
    encode(userItem(`${prefix}-u`)),
    ...Array.from({ length: 120 }, (_, i) => encode(toolCallItem(`${prefix}-tc-${i}`))),
    encode(agentItem(`${prefix}-a`)),
  ];
  const logs = new Map<string, FakeLogEntry>([
    [transcriptLog("s1"), { epoch: epoch1, entries: makeEntries("s1") }],
    [transcriptLog("s2"), { epoch: epoch2, entries: makeEntries("s2") }],
  ]);
  const fake = makeFakeRemote(logs);
  fake.put(
    AGENTS,
    "fake",
    toBinary(AgentSchema, create(AgentSchema, { id: "fake", name: "Fake" })),
  );
  fake.put(
    SESSIONS,
    "s1",
    toBinary(
      SessionSchema,
      create(SessionSchema, { id: "s1", agent: "fake", state: SessionState.IDLE }),
    ),
  );
  fake.put(
    SESSIONS,
    "s2",
    toBinary(
      SessionSchema,
      create(SessionSchema, { id: "s2", agent: "fake", state: SessionState.IDLE }),
    ),
  );
  fake.put(
    turnsCollection("s1"),
    "t1",
    toBinary(TurnSchema, create(TurnSchema, { id: "t1", epoch: epoch1, start: 0n })),
  );
  fake.put(
    turnsCollection("s2"),
    "t2",
    toBinary(TurnSchema, create(TurnSchema, { id: "t2", epoch: epoch2, start: 0n })),
  );

  const store = memoryDeviceStore();
  const key = new Uint8Array(32).fill(7);
  const keyHex = hex(key);
  const nodeId = new Uint8Array(32).fill(8);
  const origOpen = KeptDevice.open;
  const origStateOpen = State.open;
  Object.assign(KeptDevice, {
    open: async () => ({
      network: new Uint8Array(32).fill(1),
      node: key,
      url: undefined,
      keypair: { publicKey: new Uint8Array(32).fill(2) },
      roster: {
        owners: () => [
          {
            noiseKey: key,
            nodeId,
            name: "Node",
            meta: new TextEncoder().encode("macos"),
            relays: [],
            conflict: false,
          },
        ],
        admitted: (k: Uint8Array) => (hex(k) === keyHex ? { name: "Node" } : undefined),
        networkName: () => "Net",
      },
      watchRoster: () => () => {},
      client: () => ({
        watch: (fn: (peers: unknown[]) => void) => {
          fn([{ key, rtt: 10 }]);
          return () => {};
        },
        connect: async () => {},
        close: () => {},
      }),
    }),
  });
  Object.assign(State, {
    open: async () => ({
      extension: () => ({}),
      node: () => fake.remote,
      close: async () => {},
    }),
  });

  const client = new NativeClient(store);
  try {
    await client.restore();
    await flush();
    client.open("s1");
    await flush();
    expect(client.snapshot.moreHistory).toBe(true);
    expect(client.snapshot.turnsReady).toBe(true);

    let rejectS1!: (err: Error) => void;
    fake.setReadHandler(async (name, _epoch, before, limit) => {
      if (name === transcriptLog("s1")) {
        await new Promise<void>((_, reject) => {
          rejectS1 = reject;
        });
      }
      const log = logs.get(name)!;
      const end = Number(before);
      const start = Math.max(0, end - limit);
      return { epoch: log.epoch, offset: BigInt(start), entries: log.entries.slice(start, end) };
    });

    const p1 = client.loadEarlier();
    // Second concurrent call is ignored (single in-flight).
    const concurrent = await client.loadEarlier();
    expect(concurrent).toBe(false);
    expect(client.snapshot.loadingHistory).toBe(true);

    // Switch to s2 mid-load; s2 immediately loads its own history.
    client.open("s2");
    await flush();
    expect(client.snapshot.loadingHistory).toBe(false);
    expect(await client.loadEarlier()).toBe(true);
    expect(client.snapshot.items[0].id).toBe("s2-u");

    // Stale s1 failure does not leak error or state into s2.
    rejectS1(new Error("stale s1 failure"));
    expect(await p1).toBe(false);
    expect(client.snapshot.selected).toBe("s2");
    expect(client.snapshot.error).toBe("");
    expect(client.snapshot.items[0].id).toBe("s2-u");

    // Disconnect mid-load clears loadingHistory and ignores late settlement.
    client.open("s1");
    await flush();
    let resolveLate!: () => void;
    fake.setReadHandler(async (_name, _ep, before, limit) => {
      await new Promise<void>((resolve) => {
        resolveLate = resolve;
      });
      const log = logs.get(transcriptLog("s1"))!;
      const end = Number(before);
      const start = Math.max(0, end - limit);
      return { epoch: log.epoch, offset: BigInt(start), entries: log.entries.slice(start, end) };
    });
    const pending = client.loadEarlier();
    expect(client.snapshot.loadingHistory).toBe(true);
    fake.setState("waiting");
    await flush();
    expect(client.snapshot.connected).toBe(false);
    expect(client.snapshot.loadingHistory).toBe(false);
    resolveLate();
    expect(await pending).toBe(false);
    expect(client.snapshot.transcriptBase).toBe(22n);
  } finally {
    await client.close();
    KeptDevice.open = origOpen;
    State.open = origStateOpen;
  }
});

test("NativeGuest.earlier loads earlier history with turn alignment and stops on disconnect", async () => {
  const shared = create(SharedSchema, {
    id: new Uint8Array([1, 2, 3, 4]),
    share: new Uint8Array([5]),
    reach: { network: new Uint8Array(32).fill(1), nodeKey: new Uint8Array(32).fill(2) },
    grant: { title: "Shared build", sharer: "sam", level: ShareLevel.VIEW, expiresMs: 0n },
  });
  const sid = shareId(shared.id);
  const epoch = new Uint8Array([9]);
  const entries = [
    encode(userItem("guest-u")),
    ...Array.from({ length: 120 }, (_, i) => encode(toolCallItem(`guest-tc-${i}`))),
    encode(agentItem("guest-a")),
  ];
  const logs = new Map<string, FakeLogEntry>([[`share/${sid}/transcript`, { epoch, entries }]]);
  const fake = makeFakeRemote(logs);
  fake.put(
    `share/${sid}`,
    "session",
    toBinary(
      SharedSessionSchema,
      create(SharedSessionSchema, {
        title: "Shared build",
        sharer: "sam",
        level: ShareLevel.VIEW,
        expiresMs: 0n,
      }),
    ),
  );
  const origStateOpen = State.open;
  State.open = (async () =>
    ({
      guest: () => fake.remote,
      close: async () => {},
    }) as never) as typeof State.open;

  const guest = new NativeGuest(shared, {
    keypair: { publicKey: new Uint8Array(32).fill(3) } as never,
  });
  try {
    await flush();
    expect(guest.connected).toBe(true);
    expect(guest.syncing).toBe(false);
    expect(guest.turnsReady).toBe(true);
    expect(guest.transcript.more).toBe(true);
    expect(guest.items[0].id).not.toBe("guest-u");

    expect(await guest.earlier()).toBe(true);
    expect(guest.items[0].id).toBe("guest-u");
    expect(guest.transcript.more).toBe(false);
  } finally {
    guest.close();
    State.open = origStateOpen;
  }
});
