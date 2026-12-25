import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { BinaryWriter, WireType } from "@bufbuild/protobuf/wire";
import type { Remote } from "@openvandra/keywire/state";
import { expect, test } from "vitest";
import { clipboardLimits, pasteInputs, readClipboard } from "./browser.ts";
import {
  BrowserClipboardDataSchema,
  BrowserClipboardReadSchema,
  BrowserClipboardSchema,
  BrowserScreenSchema,
} from "./gen/vandra/app/v1/app_pb.ts";

test("a paste goes in bounded parts of one id, the last pasting it", () => {
  const png = new Uint8Array((256 << 10) + 5).fill(7);
  const inputs = pasteInputs({ text: "t", html: "<b>t</b>", png });
  const parts = inputs.map((i) => (i.kind.case === "clipboard" ? i.kind.value : undefined));
  expect(parts.map((p) => [p?.type, p?.data.length, p?.last])).toEqual([
    ["text/plain", 1, false],
    ["text/html", 8, false],
    ["image/png", 256 << 10, false],
    ["image/png", 5, true],
  ]);
  expect(new Set(parts.map((p) => p?.id)).size).toBe(1);
  // A format past its limit is left out; nothing to paste sends nothing.
  const over = pasteInputs({ text: "t", png: new Uint8Array(clipboardLimits["image/png"] + 1) });
  expect(over.map((i) => (i.kind.case === "clipboard" ? i.kind.value.type : ""))).toEqual([
    "text/plain",
  ]);
  expect(pasteInputs({ text: "" })).toEqual([]);
});

test("a copy's richer formats are read whole, or it is its text alone", async () => {
  const html = new TextEncoder().encode("<b>t</b>");
  const answer = (data: Uint8Array) =>
    toBinary(BrowserClipboardDataSchema, create(BrowserClipboardDataSchema, { data }));
  let refuse = false;
  const client = {
    query: async (_: string, args: Uint8Array) => {
      const q = fromBinary(BrowserClipboardReadSchema, args);
      if (refuse) throw new Error("forbidden");
      return answer(html.subarray(q.offset, q.offset + 3));
    },
  } as unknown as Remote;
  const copied = create(BrowserClipboardSchema, { text: "t", id: 4n, htmlSize: html.length });
  expect(await readClipboard(client, "tab", copied)).toEqual({ text: "t", html: "<b>t</b>" });
  refuse = true;
  expect(await readClipboard(client, "tab", copied)).toEqual({ text: "t" });
  // A size past its limit is not asked for.
  const huge = create(BrowserClipboardSchema, { text: "t", id: 4n, pngSize: (8 << 20) + 1 });
  refuse = false;
  expect(await readClipboard(client, "tab", huge)).toEqual({ text: "t" });
});

test("a Node of before clipboard formats sends text this client drops", () => {
  const old = new BinaryWriter().tag(10, WireType.LengthDelimited).string("copied").finish();
  expect(fromBinary(BrowserScreenSchema, old).kind.case).toBeUndefined();
});
