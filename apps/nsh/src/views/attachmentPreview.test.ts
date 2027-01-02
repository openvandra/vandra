import { expect, test } from "nsh/test";
import {
  attachmentIconName,
  canPreviewAttachment,
  classifyAttachmentPreview,
  decodeAttachmentPreview,
  looksBinary,
  MAX_ATTACHMENT_PREVIEW_BYTES,
  parseDelimitedTable,
} from "./attachmentPreview.ts";

const enc = (text: string) => new TextEncoder().encode(text);

test("classifies safe text, markdown, code, and tables while isolating active formats", () => {
  expect(
    classifyAttachmentPreview({ name: "README.md", mediaType: "text/markdown", size: 120 }),
  ).toBe("markdown");
  expect(classifyAttachmentPreview({ name: "notes.txt", mediaType: "text/plain", size: 42 })).toBe(
    "text",
  );
  expect(classifyAttachmentPreview({ name: "LICENSE", mediaType: "", size: 100 })).toBe("text");
  expect(
    classifyAttachmentPreview({ name: "main.ts", mediaType: "application/typescript", size: 512 }),
  ).toBe("code");
  expect(
    classifyAttachmentPreview({ name: "config.json", mediaType: "application/json", size: 256 }),
  ).toBe("code");
  expect(classifyAttachmentPreview({ name: "Makefile", mediaType: "", size: 256 })).toBe("code");
  expect(classifyAttachmentPreview({ name: "metrics.csv", mediaType: "text/csv", size: 512 })).toBe(
    "table",
  );
  expect(
    classifyAttachmentPreview({
      name: "rows.tsv",
      mediaType: "text/tab-separated-values",
      size: 64,
    }),
  ).toBe("table");

  // Active web formats are strictly read-only source code, never rendered as active content.
  expect(classifyAttachmentPreview({ name: "index.html", mediaType: "text/html", size: 100 })).toBe(
    "code",
  );
  expect(
    classifyAttachmentPreview({ name: "diagram.svg", mediaType: "image/svg+xml", size: 100 }),
  ).toBe("code");
  expect(
    classifyAttachmentPreview({
      name: "script.js",
      mediaType: "application/javascript",
      size: 100,
    }),
  ).toBe("code");

  // Media, PDF, archives, and unknown binaries remain download-only.
  for (const file of [
    { name: "clip.mp4", mediaType: "video/mp4", size: 100 },
    { name: "voice.mp3", mediaType: "audio/mpeg", size: 100 },
    { name: "doc.pdf", mediaType: "application/pdf", size: 100 },
    { name: "bundle.zip", mediaType: "application/zip", size: 100 },
    { name: "blob.bin", mediaType: "application/octet-stream", size: 100 },
    { name: "huge.txt", mediaType: "text/plain", size: MAX_ATTACHMENT_PREVIEW_BYTES + 1 },
  ]) {
    expect(classifyAttachmentPreview(file)).toBe("unsupported");
    expect(canPreviewAttachment(file)).toBe(false);
  }
});

test("decodeAttachmentPreview rejects oversize, NUL binary, and invalid UTF-8 bytes", () => {
  const txt = { name: "notes.txt", mediaType: "text/plain", size: 10 };
  expect(decodeAttachmentPreview(txt, enc("hello\nworld"))).toEqual({
    ok: true,
    content: { kind: "text", text: "hello\nworld" },
  });

  // Misleading extension with NUL byte is rejected as binary.
  expect(looksBinary(new Uint8Array([0x41, 0x00, 0x42]))).toBe(true);
  expect(decodeAttachmentPreview(txt, new Uint8Array([0x41, 0x00, 0x42]))).toEqual({
    ok: false,
    reason: "binary",
  });

  // Invalid UTF-8 bytes are rejected rather than rendered as replacement garbage.
  expect(decodeAttachmentPreview(txt, new Uint8Array([0xff, 0xfe, 0xfd]))).toEqual({
    ok: false,
    reason: "binary",
  });

  // Actual payload exceeding MAX_ATTACHMENT_PREVIEW_BYTES is rejected even if declared size lied.
  const oversize = new Uint8Array(MAX_ATTACHMENT_PREVIEW_BYTES + 1);
  oversize.fill(0x61);
  expect(decodeAttachmentPreview(txt, oversize)).toEqual({
    ok: false,
    reason: "too-large",
  });

  // JSON files enable default formatting in CodeViewer.
  expect(
    decodeAttachmentPreview(
      { name: "pkg.json", mediaType: "application/json", size: 12 },
      enc('{"a":1}'),
    ),
  ).toEqual({
    ok: true,
    content: { kind: "code", text: '{"a":1}', language: "json", defaultFormatted: true },
  });
});

test("parseDelimitedTable parses quoted CSV/TSV and enforces row and column bounds", () => {
  const csv = 'Name,"Note, ""quoted""",Count\r\n"Alice","line1\nline2",42\r\nBob,ok,7\r\n';
  expect(parseDelimitedTable(csv, ",")).toEqual({
    columns: [{ name: "Name" }, { name: 'Note, "quoted"' }, { name: "Count" }],
    rows: [
      ["Alice", "line1\nline2", "42"],
      ["Bob", "ok", "7"],
    ],
  });

  expect(parseDelimitedTable("a\tb\n1\t2", "\t")).toEqual({
    columns: [{ name: "a" }, { name: "b" }],
    rows: [["1", "2"]],
  });

  // Bounded rows & columns preserve totalRows count.
  expect(parseDelimitedTable("c1,c2,c3\n1,2,3\n4,5,6\n7,8,9", ",", 2, 2)).toEqual({
    columns: [{ name: "c1" }, { name: "c2" }],
    rows: [
      ["1", "2"],
      ["4", "5"],
    ],
    totalRows: 3,
  });

  // Blank line sitting at the maxRows boundary is preserved when more rows follow.
  expect(parseDelimitedTable("h\nr1\n\nr3\n", ",", 2, 2)).toEqual({
    columns: [{ name: "h" }],
    rows: [["r1"], [""]],
    totalRows: 3,
  });

  // Trailing blank line past maxRows is excluded from totalRows without popping kept rows.
  expect(parseDelimitedTable("h\nr1\nr2\n\n", ",", 2, 2)).toEqual({
    columns: [{ name: "h" }],
    rows: [["r1"], ["r2"]],
  });

  // Ultra-wide rows drop excess columns without breaking quoted newlines, escaped quotes,
  // or unquoted quotes inside dropped columns, and multiline rows past maxRows count once.
  const extraCols = Array.from({ length: 250 }, (_, i) => `x${i}`).join(",");
  const wideCsv = [
    `c1,c2,${extraCols}`,
    `1,2,"dropped\nmultiline,""quoted""",foo"bar,${extraCols}`,
    `3,4,"second\nmultiline",z`,
    `"beyond\nmaxRows",6,7`,
  ].join("\n");
  expect(parseDelimitedTable(wideCsv, ",", 2, 2)).toEqual({
    columns: [{ name: "c1" }, { name: "c2" }],
    rows: [
      ["1", "2"],
      ["3", "4"],
    ],
    totalRows: 3,
  });

  // Explicit quoted empty cell at EOF is retained, while a bare trailing blank line is stripped.
  expect(parseDelimitedTable('h\n""\n', ",", 5, 2)).toEqual({
    columns: [{ name: "h" }],
    rows: [[""]],
  });
  expect(parseDelimitedTable("h\nr1\n\n", ",", 5, 2)).toEqual({
    columns: [{ name: "h" }],
    rows: [["r1"]],
  });
});

test("attachmentIconName maps common file types to native icon names", () => {
  expect(attachmentIconName({ name: "clip.mp4", mediaType: "video/mp4" })).toBe("FileVideo");
  expect(attachmentIconName({ name: "notes.md", mediaType: "text/markdown" })).toBe("Note01");
  expect(attachmentIconName({ name: "app.ts", mediaType: "text/plain" })).toBe("FileScript");
  expect(attachmentIconName({ name: "data.csv", mediaType: "text/csv" })).toBe("Csv01");
  expect(attachmentIconName({ name: "archive.zip", mediaType: "application/zip" })).toBe("FileZip");
  expect(attachmentIconName({ name: "doc.pdf", mediaType: "application/pdf" })).toBe("Pdf01");
  expect(attachmentIconName({ name: "unknown.xyz", mediaType: "" })).toBe("File01");
});
