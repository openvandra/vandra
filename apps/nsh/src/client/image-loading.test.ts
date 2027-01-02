import { create, toBinary } from "@bufbuild/protobuf";
import { KeywireError } from "@openvandra/keywire";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { type Remote, type Row, type RowChanges, State } from "@openvandra/keywire/state";
import {
  AGENTS,
  AgentSchema,
  AttachmentSchema,
  ImageSchema,
  type Item,
  ItemSchema,
  SESSIONS,
  SessionSchema,
  SessionState,
  SharedSchema,
  SharedSessionSchema,
  ShareLevel,
  ToolCallSchema,
  ToolResultSchema,
  TurnSchema,
  transcriptLog,
  turnsCollection,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import {
  isQueuedImageAttachment,
  MAX_QUEUE_THUMB_COUNT,
  MAX_QUEUE_THUMB_FILE_BYTES,
  QueueThumbnailCache,
} from "../queue-thumbnails.ts";
import { shareId } from "../shared/guestModel.ts";
import { NativeClient } from "./client.ts";
import { type Attached, MAX_TEXT_PREVIEW_BYTES } from "./files.ts";
import { NativeGuest } from "./guest.ts";
import { hex } from "./outbox.ts";
import { CancelledError } from "./timeout.ts";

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

test("readPreviewFile rejects same-node session switch via openSeq", async () => {
  const node = new ImageTestNode(34);
  const shownBlob = "image/s1/shown/0000000000000001/0";
  const textBytes = new TextEncoder().encode("hello preview");
  node.blobs.set(shownBlob, textBytes);
  let releaseRead!: () => void;
  const readGate = new Promise<void>((resolve) => {
    releaseRead = resolve;
  });
  const baseReadBlob = node.remote.readBlob.bind(node.remote);
  node.remote.readBlob = async (blob, opts) => {
    if (blob === shownBlob) await readGate;
    return baseReadBlob(blob, opts);
  };
  node.addSession("s1", [
    create(ItemSchema, {
      id: "tc1",
      kind: {
        case: "toolCall",
        value: create(ToolCallSchema, { callId: "c1", tool: "file_show" }),
      },
    }),
    create(ItemSchema, {
      id: "tr1",
      kind: {
        case: "toolResult",
        value: create(ToolResultSchema, {
          callId: "c1",
          output: JSON.stringify({
            shown: [{ blob: shownBlob, name: "notes.txt", type: "text/plain", size: 13 }],
          }),
        }),
      },
    }),
  ]);
  node.addSession("s2", []);

  const harness = installNode(node);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();
    client.open("s1");
    await flush();

    const originNode = client.snapshot.nodeId;
    const pending = client.readPreviewFile(shownBlob, MAX_TEXT_PREVIEW_BYTES, originNode);
    await flush(5);
    // Switch away and back on the same Node while preview read is in flight
    // so selected returns to s1 and only #openSeq distinguishes the session open.
    client.open("s2");
    client.open("s1");
    await flush(5);
    releaseRead();

    let caught: unknown;
    try {
      await pending;
    } catch (cause) {
      caught = cause;
    }
    expect(caught instanceof CancelledError).toBe(true);
  } finally {
    await client.close();
    harness.restore();
  }
});

test("downloadFile authorizes current-epoch picture-only prompt turns and rejects old or rewound turns", async () => {
  const node = new ImageTestNode(35);
  const currentBlob = "image/s1/turn/1/0";
  const oldEpochBlob = "image/s1/turn/0/0";
  const rewoundBlob = "image/s1/turn/2/0";
  node.blobs.set(currentBlob, PNG_BYTES);
  node.blobs.set(oldEpochBlob, PNG_BYTES);
  node.blobs.set(rewoundBlob, PNG_BYTES);
  node.addSession("s1", []);
  node.put(
    turnsCollection("s1"),
    "1",
    toBinary(
      TurnSchema,
      create(TurnSchema, {
        id: "1",
        start: 0n,
        startedMs: 1000n,
        epoch: new Uint8Array([1]),
        attachments: [
          create(AttachmentSchema, {
            blob: "upload/1",
            name: "prompt.png",
            image: create(ImageSchema, { blob: currentBlob, mediaType: "image/png" }),
          }),
        ],
      }),
    ),
  );
  node.put(
    turnsCollection("s1"),
    "0",
    toBinary(
      TurnSchema,
      create(TurnSchema, {
        id: "0",
        start: 0n,
        startedMs: 500n,
        epoch: new Uint8Array([2]),
        attachments: [
          create(AttachmentSchema, {
            blob: "upload/0",
            name: "stale.png",
            image: create(ImageSchema, { blob: oldEpochBlob, mediaType: "image/png" }),
          }),
        ],
      }),
    ),
  );
  node.put(
    turnsCollection("s1"),
    "2",
    toBinary(
      TurnSchema,
      create(TurnSchema, {
        id: "2",
        start: 0n,
        startedMs: 2000n,
        epoch: new Uint8Array([1]),
        rewound: true,
        attachments: [
          create(AttachmentSchema, {
            blob: "upload/2",
            name: "rewound.png",
            image: create(ImageSchema, { blob: rewoundBlob, mediaType: "image/png" }),
          }),
        ],
      }),
    ),
  );

  const harness = installNode(node);
  const client = new NativeClient(memoryDeviceStore());
  try {
    await client.restore();
    await flush();
    client.open("s1");
    await flush();

    // Prompt has no items or matched attachments, only the active current-epoch turn.
    expect(client.snapshot.items).toHaveLength(0);
    expect(Object.keys(client.snapshot.attachments)).toHaveLength(0);

    const originNode = client.snapshot.nodeId;
    const result = await client.downloadFile(currentBlob, originNode);
    expect(result.name).toBe("prompt.png");
    expect(result.data).toEqual(PNG_BYTES);

    for (const denied of [oldEpochBlob, rewoundBlob]) {
      let message = "";
      try {
        await client.downloadFile(denied, originNode);
      } catch (cause) {
        message = cause instanceof Error ? cause.message : String(cause);
      }
      expect(message).toBe("This file is not in the open conversation.");
    }
    expect(node.readCalls).toEqual([{ blob: currentBlob, variant: undefined }]);
  } finally {
    await client.close();
    harness.restore();
  }
});

test("NativeGuest enforces structured share prefix, rejects file_show JSON, and closes download on ended", async () => {
  const shared = create(SharedSchema, {
    id: new Uint8Array([1, 2, 3, 4]),
    share: new Uint8Array([5]),
    reach: { network: new Uint8Array(32).fill(1), nodeKey: new Uint8Array(32).fill(2) },
    grant: { title: "Shared build", sharer: "sam", level: ShareLevel.VIEW, expiresMs: 0n },
  });
  const sid = shareId(shared.id);
  const authorizedBlob = `share/${sid}/image/s/user/0`;
  const rawShownBlob = "image/s/shown/0000000000000001/0";
  const items = [
    create(ItemSchema, {
      id: "u1",
      kind: {
        case: "user",
        value: {
          text: "photo",
          images: [
            create(ImageSchema, {
              blob: authorizedBlob,
              mediaType: "image/png",
              size: BigInt(PNG_BYTES.length),
            }),
          ],
        },
      },
    }),
    create(ItemSchema, {
      id: "tc1",
      kind: {
        case: "toolCall",
        value: create(ToolCallSchema, { callId: "c1", tool: "file_show" }),
      },
    }),
    create(ItemSchema, {
      id: "tr1",
      kind: {
        case: "toolResult",
        value: create(ToolResultSchema, {
          callId: "c1",
          output: JSON.stringify({
            shown: [{ blob: rawShownBlob, name: "secret.txt", type: "text/plain", size: 8 }],
          }),
        }),
      },
    }),
  ];

  const readBlobs: string[] = [];
  let streamCancelled = false;
  let triggerEnded!: () => void;
  const origStateOpen = State.open;
  const remote = {
    watch(fn: (state: string) => void) {
      fn("connected");
      return () => {};
    },
    mirror(name: string, onChange: () => void) {
      const rows =
        name === `share/${sid}`
          ? [
              {
                id: "session",
                data: toBinary(
                  SharedSessionSchema,
                  create(SharedSessionSchema, {
                    title: "Shared build",
                    sharer: "sam",
                    level: ShareLevel.VIEW,
                    expiresMs: 0n,
                  }),
                ),
              },
            ]
          : [];
      queueMicrotask(onChange);
      return { synced: true, rows: () => rows, close() {} };
    },
    log(
      _name: string,
      handler: {
        reset: (offset: bigint, epoch: Uint8Array) => void;
        entries: (offset: bigint, data: Uint8Array[], synced: boolean) => void;
      },
    ) {
      queueMicrotask(() => {
        handler.reset(0n, new Uint8Array([1]));
        handler.entries(
          0n,
          items.map((it) => toBinary(ItemSchema, it)),
          true,
        );
      });
      return { close() {} };
    },
    async readBlob(blob: string) {
      readBlobs.push(blob);
      return {
        size: PNG_BYTES.length,
        stream: new ReadableStream<Uint8Array>({
          cancel() {
            streamCancelled = true;
          },
        }),
      };
    },
    close() {},
  };
  State.open = (async () =>
    ({
      guest: (_dial: unknown, options: { onError: (error: unknown) => void }) => {
        triggerEnded = () => options.onError(new KeywireError("share-ended"));
        return remote;
      },
      close: async () => {},
    }) as never) as typeof State.open;

  const guest = new NativeGuest(shared, {
    keypair: { publicKey: new Uint8Array(32).fill(3) } as never,
  });
  try {
    await flush();
    // Guest media indexes only structured share-prefixed images, never file_show raw JSON.
    expect(Object.hasOwn(guest.media?.states ?? {}, authorizedBlob)).toBe(true);
    expect(Object.hasOwn(guest.media?.states ?? {}, rawShownBlob)).toBe(false);

    // Downloading raw file_show blob is rejected without calling remote.readBlob.
    let rawErr = "";
    try {
      await guest.download(rawShownBlob);
    } catch (cause) {
      rawErr = cause instanceof Error ? cause.message : String(cause);
    }
    expect(rawErr).toBe("This file is not in the open conversation.");
    expect(readBlobs).toEqual([]);

    // In-flight structured download cancels immediately when the share enters ended.
    const inflight = guest.download(authorizedBlob);
    await flush(5);
    expect(readBlobs).toEqual([authorizedBlob]);
    triggerEnded();
    let endedErr = "";
    try {
      await inflight;
    } catch (cause) {
      endedErr = cause instanceof Error ? cause.message : String(cause);
    }
    expect(endedErr.length).toBeGreaterThan(0);
    expect(streamCancelled).toBe(true);

    // Subsequent download after ended rejects without touching remote.readBlob.
    let afterErr = "";
    try {
      await guest.download(authorizedBlob);
    } catch (cause) {
      afterErr = cause instanceof Error ? cause.message : String(cause);
    }
    expect(afterErr).toBe("This shared conversation has ended.");
    expect(readBlobs).toEqual([authorizedBlob]);
  } finally {
    guest.close();
    State.open = origStateOpen;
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
