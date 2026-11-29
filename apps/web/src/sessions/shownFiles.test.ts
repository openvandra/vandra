import { describe, expect, it } from "vitest";
import { shownFiles } from "./shownFiles.ts";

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
  ],
});

describe("shownFiles", () => {
  it("reads the files the Node's tool showed, under any agent's name for it", () => {
    for (const tool of ["mcp__vandra__show_files", "show_files", "vandra.show_files"]) {
      expect(shownFiles(tool, output)).toEqual([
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
      ]);
    }
  });

  it("reads nothing of another tool, an error, or a blob not the Node's", () => {
    expect(shownFiles("mcp__other__show_files_now", output)).toEqual([]);
    expect(shownFiles("show_files", "error: notes.txt is not a picture")).toEqual([]);
    const elsewhere = JSON.stringify({
      shown: [
        { name: "a", type: "video/mp4", size: 1, blob: "upload/abc" },
        { name: "b", type: "text/html", size: 1, blob: "image/s/shown/t/0" },
      ],
    });
    expect(shownFiles("show_files", elsewhere)).toEqual([]);
  });
});
