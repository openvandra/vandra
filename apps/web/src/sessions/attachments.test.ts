import { describe, expect, it } from "vitest";
import { attachmentsOf, placeFiles, ready, uploadedAttachments } from "./attachments.ts";
import { said } from "./said.ts";

describe("uploadedAttachments", () => {
  it("restores ready chips with their original blobs and names without local files", () => {
    const attachments = [
      { blob: "upload/one", name: "notes.txt" },
      { blob: "upload/two", name: "picture.png" },
      { blob: "upload/one", name: "copy.txt" },
    ];
    const { value, uploads } = uploadedAttachments(attachments);
    expect(value.map((c) => c.name)).toEqual(attachments.map((a) => a.name));
    expect(ready(value, uploads)).toBe(true);
    const at0 = attachments.map((a) => ({ ...a, at: 0 }));
    expect(attachmentsOf(value, uploads)).toEqual(at0);
    expect([...uploads.values()]).toEqual(attachments.map(({ blob }) => ({ state: "done", blob })));
    const again = uploadedAttachments(attachments);
    expect(new Set([...value, ...again.value].map((c) => c.id)).size).toBe(6);
    expect(attachmentsOf(value.slice(1), uploads)).toEqual(at0.slice(1));
    expect(ready(value, new Map())).toBe(false);
  });
});

describe("placeFiles", () => {
  it("sends files where they sit in the text and puts them back there", () => {
    const { value: chips, uploads } = uploadedAttachments([
      { blob: "upload/one", name: "a.png" },
      { blob: "upload/two", name: "b.png" },
    ]);
    const [a, b] = chips;
    if (!a || !b) throw new Error("no chips");
    const message = ["看 ", a, " and é", b, " done"];
    const files = attachmentsOf(message, uploads);
    // Byte offsets into the UTF-8 of what is said: "看 " is 4 bytes.
    expect(files.map((f) => f.at)).toEqual([4, 4 + " and é".length + 1]);
    expect(placeFiles(said(message), files, chips)).toEqual(message);
    // Past the text, as after an edit, at its end.
    expect(placeFiles("hi", [{ blob: "upload/one", name: "a.png", at: 99 }], [a])).toEqual([
      "hi",
      a,
    ]);
    // Whitespace-only text sends empty, so files sit at byte offset 0.
    expect(attachmentsOf(["\n", a], uploads)).toEqual([
      { blob: "upload/one", name: "a.png", at: 0 },
    ]);
  });
});
