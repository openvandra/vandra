import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { ImageSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { installFakeClock } from "./blackhole-remote.ts";
import { TranscriptMedia } from "./media.ts";

const large = 4 * 1024 * 1024;
const ids = ["a", "b", "c", "d", "e"];
// The original size is deliberately different from the size on the wire.
const picture = (blob: string) => create(ImageSchema, { blob, mediaType: "image/webp", size: 42n });

async function withStreams(run: (fixture: ReturnType<typeof streams>) => Promise<void>) {
  const fixture = streams();
  try {
    await run(fixture);
  } finally {
    fixture.media.close();
    fixture.clock.restore();
  }
}

function streams() {
  const clock = installFakeClock();
  const opened: string[] = [];
  const cancelled: string[] = [];
  const writers = new Map<string, ReadableStreamDefaultController<Uint8Array>>();
  const sizes = new Map<string, number>();
  const media = new TranscriptMedia({
    async readBlob(blob: string) {
      opened.push(blob);
      return {
        size: sizes.get(blob) ?? large,
        stream: new ReadableStream<Uint8Array>({
          start(c) {
            writers.set(blob, c);
          },
          cancel() {
            writers.delete(blob);
            cancelled.push(blob);
          },
        }),
      };
    },
  } as unknown as Remote);
  media.setImages(ids.map(picture));
  async function settle() {
    // Flush stream jobs, zero-delay encoding yields and the next admission.
    for (let i = 0; i < 6; i++) await clock.advance(0);
  }
  async function transfer(kib: number) {
    await settle();
    let left = large;
    while (left && writers.has("a")) {
      const count = Math.min(left, kib * 1024);
      await clock.advance(1000);
      const writer = writers.get("a");
      if (!writer) break;
      writer.enqueue(new Uint8Array(count));
      left -= count;
      if (!left) writer.close();
      await settle();
    }
  }
  return { clock, media, opened, writers, cancelled, sizes, settle, transfer };
}

test("a full-size automatic preview can stream at 100 KiB/s", () =>
  withStreams(async ({ media, transfer, clock }) => {
    media.near(["a"]);
    await transfer(100);
    expect(media.states.a.status).toBe("loaded");
    expect(clock.pendingTimers()).toBe(0);
  }));

test("a 30 KiB/s preview reaches its automatic limit but finishes on retry", () =>
  withStreams(async ({ media, transfer, clock, cancelled }) => {
    media.near(["a"]);
    const start = clock.now();
    await transfer(30);
    expect(media.states.a.status).toBe("unavailable");
    expect(clock.now() - start).toBe(72000);
    expect(cancelled).toEqual(["a"]);
    const retry = media.load("a");
    await transfer(30);
    expect(media.states.a.status).toBe("loaded");
    await retry;
    expect(clock.pendingTimers()).toBe(0);
  }));

test("the total budget includes opening and empty chunks do not reset idle time", () =>
  withStreams(async ({ media, sizes, writers, clock, settle, cancelled, opened }) => {
    sizes.set("a", 100);
    media.near(["a", "b", "c", "d"]);
    await settle();
    for (let i = 0; i < 8; i++) {
      await clock.advance(990);
      writers.get("a")?.enqueue(new Uint8Array(1));
      await settle();
    }
    expect(cancelled).toEqual([]);
    await clock.advance(100);
    await settle();
    expect(cancelled).toEqual(["a"]);
    expect(opened).toEqual(["a", "b", "c"]);
    await clock.advance(21000);
    writers.get("b")?.enqueue(new Uint8Array(0));
    await settle();
    expect(media.states.b.status).toBe("loading");
    await clock.advance(1000);
    await settle();
    expect(cancelled).toEqual(["a", "b"]);
    expect(opened).toEqual(["a", "b", "c", "d"]);
  }));

test("each nonempty chunk gives a stalled stream another 30 seconds of idle time", () =>
  withStreams(async ({ media, writers, clock, settle, cancelled }) => {
    media.near(["a"]);
    await settle();
    await clock.advance(20000);
    writers.get("a")?.enqueue(new Uint8Array(1));
    await settle();
    await clock.advance(29999);
    expect(cancelled).toEqual([]);
    await clock.advance(1);
    await settle();
    expect(cancelled).toEqual(["a"]);
    expect(clock.pendingTimers()).toBe(0);
  }));

test("opening a preview has a short automatic and a longer manual deadline", async () => {
  const clock = installFakeClock();
  const media = new TranscriptMedia({ readBlob: () => new Promise(() => {}) } as unknown as Remote);
  try {
    media.setImages([picture("a")]);
    media.near(["a"]);
    await clock.advance(7999);
    expect(media.states.a.status).toBe("loading");
    await clock.advance(1);
    expect(media.states.a.status).toBe("unavailable");
    const retry = media.load("a");
    await clock.advance(29999);
    expect(media.states.a.status).toBe("loading");
    await clock.advance(1);
    await retry;
    expect(media.states.a.status).toBe("unavailable");
    expect(clock.pendingTimers()).toBe(0);
  } finally {
    media.close();
    clock.restore();
  }
});

for (const manual of [false, true]) {
  test(`five slow ${manual ? "retries" : "automatic previews"} finish in order`, () =>
    withStreams(async ({ media, sizes, writers, opened, clock, settle }) => {
      for (const id of ids) sizes.set(id, 128 * 1024);
      const finished: string[] = [];
      if (manual) {
        for (const id of ids) {
          media.unavailable(id);
          void media.load(id).then(() => {
            finished.push(id);
          });
        }
      } else media.near(ids);
      for (let i = 0; i < ids.length; i += 2) {
        await settle();
        expect(opened).toEqual(ids.slice(0, i + 2));
        await clock.advance(9000);
        expect(ids.some((id) => media.states[id].status === "unavailable")).toBe(false);
        if (manual) expect(finished).toHaveLength(i);
        for (const id of ids.slice(i, i + 2)) {
          const writer = writers.get(id)!;
          writer.enqueue(new Uint8Array(sizes.get(id)!));
          writer.close();
        }
        await settle();
      }
      expect(ids.every((id) => media.states[id].status === "loaded")).toBe(true);
      if (manual) expect(finished).toHaveLength(5);
      expect(clock.pendingTimers()).toBe(0);
    }));
}

for (const action of ["remove", "disconnect", "close"]) {
  test(`${action} releases active reads and registered retries even with a watcher`, () =>
    withStreams(async ({ media, clock, settle, cancelled, opened }) => {
      media.near(["a", "b", "c"]);
      let done = false;
      void media.load("c").then(() => {
        done = true;
      });
      await settle();
      if (action === "remove") media.setImages([]);
      else if (action === "disconnect") media.setConnected(false);
      else media.close();
      await settle();
      expect(done).toBe(true);
      expect(cancelled.sort()).toEqual(["a", "b"]);
      expect(opened).toEqual(["a", "b"]);
      expect(media.diagnostics().reading).toBe(0);
      expect(clock.pendingTimers()).toBe(0);
    }));
}

test("late registration stops the missing-entry timer before waiting for a slot", () =>
  withStreams(async ({ media, clock, opened, settle }) => {
    media.setImages(["a", "b"].map(picture));
    media.near(["a", "b", "c"]);
    let done = false;
    void media.load("c").then(() => {
      done = true;
    });
    await settle();
    await clock.advance(7000);
    media.setImages(ids.map(picture));
    await clock.advance(2000);
    expect(done).toBe(false);
    media.setImages(["a", "b"].map(picture));
    await settle();
    expect(done).toBe(true);
    expect(opened).toEqual(["a", "b"]);
  }));
