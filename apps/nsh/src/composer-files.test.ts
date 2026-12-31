import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { ImageSchema } from "@vandra/app";
import { expect, open, test } from "nsh/test";
import { DiskFiles } from "vandra-mobile";
import { TranscriptMedia } from "./client/media.ts";
import { ComposerFiles } from "./composer-files.ts";
import { diskFile } from "./disk-file.ts";
import { pickComposerFiles, planPaste } from "./pick-composer-files.ts";
import { previewSource, transcriptImages } from "./views/transcriptMedia.ts";

test("native paste preserves file bytes after the draft clears", async () => {
  const files = new ComposerFiles();
  const picked = await pickComposerFiles({
    files: [{ name: "sample.txt", mime: "text/plain", data: new Uint8Array([65, 66]) }],
  });
  const submitted = files.files(files.add([], picked.files));
  files.sync([]);
  expect(submitted[0].name).toBe("sample.txt");
  expect(await (submitted[0] as File).text()).toBe("AB");
});

const editor = "id:message:editor";
const desktop = { width: 1000, height: 800, platform: "macos" } as const;
const sample = new URL("../bench/sample.txt", import.meta.url).pathname;
const link = "https://example.test/a%20b?q=1#here";

for (const action of ["paste", "drop"]) {
  test(`a URL-only ${action} inserts text into the draft`, async () => {
    const app = await open("../DraftProbe.tsx", desktop);
    await app.type(editor, "See ");
    if (action === "paste") await app.paste(editor, { text: link, uris: [link] });
    else await app.dropFiles(editor, [link]);
    await app.wait(300);
    await app.keyboard.press("enter");
    await app.waitUntil(() => !!app.storage()["sent-message"]);
    expect(app.storage()["sent-message"]).toBe(`See ${link}`);
    expect(app.storage()["sent-files"]).toBe("[]");
  });
}

test("a pasted image keeps its bytes and caption without attaching its web address", async () => {
  const app = await open("../DraftProbe.tsx", desktop);
  await app.type(editor, "Before ");
  await app.paste(editor, { text: "caption", files: ["bench/pixel.png"], uris: [link] });
  await app.wait(300);
  await app.keyboard.press("enter");
  await app.waitUntil(() => !!app.storage()["sent-message"]);
  expect(app.storage()["sent-files"]).toBe("[67]");
  expect(app.storage()["sent-message"]).toBe("Before caption");
});

test("a pasted image is attached even when its caption matches the selection", async () => {
  const app = await open("../DraftProbe.tsx", desktop);
  await app.type(editor, "caption");
  await app.keyboard.press("mod+a");
  await app.paste(editor, { text: "caption", files: ["bench/pixel.png"] });
  await app.wait(300);
  await app.keyboard.press("enter");
  await app.waitUntil(() => !!app.storage()["sent-message"]);
  expect(app.storage()["sent-message"]).toBe("caption");
  expect(app.storage()["sent-files"]).toBe("[67]");
});

test("a localhost paste uses the original file grant", async () => {
  const app = await open("../DraftProbe.tsx", desktop);
  await app.type(editor, "Local");
  await app.paste(editor, { uris: [`file://localhost${sample}`] });
  await app.wait(500);
  await app.keyboard.press("enter");
  await app.waitUntil(() => !!app.storage()["sent-message"]);
  expect(app.storage()["sent-files"]).toBe("[7]");
});

test("a single slash file drop works in an existing conversation", async () => {
  const app = await open("../DraftProbe.tsx", desktop);
  await app.press("id:sidebar-row:second >> role:button >> nth=0");
  await app.waitFor(`id:agent-app-dock >> ${editor}`);
  await app.type(editor, "Local");
  await app.dropFiles(editor, [`file:${sample}`]);
  await app.wait(500);
  await app.keyboard.press("enter");
  await app.waitUntil(() => !!app.storage()["second-message"]);
  expect(app.storage()["second-files"]).toBe("[7]");
});

test("a missing file can be dismissed without losing the next dropped file", async () => {
  const app = await open("../DraftProbe.tsx", desktop);
  await app.type(editor, "Mixed");
  await app.dropFiles(editor, [`file://${sample}.missing`, `file://${sample}`]);
  await app.wait(500);
  await app.press("role:button[Dismiss]");
  await app.press("role:button[Send]");
  await app.waitUntil(() => !!app.storage()["sent-message"]);
  expect(app.storage()["sent-files"]).toBe("[7]");
});

test("only exact local paths reach the file reader, even in a mixed batch", async () => {
  const checked: string[] = [];
  const read: string[] = [];
  const app = await open("../DraftProbe.tsx", {
    ...desktop,
    modules: {
      "fs/promises": {
        lstat: (path: string) => {
          checked.push(path);
          if (path.endsWith("denied")) throw new Error("Denied");
        },
      },
      "vandra-mobile": {
        "DiskFiles.stat": (path: string) => {
          read.push(path);
          return [1, 1];
        },
        "DiskFiles.read": () => [65],
      },
    },
  });
  await app.type(editor, "Mixed");
  await app.dropFiles(editor, [
    "file://other.example/test",
    "file://localhost@other.example/test",
    "file:////other.example/test",
    "file:relative",
    "file:///synthetic/test#part",
    "file:///synthetic/test?query",
    "file:///synthetic/%ff",
    "file:///synthetic/%00",
    "file:///synthetic/a%2Fb",
    "content://example/test",
    link,
    "file:///synthetic/denied",
    "FILE://LOCALHOST/synthetic/%23%3F%2523+%20%E4%B8%AD.txt",
  ]);
  await app.wait(500);
  const chosen = "/synthetic/#?%23+ 中.txt";
  expect(checked).toEqual(["/synthetic/denied", chosen]);
  expect(read).toEqual([chosen]);
});

test("an invalid or oversized item does not consume the next file's allowance", async () => {
  const file = (name: string, size: number) => ({
    name,
    mime: "text/plain",
    data: new Uint8Array(size),
  });
  const picked = await pickComposerFiles(
    {
      files: [
        file("empty", 0),
        file("../bad", 1),
        file("big", 4),
        file("first", 2),
        file("over-total", 2),
        file("last", 1),
      ],
      uris: [link],
    },
    { files: 2, each: 3, total: 3 },
  );
  expect(picked.files.map((f) => f.name)).toEqual(["first", "last"]);
  expect(picked.error).toContain("empty");
});

test("the draft counts toward the limits but web addresses do not", async () => {
  const kept = new File(["x"], "old.txt");
  const data = new Uint8Array([1]);
  const input = {
    uris: [link, "http://example.test/"],
    files: [{ name: "new.txt", mime: "text/plain", data }],
  };
  const limits = { files: 2, total: 2 };
  const picked = await pickComposerFiles(input, limits, [kept]);
  expect(picked.error).toBe("");
  expect(picked.files.map((f) => f.name)).toEqual(["new.txt"]);
  const full = await pickComposerFiles(input, limits, [kept, ...picked.files]);
  expect(full.files).toEqual([]);
  expect(full.error).toBe("Attach at most 2 files.");
});

test("removing attachments releases bytes and preserves submitted file order", () => {
  const files = new ComposerFiles();
  const a = new File(["a"], "a.txt");
  const b = new File(["b"], "b.txt");
  const value = files.add([{ text: "message" }], [a, b]);
  expect(files.files(value)).toEqual([a, b]);
  const next = [value[0], value[2]];
  files.sync(next);
  expect(files.files(next)).toEqual([b]);
  files.clear();
  let rejected = false;
  try {
    files.files(next);
  } catch {
    rejected = true;
  }
  expect(rejected).toBe(true);
});

test("a file that cannot be attached says what is wrong with it", async () => {
  for (const [uri, said] of [
    ["file://other.example/file", "Choose a file on this device with the + button."],
    // Nothing the user did not choose is looked at, not even what it is.
    ["file:///usr/", 'Cannot read "usr". It may have moved, or Vandra may not open its folder.'],
    [
      "file:///usr/no-such-synthetic-file",
      'Cannot read "no-such-synthetic-file". It may have moved, or Vandra may not open its folder.',
    ],
  ] as const) {
    const picked = await pickComposerFiles({ files: [], uris: [uri] });
    expect(picked.files).toEqual([]);
    expect(picked.error).toBe(said);
  }
});

test("a large file is read from its path as it is sent, from any place in it", async () => {
  const small = await diskFile("bench/pixel.png", "image/png");
  expect("open" in small).toBe(false);
  const whole = new Uint8Array(await (small as File).arrayBuffer());
  expect(whole.length).toBe(67);
  const large = await diskFile("bench/pixel.png", "image/png", 0);
  if (!("open" in large)) throw new Error("held whole");
  expect(large.size).toBe(67);
  const reader = large.open(7).getReader();
  const bytes: number[] = [];
  for (;;) {
    const { value, done } = await reader.read();
    if (done) break;
    bytes.push(...value);
  }
  expect(bytes).toEqual([...whole.subarray(7)]);
});

test("a streamed picture can supply a small preview independently of its upload", async () => {
  const photo = await diskFile("bench/pixel.png", "image/png", 0);
  if (!("open" in photo)) throw new Error("held whole");
  const smallPreview = (preview: string) => {
    expect(preview.startsWith("data:image/png;base64,")).toBe(true);
    expect(preview.length < 256 * 1024).toBe(true);
  };
  // Headless tests can emulate a different platform from the native build.
  if (await DiskFiles.previews()) {
    if (!photo.preview) throw new Error("Missing disk preview");
    smallPreview(await photo.preview());
  } else {
    expect(photo.preview).toBe(undefined);
    const local = create(ImageSchema, { blob: "local:photo:0", mediaType: photo.type });
    const [pending] = transcriptImages([local], {}, () => {}, "Photo");
    expect(pending.status).toBe("pending");
    expect(pending.hasLoadRequest).toBe(false);
  }

  const reader = photo.open(0).getReader();
  const { value } = await reader.read();
  expect(value?.length).toBe(67);
  await reader.cancel();

  // Once the Node records the upload, its preview works without a local source.
  const image = create(ImageSchema, { blob: "image/photo", mediaType: photo.type, size: 67n });
  const media = new TranscriptMedia({
    async readBlob(blob: string) {
      if (blob !== image.blob) throw new Error("Unknown image");
      return {
        size: photo.size,
        stream: new ReadableStream<Uint8Array>({
          start(out) {
            out.enqueue(value!);
            out.close();
          },
        }),
      };
    },
  } as unknown as Remote);
  try {
    media.setImages([image]);
    await media.load(image.blob);
    const source = previewSource(media.states[image.blob]);
    expect(source?.status).toBe("done");
    smallPreview(source?.src ?? "");
  } finally {
    media.close();
  }
});

test("pasting over the UTF-8 budget attaches just the pasted text intact", async () => {
  const paste = { text: `${"a".repeat(65533)}\u4f60`, html: "", code: false, files: [], uris: [] };
  expect(planPaste("", paste).text).toBe(paste.text);
  const result = planPaste("?", paste);
  expect(result.text).toBe("");
  const picked = await pickComposerFiles(result.attachments!);
  expect(await (picked.files[0] as File).text()).toBe(paste.text);
  expect(picked.files[0].type).toBe("text/plain");
  const long = `${paste.text}\nmore\n`;
  expect(planPaste("", { ...paste, text: long }).attachments?.files.length).toBe(1);
});

test("a large paste sends the existing question with one text attachment", async () => {
  const app = await open("../DraftProbe.tsx", desktop);
  await app.type(editor, "Review this");
  await app.paste(editor, { text: "x".repeat(65536) });
  await app.wait(300);
  await app.keyboard.press("enter");
  await app.waitUntil(() => !!app.storage()["sent-message"]);
  expect(app.storage()["sent-message"]).toBe("Review this");
  expect(app.storage()["sent-files"]).toBe("[65536]");
});
