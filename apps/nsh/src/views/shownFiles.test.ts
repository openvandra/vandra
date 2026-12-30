import { expect, test } from "nsh/test";
import {
  isShownFilesCall,
  isShownFilesTool,
  SHOWN_FILES_TOOL,
  shownFiles,
  shownFilesForCall,
} from "./shownFiles.ts";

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

test("shownFilesForCall recognizes ACP-wrapped vandra file_show calls and rejects foreign servers", () => {
  const olderAcp = {
    tool: "other",
    title: "Run mcp_vandra_file_show",
    input: '{"paths":["/tmp/screen.png"]}',
  };
  const newerAcp = {
    tool: "execute",
    title: "MCP Tool file_show",
    input: JSON.stringify({ ServerName: "vandra", ToolName: "file_show", Arguments: {} }),
  };
  const nodeToolCall = {
    tool: "other",
    nodeTool: "file_show",
    title: "Show files",
  };
  const foreignAcp = {
    tool: "execute",
    title: "MCP Tool file_show",
    input: JSON.stringify({ ServerName: "third-party", ToolName: "file_show", Arguments: {} }),
  };
  const foreignOlderAcp = {
    tool: "other",
    title: "Run mcp_other_file_show",
    input: "{}",
  };

  expect(isShownFilesCall(olderAcp)).toBe(true);
  expect(isShownFilesCall(newerAcp)).toBe(true);
  expect(isShownFilesCall(nodeToolCall)).toBe(true);
  expect(isShownFilesCall(foreignAcp)).toBe(false);
  expect(isShownFilesCall(foreignOlderAcp)).toBe(false);

  expect(shownFilesForCall(olderAcp, sampleOutput).media.map((f) => f.name)).toEqual([
    "screen.png",
  ]);
  expect(shownFilesForCall(newerAcp, sampleOutput).media.map((f) => f.name)).toEqual([
    "screen.png",
  ]);
  expect(shownFilesForCall(foreignAcp, sampleOutput).media).toEqual([]);
  expect(shownFilesForCall(foreignOlderAcp, sampleOutput).media).toEqual([]);
});

test("shownFiles normalizes parameterized and uppercase media types", () => {
  const output = JSON.stringify({
    shown: [
      {
        blob: "image/s/shown/1",
        name: "photo.webp",
        type: "IMAGE/WEBP; charset=binary",
        size: 120,
        width: 40,
        height: 30,
      },
      {
        blob: "image/s/shown/2",
        name: "anim.gif",
        type: "Image/GIF ; version=89a",
        size: 200,
        width: 40,
        height: 30,
      },
    ],
  });
  const shown = shownFiles("file_show", output);
  expect(shown.media.map((m) => m.mediaType)).toEqual(["image/webp", "image/gif"]);
});
