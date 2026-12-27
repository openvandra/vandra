import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { ImageSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { installFakeClock } from "./blackhole-remote.ts";
import { FileDownload, sendFile, Upload } from "./files.ts";
import { TranscriptMedia } from "./media.ts";

test("a download releases its slot on timeout and closes a late stream", async () => {
  const clock = installFakeClock();
  let deliver!: (value: unknown) => void;
  const download = new FileDownload({
    readBlob: () =>
      new Promise((resolve) => {
        deliver = resolve;
      }),
  } as unknown as Remote);
  try {
    let problem = "";
    void download.read("late").catch((e) => {
      problem = String(e);
    });
    await clock.advance(60_000);
    expect(problem).toContain("in time");
    let cancelled = false;
    deliver({
      size: 1,
      stream: new ReadableStream({
        cancel() {
          cancelled = true;
        },
      }),
    });
    await clock.advance(1);
    expect(cancelled).toBe(true);
    const next = download.read("next");
    deliver({
      size: 0,
      stream: new ReadableStream({
        start(c) {
          c.close();
        },
      }),
    });
    expect((await next).length).toBe(0);
  } finally {
    download.close();
    clock.restore();
  }
});

test("a stalled preview stream cannot hold a loading slot forever", async () => {
  const clock = installFakeClock();
  let cancelled = false;
  const media = new TranscriptMedia(
    {
      readBlob: async () => ({
        size: 2,
        stream: new ReadableStream({
          cancel() {
            cancelled = true;
          },
        }),
      }),
    } as unknown as Remote,
    () => {},
  );
  try {
    media.setImages([create(ImageSchema, { blob: "image", mediaType: "image/png", size: 2n })]);
    const pending = media.load("image");
    await clock.advance(1);
    await clock.advance(60_000);
    expect(media.states.image.status).toBe("unavailable");
    expect(cancelled).toBe(true);
    await pending;
  } finally {
    media.close();
    clock.restore();
  }
});

test("a stalled attachment upload fails before message submission", async () => {
  const clock = installFakeClock();
  const upload = new Upload();
  let finish!: (blob: string) => void;
  let submitted = false;
  let problem = "";
  try {
    const pending = sendFile(
      new File(["file"], "sample.txt"),
      () =>
        new Promise<string>((resolve) => {
          finish = resolve;
        }),
      upload,
    )
      .then(() => {
        submitted = true;
      })
      .catch((e) => {
        problem = String(e);
      });
    await clock.advance(300_000);
    expect(problem).toContain("timed out");
    finish("late");
    await pending;
    expect(submitted).toBe(false);
    expect(upload.cancelled).toBe(true);
  } finally {
    upload.cancel();
    clock.restore();
  }
});
