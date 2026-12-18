import type { Remote } from "@bowl42/keywire/state";
import { type PathEntry, type PathInfo, PathKind, readPath } from "@vandra/app";
import type { ReactNode } from "react";
import type { BrowserFile, BrowserPage } from "@/components/browser";
import { fileSize } from "./attachments.ts";
import { type BlobReads, download } from "./fileDownload.ts";
import { saveFile } from "./fileSave.ts";

export const maxMediaPreviewBytes = 32 << 20;
export const maxTextPreviewBytes = 2 << 20;

export type PathPreviewKind =
  | "directory"
  | "image"
  | "video"
  | "audio"
  | "pdf"
  | "table"
  | "code"
  | "download";

const inlineImages = new Set(["image/png", "image/jpeg", "image/gif", "image/webp"]);
const inlineVideos = new Set(["video/mp4", "video/webm"]);
const textMimes = new Set([
  "application/json",
  "application/xml",
  "application/javascript",
  "application/x-javascript",
  "application/typescript",
  "application/x-yaml",
  "application/yaml",
  "application/toml",
  "application/x-sh",
  "application/x-shellscript",
  "application/sql",
  "image/svg+xml",
]);
const codeExtensions = new Set([
  "ts",
  "tsx",
  "mts",
  "cts",
  "js",
  "jsx",
  "mjs",
  "cjs",
  "go",
  "py",
  "rs",
  "rb",
  "java",
  "kt",
  "kts",
  "swift",
  "c",
  "cc",
  "cpp",
  "cxx",
  "h",
  "hh",
  "hpp",
  "cs",
  "php",
  "sh",
  "bash",
  "zsh",
  "fish",
  "ps1",
  "sql",
  "html",
  "htm",
  "css",
  "scss",
  "sass",
  "less",
  "xml",
  "svg",
  "yaml",
  "yml",
  "toml",
  "ini",
  "cfg",
  "conf",
  "env",
  "md",
  "mdx",
  "txt",
  "log",
  "json",
  "jsonc",
  "jsonl",
  "proto",
  "graphql",
  "gql",
  "dockerfile",
  "makefile",
  "cmake",
  "gradle",
  "tf",
  "hcl",
  "nix",
  "lua",
  "zig",
  "ex",
  "exs",
  "erl",
  "hs",
  "ml",
  "mli",
  "r",
  "jl",
  "dart",
  "vue",
  "svelte",
  "astro",
  "gitignore",
  "dockerignore",
  "editorconfig",
]);
const codeBasenames = new Set([
  "makefile",
  "dockerfile",
  "vagrantfile",
  "gemfile",
  "rakefile",
  "procfile",
  "justfile",
  "readme",
  "license",
  "changelog",
]);

function fileExt(name: string): string {
  const dot = name.lastIndexOf(".");
  if (dot <= 0 || dot === name.length - 1) return "";
  return name.slice(dot + 1).toLowerCase();
}

function baseMime(mediaType: string): string {
  return mediaType.split(";")[0]?.trim().toLowerCase() ?? "";
}

// previewKind classifies how a inspected Node path should be opened.
export function previewKind(
  info: Pick<PathInfo, "kind" | "name" | "mediaType" | "size">,
): PathPreviewKind {
  if (info.kind === PathKind.DIRECTORY) return "directory";
  if (info.kind !== PathKind.FILE) return "download";
  const size = Number(info.size);
  const mime = baseMime(info.mediaType);
  const ext = fileExt(info.name);
  if (inlineImages.has(mime)) return size <= maxMediaPreviewBytes ? "image" : "download";
  if (inlineVideos.has(mime)) return size <= maxMediaPreviewBytes ? "video" : "download";
  if (mime.startsWith("audio/")) return size <= maxMediaPreviewBytes ? "audio" : "download";
  if (mime === "application/pdf" || ext === "pdf") {
    return size <= maxMediaPreviewBytes ? "pdf" : "download";
  }
  if (
    mime === "text/csv" ||
    mime === "text/tab-separated-values" ||
    ext === "csv" ||
    ext === "tsv"
  ) {
    return size <= maxTextPreviewBytes ? "table" : "download";
  }
  if (
    mime.startsWith("text/") ||
    textMimes.has(mime) ||
    codeExtensions.has(ext) ||
    codeBasenames.has(info.name.toLowerCase())
  ) {
    return size <= maxTextPreviewBytes ? "code" : "download";
  }
  return "download";
}

// looksBinary checks the first 8 KiB for NUL bytes so binary data with a
// text-like extension is downloaded instead of rendered as garbled code.
export function looksBinary(bytes: Uint8Array): boolean {
  const end = Math.min(bytes.length, 8192);
  for (let i = 0; i < end; i++) {
    if (bytes[i] === 0) return true;
  }
  return false;
}

// readBlobBytes reads a bounded blob completely into memory for inline viewing.
export async function readBlobBytes(
  client: BlobReads,
  blob: string,
  size: number,
  maxBytes: number,
): Promise<Uint8Array> {
  const limit = Math.min(Math.max(size, 1), maxBytes);
  const read = await client.readBlob(blob, { maxSize: limit });
  const reader = read.stream.getReader();
  const chunks: Uint8Array[] = [];
  let total = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      total += value.byteLength;
      if (total > maxBytes) {
        await reader.cancel().catch(() => {});
        throw new Error("file is too large to preview");
      }
      chunks.push(value);
    }
  } finally {
    reader.releaseLock();
  }
  const out = new Uint8Array(total);
  let offset = 0;
  for (const chunk of chunks) {
    out.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return out;
}

// ObjectUrlPool keeps at most cap blob: URLs alive, revoking the oldest when
// full so opening many previews never leaks memory.
export class ObjectUrlPool {
  readonly #cap: number;
  readonly #urls = new Map<string, string>();

  constructor(cap = 32) {
    this.#cap = cap;
  }

  put(key: string, blob: Blob): string {
    const prev = this.#urls.get(key);
    if (prev) {
      URL.revokeObjectURL(prev);
      this.#urls.delete(key);
    }
    const url = URL.createObjectURL(blob);
    this.#urls.set(key, url);
    while (this.#urls.size > this.#cap) {
      const oldest = this.#urls.keys().next().value;
      if (oldest === undefined) break;
      const oldUrl = this.#urls.get(oldest);
      if (oldUrl) URL.revokeObjectURL(oldUrl);
      this.#urls.delete(oldest);
    }
    return url;
  }

  clear() {
    for (const url of this.#urls.values()) URL.revokeObjectURL(url);
    this.#urls.clear();
  }
}

export type PathClient = Pick<Remote, "query" | "readBlob">;

export interface BuildPathPageOptions {
  iconForEntry?: (entry: PathEntry) => ReactNode;
  parentIcon?: ReactNode;
  parentLabel?: string;
}

// buildDirectoryPage converts a directory PathInfo into a BrowserPage.
export function buildDirectoryPage(info: PathInfo, opts: BuildPathPageOptions = {}): BrowserPage {
  const files: BrowserFile[] = [];
  if (info.parent) {
    files.push({
      name: opts.parentLabel ?? "..",
      path: info.parent,
      ...(opts.parentIcon ? { icon: opts.parentIcon } : {}),
    });
  }
  for (const entry of info.entries) {
    const icon = opts.iconForEntry?.(entry);
    files.push({
      name: entry.name,
      path: entry.path,
      ...(icon ? { icon } : {}),
      ...(entry.kind === PathKind.FILE ? { size: Number(entry.size) } : {}),
      ...(entry.modifiedMs ? { modified: Number(entry.modifiedMs) } : {}),
    });
  }
  return {
    id: `path:${info.path}`,
    title: info.name || info.path,
    location: info.path,
    content: {
      type: "files",
      files,
    },
  };
}

// buildPreviewPage inspects info and, if previewable, reads its content into a
// BrowserPage. Returns null when the file should be downloaded or revealed
// instead of previewed inline.
export async function buildPreviewPage(
  client: PathClient,
  info: PathInfo,
  urls: ObjectUrlPool,
  opts: BuildPathPageOptions = {},
): Promise<BrowserPage | null> {
  const kind = previewKind(info);
  if (kind === "directory") return buildDirectoryPage(info, opts);
  if (kind === "download" || !info.blob) return null;

  const size = Number(info.size);
  const details = [fileSize(size)];
  const mime = baseMime(info.mediaType);

  if (kind === "image" || kind === "video" || kind === "audio" || kind === "pdf") {
    const bytes = await readBlobBytes(client, info.blob, size, maxMediaPreviewBytes);
    const blob = new Blob([bytes as Uint8Array<ArrayBuffer>], {
      type: mime || "application/octet-stream",
    });
    const src = urls.put(info.path, blob);
    if (kind === "image") {
      return {
        id: `path:${info.path}`,
        title: info.name,
        location: info.path,
        content: {
          type: "image",
          src,
          alt: info.name,
          ...(info.width ? { width: info.width } : {}),
          ...(info.height ? { height: info.height } : {}),
          details,
          download: src,
        },
      };
    }
    if (kind === "video" || kind === "audio") {
      return {
        id: `path:${info.path}`,
        title: info.name,
        location: info.path,
        content: {
          type: kind,
          src,
          details,
          download: src,
        },
      };
    }
    return {
      id: `path:${info.path}`,
      title: info.name,
      location: info.path,
      content: {
        type: "pdf",
        src,
        details,
        download: src,
      },
    };
  }

  const bytes = await readBlobBytes(client, info.blob, size, maxTextPreviewBytes);
  if (looksBinary(bytes)) return null;
  const text = new TextDecoder("utf-8").decode(bytes);
  if (kind === "table") {
    const blob = new Blob([bytes as Uint8Array<ArrayBuffer>], { type: mime || "text/csv" });
    const src = urls.put(info.path, blob);
    return {
      id: `path:${info.path}`,
      title: info.name,
      location: info.path,
      content: {
        type: "table",
        csv: text,
        separator:
          fileExt(info.name) === "tsv" || mime === "text/tab-separated-values" ? "\t" : ",",
        details,
        download: src,
      },
    };
  }

  return {
    id: `path:${info.path}`,
    title: info.name,
    location: info.path,
    content: {
      type: "code",
      code: text,
      defaultFormatted: fileExt(info.name) === "json" || mime === "application/json",
    },
  };
}

// downloadNodeFile streams an already-inspected file from the Node to disk.
export async function downloadNodeFile(client: BlobReads, info: PathInfo): Promise<void> {
  if (info.kind !== PathKind.FILE || !info.blob) {
    throw new Error("not a downloadable file");
  }
  const sink = await saveFile(info.name);
  if (!sink) return;
  await download(client, info.blob, Number(info.size), sink, () => {});
}

// downloadNodePath inspects path on the Node and streams it to disk.
export async function downloadNodePath(client: PathClient, path: string): Promise<void> {
  const info = await readPath(client, path);
  await downloadNodeFile(client, info);
}
