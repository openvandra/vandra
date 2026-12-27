import { create, toBinary } from "@bufbuild/protobuf";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { type CommandOutcome, type Remote, State } from "@openvandra/keywire/state";
import { newId, SessionSchema, SessionState } from "@vandra/app";
import { expect, test } from "nsh/test";
import { NativeClient } from "./client.ts";
import { Decoding } from "./decoding.ts";
import { hex } from "./outbox.ts";
import { toldMirror, toldOn } from "./told-mirror.ts";

const row = (id: string, text = id) => ({ id, data: new TextEncoder().encode(text) });

function followed(rows: { id: string; data: Uint8Array }[]) {
  const source = toldMirror(rows);
  const told: { text: string }[][] = [];
  let decoded = 0;
  let together = 0;
  const decoding = new Decoding((tell) => {
    together++;
    tell();
  });
  const held = decoding.follow(
    { mirror: source.open } as Remote,
    "synthetic",
    (data) => {
      decoded++;
      return { text: new TextDecoder().decode(data) };
    },
    ({ list }) => told.push(list),
  );
  return { ...source, held, told, decoded: () => decoded, together: () => together, decoding };
}

test("only a row that changed is decoded again, and the others stay the same objects", async () => {
  const rows = followed([row("a"), row("b"), row("c")]);
  await toldOn();
  expect(rows.decoded()).toBe(3);
  const [a, b, c] = rows.held.list;
  rows.say([row("b", "again")]);
  rows.say([row("b", "once more")]);
  await toldOn();
  // Both changes came within a frame: one decoding, told of once.
  expect(rows.decoded()).toBe(4);
  expect(rows.told).toHaveLength(2);
  expect(rows.told[1]!.map((value) => value.text)).toEqual(["a", "once more", "c"]);
  expect(rows.told[1]![0] === a && rows.told[1]![2] === c).toBe(true);
  expect(rows.told[1]![1] === b).toBe(false);
  // What was told of before is left as it was.
  expect(rows.told[0]!.map((value) => value.text)).toEqual(["a", "b", "c"]);
});

test("a removed row is gone, also when it was still to be decoded", async () => {
  const rows = followed([row("a"), row("b")]);
  await toldOn();
  rows.say([row("c")]);
  rows.say([], ["c", "a"]);
  await toldOn();
  expect(rows.held.list.map((value) => value.text)).toEqual(["b"]);
  expect([...rows.held.entries.keys()]).toEqual(["b"]);
});

test("many rows are decoded in turns the app can answer between, and told of when all are there", async () => {
  const source = toldMirror(Array.from({ length: 60 }, (_, i) => row(String(i))));
  const lengths: number[] = [];
  let longest = 0;
  let last = performance.now();
  const beat = setInterval(() => {
    longest = Math.max(longest, performance.now() - last);
    last = performance.now();
  }, 1);
  new Decoding().follow(
    { mirror: source.open } as Remote,
    "synthetic",
    () => {
      const until = performance.now() + 2;
      while (performance.now() < until);
      return {};
    },
    ({ list }) => lengths.push(list.length),
  );
  for (let i = 0; i < 100 && !lengths.length; i++) await toldOn();
  clearInterval(beat);
  expect(lengths).toEqual([60]);
  // All at once it would be 120 milliseconds.
  expect(longest).toBeLessThan(80);
});

test("rows that are closed tell of nothing more and clear synced, entries and list", async () => {
  const before = followed([row("a")]);
  await Promise.resolve();
  before.held.close();
  before.say([row("b")]);
  await toldOn();
  expect(before.told).toEqual([]);
  expect(before.held.synced).toBe(false);
  expect(before.held.entries.size).toBe(0);
  expect(before.held.list).toEqual([]);
  expect(before.mirror.closed).toBe(true);

  const synced = followed([row("a")]);
  await toldOn();
  const published = synced.told[0]!;
  expect(synced.held.synced).toBe(true);
  synced.held.close();
  expect(synced.held.synced).toBe(false);
  expect(synced.held.entries.size).toBe(0);
  expect(synced.held.list).toEqual([]);
  // Previously published snapshot array is untouched by close().
  expect(published.map((value) => value.text)).toEqual(["a"]);
  synced.say([row("b")]);
  await toldOn();
  expect(synced.told).toHaveLength(1);
});

test("same-id remove and upsert in one batch keeps the new row", async () => {
  const rows = followed([row("a", "old")]);
  await toldOn();
  rows.say([row("a", "fresh")], ["a"]);
  await toldOn();
  expect(rows.held.list.map((value) => value.text)).toEqual(["fresh"]);
  expect(rows.held.synced).toBe(true);
});

for (const [where, batch] of [
  ["first", [row("bad", "corrupt"), row("ok1", "one"), row("ok2", "two")]],
  ["middle", [row("ok1", "one"), row("bad", "corrupt"), row("ok2", "two")]],
  ["last", [row("ok1", "one"), row("ok2", "two"), row("bad", "corrupt")]],
] as const)
  test(`a corrupt row (${where} in batch) reports an error, keeps synced and sibling rows, and recovers on retry or removal`, async () => {
    const source = toldMirror([row("bad", "previous")]);
    const errors: [string, boolean][] = [];
    const recovered: boolean[] = [];
    const decoding = new Decoding(
      (tell) => tell(),
      (error, background) =>
        errors.push([error instanceof Error ? error.message : String(error), background]),
      (background) => recovered.push(background),
    );
    const held = decoding.follow(
      { mirror: source.open } as Remote,
      "synthetic",
      (data) => {
        const text = new TextDecoder().decode(data);
        if (text === "corrupt") throw new Error("Synthetic corrupt row");
        return { text };
      },
      () => {},
    );
    await toldOn();
    expect(held.synced).toBe(true);
    expect(held.entries.get("bad")?.text).toBe("previous");

    // Batch containing a corrupt row at start/middle/end: error reported,
    // prior content preserved, row marked failed, synced stays mirror.synced, sibling rows decoded.
    source.say([...batch]);
    await toldOn();
    expect(errors).toEqual([["Synthetic corrupt row", false]]);
    expect(recovered).toEqual([]);
    expect(held.synced).toBe(true);
    expect(held.failed.has("bad")).toBe(true);
    expect(held.entries.get("bad")?.text).toBe("previous");
    expect(held.entries.get("ok1")?.text).toBe("one");
    expect(held.entries.get("ok2")?.text).toBe("two");

    // Subsequent batch with other rows still decodes cleanly while failure remains tracked.
    source.say([row("ok3", "three")]);
    await toldOn();
    expect(held.entries.get("ok3")?.text).toBe("three");
    expect(recovered).toEqual([]);

    // Subsequent batch with valid bytes for the failed row retries and signals recovery.
    source.say([row("bad", "recovered")]);
    await toldOn();
    expect(held.entries.get("bad")?.text).toBe("recovered");
    expect(held.failed.size).toBe(0);
    expect(held.synced).toBe(true);
    expect(recovered).toEqual([false]);

    // Failing again and then removing the corrupt row also signals recovery.
    source.say([row("bad", "corrupt")]);
    await toldOn();
    expect(held.failed.has("bad")).toBe(true);
    source.say([], ["bad"]);
    await toldOn();
    expect(held.failed.size).toBe(0);
    expect(recovered).toEqual([false, false]);
  });

test("background decoder tags errors and recovery separately from primary", async () => {
  const source = toldMirror([]);
  const errors: boolean[] = [];
  const recovered: boolean[] = [];
  const decoding = new Decoding(
    (tell) => tell(),
    (_error, background) => errors.push(background),
    (background) => recovered.push(background),
  );
  decoding.background().follow(
    { mirror: source.open } as Remote,
    "synthetic",
    (data) => {
      if (new TextDecoder().decode(data) === "corrupt") throw new Error("Peer corrupt row");
      return {};
    },
    () => {},
  );
  await toldOn();
  source.say([row("peer", "corrupt")]);
  await toldOn();
  expect(errors).toEqual([true]);
  expect(recovered).toEqual([]);
  source.say([], ["peer"]);
  await toldOn();
  expect(recovered).toEqual([true]);
});

test("DecodedRows.synced drops immediately on resync and settled() waits for multi-turn decoding", async () => {
  const source = toldMirror([row("initial")]);
  const decoding = new Decoding();
  let slow = false;
  const held = decoding.follow(
    { mirror: source.open } as Remote,
    "synthetic",
    (data) => {
      if (slow) {
        const until = performance.now() + 2;
        while (performance.now() < until);
      }
      return { text: new TextDecoder().decode(data) };
    },
    () => {},
  );
  await toldOn();
  expect(held.synced).toBe(true);
  // Already settled: resolves immediately without waiting for another turn.
  await held.settled(5);

  // Resync begins: mirror.synced drops to false -> synced drops immediately.
  source.mirror.synced = false;
  expect(held.synced).toBe(false);
  source.say([]);

  // Mirror finishes receiving a large batch (synced flips back true) while
  // decoding takes multiple 8ms turns (~120ms total).
  slow = true;
  source.mirror.synced = true;
  source.say(Array.from({ length: 60 }, (_, i) => row(`r${i}`)));
  expect(held.synced).toBe(false);
  await expect(held.settled(25)).rejects.toThrow("settle");

  // Waiting with enough budget resolves only after all 60 rows finish decoding.
  await held.settled(2_000);
  expect(held.synced).toBe(true);
  expect(held.entries.size).toBe(61);
  held.close();
});

test("archiveSession settles latest decoded sessions, handles ongoing updates, and aborts on node switch", async () => {
  const openState = State.open;
  const openKept = KeptDevice.open;
  const parentId = newId();
  const childId = newId();
  const churnId = newId();
  const parentUri = `vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/fausukzmfuxc6mbrgiztinjwg4/sessions/${parentId}`;
  const sessionRow = (id: string, title = "", parent = "") => ({
    id,
    version: 1n,
    data: toBinary(
      SessionSchema,
      create(SessionSchema, { id, title, parent, state: SessionState.IDLE }),
    ),
    deleted: false,
  });

  type NodeHarness = {
    key: Uint8Array;
    sent: string[];
    synced: boolean;
    onSessions?: (changes: {
      upserted: ReturnType<typeof sessionRow>[];
      removed: string[];
    }) => void;
    watchers: Set<(state: string) => void>;
    remote: Remote;
  };
  const makeNode = (fill: number): NodeHarness => {
    const key = new Uint8Array(32).fill(fill);
    const harness: NodeHarness = {
      key,
      sent: [],
      synced: false,
      watchers: new Set(),
      remote: undefined as unknown as Remote,
    };
    harness.remote = {
      watch: (f: (state: string) => void) => {
        harness.watchers.add(f);
        f("connected");
        return () => {
          harness.watchers.delete(f);
        };
      },
      watchPending: () => () => {},
      mirror: (
        collection: string,
        onChange?: (changes: {
          upserted: ReturnType<typeof sessionRow>[];
          removed: string[];
        }) => void,
      ) => {
        if (collection === "sessions") harness.onSessions = onChange;
        return {
          get synced() {
            return collection === "sessions" ? harness.synced : true;
          },
          size: 0,
          get: () => undefined,
          close() {},
          rows: () => [],
        };
      },
      query: () => Promise.resolve(new Uint8Array()),
      command: async (name: string): Promise<CommandOutcome> => {
        harness.sent.push(name);
        return { accepted: true, result: new Uint8Array() };
      },
      openChannel: async () => {},
      close() {},
    } as unknown as Remote;
    return harness;
  };

  const nodeA = makeNode(31);
  const nodeB = makeNode(32);
  const fakeDevice = {
    node: nodeA.key,
    network: new Uint8Array(32).fill(33),
    url: undefined,
    keypair: { publicKey: new Uint8Array(32).fill(34) },
    roster: {
      owners: () => [
        {
          noiseKey: nodeA.key,
          nodeId: new Uint8Array(32).fill(35),
          name: "Node A",
          meta: new TextEncoder().encode("linux"),
          relays: [],
          conflict: false,
        },
        {
          noiseKey: nodeB.key,
          nodeId: new Uint8Array(32).fill(36),
          name: "Node B",
          meta: new TextEncoder().encode("linux"),
          relays: [],
          conflict: false,
        },
      ],
      admitted: (k: Uint8Array) => ({ name: hex(k) === hex(nodeA.key) ? "Node A" : "Node B" }),
      networkName: () => "Synthetic",
    },
    watchRoster: () => () => {},
    client: () => ({
      watch: () => () => {},
      connect: async () => {},
      close: () => {},
    }),
  };

  const client = new NativeClient(memoryDeviceStore());
  try {
    Object.assign(KeptDevice, { open: async () => fakeDevice });
    Object.assign(State, {
      open: async () => ({
        extension: () => ({}),
        node: (k: Uint8Array) => (hex(k) === hex(nodeB.key) ? nodeB.remote : nodeA.remote),
        close: async () => {},
      }),
    });
    await client.restore();

    // 1. Single-batch full sync: archiveSession succeeds immediately.
    nodeA.synced = true;
    nodeA.onSessions?.({ upserted: [sessionRow(parentId)], removed: [] });
    await toldOn();
    expect(client.snapshot.sessionsReady).toBe(true);
    await client.archiveSession(parentId);
    expect(nodeA.sent).toEqual(["session.archive"]);
    nodeA.sent.length = 0;

    // 2. Resync (true -> false -> true) with pending undecoded batch where a
    //    child arrives in the final batch: archiveSession must NOT send before
    //    decoding finishes, then refuses once the child is decoded.
    nodeA.synced = false;
    nodeA.onSessions?.({ upserted: [], removed: [] });
    nodeA.synced = true;
    nodeA.onSessions?.({
      upserted: [sessionRow(parentId), sessionRow(childId, "child", parentUri)],
      removed: [],
    });
    // Still inside the 16ms decode window: archiveSession waits for tell(),
    // sees the newly decoded child, and refuses without sending.
    await expect(client.archiveSession(parentId)).rejects.toThrow("child conversations");
    expect(nodeA.sent).toEqual([]);

    // Remove the child and settle again.
    nodeA.onSessions?.({ upserted: [], removed: [childId] });
    await toldOn();

    // 3. Normal ongoing session updates (continuous churn) must NOT cause
    //    spurious archive refusals: archive waits for the next tell and succeeds.
    let tick = 0;
    const churn = setInterval(() => {
      tick++;
      nodeA.onSessions?.({ upserted: [sessionRow(churnId, `msg-${tick}`)], removed: [] });
    }, 8);
    try {
      nodeA.onSessions?.({ upserted: [sessionRow(churnId, "start")], removed: [] });
      await client.archiveSession(parentId);
      expect(nodeA.sent).toEqual(["session.archive"]);
      nodeA.sent.length = 0;
    } finally {
      clearInterval(churn);
    }
    await toldOn();

    // 4. Resync true -> false -> true, pending decode interrupted by disconnect:
    //    archiveSession refuses and sends nothing.
    nodeA.synced = false;
    nodeA.onSessions?.({ upserted: [], removed: [] });
    nodeA.synced = true;
    nodeA.onSessions?.({ upserted: [sessionRow(parentId)], removed: [] });
    const pendingDisconnect = client.archiveSession(parentId);
    for (const watcher of [...nodeA.watchers]) watcher("waiting");
    await expect(pendingDisconnect).rejects.toThrow("still syncing");
    expect(nodeA.sent).toEqual([]);
    for (const watcher of [...nodeA.watchers]) watcher("connected");
    await toldOn();

    // 5. Waiting for sync while switching Nodes cancels archive and sends nothing
    //    to either the old or the new Node.
    nodeA.synced = false;
    nodeA.onSessions?.({ upserted: [], removed: [] });
    const pendingSwitch = client.archiveSession(parentId);
    await client.selectNode(hex(nodeB.key));
    nodeB.synced = true;
    nodeB.onSessions?.({ upserted: [sessionRow(parentId)], removed: [] });
    await expect(pendingSwitch).rejects.toThrow("still syncing");
    await toldOn();
    expect(nodeA.sent).toEqual([]);
    expect(nodeB.sent).toEqual([]);
  } finally {
    try {
      await client.close();
    } finally {
      Object.assign(State, { open: openState });
      Object.assign(KeptDevice, { open: openKept });
    }
  }
});
