import { ToolKind } from "@vandra/app";
import { expect, test } from "vitest";
import type { Entry, ToolImage } from "./model.ts";
import { toolMedia } from "./toolMedia.ts";

const image = (blob: string): ToolImage => ({
  blob,
  mediaType: "image/png",
  size: 3,
  width: 1,
  height: 1,
});

const call = (tool: string, toolKind: ToolKind, output: string, images: ToolImage[]) =>
  ({
    id: "c1",
    live: false,
    kind: "tool",
    callId: "c1",
    tool,
    title: "",
    toolKind,
    input: "",
    inputTruncated: false,
    changes: [],
    result: { error: false, output, truncated: false, images },
    ended: true,
  }) as Entry & { kind: "tool" };

const blobs = (m: ReturnType<typeof toolMedia>) => ({
  shown: m.shown.map((i) => i.blob),
  folded: m.folded.map((i) => i.blob),
});

test("folds a picture an agent read for itself into its step", () => {
  expect(blobs(toolMedia(call("Read", ToolKind.READ, "", [image("r")])))).toEqual({
    shown: [],
    folded: ["r"],
  });
});

test("keeps shown files, screenshots and other tools' pictures in sight", () => {
  const output = JSON.stringify({
    shown: [{ name: "a.png", type: "image/png", size: 3, blob: "image/s/shown/t/0" }],
  });
  expect(
    blobs(toolMedia(call("mcp__vandra__show_files", ToolKind.UNSPECIFIED, output, []))),
  ).toEqual({
    shown: ["image/s/shown/t/0"],
    folded: [],
  });
  expect(blobs(toolMedia(call("browser_screenshot", ToolKind.FETCH, "", [image("s")])))).toEqual({
    shown: ["s"],
    folded: [],
  });
});
