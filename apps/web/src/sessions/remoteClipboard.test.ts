import { create } from "@bufbuild/protobuf";
import { BrowserClipboardSchema, clipboardLimits } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { pasteClip, remoteCopy } from "./remoteClipboard.ts";

describe("remoteCopy", () => {
  it("gives the text at once and the formats once read", async () => {
    const copied = create(BrowserClipboardSchema, { text: "t", id: 1n, htmlSize: 3, pngSize: 2 });
    const copy = remoteCopy(Promise.resolve(copied), async () => ({
      text: "t",
      html: "<b>",
      png: new Uint8Array([1, 2]),
    }));
    expect(await copy.text).toBe("t");
    const formats = await copy.formats;
    expect(formats?.html).toBe("<b>");
    expect(formats?.image?.type).toBe("image/png");
    expect(formats?.image?.size).toBe(2);
  });

  it("asks for no formats without any, and writes nothing for nothing copied", async () => {
    let reads = 0;
    const read = async () => {
      reads++;
      return { text: "" };
    };
    const plain = remoteCopy(Promise.resolve(create(BrowserClipboardSchema, { text: "t" })), read);
    expect(await plain.formats).toBeUndefined();
    const none = remoteCopy(Promise.resolve(undefined), read);
    expect(await none.text).toBeUndefined();
    expect(reads).toBe(0);
  });
});

describe("pasteClip", () => {
  it("carries the text, HTML and first PNG, leaving out what is past its limit", async () => {
    const png = new File([new Uint8Array([1, 2, 3])], "a.png", { type: "image/png" });
    const other = new File(["x"], "a.txt", { type: "text/plain" });
    const clip = await pasteClip({
      type: "paste",
      text: "",
      html: "<i>x</i>",
      files: [other, png],
    });
    expect(clip).toEqual({ text: "", html: "<i>x</i>", png: new Uint8Array([1, 2, 3]) });
    const big = "x".repeat(clipboardLimits["text/html"] + 1);
    expect(
      (await pasteClip({ type: "paste", text: "t", html: big, files: [] })).html,
    ).toBeUndefined();
  });
});
