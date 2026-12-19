import { PathKind } from "@vandra/app";
import { afterEach, expect, it, vi } from "vitest";
import {
  buildDirectoryPage,
  looksBinary,
  maxMediaPreviewBytes,
  maxTextPreviewBytes,
  ObjectUrlPool,
  pageBlobUrls,
  previewKind,
  readBlobBytes,
} from "./pathOpen.ts";

afterEach(() => {
  vi.restoreAllMocks();
});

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
    expect(page.content.details).toBeUndefined();
  }
});

it("shows truncation details on a partial directory listing", () => {
  const page = buildDirectoryPage(
    {
      $typeName: "vandra.app.v1.PathInfo",
      path: "/work/huge",
      name: "huge",
      kind: PathKind.DIRECTORY,
      size: 0n,
      mediaType: "",
      modifiedMs: 0n,
      blob: "",
      width: 0,
      height: 0,
      parent: "/work",
      partial: true,
      entries: [
        {
          $typeName: "vandra.app.v1.PathEntry",
          name: "a.txt",
          path: "/work/huge/a.txt",
          kind: PathKind.FILE,
          size: 1n,
          modifiedMs: 0n,
        },
      ],
    },
    { partialLabel: (n) => `First ${n} entries` },
  );
  expect(page.content.type).toBe("files");
  if (page.content.type === "files") {
    expect(page.content.details).toEqual(["First 1 entries"]);
  }
});

it("retains blob URLs referenced by open pages and revokes unreferenced ones", () => {
  let seq = 0;
  vi.spyOn(URL, "createObjectURL").mockImplementation(() => `blob:item-${++seq}`);
  const revoked: string[] = [];
  vi.spyOn(URL, "revokeObjectURL").mockImplementation((u) => void revoked.push(u));

  const pool = new ObjectUrlPool();
  const u1 = pool.create(new Blob(["a"]));
  const u2 = pool.create(new Blob(["b"]));
  // Creating a second URL does not revoke the first while it may still be open.
  expect(revoked).toEqual([]);

  const livePage = {
    id: "path:/a.png",
    title: "a.png",
    content: { type: "image" as const, src: u2, alt: "a.png", download: u2 },
  };
  pool.retain(new Set(pageBlobUrls(livePage)));
  expect(revoked).toEqual([u1]);

  pool.clear();
  expect(revoked).toEqual([u1, u2]);
});

it("cancels readBlobBytes when the abort signal fires", async () => {
  const ac = new AbortController();
  ac.abort();
  const client = {
    readBlob: vi.fn(),
  };
  await expect(readBlobBytes(client, "file/1", 10, 100, ac.signal)).rejects.toThrow(/aborted/i);
  expect(client.readBlob).not.toHaveBeenCalled();
});

it("releases a preview stream that arrives after the session changed", async () => {
  const ac = new AbortController();
  const cancel = vi.fn();
  const stream = new ReadableStream<Uint8Array>({ cancel });
  const client = {
    readBlob: async () => ({ stream, size: 10, from: 0, digest: new Uint8Array(32) }),
  };
  const pending = readBlobBytes(client, "file/1", 10, 100, ac.signal);
  ac.abort();
  await expect(pending).rejects.toThrow(/aborted/i);
  expect(cancel).toHaveBeenCalledOnce();
});
