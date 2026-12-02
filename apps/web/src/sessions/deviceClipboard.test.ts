import { create } from "@bufbuild/protobuf";
import { BrowserClipboardSchema } from "@vandra/app";
import { afterEach, describe, expect, it, vi } from "vitest";
import { copyToDevice } from "./deviceClipboard.ts";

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

