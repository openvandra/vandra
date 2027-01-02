import { create } from "@bufbuild/protobuf";
import { AttachmentSchema, ImageSchema, ItemSchema } from "@vandra/app";
import type { MediaItem } from "agentui/native";
import { expect, test } from "nsh/test";
import { hasGuestAuthorizedBlob } from "../client/files.ts";
import { languagePreference } from "../language.ts";
import { isMeasuredVisible, nextLayoutSize } from "./NearTranscriptImages.tsx";
import {
  guardTranscriptImageOpen,
  type OpenTranscriptImageOptions,
} from "./OpenTranscriptImage.ts";
import { shownFileDescription } from "./ShownFiles.tsx";
import {
  formatMediaBytes,
  imageErrorText,
  requestImage,
  sentImageDownloadTarget,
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

test("guardTranscriptImageOpen enforces active state, authorized blobs, and scope", () => {
  expect(
    guardTranscriptImageOpen(undefined, {
      scope: "guest:01020304",
      isActive: () => true,
      canOpenBlob: () => true,
    }),
  ).toBeUndefined();

  const forwarded: Array<{
    image: MediaItem | undefined;
    options: OpenTranscriptImageOptions | undefined;
  }> = [];
  const checkedBlobs: string[] = [];
  let active = true;
  const authorized = new Set(["share/01020304/image/s/user/0"]);
  const guarded = guardTranscriptImageOpen(
    (image, options) => {
      forwarded.push({ image, options });
    },
    {
      scope: "guest:01020304",
      isActive: () => active,
      canOpenBlob: (blob) => {
        checkedBlobs.push(blob);
        return authorized.has(blob);
      },
    },
  )!;

  const validImg: MediaItem = {
    id: "share/01020304/image/s/user/0",
    kind: "image",
    src: "data:image/png;base64,AA==",
  };
  const localImg: MediaItem = {
    id: "local:preview:0",
    kind: "image",
    src: "data:image/png;base64,AA==",
  };
  const noIdImg: MediaItem = { kind: "image", src: "data:image/png;base64,AA==" };
  const unauthorizedImg: MediaItem = {
    id: "image/s/shown/0000000000000001/0",
    kind: "image",
    src: "data:image/png;base64,AA==",
  };

  // Authorized remote, local, and id-less images open while active and pin the guest scope.
  guarded(validImg, { scope: "guest:01020304" });
  guarded(localImg);
  guarded(noIdImg, { scope: "guest:01020304" });
  expect(checkedBlobs).toEqual(["share/01020304/image/s/user/0"]);
  expect(forwarded).toEqual([
    { image: validImg, options: { scope: "guest:01020304" } },
    { image: localImg, options: { scope: "guest:01020304" } },
    { image: noIdImg, options: { scope: "guest:01020304" } },
  ]);

  // Unauthorized blobs and foreign/empty scopes are rejected.
  guarded(unauthorizedImg, { scope: "guest:01020304" });
  guarded(validImg, { scope: "guest:deadbeef" });
  guarded(validImg, { scope: "" });
  expect(forwarded).toHaveLength(3);

  // Late opens after ended/disposed cannot reopen even already-decoded or local images.
  active = false;
  guarded(validImg, { scope: "guest:01020304" });
  guarded(localImg, { scope: "guest:01020304" });
  guarded(noIdImg);
  expect(forwarded).toHaveLength(3);

  // Close forwards only for this guest scope and drops foreign scopes.
  guarded(undefined, { scope: "guest:deadbeef" });
  guarded(undefined, { scope: "" });
  guarded(undefined);
  guarded(undefined, { scope: "guest:01020304" });
  expect(forwarded.slice(3)).toEqual([
    { image: undefined, options: { scope: "guest:01020304" } },
    { image: undefined, options: { scope: "guest:01020304" } },
  ]);
});

test("sentImageDownloadTarget prefers original attachment and authorizes guest fallback", () => {
  const sid = "01020304";
  const guestBlob = `share/${sid}/image/s/user/0`;
  const guestImage = create(ImageSchema, {
    blob: guestBlob,
    mediaType: "image/png",
    size: 64n,
  });
  const guestItems = [
    create(ItemSchema, {
      id: "u1",
      kind: { case: "user", value: { text: "photo", images: [guestImage] } },
    }),
  ];
  const guestCanDownload = (file: { blob: string }) =>
    hasGuestAuthorizedBlob(guestItems, [], sid, file.blob);

  // Guest turns omit attachments: authorized structured user.images fall back cleanly.
  expect(
    sentImageDownloadTarget({
      picture: undefined,
      image: guestImage,
      fallbackName: "Image",
      canDownloadFile: guestCanDownload,
    }),
  ).toEqual({
    blob: guestBlob,
    name: "Image",
    mediaType: "image/png",
    size: 64,
  });

  // Fallback requires explicit canDownloadFile authorization and rejects invalid blobs.
  expect(
    sentImageDownloadTarget({
      picture: undefined,
      image: guestImage,
      fallbackName: "Image",
    }),
  ).toBeUndefined();
  expect(
    sentImageDownloadTarget({
      picture: undefined,
      image: create(ImageSchema, { blob: "image/s/user/0", mediaType: "image/png", size: 64n }),
      fallbackName: "Image",
      canDownloadFile: guestCanDownload,
    }),
  ).toBeUndefined();
  let checkedLocalOrEmpty = false;
  for (const invalid of ["", "local:preview:0"]) {
    expect(
      sentImageDownloadTarget({
        picture: undefined,
        image: create(ImageSchema, { blob: invalid, mediaType: "image/png", size: 64n }),
        fallbackName: "Image",
        canDownloadFile: () => {
          checkedLocalOrEmpty = true;
          return true;
        },
      }),
    ).toBeUndefined();
  }
  expect(checkedLocalOrEmpty).toBe(false);

  // Original attachment image takes priority over the transcript copy when present.
  const originalPicture = create(AttachmentSchema, {
    blob: "upload/0",
    name: "diagram.png",
    image: create(ImageSchema, {
      blob: "image/s/turn/0",
      mediaType: "image/webp",
      size: 128n,
    }),
  });
  expect(
    sentImageDownloadTarget({
      picture: originalPicture,
      image: guestImage,
      fallbackName: "Image",
      canDownloadFile: (file) => file.blob === "image/s/turn/0",
    }),
  ).toEqual({
    blob: "image/s/turn/0",
    name: "diagram.png",
    mediaType: "image/webp",
    size: 128,
  });
  // An unauthorized original attachment does not silently fall back to the copy blob.
  expect(
    sentImageDownloadTarget({
      picture: originalPicture,
      image: guestImage,
      fallbackName: "Image",
      canDownloadFile: (file) => file.blob === guestBlob,
    }),
  ).toBeUndefined();
});
