import { create, toBinary } from "@bufbuild/protobuf";
import { BinaryReader, BinaryWriter, WireType } from "@bufbuild/protobuf/wire";
import type { ExtensionLink } from "@openvandra/keywire";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { State } from "@openvandra/keywire/state";
import { decodeHourUsage, HourUsageSchema, USAGE_HOURS } from "@vandra/app";
import { expect, test } from "nsh/test";
import { SyntheticNetwork } from "../synthetic-network.ts";
import { NativeClient } from "./client.ts";
import { Decoding } from "./decoding.ts";
import { nativeStateOptions } from "./state-options.ts";
import { toldOn } from "./told-mirror.ts";

function frameEnvelope(field: number, body: Uint8Array, first = true): Uint8Array {
  const w = new BinaryWriter();
  if (first) w.tag(1, WireType.Varint).uint32(1);
  const payload = w.tag(field, WireType.LengthDelimited).bytes(body).finish();
  const framed = new Uint8Array(4 + payload.length);
  new DataView(framed.buffer).setUint32(0, payload.length);
  framed.set(payload, 4);
  return framed;
}

function infoResultBytes(epochByte: number): Uint8Array {
  const epoch = new Uint8Array(16).fill(epochByte);
  return new BinaryWriter()
    .tag(1, WireType.Varint)
    .uint32(1)
    .tag(2, WireType.Varint)
    .uint64(65536)
    .tag(3, WireType.LengthDelimited)
    .bytes(epoch)
    .tag(4, WireType.Varint)
    .uint64(300_000)
    .tag(5, WireType.Varint)
    .uint64(1024)
    .tag(6, WireType.Varint)
    .uint64(256)
    .tag(7, WireType.Varint)
    .uint64(512 * 1024)
    .tag(8, WireType.Varint)
    .uint64(512 * 1024)
    .tag(9, WireType.Varint)
    .uint64(1024)
    .tag(10, WireType.Varint)
    .uint64(256 * 1024)
    .tag(11, WireType.Varint)
    .uint64(64 * 1024)
    .tag(12, WireType.Varint)
    .uint64(512 * 1024)
    .tag(13, WireType.Varint)
    .uint64(512 * 1024)
    .tag(14, WireType.Varint)
    .uint64(4 * 1024 * 1024 * 1024)
    .tag(15, WireType.Varint)
    .uint64(1024 * 1024)
    .finish();
}

function failureBytes(code: string, message: string): Uint8Array {
  return new BinaryWriter()
    .tag(1, WireType.LengthDelimited)
    .string(code)
    .tag(2, WireType.LengthDelimited)
    .string(message)
    .finish();
}

function rowBatchBytes(
  epoch: Uint8Array,
  seq: bigint,
  rows: { id: string; version: bigint; data: Uint8Array }[],
  synced: boolean,
): Uint8Array {
  const w = new BinaryWriter();
  for (const r of rows) {
    const rb = new BinaryWriter()
      .tag(1, WireType.LengthDelimited)
      .string(r.id)
      .tag(2, WireType.Varint)
      .uint64(r.version)
      .tag(3, WireType.LengthDelimited)
      .bytes(r.data)
      .finish();
    w.tag(2, WireType.LengthDelimited).bytes(rb);
  }
  const cursor = new BinaryWriter()
    .tag(1, WireType.LengthDelimited)
    .bytes(epoch)
    .tag(2, WireType.Varint)
    .uint64(seq)
    .finish();
  w.tag(3, WireType.LengthDelimited).bytes(cursor);
  if (synced) w.tag(4, WireType.Varint).bool(true);
  return w.finish();
}

function decodeEnvelopeReq(frame: Uint8Array): {
  kind: "info" | "subscribe" | "other";
  name: string;
} {
  const size = new DataView(frame.buffer, frame.byteOffset, frame.byteLength).getUint32(0);
  const env = new BinaryReader(frame.subarray(4, 4 + size));
  while (env.pos < env.len) {
    const [field, wire] = env.tag();
    if (field === 2) return { kind: "info", name: "" };
    if (field === 3 && wire === WireType.LengthDelimited) {
      const sub = new BinaryReader(env.bytes());
      let name = "";
      while (sub.pos < sub.len) {
        const [f, w] = sub.tag();
        if (f === 1 && w === WireType.LengthDelimited) name = sub.string();
        else sub.skip(w);
      }
      return { kind: "subscribe", name };
    }
    env.skip(wire);
  }
  return { kind: "other", name: "" };
}

function fakeKeywireLink(
  peer: Uint8Array,
  onSubscribe: (collection: string, push: (frame: Uint8Array) => void) => void,
) {
  const ext = {
    peer,
    openStream() {
      const chunks: Uint8Array[] = [];
      let waiter: ((v: Uint8Array | null) => void) | undefined;
      let closed = false;
      let removed = false;
      const removedListeners: (() => void)[] = [];
      const markRemoved = () => {
        if (removed) return;
        removed = true;
        for (const fn of removedListeners.splice(0)) fn();
      };
      const push = (data: Uint8Array) => {
        if (closed) return;
        if (waiter) {
          const w = waiter;
          waiter = undefined;
          w(data);
        } else {
          chunks.push(data);
        }
      };
      return {
        get removed() {
          return removed;
        },
        onRemoved(fn: () => void) {
          if (removed) fn();
          else removedListeners.push(fn);
        },
        setWriteCompression() {},
        async write(data: Uint8Array) {
          const req = decodeEnvelopeReq(data);
          if (req.kind === "info") {
            push(frameEnvelope(20, infoResultBytes(1), true));
          } else if (req.kind === "subscribe") {
            onSubscribe(req.name, push);
          }
        },
        read() {
          if (chunks.length) return Promise.resolve(chunks.shift()!);
          if (closed) return Promise.resolve(null);
          return new Promise<Uint8Array | null>((resolve) => {
            waiter = resolve;
          });
        },
        closeWrite() {
          return Promise.resolve();
        },
        reset() {
          closed = true;
          markRemoved();
          if (waiter) {
            const w = waiter;
            waiter = undefined;
            w(null);
          }
        },
      };
    },
  };
  return ext as unknown as ExtensionLink;
}

const sampleHourBytes = (now = Date.now(), cost = 0.25) =>
  toBinary(
    HourUsageSchema,
    create(HourUsageSchema, {
      hourMs: BigInt(now),
      agent: "claude",
      cwd: "/work/sam/code/app",
      usage: { model: "synthetic-model", requests: 2n, cost, tokens: { input: 200n } },
    }),
  );

test("DecodedRows error guard surfaces mirror not_found and StateFull and clears its timer on sync, error, and close", async () => {
  // 1. Mirror Failure("not_found")
  const state1 = await State.open(nativeStateOptions);
  try {
    const peer = new Uint8Array(32).fill(1);
    const remote = state1.node(peer);
    remote.linked(
      fakeKeywireLink(peer, (collection, push) => {
        if (collection === USAGE_HOURS) {
          push(frameEnvelope(32, failureBytes("not_found", "no collection usage-hours"), true));
        }
      }),
    );
    for (let i = 0; i < 40 && remote.state !== "connected"; i++)
      await new Promise((r) => setTimeout(r, 10));
    expect(remote.state).toBe("connected");

    const seenErrors: string[] = [];
    const decoding = new Decoding();
    const rows = decoding.follow(remote, USAGE_HOURS, decodeHourUsage, (r) => {
      if (r.error) seenErrors.push(r.error.message);
    });
    expect(rows.watchingError).toBe(true);
    for (let i = 0; i < 30 && seenErrors.length === 0; i++)
      await new Promise((r) => setTimeout(r, 20));
    expect(seenErrors[0]).toContain("no collection usage-hours");
    expect(rows.watchingError).toBe(false);
    rows.close();
  } finally {
    await state1.close();
  }

  // 2. Mirror StateFull (> mirrorRows)
  const state2 = await State.open({ ...nativeStateOptions, mirrorRows: 50 });
  try {
    const peer = new Uint8Array(32).fill(2);
    const remote = state2.node(peer);
    const epoch = new Uint8Array(16).fill(3);
    const sample = sampleHourBytes();
    remote.linked(
      fakeKeywireLink(peer, (collection, push) => {
        if (collection === USAGE_HOURS) {
          const b1 = Array.from({ length: 30 }, (_, i) => ({
            id: `h-${i}`,
            version: BigInt(i + 1),
            data: sample,
          }));
          const b2 = Array.from({ length: 30 }, (_, i) => ({
            id: `h-${30 + i}`,
            version: BigInt(31 + i),
            data: sample,
          }));
          push(frameEnvelope(21, rowBatchBytes(epoch, 30n, b1, false), true));
          push(frameEnvelope(21, rowBatchBytes(epoch, 60n, b2, true), false));
        }
      }),
    );
    for (let i = 0; i < 40 && remote.state !== "connected"; i++)
      await new Promise((r) => setTimeout(r, 10));
    const seenErrors: string[] = [];
    const decoding = new Decoding();
    const rows = decoding.follow(remote, USAGE_HOURS, decodeHourUsage, (r) => {
      if (r.error) seenErrors.push(r.error.message);
    });
    for (let i = 0; i < 30 && seenErrors.length === 0; i++)
      await new Promise((r) => setTimeout(r, 20));
    expect(seenErrors[0]).toContain("at most 50 rows");
    expect(rows.watchingError).toBe(false);
    rows.close();
  } finally {
    await state2.close();
  }

  // 3. Timer clears immediately on sync and on close (0 leaked intervals).
  const state3 = await State.open(nativeStateOptions);
  try {
    const peer = new Uint8Array(32).fill(3);
    const remote = state3.node(peer);
    const epoch = new Uint8Array(16).fill(4);
    remote.linked(
      fakeKeywireLink(peer, (collection, push) => {
        if (collection === USAGE_HOURS) {
          push(
            frameEnvelope(
              21,
              rowBatchBytes(epoch, 1n, [{ id: "h-0", version: 1n, data: sampleHourBytes() }], true),
              true,
            ),
          );
        }
      }),
    );
    for (let i = 0; i < 40 && remote.state !== "connected"; i++)
      await new Promise((r) => setTimeout(r, 10));
    const decoding = new Decoding();
    const syncedRows = decoding.follow(remote, USAGE_HOURS, decodeHourUsage, () => {});
    for (let i = 0; i < 40 && !syncedRows.synced; i++) await new Promise((r) => setTimeout(r, 10));
    expect(syncedRows.synced).toBe(true);
    expect(syncedRows.watchingError).toBe(false);
    syncedRows.close();

    // Unsynced mirror that is closed before sync or error: timer must clear on close().
    const silentRows = decoding.follow(remote, "synthetic-silent", decodeHourUsage, () => {});
    expect(silentRows.watchingError).toBe(true);
    silentRows.close();
    expect(silentRows.watchingError).toBe(false);
  } finally {
    await state3.close();
  }
});

test("NativeClient usage handles offline auto-recovery, node switch clearing old hours, corrupt rows, empty, and rapid 10x", async () => {
  const openState = State.open;
  const openKept = KeptDevice.open;

  // 1. Offline open -> terminal error with retry; reconnect auto-recovers without clicking retry.
  {
    const watchers = new Set<(state: string) => void>();
    let remoteState = "waiting";
    let hoursOnChange:
      | ((changes: {
          upserted: { id: string; version: bigint; data: Uint8Array; deleted: boolean }[];
          removed: string[];
        }) => void)
      | undefined;
    let hoursSynced = false;
    const peerKey = new Uint8Array(32).fill(11);
    const fakeDevice = {
      node: peerKey,
      network: new Uint8Array(32).fill(12),
      url: undefined,
      keypair: { publicKey: new Uint8Array(32).fill(13) },
      roster: {
        owners: () => [
          {
            noiseKey: peerKey,
            nodeId: new Uint8Array(32).fill(14),
            name: "offline-box",
            meta: new TextEncoder().encode("linux"),
            relays: [],
            conflict: false,
          },
        ],
        admitted: () => ({ name: "offline-box" }),
        networkName: () => "Synthetic",
      },
      watchRoster: () => () => {},
      client: () => ({ watch: () => () => {}, connect: async () => {}, close: () => {} }),
    };
    Object.assign(KeptDevice, { open: async () => fakeDevice });
    Object.assign(State, {
      open: async () => ({
        extension: () => ({}),
        node: () => ({
          get state() {
            return remoteState;
          },
          watch: (fn: (s: string) => void) => {
            watchers.add(fn);
            fn(remoteState);
            return () => watchers.delete(fn);
          },
          watchPending: () => () => {},
          mirror: (collection: string, onChange?: typeof hoursOnChange) => {
            if (collection === USAGE_HOURS) hoursOnChange = onChange;
            return {
              get synced() {
                return collection === USAGE_HOURS ? hoursSynced : true;
              },
              size: 0,
              get: () => undefined,
              close() {},
              rows: () => [],
            };
          },
          log: () => ({ close() {} }),
          query: async () => new Uint8Array(),
          command: async () => ({ accepted: false, code: "offline", message: "offline" }),
          openChannel: async () => {},
          resume: async () => {},
          withdraw() {},
          close() {},
        }),
        close: async () => {},
      }),
    });
    const client = new NativeClient(memoryDeviceStore());
    try {
      await client.restore();
      client.watchUsage(true);
      expect(client.snapshot.hoursStatus).toBe("error");
      expect(client.snapshot.hoursError).toContain("disconnected");

      // Reconnect happens automatically -> no retry click needed.
      remoteState = "connected";
      for (const fn of [...watchers]) fn("connected");
      expect(client.snapshot.hoursStatus).toBe("loading");
      expect(client.snapshot.hoursError).toBe("");
      hoursSynced = true;
      hoursOnChange?.({
        upserted: [{ id: "h-0", version: 1n, data: sampleHourBytes(), deleted: false }],
        removed: [],
      });
      await toldOn();
      expect(client.snapshot.hoursStatus).toBe("ready");
      expect(client.snapshot.hours).toHaveLength(1);
      expect(client.snapshot.hoursSyncing).toBe(false);

      // Mid-view disconnect shows offline error while keeping last known data; reconnect clears it.
      remoteState = "waiting";
      for (const fn of [...watchers]) fn("waiting");
      expect(client.snapshot.hoursError).toContain("disconnected");
      remoteState = "connected";
      for (const fn of [...watchers]) fn("connected");
      expect(client.snapshot.hoursError).toBe("");
    } finally {
      await client.close();
      Object.assign(State, { open: openState });
      Object.assign(KeptDevice, { open: openKept });
    }
  }

  // 2. Switch node clears old node's hours immediately (no stale leak), rapid 10x, empty, all-corrupt & partial-corrupt.
  const network = new SyntheticNetwork([
    { sessions: 10, projects: 2, running: 0 },
    { sessions: 4, projects: 1, running: 0 },
  ]);
  const fillHours = (idx: number, count: number) => {
    const node = network.nodes[idx]!;
    const data = sampleHourBytes();
    const map = new Map<
      string,
      { id: string; version: bigint; data: Uint8Array; deleted: boolean }
    >();
    for (let i = 0; i < count; i++) {
      map.set(`h-${idx}-${i}`, {
        id: `h-${idx}-${i}`,
        version: node.version++,
        data,
        deleted: false,
      });
    }
    node.collections.set(USAGE_HOURS, map);
  };
  fillHours(0, 300);
  fillHours(1, 50);
  network.install(State, KeptDevice);
  const client = new NativeClient(memoryDeviceStore());
  const usageMirrorsOn = (idx: number) =>
    [...network.nodes[idx]!.mirrors].filter((m) => m.collection === USAGE_HOURS).length;

  try {
    await client.restore();
    for (let i = 0; i < 60 && !client.snapshot.connected; i++) await toldOn();

    // Load node 0's 300 hours.
    client.watchUsage(true);
    for (let i = 0; i < 100 && client.snapshot.hours?.length !== 300; i++) await toldOn();
    expect(client.snapshot.hoursStatus).toBe("ready");
    expect(client.snapshot.hoursSyncing).toBe(false);

    // Switch to node 1: node 0's 300 hours must NEVER appear under node 1's nodeId!
    network.batchRows = 20;
    const leaked: { nodeId: string; hours: number | undefined }[] = [];
    const unwatch = client.watch((s) => {
      if (s.nodeId === network.nodes[1]!.key && s.hours?.length === 300) {
        leaked.push({ nodeId: s.nodeId, hours: s.hours?.length });
      }
    });
    await client.selectNode(network.nodes[1]!.key);
    for (
      let i = 0;
      i < 100 &&
      !(
        client.snapshot.connected &&
        client.snapshot.hours?.length === 50 &&
        !client.snapshot.hoursSyncing
      );
      i++
    )
      await toldOn();
    unwatch();
    expect(leaked).toEqual([]);
    expect(usageMirrorsOn(0)).toBe(0);
    expect(usageMirrorsOn(1)).toBe(1);
    expect(client.snapshot.hours).toHaveLength(50);

    // Rapid enter/leave 10x leaves 0 mirrors on leave and 1 mirror on stay.
    network.batchRows = 1024;
    for (let i = 0; i < 10; i++) {
      client.watchUsage(true);
      client.watchUsage(false);
    }
    expect(usageMirrorsOn(1)).toBe(0);
    expect(client.snapshot.hours).toBe(undefined);
    expect(client.snapshot.hoursStatus).toBe("idle");

    // Empty (0 rows) reaches ready with hours = [].
    network.nodes[1]!.collections.set(USAGE_HOURS, new Map());
    client.watchUsage(true);
    for (
      let i = 0;
      i < 60 && !(client.snapshot.hoursStatus === "ready" && !client.snapshot.hoursSyncing);
      i++
    )
      await toldOn();
    expect(client.snapshot.hours).toEqual([]);
    expect(client.snapshot.hoursError).toBe("");

    // All-corrupt (only 1 bad row) -> terminal error + retryable, NOT false "No usage yet".
    client.watchUsage(false);
    network.nodes[1]!.collections.set(USAGE_HOURS, new Map());
    network.nodes[1]!.put(USAGE_HOURS, "only-bad", new Uint8Array([0xff, 0xff, 0xff, 0xff, 0xff]));
    client.watchUsage(true);
    for (let i = 0; i < 60 && client.snapshot.hoursStatus !== "error"; i++) await toldOn();
    expect(client.snapshot.hoursStatus).toBe("error");
    expect(client.snapshot.hours).toBe(undefined);
    expect(client.snapshot.hoursFailed).toBe(1);
    expect(client.snapshot.hoursError).not.toBe("");

    // Partial corrupt (valid rows + 1 bad row) -> ready with valid rows + hoursFailed = 1.
    fillHours(1, 20);
    network.nodes[1]!.put(USAGE_HOURS, "bad-row", new Uint8Array([0xff, 0xff, 0xff, 0xff, 0xff]));
    client.retryUsage();
    for (
      let i = 0;
      i < 60 && !(client.snapshot.hoursStatus === "ready" && client.snapshot.hours?.length === 20);
      i++
    )
      await toldOn();
    expect(client.snapshot.hoursStatus).toBe("ready");
    expect(client.snapshot.hours).toHaveLength(20);
    expect(client.snapshot.hoursFailed).toBe(1);
  } finally {
    await client.close();
    Object.assign(State, { open: openState });
    Object.assign(KeptDevice, { open: openKept });
  }
});

test("NativeClient usage publishes a progressive first frame on 50,000 rows and preserves shown data across slow resync", async () => {
  const openState = State.open;
  const openKept = KeptDevice.open;
  const network = new SyntheticNetwork([{ sessions: 10, projects: 2, running: 0 }]);
  const node = network.nodes[0]!;
  const data = sampleHourBytes();
  const map = new Map<
    string,
    { id: string; version: bigint; data: Uint8Array; deleted: boolean }
  >();
  for (let i = 0; i < 50_000; i++) {
    map.set(`h-${i}`, { id: `h-${i}`, version: node.version++, data, deleted: false });
  }
  node.collections.set(USAGE_HOURS, map);
  network.install(State, KeptDevice);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    for (let i = 0; i < 60 && !client.snapshot.connected; i++) await toldOn();

    let progressiveSeen: { count: number; syncing: boolean; ms: number } | undefined;
    let finalSeen: { count: number; syncing: boolean; ms: number } | undefined;
    const start = performance.now();
    const unwatch = client.watch((s) => {
      if (
        s.hoursStatus === "ready" &&
        s.hoursSyncing &&
        !progressiveSeen &&
        (s.hours?.length ?? 0) > 0
      ) {
        progressiveSeen = {
          count: s.hours!.length,
          syncing: s.hoursSyncing,
          ms: Math.round(performance.now() - start),
        };
      }
      if (
        s.hoursStatus === "ready" &&
        !s.hoursSyncing &&
        s.hours?.length === 50_000 &&
        !finalSeen
      ) {
        finalSeen = {
          count: s.hours.length,
          syncing: s.hoursSyncing,
          ms: Math.round(performance.now() - start),
        };
      }
    });
    client.watchUsage(true);
    for (let i = 0; i < 300 && !finalSeen; i++) await new Promise((r) => setTimeout(r, 20));
    unwatch();
    console.log(`USAGE_PROGRESSIVE_50K ${JSON.stringify({ progressiveSeen, finalSeen })}`);
    expect(progressiveSeen).toBeDefined();
    expect(progressiveSeen!.count).toBeGreaterThan(0);
    expect(progressiveSeen!.count).toBeLessThan(50_000);
    expect(progressiveSeen!.syncing).toBe(true);
    expect(finalSeen?.count).toBe(50_000);
    expect(finalSeen?.syncing).toBe(false);

    // Resync after data is already shown must keep hours defined (never flash back to loading).
    const droppedToUndefined: boolean[] = [];
    const unwatchResync = client.watch((s) => {
      if (s.hours === undefined) droppedToUndefined.push(true);
    });
    await client.resume();
    for (
      let i = 0;
      i < 300 &&
      !(
        client.snapshot.connected &&
        !client.snapshot.hoursSyncing &&
        client.snapshot.hours?.length === 50_000
      );
      i++
    )
      await new Promise((r) => setTimeout(r, 20));
    unwatchResync();
    expect(droppedToUndefined).toEqual([]);
  } finally {
    await client.close();
    Object.assign(State, { open: openState });
    Object.assign(KeptDevice, { open: openKept });
  }
}, 60_000);
