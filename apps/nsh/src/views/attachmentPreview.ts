import { MAX_TEXT_PREVIEW_BYTES } from "../client/files.ts";
import type { ShownFile } from "./shownFiles.ts";

export const MAX_ATTACHMENT_PREVIEW_BYTES = MAX_TEXT_PREVIEW_BYTES;
export const MAX_TABLE_ROWS = 5_000;
export const MAX_TABLE_COLS = 100;

export type AttachmentPreviewKind = "markdown" | "table" | "code" | "text" | "unsupported";

export type AttachmentPreviewContent =
  | { kind: "markdown"; text: string }
  | { kind: "code"; text: string; language?: string; defaultFormatted?: boolean }
  | { kind: "text"; text: string }
  | {
      kind: "table";
      columns: { name: string }[];
      rows: string[][];
      totalRows?: number;
    };

export type AttachmentIconName =
  | "FileVideo"
  | "FileAudio"
  | "Image01"
  | "Csv01"
  | "FileZip"
  | "Pdf01"
  | "FileScript"
  | "Note01"
  | "File01";

const markdownExtensions = new Set(["md", "markdown", "mdx"]);
const tableExtensions = new Set(["csv", "tsv"]);
const textExtensions = new Set(["txt", "log", "text", "out"]);
const textBasenames = new Set(["readme", "license", "changelog", "authors", "notice"]);

// Matches web's safe text/code list (apps/web/src/sessions/pathOpen.ts).
// Active formats (html, svg, xml, js) are only ever previewed as plain source
// code in read-only CodeViewer, never rendered or executed.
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
  "xhtml",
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
  "diff",
  "patch",
]);

const codeBasenames = new Set([
  "makefile",
  "dockerfile",
  "vagrantfile",
  "gemfile",
  "rakefile",
  "procfile",
  "justfile",
]);

const codeMimes = new Set([
  "application/json",
  "application/xml",
  "application/xhtml+xml",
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
  "text/html",
  "text/css",
  "text/javascript",
  "text/xml",
  "text/x-python",
  "text/x-go",
  "text/x-rust",
  "text/x-c",
  "text/x-shellscript",
]);

const archiveExtensions = new Set(["zip", "tar", "gz", "tgz", "7z", "rar", "xz"]);
const spreadsheetExtensions = new Set(["csv", "tsv", "xls", "xlsx", "ods", "numbers"]);

function fileExt(name: string): string {
  const dot = name.lastIndexOf(".");
  if (dot <= 0 || dot === name.length - 1) return "";
  return name.slice(dot + 1).toLowerCase();
}

function baseMime(mediaType: string): string {
  return mediaType.split(";")[0]?.trim().toLowerCase() ?? "";
}

export function isJsonAttachment(file: Pick<ShownFile, "name" | "mediaType">): boolean {
  const ext = fileExt(file.name);
  return ext === "json" || baseMime(file.mediaType) === "application/json";
}

export function codeLanguageFor(file: Pick<ShownFile, "name" | "mediaType">): string | undefined {
  const ext = fileExt(file.name);
  if (ext) return ext;
  const lower = file.name.toLowerCase();
  if (lower === "makefile") return "makefile";
  if (lower === "dockerfile") return "dockerfile";
  const mime = baseMime(file.mediaType);
  if (mime === "application/json") return "json";
  if (mime === "image/svg+xml" || mime === "application/xml" || mime === "text/xml") return "xml";
  if (mime === "text/html" || mime === "application/xhtml+xml") return "html";
  if (mime === "application/javascript" || mime === "text/javascript") return "js";
  if (mime === "application/x-yaml" || mime === "application/yaml") return "yaml";
  if (mime === "application/toml") return "toml";
  if (mime === "application/x-sh" || mime === "application/x-shellscript") return "sh";
  if (mime === "application/sql") return "sql";
  return undefined;
}

export function attachmentIconName(
  file: Pick<ShownFile, "name" | "mediaType">,
): AttachmentIconName {
  const mime = baseMime(file.mediaType);
  const ext = fileExt(file.name);
  if (mime.startsWith("video/")) return "FileVideo";
  if (mime.startsWith("audio/")) return "FileAudio";
  if (mime.startsWith("image/") && mime !== "image/svg+xml") return "Image01";
  if (spreadsheetExtensions.has(ext) || mime === "text/csv" || mime === "text/tab-separated-values")
    return "Csv01";
  if (archiveExtensions.has(ext)) return "FileZip";
  if (mime === "application/pdf" || ext === "pdf") return "Pdf01";
  if (codeExtensions.has(ext) || codeBasenames.has(file.name.toLowerCase()) || codeMimes.has(mime))
    return "FileScript";
  if (
    markdownExtensions.has(ext) ||
    textExtensions.has(ext) ||
    textBasenames.has(file.name.toLowerCase()) ||
    mime.startsWith("text/")
  )
    return "Note01";
  return "File01";
}

/**
 * Classifies a shown attachment for bounded, read-only native preview.
 * Active formats (HTML, SVG, scripts) are strictly classified as source code
 * and never rendered as active content. Binary/media/oversize files stay
 * download-only.
 */
export function classifyAttachmentPreview(
  file: Pick<ShownFile, "name" | "mediaType" | "size">,
): AttachmentPreviewKind {
  if (!Number.isSafeInteger(file.size) || file.size < 0 || file.size > MAX_ATTACHMENT_PREVIEW_BYTES)
    return "unsupported";
  const mime = baseMime(file.mediaType);
  const ext = fileExt(file.name);
  const lowerName = file.name.toLowerCase();

  if (
    mime.startsWith("video/") ||
    mime.startsWith("audio/") ||
    (mime.startsWith("image/") && mime !== "image/svg+xml") ||
    mime === "application/pdf" ||
    ext === "pdf" ||
    archiveExtensions.has(ext)
  ) {
    return "unsupported";
  }
  if (markdownExtensions.has(ext) || mime === "text/markdown" || mime === "text/x-markdown") {
    return "markdown";
  }
  if (tableExtensions.has(ext) || mime === "text/csv" || mime === "text/tab-separated-values") {
    return "table";
  }
  if (codeExtensions.has(ext) || codeBasenames.has(lowerName) || codeMimes.has(mime)) {
    return "code";
  }
  if (textExtensions.has(ext) || textBasenames.has(lowerName) || mime.startsWith("text/")) {
    return "text";
  }
  return "unsupported";
}

export function canPreviewAttachment(
  file: Pick<ShownFile, "name" | "mediaType" | "size">,
): boolean {
  return classifyAttachmentPreview(file) !== "unsupported";
}

// Rejects NUL bytes in the first 8 KiB so binary files with text-like names
// are never rendered as garbled text.
export function looksBinary(bytes: Uint8Array): boolean {
  const end = Math.min(bytes.length, 8192);
  for (let i = 0; i < end; i++) {
    if (bytes[i] === 0) return true;
  }
  return false;
}

/**
 * Bounded RFC-4180 CSV/TSV parser for read-only TableViewer previews.
 */
export function parseDelimitedTable(
  text: string,
  separator: "," | "\t",
  maxRows = MAX_TABLE_ROWS,
  maxCols = MAX_TABLE_COLS,
): { columns: { name: string }[]; rows: string[][]; totalRows?: number } | undefined {
  const rowLimit = Math.max(0, maxRows);
  const colLimit = Math.max(1, maxCols);
  const maxStoredRows = rowLimit + 1; // +1 for header row
  const parsed: string[][] = [];
  let totalDataRows = 0;
  let lastDataRowBlank = false;
  let lastDataRowStored = false;
  let row: string[] = [];
  let colIndex = 0;
  let cell = "";
  let atCellStart = true;
  let quoted = false;
  let cellQuoted = false;

  const keepingCell = () => parsed.length < maxStoredRows && colIndex < colLimit;

  const pushRow = () => {
    const blank = colIndex === 0 && atCellStart && !cellQuoted;
    if (keepingCell()) row.push(cell);
    if (parsed.length === 0) {
      parsed.push(row);
    } else {
      totalDataRows++;
      const stored = parsed.length < maxStoredRows;
      if (stored) parsed.push(row);
      lastDataRowBlank = blank;
      lastDataRowStored = stored;
    }
    row = [];
    colIndex = 0;
    cell = "";
    atCellStart = true;
    cellQuoted = false;
  };

  for (let i = 0; i < text.length; i++) {
    const ch = text[i]!;
    if (quoted) {
      if (ch === '"') {
        if (text[i + 1] === '"') {
          if (keepingCell()) cell += '"';
          i++;
        } else {
          quoted = false;
        }
      } else if (keepingCell()) {
        cell += ch;
      }
    } else if (ch === '"' && atCellStart) {
      quoted = true;
      cellQuoted = true;
      atCellStart = false;
    } else if (ch === separator) {
      if (keepingCell()) row.push(cell);
      cell = "";
      colIndex++;
      atCellStart = true;
      cellQuoted = false;
    } else if (ch === "\n" || ch === "\r") {
      if (ch === "\r" && text[i + 1] === "\n") i++;
      pushRow();
    } else {
      atCellStart = false;
      if (keepingCell()) cell += ch;
    }
  }
  if (!atCellStart || colIndex > 0) pushRow();

  // Strip a trailing blank line only when it is the final row of the input.
  if (lastDataRowBlank) {
    totalDataRows = Math.max(0, totalDataRows - 1);
    if (lastDataRowStored) parsed.pop();
  }

  if (parsed.length === 0) return undefined;
  const header = parsed[0]!;
  if (header.length === 0 || (header.length === 1 && header[0] === "" && parsed.length === 1)) {
    return undefined;
  }
  const colCount = Math.min(
    colLimit,
    Math.max(header.length, ...parsed.slice(1).map((r) => r.length)),
  );
  const columns = Array.from({ length: colCount }, (_, index) => ({
    name: header[index]?.trim() || `Column ${index + 1}`,
  }));
  const rows = parsed
    .slice(1)
    .map((r) => Array.from({ length: colCount }, (_, index) => r[index] ?? ""));
  return {
    columns,
    rows,
    ...(totalDataRows > rows.length ? { totalRows: totalDataRows } : {}),
  };
}

export function decodeAttachmentPreview(
  file: Pick<ShownFile, "name" | "mediaType" | "size">,
  bytes: Uint8Array,
):
  | { ok: true; content: AttachmentPreviewContent }
  | { ok: false; reason: "type" | "too-large" | "binary" } {
  if (bytes.byteLength > MAX_ATTACHMENT_PREVIEW_BYTES) {
    return { ok: false, reason: "too-large" };
  }
  const kind = classifyAttachmentPreview({ ...file, size: bytes.byteLength });
  if (kind === "unsupported") return { ok: false, reason: "type" };
  if (looksBinary(bytes)) return { ok: false, reason: "binary" };

  let text: string;
  try {
    text = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
  } catch {
    return { ok: false, reason: "binary" };
  }

  if (kind === "markdown") {
    return { ok: true, content: { kind: "markdown", text } };
  }
  if (kind === "table") {
    const ext = fileExt(file.name);
    const sep: "," | "\t" =
      ext === "tsv" || baseMime(file.mediaType) === "text/tab-separated-values" ? "\t" : ",";
    const table = parseDelimitedTable(text, sep);
    if (table) {
      return { ok: true, content: { kind: "table", ...table } };
    }
    return { ok: true, content: { kind: "text", text } };
  }
  if (kind === "code") {
    return {
      ok: true,
      content: {
        kind: "code",
        text,
        language: codeLanguageFor(file),
        defaultFormatted: isJsonAttachment(file),
      },
    };
  }
  return { ok: true, content: { kind: "text", text } };
}
