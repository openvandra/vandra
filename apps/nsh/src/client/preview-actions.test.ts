import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { AttachmentSchema, ImageSchema, ItemSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { TranscriptMedia } from "./media.ts";
import { collectTranscriptImages } from "./transcript-images.ts";

const picture = (blob: string) =>
  create(ImageSchema, { blob, mediaType: "image/png", size: 5n * 1024n * 1024n });
const success = () => ({
  size: 4,
  stream: new ReadableStream<Uint8Array>({
    start(c) {
      c.enqueue(new Uint8Array([137, 80, 78, 71]));
      c.close();
    },
  }),
});

test("a direct press on either shown image still works after eighteen user photos", async () => {
  const shown = [1140, 390].map((width, i) => ({
    blob: "image/sample/" + i,
    name: i ? "Portrait.png" : "Landscape.png",
    type: "image/png",
    width,
    height: 820,
    size: i ? 53000 : 83000,
  }));
  const items = [
    ...Array.from({ length: 18 }, (_, i) =>
      create(ItemSchema, {
        id: "sample" + i,
        kind: { case: "user", value: { images: [picture("user" + i)] } },
      }),
    ),
    create(ItemSchema, {
      id: "call",
      kind: { case: "toolCall", value: { callId: "pictures", tool: "file_show" } },
    }),
    create(ItemSchema, {
      id: "result",
      kind: {
        case: "toolResult",
        value: { callId: "pictures", output: JSON.stringify({ shown }) },
      },
    }),
  ];
  const reads: string[] = [];
  const media = new TranscriptMedia(
    {
      async readBlob(blob: string) {
        reads.push(blob);
        return success();
      },
    } as unknown as Remote,
    () => {},
  );
  media.setImages(collectTranscriptImages(items, []));
  for (const { blob } of shown) await media.load(blob);
  expect(reads).toEqual(shown.map((x) => x.blob));
  media.close();
});

test("a visible manual preview waits its turn when two reads are active", async () => {
  const reads: string[] = [];
  let release!: () => void;
  const gate = new Promise<void>((resolve) => {
    release = resolve;
  });
  const media = new TranscriptMedia(
    {
      async readBlob(blob: string) {
        reads.push(blob);
        await gate;
        return success();
      },
    } as unknown as Remote,
    () => {},
  );
  media.setImages(["first", "second", "large"].map(picture));
  media.near(["first", "second", "large"]);
  const a = media.load("first"),
    b = media.load("second"),
    c = media.load("large");
  expect(reads).toEqual(["first", "second"]);
  release();
  await Promise.all([a, b, c]);
  expect(reads).toEqual(["first", "second", "large"]);
  expect(media.states.large.status).toBe("loaded");
  media.close();
});

test("the failing card alone reports a retry without exposing a remote message", async () => {
  let fail = true;
  const media = new TranscriptMedia(
    {
      async readBlob(blob: string) {
        if (blob === "bad" && fail) throw new Error("private diagnostic");
        return success();
      },
    } as unknown as Remote,
    () => {},
  );
  media.setImages(["good", "bad"].map(picture));
  await media.load("good");
  await media.load("bad");
  expect(media.states.good.status).toBe("loaded");
  expect(media.states.bad.status).toBe("unavailable");
  expect(JSON.stringify(media.states).includes("private diagnostic")).toBe(false);
  fail = false;
  await media.load("bad");
  expect(media.states.bad.status).toBe("loaded");
  media.close();
});

test("a press before registration waits only for a watched blob in this transcript", async () => {
  const reads: string[] = [];
  const media = new TranscriptMedia({
    async readBlob(blob: string) {
      reads.push(blob);
      return success();
    },
  } as unknown as Remote);
  media.near(["late", "removed"]);
  const first = media.load("late"),
    removed = media.load("removed");
  expect(reads).toEqual([]);
  media.near(["late"]);
  media.setImages([picture("late"), picture("removed")]);
  await Promise.all([first, removed]);
  expect(reads).toEqual(["late"]);
  expect(media.states.late.status).toBe("loaded");
  media.close();
});

test("sent originals share their user row's distance even with later tool results", () => {
  const file = create(AttachmentSchema, { image: picture("original") });
  const items = [
    create(ItemSchema, {
      id: "ask",
      kind: { case: "user", value: { images: [picture("recorded")] } },
    }),
    create(ItemSchema, {
      id: "result",
      kind: { case: "toolResult", value: { images: [picture("later")] } },
    }),
  ];
  expect(collectTranscriptImages(items, [file], { ask: [file] }).map((i) => i.blob)).toEqual([
    "original",
    "recorded",
    "later",
  ]);
});
