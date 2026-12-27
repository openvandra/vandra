import { expect, test } from "nsh/test";
import { isShownFilesTool, SHOWN_FILES_TOOL, shownFiles } from "./shownFiles.ts";

const sampleOutput = JSON.stringify({
  shown: [
    {
      blob: "image/session/shown/0",
      name: "screen.png",
      type: "image/png",
      size: 32,
      width: 8,
      height: 6,
    },
    {
      blob: "image/session/shown/1",
      name: "clip.mp4",
      type: "video/mp4",
      size: 33 * 1024 * 1024,
    },
    { blob: "image/session/shown/2", name: "notes.txt", type: "text/plain", size: 4 },
    { blob: "upload/other", name: "bad.png", type: "image/png", size: 1 },
  ],
});

test("shown files recognize file_show, turn_show, and show_files matching web rules", () => {
  // Exact rule parity with apps/web/src/sessions/shownFiles.ts
  expect(SHOWN_FILES_TOOL.source).toBe("(^|[_.])(file_show|turn_show|show_files)$");

  const validTools = [
    "file_show",
    "mcp__vandra__file_show",
    "vandra.file_show",
    "turn_show",
    "mcp__vandra__turn_show",
    "vandra.turn_show",
    "show_files",
    "mcp__vandra__show_files",
    "vandra.show_files",
  ];
  for (const tool of validTools) {
    expect(isShownFilesTool(tool)).toBe(true);
    const shown = shownFiles(tool, sampleOutput);
    expect(shown.media.map((file) => file.name)).toEqual(["screen.png"]);
    expect(shown.files.map((file) => file.name)).toEqual(["clip.mp4", "notes.txt"]);
  }

  const invalidTools = [
    "other_tool",
    "file_show_more",
    "my_file_show_v2",
    "xfile_show",
    "show_files_now",
  ];
  for (const tool of invalidTools) {
    expect(isShownFilesTool(tool)).toBe(false);
    expect(shownFiles(tool, sampleOutput).media).toEqual([]);
  }
  expect(shownFiles("file_show", "not json").files).toEqual([]);
});

test("videos from file_show route to downloadable files instead of unsupported inline media", () => {
  const output = JSON.stringify({
    shown: [
      { blob: "image/s/shown/v1", name: "demo.mp4", type: "video/mp4", size: 1200 },
      { blob: "image/s/shown/v2", name: "", type: "video/webm", size: 800 },
      {
        blob: "image/s/shown/img",
        name: "pic.webp",
        type: "image/webp",
        size: 500,
        width: 100,
        height: 80,
      },
    ],
  });
  const shown = shownFiles("mcp__vandra__file_show", output);
  expect(shown.media.map((m) => m.name)).toEqual(["pic.webp"]);
  expect(shown.files.map((f) => ({ blob: f.blob, name: f.name, mediaType: f.mediaType }))).toEqual([
    { blob: "image/s/shown/v1", name: "demo.mp4", mediaType: "video/mp4" },
    { blob: "image/s/shown/v2", name: "video.webm", mediaType: "video/webm" },
  ]);
});
