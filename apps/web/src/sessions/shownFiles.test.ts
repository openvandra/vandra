import { describe, expect, it } from "vitest";
import { maxInline, shownFiles } from "./shownFiles.ts";

const output = JSON.stringify({
  shown: [
    { name: "rec.mp4", type: "video/mp4", size: 120, blob: "image/s/shown/t/0" },
    {
      name: "shot.png",
      type: "image/png",
      size: 30,
      blob: "image/s/shown/t/1",
      width: 3,
      height: 2,
    },
    { name: "sheet.xlsx", type: "application/zip", size: 9, blob: "image/s/shown/t/2" },
    { name: "long.mp4", type: "video/mp4", size: maxInline + 1, blob: "image/s/shown/t/3" },
  ],
});

describe("shownFiles", () => {
  it("shows pictures and videos, and gives any other file, or one too large to hold, to download", () => {
    for (const tool of [
      "mcp__vandra__file_show",
      "file_show",
      "vandra.file_show",
      "mcp__vandra__show_files",
      "mcp__vandra__turn_show",
    ]) {
      expect(shownFiles(tool, output)).toEqual({
        media: [
          {
            blob: "image/s/shown/t/0",
            mediaType: "video/mp4",
            size: 120,
            width: 0,
            height: 0,
            name: "rec.mp4",
          },
          {
            blob: "image/s/shown/t/1",
            mediaType: "image/png",
            size: 30,
            width: 3,
            height: 2,
            name: "shot.png",
          },
        ],
        files: [
          { blob: "image/s/shown/t/2", name: "sheet.xlsx", mediaType: "application/zip", size: 9 },
          {
            blob: "image/s/shown/t/3",
            name: "long.mp4",
            mediaType: "video/mp4",
            size: maxInline + 1,
          },
        ],
      });
    }
  });

  it("reads nothing of another tool, an error, or a blob not the Node's", () => {
    const none = { media: [], files: [] };
    expect(shownFiles("mcp__other__file_show_now", output)).toEqual(none);
    expect(shownFiles("file_show", "error: notes.txt: no such file")).toEqual(none);
    const elsewhere = JSON.stringify({
      shown: [{ name: "a", type: "video/mp4", size: 1, blob: "upload/abc" }],
    });
    expect(shownFiles("file_show", elsewhere)).toEqual(none);
    // A type the Node never shows, such as a page, is only downloaded.
    const page = JSON.stringify({
      shown: [{ name: "b.svg", type: "image/svg+xml", size: 1, blob: "image/s/shown/t/0" }],
    });
    expect(shownFiles("file_show", page).media).toEqual([]);
  });
});
