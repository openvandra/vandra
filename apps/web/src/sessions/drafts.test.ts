import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { ComposerValue } from "@/components/composer";
import { attachmentsOf, type Upload } from "./attachments.ts";

// A page's storage, kept across the page's modules loaded again.
const stored = new Map<string, string>();
const pages: typeof import("./drafts.ts")[] = [];

beforeEach(() => {
  stored.clear();
  vi.stubGlobal("localStorage", {
    get length() {
      return stored.size;
    },
    key: (i: number) => [...stored.keys()][i] ?? null,
    getItem: (key: string) => stored.get(key) ?? null,
    setItem: (key: string, value: string) => stored.set(key, value),
    removeItem: (key: string) => stored.delete(key),
  });
});
afterEach(() => {
  for (const p of pages.splice(0)) p.forgetDrafts();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

// page loads the drafts module as a page opened anew would.
async function page() {
  vi.resetModules();
  const p = await import("./drafts.ts");
  pages.push(p);
  return p;
}

const picture = new File(["png"], "shot.png", { type: "image/png" });
const draft = (): { value: ComposerValue; uploads: Map<string, Upload> } => ({
  value: [
    "look at ",
    { type: "attachment", id: "a", name: "notes.txt", preview: "blob:old" },
    { type: "attachment", id: "b", name: "shot.png", mediaType: "image/png", preview: "blob:old" },
    { type: "mention", trigger: "@", id: "src/app.ts", label: "app.ts" },
  ],
  uploads: new Map<string, Upload>([
    ["a", { state: "done", blob: "upload/n1" }],
    [
      "b",
      { state: "uploading", file: picture, preview: "blob:old", pending: new Promise(() => {}) },
    ],
  ]),
});

it("gives a box back its draft with its files as they were", async () => {
  const { keepDraft, takeDraft } = await page();
  keepDraft("node/s1", draft());
  const back = takeDraft("node/s1")!;
  expect(back.value.map((p) => (typeof p === "string" ? p : p.type))).toEqual([
    "look at ",
    "attachment",
    "attachment",
    "mention",
  ]);
  // The upload still under way, its image shown anew.
  const shot = back.uploads.get("b")!;
  expect(shot.state).toBe("uploading");
  expect(shot.preview).toMatch(/^blob:/);
  expect(shot.preview).not.toBe("blob:old");
  expect(back.value[2]).toMatchObject({ id: "b", preview: shot.preview });
  expect(takeDraft("node/s2")).toBeUndefined();
});

it("keeps a draft's text and uploaded files for when the page opens again", async () => {
  const first = await page();
  first.keepDraft("node/s1", draft());
  first.flushDrafts();

  const { takeDraft } = await page();
  const back = takeDraft("node/s1")!;
  // The file not uploaded yet has nothing to come back as.
  expect(back.value.map((p) => (typeof p === "string" ? p : p.type))).toEqual([
    "look at ",
    "attachment",
    "mention",
  ]);
  const notes = back.value[1] as { id: string; preview?: string };
  expect(notes.preview).toBeUndefined();
  expect(back.uploads.get(notes.id)).toEqual({ state: "done", blob: "upload/n1" });
});

it("lets an emptied draft go, and every draft when the device is forgotten", async () => {
  const first = await page();
  first.keepDraft("node/s1", draft());
  first.keepDraft("node/s2", draft());
  first.flushDrafts();
  first.keepDraft("node/s1", { value: ["  "], uploads: new Map() });
  expect(first.takeDraft("node/s1")).toBeUndefined();
  expect((await page()).takeDraft("node/s1")).toBeUndefined();

  const again = await page();
  expect(again.takeDraft("node/s2")).toBeDefined();
  again.forgetDrafts();
  expect(again.takeDraft("node/s2")).toBeUndefined();
  expect(stored.size).toBe(0);
});

it("reads nothing from a malformed draft", async () => {
  stored.set("vandra.draft:node/s1", "not json");
  stored.set("vandra.draft:node/s2", JSON.stringify({ value: "text" }));
  const { takeDraft } = await page();
  expect(takeDraft("node/s1")).toBeUndefined();
  expect(takeDraft("node/s2")).toBeUndefined();
});

it("stores an upload that finishes while its box is away, even over an older snapshot", async () => {
  const first = await page();
  let finish!: (blob: string) => void;
  const pending = new Promise<string>((resolve) => {
    finish = resolve;
  });
  const value = draft();
  value.uploads.set("b", { state: "uploading", file: picture, pending });
  first.keepDraft("node/s1", value);
  first.flushDrafts();
  finish("upload/finished");
  await pending;
  // Cleanup may still save a render from before completion.
  first.keepDraft("node/s1", value);
  first.flushDrafts();
  expect(first.takeDraft("node/s1")?.uploads.get("b")).toMatchObject({
    state: "done",
    blob: "upload/finished",
  });
  const back = (await page()).takeDraft("node/s1")!;
  expect(attachmentsOf(back.value, back.uploads).map((file) => file.blob)).toEqual([
    "upload/n1",
    "upload/finished",
  ]);
});

it("keeps a failed upload's file to send again without saving an uploaded blob", async () => {
  const first = await page();
  let fail!: (error: Error) => void;
  const pending = new Promise<string>((_, reject) => {
    fail = reject;
  });
  const value = draft();
  value.uploads.set("b", { state: "uploading", file: picture, pending });
  first.keepDraft("node/s1", value);
  fail(new Error("synthetic upload failure"));
  await expect(pending).rejects.toThrow("synthetic upload failure");
  const upload = first.takeDraft("node/s1")!.uploads.get("b")!;
  expect(upload).toMatchObject({ state: "error", file: picture });
  expect(upload.blob).toBeUndefined();
  const back = (await page()).takeDraft("node/s1")!;
  expect(attachmentsOf(back.value, back.uploads).map((file) => file.blob)).toEqual(["upload/n1"]);
});

it("never revives a cleared or forgotten draft from a late upload or an old box", async () => {
  const first = await page();
  const owner = first.draftGeneration();
  let finish!: (blob: string) => void;
  const pending = new Promise<string>((resolve) => {
    finish = resolve;
  });
  const value = draft();
  value.uploads.set("b", { state: "uploading", file: picture, pending });
  first.keepDraft("node/cleared", value, owner);
  first.keepDraft("node/forgotten", value, owner);
  first.keepDraft("node/cleared", { value: [], uploads: new Map() }, owner);
  finish("upload/late");
  await pending;
  expect(first.takeDraft("node/cleared")).toBeUndefined();
  first.forgetDrafts();
  first.keepDraft("node/forgotten", value, owner);
  first.flushDrafts();
  expect(first.takeDraft("node/forgotten")).toBeUndefined();
  expect(stored.size).toBe(0);
});

it("bounds held drafts and pending writes, storing evicted drafts before letting their files go", async () => {
  vi.useFakeTimers();
  let ms = 0;
  vi.spyOn(Date, "now").mockImplementation(() => ++ms);
  const first = await page();
  for (let i = 0; i < 70; i++) {
    const value = draft();
    value.value.unshift(String(i));
    first.keepDraft(`node/${i}`, value);
  }
  expect(vi.getTimerCount()).toBe(32);
  expect([...first.takeDraft("node/0")!.uploads.values()].every((u) => u.state === "done")).toBe(
    true,
  );
  expect(first.takeDraft("node/69")!.uploads.get("b")?.file).toBe(picture);
  first.flushDrafts();
  expect(vi.getTimerCount()).toBe(0);
  expect(stored.size).toBe(64);
  const again = await page();
  expect(again.takeDraft("node/0")).toBeUndefined();
  expect(again.takeDraft("node/6")?.value[0]).toBe("6");
  expect(again.takeDraft("node/69")?.value[0]).toBe("69");
});

it("enforces the stored byte limit for Unicode and ignores oversized stored data", async () => {
  const first = await page();
  first.keepDraft("node/s1", { value: ["a".repeat(100_000)], uploads: new Map() });
  first.flushDrafts();
  expect(stored.size).toBe(1);
  first.keepDraft("node/s1", { value: ["界".repeat(100_000)], uploads: new Map() });
  first.flushDrafts();
  expect(stored.size).toBe(0);
  stored.set(
    "vandra.draft:node/oversized",
    JSON.stringify({
      value: ["a".repeat(300_000)],
      blobs: {},
      ms: 1,
    }),
  );
  expect((await page()).takeDraft("node/oversized")).toBeUndefined();
});

it("rejects malformed chip values before rendering or sending them", async () => {
  const first = await page();
  for (const value of [
    [null],
    [{}],
    [{ type: "mention", trigger: "@", id: "x", label: 1 }],
    [{ type: "attachment", id: "x" }],
    [{ type: "quote", text: {} }],
    [{ type: "link", url: 7 }],
  ]) {
    stored.set("vandra.draft:node/s1", JSON.stringify({ value, blobs: {}, ms: 1 }));
    expect(first.takeDraft("node/s1")).toBeUndefined();
  }
});
