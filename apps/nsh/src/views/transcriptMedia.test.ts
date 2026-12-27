import { create } from "@bufbuild/protobuf";
import { ImageSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { requestImage, transcriptImages } from "./transcriptMedia.ts";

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
});
