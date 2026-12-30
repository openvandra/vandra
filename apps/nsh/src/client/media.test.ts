import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { ImageSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { sniffImageType, TranscriptMedia } from "./media.ts";

const picture = (blob: string) => create(ImageSchema, { blob, mediaType: "image/png", size: 4n });
test("image reads are explicit, bounded and restricted to the open transcript", async () => {
  let reads = 0;
  const statuses: string[] = [];
  const remote = {
    readBlob: async (_blob: string, options: { maxSize: number }) => {
      reads++;
      expect(options.maxSize).toBe(4 * 1024 * 1024);
      return {
        size: 4,
        stream: new ReadableStream<Uint8Array>({
          start(controller) {
            controller.enqueue(new Uint8Array([137, 80, 78, 71]));
            controller.close();
          },
        }),
      };
    },
  } as unknown as Remote;
  const media = new TranscriptMedia(remote, () => statuses.push(media.states.image.status));
  media.setImages([picture("image")]);
  expect(reads).toBe(0);
  expect(media.states.image.status).toBe("deferred");
  const unchanged = media.states;
  media.setImages([picture("image")]);
  expect(media.states).toBe(unchanged);
  await media.load("image");
  expect(statuses).toEqual(["loading", "loaded"]);
  expect(media.states.image.src).toBe("data:image/png;base64,iVBORw==");
  await media.load("image");
  expect(reads).toBe(1);
  let rejected = false;
  try {
    await media.load("unlisted");
  } catch {
    rejected = true;
  }
  expect(rejected).toBe(true);
  expect(reads).toBe(1);
  media.setImages([]);
  expect(media.states.image).toBeUndefined();
  media.close();
});

test("oversized images become unavailable and closing discards late reads", async () => {
  let cancelled = false;
  const remote = {
    readBlob: async () => ({
      size: 5 * 1024 * 1024,
      stream: new ReadableStream<Uint8Array>({
        cancel() {
          cancelled = true;
        },
      }),
    }),
  } as unknown as Remote;
  const media = new TranscriptMedia(remote, () => {});
  media.setImages([picture("large")]);
  await media.load("large");
  expect(media.states.large.status).toBe("unavailable");
  expect(cancelled).toBe(true);
  let resolve!: (value: unknown) => void;
  let updates = 0;
  const late = new TranscriptMedia(
    {
      readBlob: () =>
        new Promise((done) => {
          resolve = done;
        }),
    } as unknown as Remote,
    () => {
      updates++;
    },
  );
  late.setImages([picture("late")]);
  const pending = late.load("late");
  late.close();
  resolve({
    size: 0,
    stream: new ReadableStream({
      start(controller) {
        controller.close();
      },
    }),
  });
  await pending;
  expect(updates).toBe(1);
  expect(late.states).toEqual({});
});

test("near previews latch, queue within two reads, and leave large images explicit", async () => {
  const reads: string[] = [];
  const finish: (() => void)[] = [];
  const remote = {
    readBlob: async (blob: string) => {
      reads.push(blob);
      await new Promise<void>((resolve) => finish.push(resolve));
      return {
        size: 4,
        stream: new ReadableStream<Uint8Array>({
          start(c) {
            c.enqueue(new Uint8Array([137, 80, 78, 71]));
            c.close();
          },
        }),
      };
    },
  } as unknown as Remote;
  const media = new TranscriptMedia(remote, () => {});
  const large = picture("large");
  large.size = 5n * 1024n * 1024n;
  media.setImages([picture("first"), picture("second"), picture("third"), picture("far"), large]);
  media.near(["first", "second", "third", "large", "unknown"]);
  expect(reads).toEqual(["first", "second"]);
  finish.shift()!();
  await new Promise((resolve) => setTimeout(resolve, 0));
  expect(reads).toEqual(["first", "second", "third"]);
  media.near(["first", "second", "third"]);
  expect(reads.length).toBe(3);
  expect(media.states.far.status).toBe("deferred");
  expect(media.states.large.status).toBe("deferred");
  media.close();
  for (const done of finish) done();
  media.near(["far"]);
  expect(reads.length).toBe(3);
});

test("TranscriptMedia.owns accepts frame-lagged states from the same instance and rejects others", () => {
  const remote = { readBlob: async () => new Promise(() => {}) } as unknown as Remote;
  const media = new TranscriptMedia(remote, () => {});
  const other = new TranscriptMedia(remote, () => {});
  const initial = media.states;
  media.setImages([picture("a")]);
  const afterA = media.states;
  media.setImages([picture("a"), picture("b")]);
  const afterB = media.states;

  expect(afterA).not.toBe(afterB);
  expect(media.owns(initial)).toBe(true);
  expect(media.owns(afterA)).toBe(true);
  expect(media.owns(afterB)).toBe(true);
  expect(media.owns(other.states)).toBe(false);
  expect(other.owns(afterB)).toBe(false);

  media.close();
  expect(media.owns(afterB)).toBe(false);
  other.close();
});

test("sniffImageType and TranscriptMedia.load support GIF and WebP bytes without declared type", async () => {
  const gif = new Uint8Array([0x47, 0x49, 0x46, 0x38, 0x39, 0x61, 0x01, 0x00]);
  const webp = new Uint8Array([
    0x52, 0x49, 0x46, 0x46, 0x04, 0x00, 0x00, 0x00, 0x57, 0x45, 0x42, 0x50,
  ]);
  expect(sniffImageType(gif)).toBe("image/gif");
  expect(sniffImageType(webp)).toBe("image/webp");
  expect(sniffImageType(new Uint8Array([1, 2, 3]), "IMAGE/PNG; charset=binary")).toBe("image/png");

  const blobs: Record<string, Uint8Array> = { gif, webp };
  const remote = {
    readBlob: async (blob: string) => {
      const data = blobs[blob]!;
      return {
        size: data.byteLength,
        stream: new ReadableStream<Uint8Array>({
          start(c) {
            c.enqueue(data);
            c.close();
          },
        }),
      };
    },
  } as unknown as Remote;
  const media = new TranscriptMedia(remote, () => {});
  media.setImages([
    create(ImageSchema, { blob: "gif", mediaType: "", size: BigInt(gif.byteLength) }),
    create(ImageSchema, {
      blob: "webp",
      mediaType: "IMAGE/WEBP; foo=bar",
      size: BigInt(webp.byteLength),
    }),
  ]);
  await media.load("gif");
  await media.load("webp");
  expect(media.states.gif.status).toBe("loaded");
  expect(media.states.gif.src?.startsWith("data:image/gif;base64,")).toBe(true);
  expect(media.states.webp.status).toBe("loaded");
  expect(media.states.webp.src?.startsWith("data:image/webp;base64,")).toBe(true);
  media.close();
});

test("TranscriptMedia classifies failure reasons without leaking remote text", async () => {
  const cases: Record<string, () => Promise<{ size: number; stream: ReadableStream<Uint8Array> }>> =
    {
      big: async () => ({
        size: 5 * 1024 * 1024,
        stream: new ReadableStream({
          start(c) {
            c.close();
          },
        }),
      }),
      badType: async () => ({
        size: 4,
        stream: new ReadableStream({
          start(c) {
            c.enqueue(new Uint8Array([0x00, 0x00, 0x00, 0x00]));
            c.close();
          },
        }),
      }),
      short: async () => ({
        size: 10,
        stream: new ReadableStream({
          start(c) {
            c.enqueue(new Uint8Array([137, 80, 78, 71]));
            c.close();
          },
        }),
      }),
      boom: async () => {
        throw new Error("secret remote stack detail");
      },
    };
  const remote = {
    readBlob: (blob: string) => cases[blob]!(),
  } as unknown as Remote;
  const media = new TranscriptMedia(remote, () => {});
  media.setImages([
    picture("big"),
    create(ImageSchema, { blob: "badType", mediaType: "application/octet-stream", size: 4n }),
    picture("short"),
    picture("boom"),
  ]);
  for (const id of Object.keys(cases)) await media.load(id);
  expect(media.states.big.error).toBe("too-large");
  expect(media.states.badType.error).toBe("unsupported");
  expect(media.states.short.error).toBe("incomplete");
  expect(media.states.boom.error).toBe("failed");
  expect(JSON.stringify(media.states).includes("secret remote stack detail")).toBe(false);
  media.close();
});
