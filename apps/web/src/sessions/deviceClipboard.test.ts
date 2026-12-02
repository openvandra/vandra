import { create } from "@bufbuild/protobuf";
import { BrowserClipboardSchema } from "@vandra/app";
import { afterEach, describe, expect, it, vi } from "vitest";
import { copyToDevice, pageOf } from "./deviceClipboard.ts";

// A device clipboard that records each write's formats, refusing late
// ones as a device that needs the gesture does.
function device(lateRefused: boolean) {
  const writes: string[][] = [];
  let calls = 0;
  const clipboard = {
    write: async (items: { formats: Record<string, Blob | Promise<Blob>> }[]) => {
      const first = calls++ === 0;
      if (!first && lateRefused) throw new Error("NotAllowedError");
      const formats = items[0]?.formats ?? {};
      const out: string[] = [];
      for (const [type, data] of Object.entries(formats))
        out.push(`${type}:${await (await data).text()}`);
      writes.push(out);
    },
  } as unknown as Clipboard;
  return { clipboard, writes };
}

describe("copyToDevice", () => {
  vi.stubGlobal(
    "ClipboardItem",
    class {
      constructor(public formats: Record<string, Blob | Promise<Blob>>) {}
      static supports = () => true;
    },
  );
  afterEach(() => vi.clearAllMocks());
  const rich = create(BrowserClipboardSchema, { text: "t", id: 1n, htmlSize: 3 });
  const read = async () => ({ text: "t", html: "<b>" });

  it("writes the text within the gesture, then the richer formats", async () => {
    const { clipboard, writes } = device(false);
    expect(await copyToDevice(Promise.resolve(rich), read, clipboard)).toBeUndefined();
    expect(writes).toEqual([["text/plain:t"], ["text/plain:t", "text/html:<b>"]]);
  });

  it("keeps the text where the device refuses formats late", async () => {
    const { clipboard, writes } = device(true);
    expect(await copyToDevice(Promise.resolve(rich), read, clipboard)).toBeUndefined();
    expect(writes).toEqual([["text/plain:t"]]);
  });

  it("answers with the text where nothing could be written, and writes nothing for no copy", async () => {
    const plain = create(BrowserClipboardSchema, { text: "t" });
    expect(await copyToDevice(Promise.resolve(plain), read, undefined)).toBe("t");
    const { clipboard, writes } = device(false);
    expect(await copyToDevice(Promise.resolve(undefined), read, clipboard)).toBeUndefined();
    expect(writes).toEqual([]);
  });
});

describe("pageOf", () => {
  // A panel holding the given picture elements, and a target in it.
  const panel = (holds: object[], images: string[] = []) => {
    const element = {
      contains: (node: object) => holds.includes(node),
      querySelectorAll: () => images.map((src) => ({ getAttribute: () => src })),
    };
    return {
      closest: (selector: string) => (selector.includes("browser-remote") ? element : null),
    };
  };
  const canvas = {};
  const pages = [
    { id: "a", picture: { canvas: {} } },
    { id: "b", picture: { canvas } },
    { id: "c", picture: { src: "blob:c" } },
  ];
  const picture = (p: (typeof pages)[number]) => p.picture as never;

  it("is the page whose picture the target's panel shows", () => {
    expect(pageOf(panel([canvas]) as unknown as Element, pages, picture)?.id).toBe("b");
    expect(pageOf(panel([], ["blob:c"]) as unknown as Element, pages, picture)?.id).toBe("c");
  });

  it("is none for a panel of pages not these", () => {
    expect(pageOf(panel([{}], ["blob:x"]) as unknown as Element, pages, picture)).toBeUndefined();
    const outside = { closest: () => null } as unknown as Element;
    expect(pageOf(outside, pages, picture)).toBeUndefined();
  });
});
