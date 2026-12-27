import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { ImageSchema, ItemSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { installFakeClock } from "./blackhole-remote.ts";
import { TranscriptMedia } from "./media.ts";
import { collectTranscriptImages } from "./transcript-images.ts";

const image = (blob: string) =>
  create(ImageSchema, { blob, mediaType: "image/png", size: 407000n, width: 2800, height: 2170 });
const bytes = () => ({
  size: 4,
  stream: new ReadableStream<Uint8Array>({
    start(c) {
      c.enqueue(new Uint8Array([137, 80, 78, 71]));
      c.close();
    },
  }),
});
// A stream read, its deadline wrapper and encoding each enqueue more
// microtasks. Drain those jobs without advancing to the timeout.
async function settleRead(clock: ReturnType<typeof installFakeClock>) {
  for (let i = 0; i < 5; i++) await clock.advance(1);
}

const pair = () => {
  const shown = [
    { blob: "image/paint", type: "image/png", size: 407000, width: 2800, height: 2170 },
  ];
  return [
    create(ItemSchema, {
      id: "call",
      kind: { case: "toolCall", value: { callId: "chart", tool: "file_show" } },
    }),
    create(ItemSchema, {
      id: "result",
      kind: { case: "toolResult", value: { callId: "chart", output: JSON.stringify({ shown }) } },
    }),
  ];
};

test("a second incomplete reference cannot disable a visible shown picture", async () => {
  const items = [
    ...pair(),
    create(ItemSchema, {
      id: "comment",
      kind: { case: "user", value: { steer: true, images: [{ blob: "image/paint" }] } },
    }),
  ];
  const media = new TranscriptMedia({ readBlob: async () => bytes() } as unknown as Remote);
  try {
    media.setImages(collectTranscriptImages(items, []));
    media.near(["image/paint"]);
    await new Promise<void>((done) => setTimeout(done, 0));
    expect(media.states["image/paint"].status).toBe("loaded");
  } finally {
    media.close();
  }
});

test("a result without an authorized tool call cannot enable a new preview", () => {
  const [call, result] = pair();
  expect(collectTranscriptImages([result], [])).toHaveLength(0);
  expect(collectTranscriptImages([result, call], [])).toHaveLength(1);
});

test("visible reads have a total deadline even while bytes keep arriving", async () => {
  const clock = installFakeClock();
  let controller!: ReadableStreamDefaultController<Uint8Array>;
  let cancelled = 0,
    reads = 0;
  const media = new TranscriptMedia({
    readBlob: async () =>
      ++reads === 1
        ? {
            size: 100,
            stream: new ReadableStream<Uint8Array>({
              start(c) {
                controller = c;
              },
              cancel() {
                cancelled++;
              },
            }),
          }
        : bytes(),
  } as unknown as Remote);
  try {
    media.setImages([image("slow")]);
    media.near(["slow"]);
    await clock.advance(1);
    for (let n = 0; n < 4; n++) {
      await clock.advance(1500);
      controller.enqueue(new Uint8Array([1]));
    }
    await clock.advance(4500);
    expect(media.states.slow.status).toBe("unavailable");
    expect(cancelled).toBe(1);
    await media.load("slow");
    expect(media.states.slow.status).toBe("loaded");
    expect(reads).toBe(2);
  } finally {
    media.close();
    clock.restore();
  }
});

test("a lost registration cannot hold a manual callback forever or authorize a read", async () => {
  const clock = installFakeClock();
  let reads = 0;
  const media = new TranscriptMedia({
    readBlob: async () => {
      reads++;
      return bytes();
    },
  } as unknown as Remote);
  try {
    media.near(["missing"]);
    let done = false;
    void media.load("missing").then(() => {
      done = true;
    });
    await clock.advance(10500);
    expect(done).toBe(true);
    expect(reads).toBe(0);
    media.setImages([image("missing")]);
    await settleRead(clock);
    expect(media.states.missing.status).toBe("loaded");
  } finally {
    media.close();
    clock.restore();
  }
});

test("two stalled reads cannot hide the next visible image indefinitely", async () => {
  const clock = installFakeClock();
  let reads = 0;
  const media = new TranscriptMedia({
    readBlob: async () => (++reads <= 2 ? new Promise(() => {}) : bytes()),
  } as unknown as Remote);
  try {
    media.setImages(["left", "right", "next"].map(image));
    media.near(["left", "right", "next"]);
    await clock.advance(10500);
    expect(reads).toBe(3);
    expect(media.states.next.status).toBe("loaded");
    expect(media.states.left.status).toBe("unavailable");
    media.close();
    expect(clock.pendingTimers()).toBe(0);
  } finally {
    media.close();
    clock.restore();
  }
});

test("repeated handoffs release viewers, timers and reservations without logging ids", async () => {
  const clock = installFakeClock();
  const media = new TranscriptMedia({ readBlob: async () => bytes() } as unknown as Remote);
  try {
    for (let n = 0; n < 100; n++) {
      const id = `private-${n}`;
      const release = media.near([id], {}, true);
      media.setImages([image(id)]);
      await settleRead(clock);
      expect(media.states[id].status).toBe("loaded");
      release?.();
      media.setImages([]);
      await clock.advance(1);
      expect(media.diagnostics().watchers).toBe(0);
      expect(media.diagnostics().reading).toBe(0);
      expect(media.bytes).toBe(0);
      expect(clock.pendingTimers()).toBe(0);
    }
    expect(media.diagnostics().reads).toBe(100);
    expect(media.diagnostics().peak).toBe(1);
    expect(JSON.stringify(media.diagnostics()).includes("private")).toBe(false);
  } finally {
    media.close();
    clock.restore();
  }
});

test("queued and reading counters do not include offscreen or large manual entries", async () => {
  const clock = installFakeClock();
  const media = new TranscriptMedia({
    readBlob: async () => new Promise(() => {}),
  } as unknown as Remote);
  try {
    const big = image("manual");
    big.size = 5242880n;
    media.setImages([big, ...["one", "two", "three", "far"].map(image)]);
    media.near(["one", "two", "three", "manual"]);
    expect(media.diagnostics().queued).toBe(1);
    expect(media.diagnostics().reading).toBe(2);
    expect(media.diagnostics().peak).toBe(2);
    media.setConnected(false);
    await clock.advance(1);
    expect(media.diagnostics().reading).toBe(0);
    expect(clock.pendingTimers()).toBe(0);
  } finally {
    media.close();
    clock.restore();
  }
});
