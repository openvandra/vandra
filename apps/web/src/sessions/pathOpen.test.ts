import { PathKind } from "@vandra/app";
import { expect, it } from "vitest";
import {
  buildDirectoryPage,
  looksBinary,
  maxMediaPreviewBytes,
  maxTextPreviewBytes,
  previewKind,
} from "./pathOpen.ts";

it("classifies file types and size limits for preview vs download", () => {
  expect(previewKind({ kind: PathKind.DIRECTORY, name: "src", mediaType: "", size: 0n })).toBe(
    "directory",
  );
  expect(
    previewKind({ kind: PathKind.FILE, name: "shot.png", mediaType: "image/png", size: 1024n }),
  ).toBe("image");
  expect(
    previewKind({
      kind: PathKind.FILE,
      name: "huge.png",
      mediaType: "image/png",
      size: BigInt(maxMediaPreviewBytes + 1),
    }),
  ).toBe("download");
  expect(
    previewKind({ kind: PathKind.FILE, name: "clip.mp4", mediaType: "video/mp4", size: 4096n }),
  ).toBe("video");
  expect(
    previewKind({
      kind: PathKind.FILE,
      name: "doc.pdf",
      mediaType: "application/pdf",
      size: 4096n,
    }),
  ).toBe("pdf");
  expect(
    previewKind({ kind: PathKind.FILE, name: "data.csv", mediaType: "text/csv", size: 512n }),
  ).toBe("table");
  expect(
    previewKind({
      kind: PathKind.FILE,
      name: "main.ts",
      mediaType: "application/octet-stream",
      size: 512n,
    }),
  ).toBe("code");
  expect(
    previewKind({
      kind: PathKind.FILE,
      name: "huge.log",
      mediaType: "text/plain",
      size: BigInt(maxTextPreviewBytes + 1),
    }),
  ).toBe("download");
  expect(
    previewKind({
      kind: PathKind.FILE,
      name: "archive.zip",
      mediaType: "application/zip",
      size: 1024n,
    }),
  ).toBe("download");
});

it("detects NUL bytes as binary", () => {
  expect(looksBinary(new Uint8Array([0x61, 0x62, 0x63]))).toBe(false);
  expect(looksBinary(new Uint8Array([0x61, 0x00, 0x63]))).toBe(true);
});

it("builds a directory page with parent navigation and file metadata", () => {
  const page = buildDirectoryPage({
    $typeName: "vandra.app.v1.PathInfo",
    path: "/work/src",
    name: "src",
    kind: PathKind.DIRECTORY,
    size: 0n,
    mediaType: "",
    modifiedMs: 0n,
    blob: "",
    width: 0,
    height: 0,
    parent: "/work",
    partial: false,
    entries: [
      {
        $typeName: "vandra.app.v1.PathEntry",
        name: "app",
        path: "/work/src/app",
        kind: PathKind.DIRECTORY,
        size: 0n,
        modifiedMs: 1000n,
      },
      {
        $typeName: "vandra.app.v1.PathEntry",
        name: "main.ts",
        path: "/work/src/main.ts",
        kind: PathKind.FILE,
        size: 42n,
        modifiedMs: 2000n,
      },
    ],
  });
  expect(page.location).toBe("/work/src");
  expect(page.content.type).toBe("files");
  if (page.content.type === "files") {
    expect(page.content.files.map((f) => f.path)).toEqual([
      "/work",
      "/work/src/app",
      "/work/src/main.ts",
    ]);
    expect(page.content.files[2]?.size).toBe(42);
  }
});
