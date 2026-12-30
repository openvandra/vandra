import { create, toBinary } from "@bufbuild/protobuf";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { type Remote, type Row, type RowChanges, State } from "@openvandra/keywire/state";
import {
  AGENTS,
  AgentSchema,
  ImageSchema,
  type Item,
  ItemSchema,
  SESSIONS,
  SessionSchema,
  SessionState,
  transcriptLog,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import {
  isQueuedImageAttachment,
  MAX_QUEUE_THUMB_COUNT,
  MAX_QUEUE_THUMB_FILE_BYTES,
  QueueThumbnailCache,
} from "../queue-thumbnails.ts";
import { NativeClient } from "./client.ts";
import type { Attached } from "./files.ts";
import { hex } from "./outbox.ts";

const flush = (ms = 20) => new Promise<void>((resolve) => setTimeout(resolve, ms));
async function waitUntil(check: () => boolean, timeoutMs = 5000): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  while (!check()) {
    if (Date.now() >= deadline) throw new Error("Timed out waiting for condition.");
    await flush(10);
  }
}

const makeKey = (seed: number) => Uint8Array.from({ length: 32 }, (_, i) => (seed + i) & 255);
const PNG_BYTES = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
const WEBP_BYTES = new Uint8Array([
  0x52, 0x49, 0x46, 0x46, 0x04, 0x00, 0x00, 0x00, 0x57, 0x45, 0x42, 0x50,
]);

function makeSizedPng(size: number, name: string): File {
  const bytes = new Uint8Array(size);
  bytes.set(PNG_BYTES);
  return new File([bytes], name, { type: "image/png" });
}

const imageUserItem = (id: string, blob: string, size = 8n) =>
  create(ItemSchema, {
    id,
    kind: {
      case: "user",
      value: {
        text: `photo ${id}`,
        images: [create(ImageSchema, { blob, mediaType: "image/png", size })],
      },
    },
  });

class ImageTestNode {
  readonly noiseKey: Uint8Array<ArrayBuffer>;
  readonly nodeId: Uint8Array<ArrayBuffer>;
  readonly keyHex: string;
  readonly collections = new Map<string, Map<string, Row>>();
  readonly logs = new Map<string, { epoch: Uint8Array; entries: Uint8Array[] }>();
  readonly blobs = new Map<string, Uint8Array>();
  readonly readCalls: { blob: string; variant?: string }[] = [];
  readonly logSubs: {
    name: string;
    handler: {
      reset?: (offset: bigint, epoch: Uint8Array) => void;
      entries: (offset: bigint, entries: Uint8Array[], synced: boolean) => void;
    };
  }[] = [];
  readonly remote: Remote;
  #seq = 1n;
  #mirrors = new Set<{
    collection: string;
    closed: boolean;
    synced: boolean;
    onChange?: (changes: RowChanges) => void;
  }>();

  constructor(
    seed: number,
    readonly name = "studio",
  ) {
    this.noiseKey = makeKey(seed);
    this.nodeId = makeKey(seed + 100);
    this.keyHex = hex(this.noiseKey);
    this.put(
      AGENTS,
      "claude",
      toBinary(AgentSchema, create(AgentSchema, { id: "claude", name: "Claude" })),
    );
    const self = this;
    this.remote = {
      get state() {
        return "connected";
      },
      get key() {
        return self.noiseKey;
      },
      watch(fn: (state: string) => void) {
        fn("connected");
        return () => {};
      },
      watchPending: () => () => {},
      mirror(collection: string, onChange?: (changes: RowChanges) => void) {
        const entry = { collection, closed: false, synced: false, onChange };
        self.#mirrors.add(entry);
        const rows = () => self.collections.get(collection) ?? new Map<string, Row>();
        queueMicrotask(() => {
          if (entry.closed) return;
          entry.synced = true;
          onChange?.({ upserted: [...rows().values()], removed: [] });
        });
        return {
          get synced() {
            return entry.synced;
          },
          get live() {
            return entry.synced;
          },
          get error() {
            return undefined;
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
      ) {
        self.logSubs.push({ name, handler });
        queueMicrotask(() => {
          const stored = self.logs.get(name);
          if (!stored) {
            handler.reset?.(0n, new Uint8Array([1]));
            handler.entries(0n, [], true);
            return;
          }
          handler.reset?.(0n, stored.epoch);
          handler.entries(0n, stored.entries, true);
        });
        return { error: undefined, close() {} };
      },
      readLog: async (_name: string, epoch: Uint8Array) => ({ epoch, offset: 0n, entries: [] }),
      async readBlob(blob: string, opts?: { variant?: Uint8Array }) {
        const variant = opts?.variant ? new TextDecoder().decode(opts.variant) : undefined;
        self.readCalls.push({ blob, variant });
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
      close() {},
    } as unknown as Remote;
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

  addSession(id: string, items: Item[]) {
    this.put(
      SESSIONS,
      id,
      toBinary(
        SessionSchema,
        create(SessionSchema, {
          id,
          title: id,
          agent: "claude",
          cwd: "/code/app",
          state: SessionState.IDLE,
        }),
      ),
    );
    this.logs.set(transcriptLog(id), {
      epoch: new Uint8Array([1]),
      entries: items.map((item) => toBinary(ItemSchema, item)),
    });
  }

  appendTranscript(sessionId: string, item: Item) {
    const logName = transcriptLog(sessionId);
    const stored = this.logs.get(logName)!;
    const offset = BigInt(stored.entries.length);
    const encoded = toBinary(ItemSchema, item);
    stored.entries.push(encoded);
    for (const sub of this.logSubs) {
      if (sub.name === logName) sub.handler.entries(offset, [encoded], true);
    }
  }
}

function installNode(node: ImageTestNode, seed = 80) {
  const origState = State.open;
  const origKept = KeptDevice.open;
  const networkId = makeKey(seed);
  const keypair = { publicKey: makeKey(seed + 10) };
  const ownKey = hex(keypair.publicKey);
  const device = {
    get node() {
      return node.noiseKey;
    },
    network: networkId,
    url: undefined,
    keypair,
    roster: {
      owners: () => [
        {
          noiseKey: node.noiseKey,
          nodeId: node.nodeId,
          name: node.name,
          meta: new TextEncoder().encode("linux"),
          relays: [],
          conflict: false,
        },
      ],
      admitted: () => ({ name: node.name }),
      networkName: () => "Synthetic",
    },
    watchRoster: () => () => {},
    client: () => ({
      watch: (fn: (peers: unknown[]) => void) => {
        fn([{ key: node.noiseKey, rtt: 10 }]);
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
      node: () => node.remote,
      close: async () => {},
    }),
  });
  return {
    ownKey,
    restore() {
      State.open = origState;
      KeptDevice.open = origKept;
    },
  };
}

test("nearImages and loadImage accept frame-lagged media snapshots from the active session but reject prior sessions", async () => {
  const node = new ImageTestNode(31);
  node.blobs.set("img-1", PNG_BYTES);
  node.blobs.set("img-2", PNG_BYTES);
  node.blobs.set("other-img", PNG_BYTES);
  node.addSession("s1", [imageUserItem("u1", "img-1")]);
  node.addSession("s2", [imageUserItem("u2", "other-img")]);
  const harness = installNode(node);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();
    client.open("s1");
    await flush();

    // Capture a frame-lagged snapshot before another item arrives and replaces
    // media.states within the same TranscriptMedia instance.
    const laggedSource = client.snapshot.media;
    const genBefore = client.snapshot.mediaGeneration;
    node.appendTranscript("s1", imageUserItem("u1b", "img-2"));
    await flush();
    expect(client.snapshot.media).not.toBe(laggedSource);
    expect(client.snapshot.mediaGeneration).toBe(genBefore);

    // Calling nearImages and loadImage with the frame-lagged source from the
    // same TranscriptMedia instance must still register and load.
    client.nearImages(["img-1"], {}, true, laggedSource);
    await flush();
    expect(client.snapshot.media["img-1"]?.status).toBe("loaded");

    await client.loadImage("img-2", laggedSource);
    expect(client.snapshot.media["img-2"]?.status).toBe("loaded");

    // Switching to another session creates a new TranscriptMedia instance; the
    // generation bumps and the old session's source must be rejected.
    client.open("s2");
    await flush();
    expect(client.snapshot.mediaGeneration).toBeGreaterThan(genBefore);
    client.nearImages(["other-img"], {}, true, laggedSource);
    await client.loadImage("other-img", laggedSource);
    await flush();
    expect(client.snapshot.media["other-img"]?.status).toBe("deferred");
  } finally {
    await client.close();
    harness.restore();
  }
});

test("readSharpImage requests the 2048 variant only for authorized session blobs", async () => {
  const node = new ImageTestNode(33);
  node.blobs.set("img-sharp", PNG_BYTES);
  node.blobs.set("img-other", PNG_BYTES);
  node.addSession("s1", [imageUserItem("u1", "img-sharp")]);
  const harness = installNode(node);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();
    client.open("s1");
    await flush();

    const sharp = await client.readSharpImage("img-sharp");
    expect(sharp?.startsWith("data:image/png;base64,")).toBe(true);
    expect(node.readCalls).toEqual([{ blob: "img-sharp", variant: "2048" }]);

    // Unauthorized blob not present in the active session must return undefined without reading.
    expect(await client.readSharpImage("img-other")).toBeUndefined();
    expect(node.readCalls).toHaveLength(1);
  } finally {
    await client.close();
    harness.restore();
  }
});

test("QueueThumbnailCache encodes local Files up to 8 MiB, filters non-images before taking slots, and releases on dequeue", async () => {
  let updates = 0;
  const cache = new QueueThumbnailCache(() => updates++);
  const pngFile = new File([PNG_BYTES], "photo.png", { type: "image/png" });
  const webpFile = new File([WEBP_BYTES], "shot.webp", { type: "" });
  const fiveMiBPng = makeSizedPng(5 * 1024 * 1024, "five-mib.png");
  const oversized = {
    name: "huge.png",
    type: "image/png",
    size: MAX_QUEUE_THUMB_FILE_BYTES + 1,
    arrayBuffer: async () => {
      throw new Error("should not read oversized file");
    },
  } as unknown as File;

  expect(isQueuedImageAttachment("shot.webp", "")).toBe(true);
  expect(isQueuedImageAttachment("notes.txt", "text/plain")).toBe(false);

  // 16 text files queued ahead of a PNG must not occupy thumbnail slots.
  const textBindings = Array.from({ length: MAX_QUEUE_THUMB_COUNT }, (_, index) => ({
    scope: "net/node/s1",
    sentId: "send-texts",
    index,
    file: new File([new TextEncoder().encode(`note ${index}`)], `note-${index}.txt`, {
      type: "text/plain",
    }),
  }));

  cache.sync([
    ...textBindings,
    { scope: "net/node/s1", sentId: "send-1", index: 0, file: pngFile },
    { scope: "net/node/s1", sentId: "send-1", index: 1, file: webpFile },
    { scope: "net/node/s1", sentId: "send-1", index: 2, file: fiveMiBPng },
    { scope: "net/node/s1", sentId: "send-1", index: 3, file: oversized },
  ]);
  await waitUntil(() => Boolean(cache.get("net/node/s1", "send-1", 2)));

  expect(cache.size).toBe(3);
  expect(cache.get("net/node/s1", "send-1", 0)?.startsWith("data:image/png;base64,")).toBe(true);
  expect(cache.get("net/node/s1", "send-1", 1)?.startsWith("data:image/webp;base64,")).toBe(true);
  expect(cache.get("net/node/s1", "send-1", 2)?.startsWith("data:image/png;base64,")).toBe(true);
  expect(cache.get("net/node/s1", "send-1", 3)).toBeUndefined();
  expect(cache.get("net/node/s2", "send-1", 0)).toBeUndefined();
  expect(updates).toBeGreaterThanOrEqual(3);

  // Removing send-1 from the queue immediately releases its thumbnails.
  cache.sync([]);
  expect(cache.size).toBe(0);
  expect(cache.totalBytes).toBe(0);
  expect(cache.get("net/node/s1", "send-1", 0)).toBeUndefined();
});

test("QueueThumbnailCache reschedules budget-deferred large images once an earlier queued image leaves", async () => {
  const cache = new QueueThumbnailCache();
  // Four 6.5 MiB PNGs (~8.67 MiB each as base64): three fit in the 32 MiB
  // budget (~26 MiB) and the fourth is deferred until one leaves the queue.
  const largeSize = Math.floor(6.5 * 1024 * 1024);
  const bindings = Array.from({ length: 4 }, (_, i) => ({
    scope: "net/node/s1",
    sentId: `large-${i}`,
    index: 0,
    file: makeSizedPng(largeSize, `large-${i}.png`),
  }));

  // Enqueue one by one, letting each finish before adding the next.
  for (let i = 0; i < 3; i++) {
    cache.sync(bindings.slice(0, i + 1));
    await waitUntil(() => Boolean(cache.get("net/node/s1", `large-${i}`, 0)));
  }

  cache.sync(bindings);
  await flush(30);
  expect(cache.size).toBe(3);
  expect(cache.get("net/node/s1", "large-3", 0)).toBeUndefined();

  // Removing the first large image frees budget; the fourth must backfill.
  cache.sync(bindings.slice(1));
  await waitUntil(() => Boolean(cache.get("net/node/s1", "large-3", 0)));
  expect(cache.get("net/node/s1", "large-0", 0)).toBeUndefined();
  expect(cache.get("net/node/s1", "large-3", 0)?.startsWith("data:image/png;base64,")).toBe(true);

  cache.clear();
  expect(cache.size).toBe(0);
  expect(cache.totalBytes).toBe(0);
});

test("QueueThumbnailCache shows the small picture of a message whose large ones exceed the budget", async () => {
  const cache = new QueueThumbnailCache();
  const large = Math.floor(7.5 * 1024 * 1024);
  const sizes = [large, large, large, 2 * 1024 * 1024];
  cache.sync(
    sizes.map((size, index) => ({
      scope: "net/node/s1",
      sentId: "send-1",
      index,
      file: makeSizedPng(size, `picture-${index}.png`),
    })),
  );
  await waitUntil(() => Boolean(cache.get("net/node/s1", "send-1", 3)));
  cache.clear();
});

test("QueueThumbnailCache builds a streamed preview once while it does not fit the budget", async () => {
  const cache = new QueueThumbnailCache();
  let previews = 0;
  const streamed = {
    name: "photo.png",
    type: "image/png",
    size: 64 * 1024 * 1024,
    open: async () => {
      throw new Error("the preview must not open the original");
    },
    preview: async () => {
      previews++;
      return `data:image/png;base64,${"A".repeat(1024 * 1024)}`;
    },
  } as unknown as Attached;
  const held = Array.from({ length: 3 }, (_, index) => ({
    scope: "net/node/s1",
    sentId: `held-${index}`,
    index: 0,
    file: makeSizedPng(8 * 1024 * 1024 - 1024, `held-${index}.png`),
  }));
  const waiting = { scope: "net/node/s1", sentId: "streamed", index: 0, file: streamed };

  cache.sync(held);
  await waitUntil(() => held.every((item) => Boolean(cache.get(item.scope, item.sentId, 0))));
  for (let i = 0; i < 4; i++) {
    cache.sync([...held, waiting]);
    await flush(10);
  }
  expect(previews).toBe(1);

  // Room again: it is built once more and shown.
  cache.sync([...held.slice(1), waiting]);
  await waitUntil(() => Boolean(cache.get("net/node/s1", "streamed", 0)));
  expect(previews).toBe(2);
  cache.clear();
});
