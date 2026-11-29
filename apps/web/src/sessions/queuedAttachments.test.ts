import { expect, it } from "vitest";
import { queueThumbs } from "./queuedAttachments.ts";

it("shows a queued picture by its thumbnail once read, and other files as files", () => {
  const attached = [
    { blob: "a", name: "shot.png", mediaType: "image/png" },
    { blob: "b", name: "notes.png", mediaType: "text/plain" },
    { blob: "c", name: "photo.JPG" },
    { blob: "d", name: "report.pdf" },
  ];
  expect(queueThumbs(attached, { a: "blob:a" })).toEqual([
    { id: "0", name: "shot.png", kind: "image", src: "blob:a" },
    { id: "1", name: "notes.png", kind: "file" },
    { id: "2", name: "photo.JPG", kind: "image" },
    { id: "3", name: "report.pdf", kind: "file" },
  ]);
});
