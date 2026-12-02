import { ToolKind } from "@vandra/app";
import { expect, test } from "vitest";
import { around, conversationImages, imageAlt, stripItems, toRead } from "./conversationImages.ts";
import type { Entry, ToolImage } from "./model.ts";
import type { Row } from "./turns.ts";

const image = (blob: string): ToolImage => ({
  blob,
  mediaType: "image/png",
  size: 3,
  width: 1,
  height: 1,
});

const user = (id: string, images: ToolImage[]): Row => ({
  kind: "user",
  entry: { id, live: false, kind: "message", role: "user", text: "", images },
});

const tool = (id: string, title: string, images: ToolImage[]): Entry => ({
  id,
  live: false,
  kind: "tool",
  callId: id,
  tool: "screenshot",
  title,
  toolKind: ToolKind.UNSPECIFIED,
  input: "",
  inputTruncated: false,
  changes: [],
  result: { error: false, output: "", truncated: false, images },
  ended: true,
});

test("lists the user's and the tools' images in the conversation's order", () => {
  const rows: Row[] = [
    user("u1", [image("a"), image("b")]),
    {
      kind: "turn",
      id: "t1",
      state: "done",
      entries: [tool("c1", "Home page", [image("c")]), tool("c2", "", [image("d")])],
    },
    user("u2", [image("e")]),
  ];
  const images = conversationImages(rows);
  expect(images.map(({ image, n, of, tool }) => [image.blob, n, of, tool])).toEqual([
    ["a", 1, 2, undefined],
    ["b", 2, 2, undefined],
    ["c", 1, 1, "Home page"],
    ["d", 1, 1, "screenshot"],
    ["e", 1, 1, undefined],
  ]);
  // A place among one is no help: each tool call here gives back a
  // single picture.
  expect(images.map(imageAlt)).toEqual([
    "Image 1 from you",
    "Image 2 from you",
    "Home page",
    "screenshot",
    "Your image",
  ]);
});

test("names an image read from a file by the file's name", () => {
  const alt = (tool: string) => imageAlt({ image: image("a"), n: 1, of: 1, tool });
  expect(alt("/tmp/shots/order-list.png")).toBe("order-list.png");
  expect(alt("C:\\shots\\order-list.png")).toBe("order-list.png");
  expect(alt("~/shots/order-list.png")).toBe("order-list.png");
  expect(alt("https://example.com/a.png")).toBe("https://example.com/a.png");
  expect(alt("/Users/me/My shots/a.png")).toBe("a.png");
  expect(alt("open /tmp/a.png")).toBe("open /tmp/a.png");
});

test("names an image an agent showed by its own name, not the tool's", () => {
  const shown = { ...image("a"), name: "order-list.png" };
  expect(imageAlt({ image: shown, n: 2, of: 3, tool: "show_files" })).toBe("order-list.png");
  expect(imageAlt({ image: image("a"), n: 1, of: 1, tool: "show_files" })).toBe("show_files");
});

test("lists the pictures an agent showed, by their names, after its read ones", () => {
  const shown = JSON.stringify({
    shown: [{ name: "order-list.png", type: "image/png", size: 3, blob: "image/s/shown/t/0" }],
  });
  const rows: Row[] = [
    {
      kind: "turn",
      id: "t1",
      state: "done",
      entries: [
        { ...tool("c1", "/tmp/order-list.png", [image("r")]), toolKind: ToolKind.READ } as Entry,
        {
          ...tool("c2", "", []),
          tool: "mcp__vandra__show_files",
          result: { error: false, output: shown, truncated: false, images: [] },
        } as Entry,
      ],
    },
  ];
  expect(conversationImages(rows).map(imageAlt)).toEqual(["order-list.png", "order-list.png"]);
  expect(conversationImages(rows).map(({ image }) => image.blob)).toEqual([
    "r",
    "image/s/shown/t/0",
  ]);
});

test("leaves out images the Node does not hold yet and lists a repeated one once", () => {
  const rows: Row[] = [user("u1", [image(""), image("a")]), user("u2", [image("a")])];
  expect(conversationImages(rows).map(({ image, n }) => [image.blob, n])).toEqual([["a", 2]]);
});

test("lists every image in the strip, read or not, and marks those being read", () => {
  const all = conversationImages([user("u1", [image("a"), image("b"), image("c"), image("d")])]);
  const items = stripItems(
    all,
    { a: "blob:a", d: "data:," },
    new Set(["b"]),
    (c) => c.image.blob,
    "data:,",
  );
  expect(items).toEqual([
    { id: "a", label: "a", thumbnail: "blob:a" },
    { id: "b", label: "b", loading: true },
    { id: "c", label: "c" },
    { id: "d", label: "d" },
  ]);
});

test("reads ahead within the bound, and not an image read only when asked", () => {
  const big = { ...image("big"), size: 6 << 20 };
  const all = conversationImages([
    user("u1", [image("a"), big, image("b"), image("c"), image("d")]),
  ]);
  const small = (c: (typeof all)[number]) => c.image.size < 5 << 20;
  expect(toRead(all, 0, 3, small).map((c) => c.image.blob)).toEqual(["a", "b"]);
  expect(toRead(all, 4, 3, small).map((c) => c.image.blob)).toEqual(["b", "c", "d"]);
});

test("keeps the images nearest the open one within the bound", () => {
  const list = [0, 1, 2, 3, 4, 5, 6, 7, 8, 9];
  expect(around(list, 5, 4)).toEqual([3, 4, 5, 6]);
  expect(around(list, 0, 4)).toEqual([0, 1, 2, 3]);
  expect(around(list, 9, 4)).toEqual([6, 7, 8, 9]);
  expect(around(list, 2, 20)).toEqual(list);
});
