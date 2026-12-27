import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { ImageSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { TranscriptMedia } from "./media.ts";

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
