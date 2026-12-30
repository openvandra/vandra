import { create } from "@bufbuild/protobuf";
import { ImageSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { languagePreference } from "../language.ts";
import { isMeasuredVisible, nextLayoutSize } from "./NearTranscriptImages.tsx";
import { shownFileDescription } from "./ShownFiles.tsx";
import {
  formatMediaBytes,
  imageErrorText,
  requestImage,
  transcriptImages,
} from "./transcriptMedia.ts";

test("image state distinguishes unavailable, deferred and loaded blobs", () => {
  const images = [create(ImageSchema, {}), create(ImageSchema, { blob: "image" })];
  const loaded: string[] = [];
  const load = (blob: string) => {
    loaded.push(blob);
  };
  const pending = transcriptImages(images, {}, load, "Image");
  expect(pending.map((image) => image.status)).toEqual(["error", "deferred"]);
  requestImage(pending, 0, load);
  requestImage(pending, 1, load);
  requestImage(pending, 2, load);
  expect(loaded).toEqual(["image"]);
  expect(
    transcriptImages(
      images,
      { image: { src: "data:image/png;base64,AA==" } },
      undefined,
      "Image",
    )[1]?.status,
  ).toBe("done");
});

test("queued automatic pictures use their declared dimensions and reserve the load action for large images", () => {
  const small = create(ImageSchema, {
    blob: "small",
    width: 1140,
    height: 820,
    size: 83000n,
    mediaType: "image/png",
  });
  const large = create(ImageSchema, {
    blob: "large",
    width: 390,
    height: 820,
    size: 5242880n,
    mediaType: "image/png",
  });
  const items = transcriptImages([small, large], {}, () => {}, "Image", true);
  expect(items.map(({ width, height, status }) => [width, height, status])).toEqual([
    [1140, 820, "pending"],
    [390, 820, "deferred"],
  ]);
  expect(items[1]?.fileSize).toBe("5.0 MB");
});

test("offline unloaded images do not stay stuck in loading and errors carry localized reasons", () => {
  languagePreference.set("en");
  const img = create(ImageSchema, {
    blob: "offline-img",
    width: 640,
    height: 480,
    size: 42_000n,
    mediaType: "image/png",
  });
  const offline = transcriptImages([img], {}, () => {}, "Image", true, false);
  expect(offline[0]?.status).toBe("deferred");
  expect(offline[0]?.fileSize).toBe(formatMediaBytes(42_000));

  const failed = transcriptImages(
    [img],
    { "offline-img": { status: "error", error: "too-large" } },
    () => {},
    "Image",
    true,
    true,
  );
  expect(failed[0]?.status).toBe("error");
  expect(failed[0]?.description).toBe(imageErrorText("too-large"));
});

test("shownFileDescription explains unsupported inline video playback and formats sizes", () => {
  languagePreference.set("en");
  const video = shownFileDescription({
    mediaType: "video/mp4",
    size: 4_500_000,
  });
  expect(video).toContain("4.3 MB");
  expect(video).toContain("not supported");

  const doc = shownFileDescription({
    mediaType: "text/plain",
    size: 2048,
  });
  expect(doc).toBe("2.0 KB");
});

test("isMeasuredVisible uses bounds.size and pagePosition and rejects 0-height startup viewports", () => {
  const zeroBox = {
    bounds: { size: { width: 390, height: 0 } },
    pagePosition: { x: 0, y: 0 },
  };
  const visibleFrame = {
    bounds: { size: { width: 300, height: 200 } },
    pagePosition: { x: 0, y: 20 },
  };
  expect(isMeasuredVisible(visibleFrame, zeroBox)).toBe(false);

  const openBox = {
    bounds: { size: { width: 390, height: 700 } },
    pagePosition: { x: 0, y: 0 },
  };
  const zeroFrame = {
    bounds: { size: { width: 300, height: 0 } },
    pagePosition: { x: 0, y: 20 },
  };
  const offscreenFrame = {
    bounds: { size: { width: 300, height: 200 } },
    pagePosition: { x: 0, y: 1500 },
  };
  expect(isMeasuredVisible(zeroFrame, openBox)).toBe(false);
  expect(isMeasuredVisible(visibleFrame, openBox)).toBe(true);
  expect(isMeasuredVisible(offscreenFrame, openBox)).toBe(false);
});

test("nextLayoutSize resets on zero height so returning to the same height still triggers", () => {
  const first = nextLayoutSize(undefined, { width: 390, height: 600 });
  expect(first).toEqual({ next: { width: 390, height: 600 }, changed: true });

  const same = nextLayoutSize(first.next, { width: 390, height: 600 });
  expect(same).toEqual({ next: { width: 390, height: 600 }, changed: false });

  const collapsed = nextLayoutSize(same.next, { width: 390, height: 0 });
  expect(collapsed).toEqual({ next: undefined, changed: false });

  const restored = nextLayoutSize(collapsed.next, { width: 390, height: 600 });
  expect(restored).toEqual({ next: { width: 390, height: 600 }, changed: true });
});
