import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import {
  ImageSchema,
  type Item,
  ItemSchema,
  ToolCallSchema,
  ToolKind,
  ToolResultSchema,
  UserMessageSchema,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { downloadName } from "./files.ts";
import { TranscriptMedia } from "./media.ts";
import { collectTranscriptImages } from "./transcript-images.ts";

const pngHeader = new Uint8Array([137, 80, 78, 71]);

function fakeRemote(reads: string[]) {
  return {
    readBlob: async (blob: string) => {
      reads.push(blob);
      return {
        size: pngHeader.byteLength,
        stream: new ReadableStream<Uint8Array>({
          start(controller) {
            controller.enqueue(pngHeader);
            controller.close();
          },
        }),
      };
    },
  } as unknown as Remote;
}

function makeShownPair(id: string, tool: string, shown: unknown[]): [Item, Item] {
  const callId = `call-${id}`;
  return [
    create(ItemSchema, {
      id: `item-call-${id}`,
      kind: {
        case: "toolCall",
        value: create(ToolCallSchema, { callId, tool, kind: ToolKind.UNSPECIFIED }),
      },
    }),
    create(ItemSchema, {
      id: `item-res-${id}`,
      kind: {
        case: "toolResult",
        value: create(ToolResultSchema, { callId, output: JSON.stringify({ shown }) }),
      },
    }),
  ];
}

test("collectTranscriptImages registers file_show, turn_show, and show_files images into TranscriptMedia", async () => {
  const items: Item[] = [
    ...makeShownPair("1", "mcp__vandra__file_show", [
      { blob: "image/s/shown/1", name: "a.png", type: "image/png", size: 4, width: 10, height: 10 },
    ]),
    ...makeShownPair("2", "vandra.turn_show", [
      { blob: "image/s/shown/2", name: "b.png", type: "image/png", size: 4, width: 10, height: 10 },
    ]),
    ...makeShownPair("3", "show_files", [
      { blob: "image/s/shown/3", name: "c.png", type: "image/png", size: 4, width: 10, height: 10 },
    ]),
  ];
  const reads: string[] = [];
  const media = new TranscriptMedia(fakeRemote(reads), () => {});
  media.setImages(collectTranscriptImages(items, []));

  for (const blob of ["image/s/shown/1", "image/s/shown/2", "image/s/shown/3"]) {
    expect(media.states[blob]?.status).toBe("deferred");
    await media.load(blob);
    expect(media.states[blob]?.status).toBe("loaded");
    expect(media.states[blob]?.src).toBe("data:image/png;base64,iVBORw==");
  }
  expect(reads).toEqual(["image/s/shown/1", "image/s/shown/2", "image/s/shown/3"]);
  media.close();
});

test("repeated refreshes reuse cached JSON parses per toolResult item", () => {
  const items: Item[] = [
    ...makeShownPair("1", "mcp__vandra__file_show", [
      { blob: "image/s/shown/1", name: "a.png", type: "image/png", size: 4, width: 10, height: 10 },
    ]),
    ...makeShownPair("2", "mcp__vandra__file_show", [
      { blob: "image/s/shown/2", name: "b.png", type: "image/png", size: 4, width: 10, height: 10 },
    ]),
  ];
  const realParse = JSON.parse;
  let parseCalls = 0;
  JSON.parse = ((...args: Parameters<typeof JSON.parse>) => {
    parseCalls++;
    return realParse(...args);
  }) as typeof JSON.parse;
  try {
    collectTranscriptImages(items, []);
    expect(parseCalls).toBe(2);
    // Repeated refreshes with the same items must not re-parse unchanged results.
    collectTranscriptImages(items, []);
    collectTranscriptImages(items, []);
    expect(parseCalls).toBe(2);
  } finally {
    JSON.parse = realParse;
  }
});

test("deduplicates blobs and keeps user-message images loadable even when >16 file_show images arrive", async () => {
  const userItems: Item[] = [0, 1, 2].map((i) =>
    create(ItemSchema, {
      id: `user-${i}`,
      kind: {
        case: "user",
        value: create(UserMessageSchema, {
          text: `user ${i}`,
          images: [
            create(ImageSchema, { blob: `image/s/user/${i}`, mediaType: "image/png", size: 4n }),
          ],
        }),
      },
    }),
  );
  // 20 file_show images, including a duplicate of user/0 and a repeated shown blob.
  const shownEntries = [
    {
      blob: "image/s/user/0",
      name: "dup-user.png",
      type: "image/png",
      size: 4,
      width: 10,
      height: 10,
    },
    {
      blob: "image/s/shown/0",
      name: "dup-shown.png",
      type: "image/png",
      size: 4,
      width: 10,
      height: 10,
    },
    ...Array.from({ length: 20 }, (_, i) => ({
      blob: `image/s/shown/${i}`,
      name: `shot-${i}.png`,
      type: "image/png",
      size: 4,
      width: 10,
      height: 10,
    })),
  ];
  const items: Item[] = [
    ...userItems,
    ...makeShownPair("burst", "mcp__vandra__file_show", shownEntries),
  ];
  const collected = collectTranscriptImages(items, []);
  expect(collected.length).toBe(23);
  expect(new Set(collected.map((i) => i.blob)).size).toBe(23);

  const reads: string[] = [];
  const media = new TranscriptMedia(fakeRemote(reads), () => {});
  media.setImages(collected);
  // All 3 user-message images must stay loadable without eviction.
  for (const blob of ["image/s/user/0", "image/s/user/1", "image/s/user/2"]) {
    await media.load(blob);
    expect(media.states[blob]?.status).toBe("loaded");
  }
  await media.load("image/s/shown/19");
  expect(media.states["image/s/shown/19"]?.status).toBe("loaded");
  expect(media.states["image/s/shown/7"]?.status).toBe("deferred");
  await media.load("image/s/shown/0");
  expect(media.states["image/s/shown/0"]?.status).toBe("loaded");
  media.close();
});

test("file_show videos stay out of TranscriptMedia and resolve cleanly for download", () => {
  const items = makeShownPair("vid", "mcp__vandra__file_show", [
    { blob: "image/s/shown/vid", name: "demo.mp4", type: "video/mp4", size: 2048 },
  ]);
  expect(collectTranscriptImages(items, [])).toEqual([]);
  expect(downloadName(items, [], "image/s/shown/vid")).toBe("demo.mp4");
});

const settle = () => new Promise<void>((done) => setTimeout(done, 0));
const picture = (blob: string) => create(ImageSchema, { blob, mediaType: "image/png", size: 4n });

test("two shown pictures after a long photo history load beside the newest user picture", async () => {
  const images = Array.from({ length: 20 }, (_, i) => picture(`user-${i}`));
  const shown = ["image/sample/wide", "image/sample/tall"];
  const items = [
    ...images.map((image, i) =>
      create(ItemSchema, {
        id: String(i),
        kind: { case: "user", value: { images: [image] } },
      }),
    ),
    ...makeShownPair(
      "pair",
      "file_show",
      shown.map((blob, i) => ({
        blob,
        type: "image/png",
        size: i ? 53000 : 83000,
        width: i ? 390 : 1140,
        height: 820,
      })),
    ),
  ];
  const reads: string[] = [];
  const media = new TranscriptMedia(fakeRemote(reads), () => {});
  media.setImages(collectTranscriptImages(items, []));
  media.near([...shown, "user-19"]);
  await settle();
  expect(reads).toEqual([...shown, "user-19"]);
  for (const blob of shown) expect(media.states[blob]?.status).toBe("loaded");
  await media.load("user-0");
  expect(media.states["user-0"].status).toBe("loaded");
  media.close();
});

test("a near edge survives registration, a temporary gap and the next turn", async () => {
  const reads: string[] = [];
  const media = new TranscriptMedia(fakeRemote(reads), () => {});
  media.near(["late"]);
  media.setImages([]);
  media.setImages([picture("late")]);
  await settle();
  expect(reads).toEqual(["late"]);
  media.setImages([]);
  media.setImages([picture("late"), picture("next")]);
  await settle();
  media.near(["next"]);
  await settle();
  expect(reads).toEqual(["late", "late", "next"]);
  media.close();
});

test("six visible previews finish together and refreshes do not restart them", async () => {
  const reads: string[] = [];
  const media = new TranscriptMedia(fakeRemote(reads), () => {});
  const blobs = Array.from({ length: 6 }, (_, i) => String(i));
  media.setImages(blobs.map(picture));
  media.near(blobs);
  await settle();
  media.setImages(blobs.map(picture));
  media.near(blobs);
  await settle();
  expect(reads).toEqual(blobs);
  expect(blobs.every((blob) => !!media.states[blob].src)).toBe(true);
  media.close();
});

test("scroll out and back reloads evicted pictures without cycling", async () => {
  const reads: string[] = [];
  const media = new TranscriptMedia(fakeRemote(reads), () => {});
  const blobs = Array.from({ length: 16 }, (_, i) => `photo-${i}`);
  media.setImages(blobs.map(picture));
  for (const blob of [...blobs, ...blobs.slice().reverse()]) {
    media.near([blob]);
    await settle();
    expect(media.states[blob].status).toBe("loaded");
    expect(Object.values(media.states).filter((s) => s.src).length).toBeLessThan(16);
  }
  expect(reads.filter((b) => b === blobs[0]).length).toBe(2);
  expect(reads.length).toBeLessThan(33);
  media.close();
});

test("a failed preview waits for a deliberate retry and large files stay manual", async () => {
  const reads: string[] = [];
  const remote = fakeRemote(reads);
  const read = remote.readBlob;
  let fail = true;
  remote.readBlob = async (...args) => {
    if (fail) {
      fail = false;
      reads.push(args[0]);
      throw new Error("Read failed");
    }
    return read(...args);
  };
  const media = new TranscriptMedia(remote, () => {});
  const large = picture("large");
  large.size = 5n * 1024n * 1024n;
  media.setImages([picture("retry"), large]);
  media.near(["retry", "large"]);
  await settle();
  media.near(["retry", "large"]);
  await settle();
  expect(media.states.retry.status).toBe("unavailable");
  expect(reads).toEqual(["retry"]);
  await media.load("retry");
  expect(media.states.retry.status).toBe("loaded");
  expect(media.states.large.status).toBe("deferred");
  media.close();
});

test("under pressure the most distant previews leave first, even after a jump", async () => {
  const reads: string[] = [];
  const media = new TranscriptMedia(fakeRemote(reads), () => {});
  const images = Array.from({ length: 18 }, (_, i) => picture(String(i)));
  media.setImages(images);
  for (const blob of ["7", "8", "1", "2", "0", "15", "16", "17", "9", "10"]) {
    media.near([blob]);
    await settle();
  }
  expect(media.states["8"].status).toBe("loaded");
  expect(media.states["0"].status).toBe("deferred");
  media.close();
});

test("a second occurrence keeps a preview pinned after the first leaves", async () => {
  const reads: string[] = [];
  const media = new TranscriptMedia(fakeRemote(reads), () => {});
  const blobs = Array.from({ length: 20 }, (_, i) => `item-${i}`);
  media.setImages(blobs.map(picture));
  const first = {};
  const second = {};
  media.near([blobs[0]], first);
  media.near([blobs[0]], second);
  media.near([], first);
  for (const blob of blobs.slice(1)) {
    media.near([blob]);
    await settle();
  }
  expect(media.states[blobs[0]].status).toBe("loaded");
  expect(reads.length).toBe(blobs.length);
  media.close();
});

test("queued reads follow the current viewport and skip departed rows", async () => {
  const reads: string[] = [];
  const media = new TranscriptMedia(fakeRemote(reads), () => {});
  media.setImages(["a", "b", "c", "d", "e"].map(picture));
  media.near(["a", "b", "c", "d"]);
  media.near(["e"]);
  await settle();
  expect(reads).toEqual(["a", "b", "e"]);
  media.close();
});

test("a recycled row releases unregistered demand and prioritizes visible pictures", async () => {
  const reads: string[] = [];
  const media = new TranscriptMedia(fakeRemote(reads));
  const row = {};
  const old = media.near(["old"], row);
  media.near(["warm"], row, false);
  old?.();
  media.near(["one", "two"], {}, true);
  media.setImages(["old", "warm", "one", "two"].map(picture));
  await settle();
  expect(reads).toEqual(["one", "two", "warm"]);
  media.close();
});

test("a dense viewport can shrink without cycling through warm previews", async () => {
  const reads: string[] = [];
  const media = new TranscriptMedia(fakeRemote(reads));
  const blobs = Array.from({ length: 28 }, (_, i) => String(i));
  media.setImages(blobs.map(picture));
  const row = {};
  media.near(blobs.slice(0, 12), row);
  media.near(blobs.slice(12), {}, false);
  await settle();
  expect(blobs.slice(0, 12).every((blob) => !!media.states[blob].src)).toBe(true);
  const count = reads.length;
  media.setImages(blobs.map(picture));
  await settle();
  expect(reads.length).toBe(count);
  media.near([], row);
  await settle();
  expect(Object.values(media.states).filter((p) => p.src).length).toBe(8);
  const quiet = reads.length;
  media.setImages(blobs.map(picture));
  await settle();
  expect(reads.length).toBe(quiet);
  media.close();
});

test("disconnect cancels an in-flight preview and a late stream cannot replace its successor", async () => {
  const reads: string[] = [];
  const remote = fakeRemote(reads);
  const read = remote.readBlob;
  let deliver!: (r: Awaited<ReturnType<typeof read>>) => void;
  let first = true;
  remote.readBlob = async (...args) => {
    if (!first) return read(...args);
    first = false;
    return new Promise<Awaited<ReturnType<typeof read>>>((done) => {
      deliver = done;
    });
  };
  const media = new TranscriptMedia(remote);
  media.setImages([picture("photo")]);
  media.near(["photo"]);
  media.setConnected(false);
  media.setConnected(true);
  await settle();
  expect(media.states.photo.status).toBe("loaded");
  const state = media.states.photo;
  let cancelled = false;
  deliver({
    size: 1,
    stream: new ReadableStream<Uint8Array>({
      cancel() {
        cancelled = true;
      },
    }),
  } as Awaited<ReturnType<typeof read>>);
  await settle();
  expect(cancelled).toBe(true);
  expect(media.states.photo).toBe(state);
  expect(reads).toEqual(["photo"]);
  media.close();
});

test("collectTranscriptImages and downloadName support ACP-wrapped vandra file_show calls", () => {
  const items: Item[] = [
    create(ItemSchema, {
      id: "c-acp-old",
      kind: {
        case: "toolCall",
        value: create(ToolCallSchema, {
          callId: "acp-old",
          tool: "other",
          title: "Run mcp_vandra_file_show",
          kind: ToolKind.UNSPECIFIED,
        }),
      },
    }),
    create(ItemSchema, {
      id: "r-acp-old",
      kind: {
        case: "toolResult",
        value: create(ToolResultSchema, {
          callId: "acp-old",
          output: JSON.stringify({
            shown: [
              {
                blob: "image/s/shown/acp-1",
                name: "acp-old.png",
                type: "image/png",
                size: 4,
                width: 20,
                height: 20,
              },
              {
                blob: "image/s/shown/acp-video",
                name: "demo.mp4",
                type: "video/mp4",
                size: 4096,
              },
            ],
          }),
        }),
      },
    }),
    create(ItemSchema, {
      id: "c-acp-new",
      kind: {
        case: "toolCall",
        value: create(ToolCallSchema, {
          callId: "acp-new",
          tool: "execute",
          title: "MCP Tool file_show",
          input: JSON.stringify({ ServerName: "vandra", ToolName: "file_show" }),
          kind: ToolKind.EXECUTE,
        }),
      },
    }),
    create(ItemSchema, {
      id: "r-acp-new",
      kind: {
        case: "toolResult",
        value: create(ToolResultSchema, {
          callId: "acp-new",
          output: JSON.stringify({
            shown: [
              {
                blob: "image/s/shown/acp-2",
                name: "acp-new.webp",
                type: "image/webp",
                size: 4,
                width: 20,
                height: 20,
              },
            ],
          }),
        }),
      },
    }),
    create(ItemSchema, {
      id: "c-foreign",
      kind: {
        case: "toolCall",
        value: create(ToolCallSchema, {
          callId: "acp-foreign",
          tool: "execute",
          title: "MCP Tool file_show",
          input: JSON.stringify({ ServerName: "untrusted", ToolName: "file_show" }),
          kind: ToolKind.EXECUTE,
        }),
      },
    }),
    create(ItemSchema, {
      id: "r-foreign",
      kind: {
        case: "toolResult",
        value: create(ToolResultSchema, {
          callId: "acp-foreign",
          output: JSON.stringify({
            shown: [
              {
                blob: "image/s/shown/foreign",
                name: "foreign.png",
                type: "image/png",
                size: 4,
              },
            ],
          }),
        }),
      },
    }),
  ];

  const collected = collectTranscriptImages(items, []);
  expect(collected.map((img) => img.blob)).toEqual(["image/s/shown/acp-1", "image/s/shown/acp-2"]);
  expect(downloadName(items, [], "image/s/shown/acp-video")).toBe("demo.mp4");
  expect(() => downloadName(items, [], "image/s/shown/foreign")).toThrow(
    "This file is not in the open conversation.",
  );
});

test("guest collectTranscriptImages ignores file_show JSON and keeps only share-prefixed structured images", () => {
  const prefix = "share/01020304/";
  const items = [
    create(ItemSchema, {
      id: "u1",
      kind: {
        case: "user",
        value: {
          text: "shared photo",
          images: [
            create(ImageSchema, {
              blob: `${prefix}image/s/user/0`,
              mediaType: "image/png",
              size: 16n,
            }),
            create(ImageSchema, {
              blob: "image/s/user/unprefixed",
              mediaType: "image/png",
              size: 16n,
            }),
          ],
        },
      },
    }),
    ...makeShownPair("shown-guest", "file_show", [
      {
        blob: "image/s/shown/raw-0",
        name: "raw.png",
        type: "image/png",
        size: 32,
        width: 10,
        height: 10,
      },
    ]),
    create(ItemSchema, {
      id: "tr-img",
      kind: {
        case: "toolResult",
        value: create(ToolResultSchema, {
          callId: "direct",
          images: [
            create(ImageSchema, {
              blob: `${prefix}image/s/tool/0`,
              mediaType: "image/webp",
              size: 24n,
            }),
          ],
        }),
      },
    }),
  ];

  const collected = collectTranscriptImages(items, [], undefined, {
    includeShown: false,
    requiredPrefix: prefix,
  });
  expect(collected.map((img) => img.blob)).toEqual([
    `${prefix}image/s/user/0`,
    `${prefix}image/s/tool/0`,
  ]);
});
