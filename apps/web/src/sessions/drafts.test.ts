import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { ComposerValue } from "@/components/composer";
import { attachmentsOf, type Upload } from "./attachments.ts";

// A page's storage, kept across the page's modules loaded again.
const stored = new Map<string, string>();
const pages: typeof import("./drafts.ts")[] = [];

beforeEach(() => {
  stored.clear();
  let tail = Promise.resolve();
  vi.stubGlobal("navigator", {
    locks: {
      request: (
        _name: string,
        options: LockOptions | (() => unknown),
        callback?: () => unknown,
      ) => {
        const change = typeof options === "function" ? options : callback!;
        const signal = typeof options === "function" ? undefined : options.signal;
        const result = tail.then(() => {
          if (!signal?.aborted) return change();
        });
        tail = result.then(
          () => {},
          () => {},
        );
        if (!signal) return result;
        let aborted!: () => void;
        const cancellation = new Promise<never>((_, reject) => {
          aborted = () => reject(new DOMException("aborted", "AbortError"));
          if (signal.aborted) aborted();
          else signal.addEventListener("abort", aborted, { once: true });
        });
        return Promise.race([result, cancellation]).finally(() =>
          signal.removeEventListener("abort", aborted),
        );
      },
    },
  });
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
afterEach(async () => {
  for (const p of pages.splice(0)) {
    p.forgetDrafts();
    await p.flushDrafts();
  }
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
    ["a", { state: "done", blob: "upload/n1", uploadedAt: Date.now() }],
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
  await first.flushDrafts();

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
  expect(back.uploads.get(notes.id)).toMatchObject({ state: "done", blob: "upload/n1" });
});

it("lets an emptied draft go, and every draft when the device is forgotten", async () => {
  const first = await page();
  first.keepDraft("node/s1", draft());
  first.keepDraft("node/s2", draft());
  await first.flushDrafts();
  first.keepDraft("node/s1", { value: ["  "], uploads: new Map() });
  await first.flushDrafts();
  expect(first.takeDraft("node/s1")).toBeUndefined();
  expect((await page()).takeDraft("node/s1")).toBeUndefined();

  const again = await page();
  expect(again.takeDraft("node/s2")).toBeDefined();
  again.forgetDrafts();
  await again.flushDrafts();
  expect(again.takeDraft("node/s2")).toBeUndefined();
  expect([...stored.keys()].filter((k) => k.startsWith("vandra.draft:"))).toHaveLength(0);
});

it("reads nothing from a malformed draft", async () => {
  const { takeDraft } = await page();
  stored.set(`vandra.draft:${stored.get("vandra.draft-device")}/node/s1`, "not json");
  stored.set(
    `vandra.draft:${stored.get("vandra.draft-device")}/node/s2`,
    JSON.stringify({ value: "text" }),
  );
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
  await first.flushDrafts();
  finish("upload/finished");
  await pending;
  // Cleanup may still save a render from before completion.
  first.keepDraft("node/s1", value);
  await first.flushDrafts();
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
  await first.flushDrafts();
  const back = (await page()).takeDraft("node/s1")!;
  expect(attachmentsOf(back.value, back.uploads).map((file) => file.blob)).toEqual(["upload/n1"]);
});

it("never revives a cleared or forgotten draft from a late upload or an old box", async () => {
  const first = await page();
  const owner = first.draftGeneration("node/forgotten");
  const cleared = first.draftGeneration("node/cleared");
  let finish!: (blob: string) => void;
  const pending = new Promise<string>((resolve) => {
    finish = resolve;
  });
  const value = draft();
  value.uploads.set("b", { state: "uploading", file: picture, pending });
  first.keepDraft("node/cleared", value, cleared);
  first.keepDraft("node/forgotten", value, owner);
  first.keepDraft("node/cleared", { value: [], uploads: new Map() }, cleared);
  finish("upload/late");
  await pending;
  expect(first.takeDraft("node/cleared")).toBeUndefined();
  first.forgetDrafts();
  first.keepDraft("node/forgotten", value, owner);
  await first.flushDrafts();
  expect(first.takeDraft("node/forgotten")).toBeUndefined();
  expect([...stored.keys()].filter((k) => k.startsWith("vandra.draft:"))).toHaveLength(0);
});

it("bounds held drafts and pending writes, retaining the newest boxes", async () => {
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
  expect(first.takeDraft("node/0")).toBeUndefined();
  expect(first.takeDraft("node/69")!.uploads.get("b")?.file).toBe(picture);
  await first.flushDrafts();
  expect(vi.getTimerCount()).toBe(0);
  expect(stored.size).toBe(33);
  const again = await page();
  expect(again.takeDraft("node/0")).toBeUndefined();
  expect(again.takeDraft("node/6")).toBeUndefined();
  expect(again.takeDraft("node/38")?.value[0]).toBe("38");
  expect(again.takeDraft("node/69")?.value[0]).toBe("69");
});

it("enforces the stored byte limit for Unicode and ignores oversized stored data", async () => {
  const first = await page();
  first.keepDraft("node/s1", { value: ["a".repeat(100_000)], uploads: new Map() });
  await first.flushDrafts();
  expect(stored.size).toBe(2);
  first.keepDraft("node/s1", { value: ["界".repeat(100_000)], uploads: new Map() });
  await first.flushDrafts();
  expect((await page()).takeDraft("node/s1")).toBeUndefined();
  stored.set(
    `vandra.draft:${stored.get("vandra.draft-device")}/node/oversized`,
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
    stored.set(
      `vandra.draft:${stored.get("vandra.draft-device")}/node/s1`,
      JSON.stringify({ value, blobs: {}, ms: 1 }),
    );
    expect(first.takeDraft("node/s1")).toBeUndefined();
  }
});

it("invalidates every writer in another tab when a device is forgotten", async () => {
  const a = await page();
  const b = await page();
  const owner = b.draftGeneration("node/s1");
  let finish!: (blob: string) => void;
  const pending = new Promise<string>((resolve) => {
    finish = resolve;
  });
  const value = draft();
  value.uploads.set("b", { state: "uploading", pending });
  b.keepDraft("node/s1", value, owner);
  await b.flushDrafts();
  a.forgetDrafts();
  finish("upload/forgotten");
  await pending;
  b.keepDraft("node/s1", draft(), owner);
  await b.flushDrafts();
  // Even a newly mounted box in the old tab belongs to the old device.
  b.keepDraft("node/s2", draft(), b.draftGeneration("node/s2"));
  await b.flushDrafts();
  const paired = await page();
  expect(paired.takeDraft("node/s1")).toBeUndefined();
  expect(paired.takeDraft("node/s2")).toBeUndefined();
  paired.keepDraft("node/s1", draft());
  await paired.flushDrafts();
  expect((await page()).takeDraft("node/s1")).toBeDefined();
});

it("rejects another tab's cleanup and upload completion after sending", async () => {
  const a = await page();
  a.keepDraft("node/s1", draft());
  await a.flushDrafts();
  const b = await page();
  const owner = b.draftGeneration("node/s1");
  let finish!: (blob: string) => void;
  const pending = new Promise<string>((resolve) => {
    finish = resolve;
  });
  const value = b.takeDraft("node/s1")!;
  value.uploads.set("b", { state: "uploading", pending });
  b.keepDraft("node/s1", value, owner);
  a.keepDraft("node/s1", { value: [], uploads: new Map() });
  finish("upload/late");
  await pending;
  // Evict the clear marker too: a missing revision must still reject B.
  await a.flushDrafts();
  for (let i = 0; i < 70; i++) {
    a.keepDraft(`node/other-${i}`, { value: [], uploads: new Map() });
    await a.flushDrafts();
  }
  b.keepDraft("node/s1", value, owner);
  await b.flushDrafts();
  expect(b.takeDraft("node/s1")).toBeUndefined();
  expect((await page()).takeDraft("node/s1")).toBeUndefined();
});

it("expires uploaded attachments without extending their life when text changes", async () => {
  vi.useFakeTimers();
  vi.setSystemTime(1_000_000);
  const a = await page();
  const initial = draft();
  initial.uploads.get("a")!.uploadedAt = 1_000_000;
  initial.value.push({ type: "attachment", id: "old", name: "old.txt" });
  initial.uploads.set("old", { state: "done", blob: "upload/unknown-age" });
  a.keepDraft("node/s1", initial);
  await a.flushDrafts();
  vi.setSystemTime(1_000_000 + 23 * 60 * 60 * 1000);
  const b = await page();
  const value = b.takeDraft("node/s1")!;
  expect(value.uploads.size).toBe(1);
  value.value.unshift("more ");
  b.keepDraft("node/s1", value);
  await b.flushDrafts();
  vi.setSystemTime(1_000_000 + 24 * 60 * 60 * 1000);
  const back = (await page()).takeDraft("node/s1")!;
  expect(back.value[0]).toBe("more ");
  expect(back.uploads.size).toBe(0);
});

it("evicts oldest drafts and retries a new write when storage is full", async () => {
  let ms = 1;
  vi.spyOn(Date, "now").mockImplementation(() => ms++);
  const original = localStorage.setItem;
  vi.spyOn(localStorage, "setItem").mockImplementation((key, value) => {
    const bytes = [...stored].filter(([k]) => k !== key).reduce((n, [, v]) => n + v.length, 0);
    if (bytes + value.length > 3000) throw new DOMException("full", "QuotaExceededError");
    original(key, value);
  });
  const a = await page();
  stored.set("other-application", "keep");
  for (let i = 0; i < 8; i++) {
    a.keepDraft(`node/${i}`, { value: [String(i), "x".repeat(1000)], uploads: new Map() });
    await a.flushDrafts();
  }
  const back = await page();
  expect(back.takeDraft("node/0")).toBeUndefined();
  expect(back.takeDraft("node/7")?.value[0]).toBe("7");
  expect(stored.get("other-application")).toBe("keep");
});

it("keeps drafts in memory when storage is refused without deleting unrelated data", async () => {
  stored.set("other-application", "keep");
  vi.spyOn(localStorage, "getItem").mockImplementation(() => {
    throw new DOMException("refused", "SecurityError");
  });
  vi.spyOn(localStorage, "setItem").mockImplementation(() => {
    throw new DOMException("refused", "SecurityError");
  });
  const a = await page();
  const owner = a.draftGeneration("node/s1");
  a.keepDraft("node/s1", draft(), owner);
  await a.flushDrafts();
  expect(a.takeDraft("node/s1")).toBeDefined();
  a.forgetDrafts();
  a.keepDraft("node/s1", draft(), owner);
  expect(a.takeDraft("node/s1")).toBeUndefined();
  a.keepDraft("node/new", draft());
  expect(a.takeDraft("node/new")).toBeDefined();
  expect(stored.get("other-application")).toBe("keep");
});

it("serializes a stale save behind a clear already waiting for the storage lock", async () => {
  const a = await page();
  a.keepDraft("node/s1", draft());
  await a.flushDrafts();
  const b = await page();
  const owner = b.draftGeneration("node/s1");
  const copy = b.takeDraft("node/s1")!;
  b.keepDraft("node/s1", copy, owner);
  await b.flushDrafts();
  let release!: () => void;
  const barrier = new Promise<void>((resolve) => {
    release = resolve;
  });
  const holding = navigator.locks.request("vandra-drafts", () => barrier);
  // B sees its old revision while A's clear is queued, then queues a save.
  a.keepDraft("node/s1", { value: [], uploads: new Map() });
  b.keepDraft("node/s1", copy, owner);
  const clearing = a.flushDrafts();
  const saving = b.flushDrafts();
  release();
  await holding;
  await Promise.all([clearing, saving]);
  expect((await page()).takeDraft("node/s1")).toBeUndefined();
});

it.each(["clear", "eviction"])(
  "lets fresh typing reclaim a box after another tab's %s",
  async (action) => {
    const a = await page();
    a.keepDraft("node/s1", draft());
    await a.flushDrafts();
    const b = await page();
    let owner = b.draftGeneration("node/s1");
    const copy = b.takeDraft("node/s1")!;
    b.keepDraft("node/s1", copy, owner);
    await b.flushDrafts();
    if (action === "clear") a.keepDraft("node/s1", { value: [], uploads: new Map() });
    else
      for (let i = 0; i < 65; i++) {
        a.keepDraft(`node/other-${i}`, { value: [], uploads: new Map() });
        await a.flushDrafts();
      }
    await a.flushDrafts();
    b.keepDraft("node/s1", copy, owner);
    await b.flushDrafts();
    expect((await page()).takeDraft("node/s1")).toBeUndefined();
    const changed = { value: ["fresh typing"], uploads: new Map<string, Upload>() };
    owner = b.keepDraft("node/s1", changed, owner, true);
    await b.flushDrafts();
    // Cleanup of the fresh edit must retain its newly acquired revision.
    b.keepDraft("node/s1", changed, owner);
    await b.flushDrafts();
    expect((await page()).takeDraft("node/s1")?.value).toEqual(["fresh typing"]);
  },
);

it("expires uploaded files on the held memory path as well as reload", async () => {
  vi.useFakeTimers();
  vi.setSystemTime(1_000_000);
  const a = await page();
  a.keepDraft("node/s1", draft());
  await a.flushDrafts();
  vi.setSystemTime(1_000_000 + 24 * 60 * 60 * 1000);
  const back = a.takeDraft("node/s1")!;
  expect(back.value[0]).toBe("look at ");
  expect(back.uploads.has("a")).toBe(false);
  expect(back.uploads.get("b")?.file).toBe(picture);
  expect(
    back.value.some((p) => typeof p !== "string" && p.type === "attachment" && p.id === "a"),
  ).toBe(false);
});

it("persists uploaded attachments without Web Locks while keeping live files in memory", async () => {
  vi.stubGlobal("navigator", {});
  const a = await page();
  a.keepDraft("node/s1", draft());
  await a.flushDrafts();
  expect(a.takeDraft("node/s1")).toBeDefined();
  const restored = (await page()).takeDraft("node/s1")!;
  expect(attachmentsOf(restored.value, restored.uploads).map((file) => file.blob)).toEqual([
    "upload/n1",
  ]);
});

it("keeps fresh text typed before a queued send-clear finishes, despite old cleanup", async () => {
  const a = await page();
  const owner = a.draftGeneration("node/s1");
  const old = draft();
  a.keepDraft("node/s1", old, owner);
  await a.flushDrafts();
  a.keepDraft("node/s1", { value: [], uploads: new Map() }, owner);
  const fresh = { value: ["next message"], uploads: new Map<string, Upload>() };
  const nextOwner = a.keepDraft("node/s1", fresh, owner, true);
  await a.flushDrafts();
  a.keepDraft("node/s1", old, owner);
  a.keepDraft("node/s1", { value: [], uploads: new Map() }, owner);
  a.keepDraft("node/s1", fresh, nextOwner);
  await a.flushDrafts();
  expect((await page()).takeDraft("node/s1")?.value).toEqual(["next message"]);
});

it("coalesces 140 edits and a clear into one pending lock request", async () => {
  const a = await page();
  let release!: () => void;
  const barrier = new Promise<void>((resolve) => {
    release = resolve;
  });
  const holding = navigator.locks.request("vandra-drafts", () => barrier);
  const request = vi.spyOn(navigator.locks, "request");
  let owner = a.draftGeneration("node/s1");
  for (let i = 0; i < 140; i++) {
    owner = a.keepDraft("node/s1", { value: [`edit ${i}`], uploads: new Map() }, owner, true);
  }
  a.keepDraft("node/s1", { value: [], uploads: new Map() }, owner);
  await Promise.resolve();
  expect(request).toHaveBeenCalledTimes(1);
  release();
  await holding;
  await a.flushDrafts();
  expect(request).toHaveBeenCalledTimes(1);
  expect(a.takeDraft("node/s1")).toBeUndefined();
  expect((await page()).takeDraft("node/s1")).toBeUndefined();
});

it("remounts the latest draft with its pending owner instead of a stale stored revision", async () => {
  const a = await page();
  a.keepDraft("node/s1", { value: ["old stored text"], uploads: new Map() });
  await a.flushDrafts();
  const oldOwner = a.draftGeneration("node/s1");
  let release!: () => void;
  const barrier = new Promise<void>((resolve) => {
    release = resolve;
  });
  const holding = navigator.locks.request("vandra-drafts", () => barrier);
  const latest = { value: ["latest typing"], uploads: new Map<string, Upload>() };
  const pendingOwner = a.keepDraft("node/s1", latest, oldOwner, true);
  const remountedOwner = a.draftGeneration("node/s1");
  const back = a.takeDraft("node/s1")!;
  expect(remountedOwner).not.toBe(pendingOwner);
  expect(remountedOwner.memory.confirmed).toBe(oldOwner.memory.confirmed);
  expect(back.value).toEqual(["latest typing"]);
  a.keepDraft("node/s1", back, remountedOwner);
  // Cleanup from the holder of the old revision cannot replace the wanted text.
  a.keepDraft("node/s1", { value: ["stale cleanup"], uploads: new Map() }, oldOwner);
  release();
  await holding;
  await a.flushDrafts();
  expect((await page()).takeDraft("node/s1")?.value).toEqual(["latest typing"]);
});

it("does not remount stored text while its clear is waiting for the lock", async () => {
  const a = await page();
  a.keepDraft("node/s1", draft());
  await a.flushDrafts();
  let release!: () => void;
  const barrier = new Promise<void>((resolve) => {
    release = resolve;
  });
  const holding = navigator.locks.request("vandra-drafts", () => barrier);
  a.keepDraft("node/s1", { value: [], uploads: new Map() });
  const owner = a.draftGeneration("node/s1");
  expect(a.takeDraft("node/s1")).toBeUndefined();
  a.keepDraft("node/s1", { value: [], uploads: new Map() }, owner);
  release();
  await holding;
  await a.flushDrafts();
  expect((await page()).takeDraft("node/s1")).toBeUndefined();
});

it.each(["missing locks", "refused writes"])(
  "invalidates an old holder before clearing with %s",
  async (failure) => {
    const a = await page();
    const owner = a.draftGeneration("node/s1");
    const old = draft();
    a.keepDraft("node/s1", old, owner);
    await a.flushDrafts();
    if (failure === "missing locks") vi.stubGlobal("navigator", {});
    else
      vi.spyOn(localStorage, "setItem").mockImplementation(() => {
        throw new DOMException("refused", "SecurityError");
      });
    a.keepDraft("node/s1", { value: [], uploads: new Map() }, owner);
    a.keepDraft("node/s1", old, owner);
    await a.flushDrafts();
    a.keepDraft("node/s1", old, owner);
    await a.flushDrafts();
    expect(a.takeDraft("node/s1")).toBeUndefined();
  },
);

it("aborts oldest pending keys and retains at most 32 writes under a blocked lock", async () => {
  const a = await page();
  let release!: () => void;
  const barrier = new Promise<void>((resolve) => {
    release = resolve;
  });
  const holding = navigator.locks.request("vandra-drafts", () => barrier);
  const request = vi.spyOn(navigator.locks, "request");
  // Let each request reach the lock manager before the next key arrives.
  for (let i = 0; i < 1000; i++) {
    a.keepDraft(
      `node/${i}`,
      { value: [`draft ${i}`], uploads: new Map() },
      a.draftGeneration(`node/${i}`),
      true,
    );
    await Promise.resolve();
    const signals = request.mock.calls.map((args) => (args[1] as LockOptions).signal!);
    expect(signals.filter((signal) => !signal.aborted).length).toBeLessThanOrEqual(32);
  }
  const signals = request.mock.calls.map((args) => (args[1] as LockOptions).signal!);
  expect(signals).toHaveLength(1000);
  expect(signals.filter((signal) => signal.aborted)).toHaveLength(968);
  release();
  await holding;
  await a.flushDrafts();
  const back = await page();
  expect(back.takeDraft("node/0")).toBeUndefined();
  expect(back.takeDraft("node/999")?.value).toEqual(["draft 999"]);
});

it("does not let a rejected empty cleanup claim another tab's newer text", async () => {
  const a = await page();
  a.keepDraft("node/s1", draft());
  await a.flushDrafts();
  const emptyOwner = a.keepDraft("node/s1", { value: [], uploads: new Map() });
  await a.flushDrafts();
  const b = await page();
  b.keepDraft(
    "node/s1",
    { value: ["newer text"], uploads: new Map() },
    b.draftGeneration("node/s1"),
    true,
  );
  await b.flushDrafts();
  a.keepDraft("node/s1", { value: [], uploads: new Map() }, emptyOwner);
  await a.flushDrafts();
  const remounted = a.draftGeneration("node/s1");
  const back = a.takeDraft("node/s1");
  expect(back?.value).toEqual(["newer text"]);
  // Even an empty mount save must use what was accepted, not the rejected clear.
  a.keepDraft("node/s1", { value: [], uploads: new Map() }, emptyOwner);
  a.keepDraft("node/s1", back!, remounted);
  await a.flushDrafts();
  expect((await page()).takeDraft("node/s1")?.value).toEqual(["newer text"]);
});

it("keeps a pending clear when 32 other content keys overflow the writer", async () => {
  const a = await page();
  a.keepDraft("node/s1", draft());
  await a.flushDrafts();
  let release!: () => void;
  const barrier = new Promise<void>((resolve) => {
    release = resolve;
  });
  const holding = navigator.locks.request("vandra-drafts", () => barrier);
  a.keepDraft("node/s1", { value: [], uploads: new Map() });
  for (let i = 0; i < 32; i++) {
    a.keepDraft(
      `node/other-${i}`,
      { value: ["text"], uploads: new Map() },
      a.draftGeneration(`node/other-${i}`),
      true,
    );
  }
  release();
  await holding;
  await a.flushDrafts();
  expect((await page()).takeDraft("node/s1")).toBeUndefined();
});

it("conditionally removes an overflowed clear when all pending keys are clears", async () => {
  const a = await page();
  for (let i = 0; i < 33; i++) {
    a.keepDraft(`node/${i}`, { value: ["text"], uploads: new Map() });
    await a.flushDrafts();
  }
  let release!: () => void;
  const barrier = new Promise<void>((resolve) => {
    release = resolve;
  });
  const holding = navigator.locks.request("vandra-drafts", () => barrier);
  for (let i = 0; i < 33; i++) a.keepDraft(`node/${i}`, { value: [], uploads: new Map() });
  // The oldest clear is removed before its lock can be granted.
  expect((await page()).takeDraft("node/0")).toBeUndefined();
  release();
  await holding;
  await a.flushDrafts();
  const back = await page();
  expect(back.takeDraft("node/0")).toBeUndefined();
  expect(back.takeDraft("node/32")).toBeUndefined();
});

it("does not conditionally remove newer text when an old clear overflows", async () => {
  const a = await page();
  a.keepDraft("node/s1", draft());
  await a.flushDrafts();
  const emptyOwner = a.keepDraft("node/s1", { value: [], uploads: new Map() });
  await a.flushDrafts();
  const b = await page();
  b.keepDraft(
    "node/s1",
    { value: ["newer text"], uploads: new Map() },
    b.draftGeneration("node/s1"),
    true,
  );
  await b.flushDrafts();
  let release!: () => void;
  const barrier = new Promise<void>((resolve) => {
    release = resolve;
  });
  const holding = navigator.locks.request("vandra-drafts", () => barrier);
  a.keepDraft("node/s1", { value: [], uploads: new Map() }, emptyOwner);
  for (let i = 0; i < 32; i++) a.keepDraft(`node/other-${i}`, { value: [], uploads: new Map() });
  release();
  await holding;
  await a.flushDrafts();
  expect((await page()).takeDraft("node/s1")?.value).toEqual(["newer text"]);
  const owner = a.draftGeneration("node/s1");
  const back = a.takeDraft("node/s1")!;
  a.keepDraft("node/s1", back, owner);
  await a.flushDrafts();
  expect((await page()).takeDraft("node/s1")?.value).toEqual(["newer text"]);
});

it("keeps C1 as the guard when an old empty composer remounts before C2 is written", async () => {
  const a = await page();
  a.keepDraft("node/s1", draft());
  await a.flushDrafts();
  const c1 = a.keepDraft("node/s1", { value: [], uploads: new Map() });
  await a.flushDrafts();
  const c1Revision = c1.memory.confirmed;
  const b = await page();
  const r2 = b.keepDraft(
    "node/s1",
    { value: ["R2"], uploads: new Map() },
    b.draftGeneration("node/s1"),
    true,
  );
  await b.flushDrafts();
  let release!: () => void;
  const barrier = new Promise<void>((resolve) => {
    release = resolve;
  });
  const holding = navigator.locks.request("vandra-drafts", () => barrier);
  const c2 = a.keepDraft("node/s1", { value: [], uploads: new Map() }, c1);
  expect(c2.memory.confirmed).toBe(c1Revision);
  const remounted = a.draftGeneration("node/s1");
  expect(remounted).not.toBe(c2);
  expect(remounted.memory.confirmed).toBe(r2.memory.confirmed);
  expect(a.takeDraft("node/s1")?.value).toEqual(["R2"]);
  a.keepDraft("node/s1", { value: [], uploads: new Map() }, remounted);
  release();
  await holding;
  await a.flushDrafts();
  expect((await page()).takeDraft("node/s1")?.value).toEqual(["R2"]);
  expect(a.takeDraft("node/s1")?.value).toEqual(["R2"]);
});

it("uses the accepted revision when an upload completes as its first write settles", async () => {
  const a = await page();
  let finish!: (blob: string) => void;
  const pending = new Promise<string>((resolve) => {
    finish = resolve;
  });
  const value = draft();
  value.uploads.set("b", { state: "uploading", pending });
  const setItem = localStorage.setItem;
  let completed = false;
  vi.spyOn(localStorage, "setItem").mockImplementation((key, text) => {
    setItem(key, text);
    if (key.startsWith("vandra.draft:") && !completed) {
      completed = true;
      queueMicrotask(() => finish("upload/just-finished"));
    }
  });
  a.keepDraft("node/s1", value);
  await a.flushDrafts();
  const back = (await page()).takeDraft("node/s1")!;
  expect(attachmentsOf(back.value, back.uploads).map((file) => file.blob)).toEqual([
    "upload/n1",
    "upload/just-finished",
  ]);
});

it("clears a queued edit sent by a remount before its delayed save", async () => {
  vi.useFakeTimers();
  const a = await page();
  const storage = await import("./draftStorage.ts");
  a.keepDraft("node/s1", { value: ["R0"], uploads: new Map() });
  await a.flushDrafts();
  let release!: () => void;
  const barrier = new Promise<void>((resolve) => {
    release = resolve;
  });
  const holding = navigator.locks.request("vandra-drafts", () => barrier);
  a.keepDraft(
    "node/s1",
    { value: ["queued edit"], uploads: new Map() },
    a.draftGeneration("node/s1"),
    true,
  );
  const remounted = a.draftGeneration("node/s1");
  const back = a.takeDraft("node/s1")!;
  expect(back.value).toEqual(["queued edit"]);
  a.keepDraft("node/s1", back, remounted);
  const before = remounted.memory.confirmed;
  release();
  await holding;
  await storage.settled();
  expect(remounted.memory.confirmed).not.toBe(before);
  // No time passes: the remount's 300 ms save has not run.
  a.keepDraft("node/s1", { value: [], uploads: new Map() }, remounted);
  await a.flushDrafts();
  expect((await page()).takeDraft("node/s1")).toBeUndefined();
});

it("invalidates held text and old owners when a remount reads another tab's revision", async () => {
  vi.useFakeTimers();
  const a = await page();
  const old = a.keepDraft("node/s1", { value: ["A old text"], uploads: new Map() });
  await a.flushDrafts();
  const b = await page();
  b.keepDraft(
    "node/s1",
    { value: ["B newer text"], uploads: new Map() },
    b.draftGeneration("node/s1"),
    true,
  );
  await b.flushDrafts();
  const remounted = a.draftGeneration("node/s1");
  const back = a.takeDraft("node/s1")!;
  expect(back.value).toEqual(["B newer text"]);
  a.keepDraft("node/s1", back, remounted);
  // The old composer's cleanup cannot reclaim the newly read revision.
  a.keepDraft("node/s1", { value: ["A old text"], uploads: new Map() }, old);
  await vi.advanceTimersByTimeAsync(300);
  await a.flushDrafts();
  expect((await page()).takeDraft("node/s1")?.value).toEqual(["B newer text"]);
});

it("accepts a user clear after remounting over a void pending cleanup", async () => {
  const a = await page();
  a.keepDraft("node/s1", { value: ["initial"], uploads: new Map() });
  await a.flushDrafts();
  const c1 = a.keepDraft("node/s1", { value: [], uploads: new Map() });
  await a.flushDrafts();
  const b = await page();
  b.keepDraft("node/s1", { value: ["R2"], uploads: new Map() }, b.draftGeneration("node/s1"), true);
  await b.flushDrafts();
  let release!: () => void;
  const barrier = new Promise<void>((resolve) => {
    release = resolve;
  });
  const holding = navigator.locks.request("vandra-drafts", () => barrier);
  a.keepDraft("node/s1", { value: [], uploads: new Map() }, c1);
  const remounted = a.draftGeneration("node/s1");
  expect(a.takeDraft("node/s1")?.value).toEqual(["R2"]);
  a.keepDraft("node/s1", { value: [], uploads: new Map() }, remounted, true);
  release();
  await holding;
  await a.flushDrafts();
  expect((await page()).takeDraft("node/s1")).toBeUndefined();
});

it("restores and writes the latest user edit after another tab writes before its lock", async () => {
  const b = await page();
  const a = await page();
  let releaseFirst!: () => void;
  const first = new Promise<void>((resolve) => {
    releaseFirst = resolve;
  });
  const holdingFirst = navigator.locks.request("vandra-drafts", () => first);
  b.keepDraft(
    "node/s1",
    { value: ["B earlier edit"], uploads: new Map() },
    b.draftGeneration("node/s1"),
    true,
  );
  await Promise.resolve();
  let releaseSecond!: () => void;
  const second = new Promise<void>((resolve) => {
    releaseSecond = resolve;
  });
  const holdingSecond = navigator.locks.request("vandra-drafts", () => second);
  a.keepDraft(
    "node/s1",
    { value: ["A latest edit"], uploads: new Map() },
    a.draftGeneration("node/s1"),
    true,
  );
  await Promise.resolve();
  releaseFirst();
  await holdingFirst;
  await b.flushDrafts();
  const remounted = a.draftGeneration("node/s1");
  expect(a.takeDraft("node/s1")?.value).toEqual(["A latest edit"]);
  releaseSecond();
  await holdingSecond;
  await a.flushDrafts();
  expect((await page()).takeDraft("node/s1")?.value).toEqual(["A latest edit"]);
  // The remounted composer can clear the accepted edit without typing again.
  a.keepDraft("node/s1", { value: [], uploads: new Map() }, remounted, true);
  await a.flushDrafts();
  expect((await page()).takeDraft("node/s1")).toBeUndefined();
});

it("keeps live uploads with a pending user edit when a remount reads another tab's write", async () => {
  const b = await page();
  const a = await page();
  let releaseFirst!: () => void;
  const first = new Promise<void>((resolve) => {
    releaseFirst = resolve;
  });
  const holdingFirst = navigator.locks.request("vandra-drafts", () => first);
  b.keepDraft(
    "node/s1",
    { value: ["B earlier edit"], uploads: new Map() },
    b.draftGeneration("node/s1"),
    true,
  );
  await Promise.resolve();
  let releaseSecond!: () => void;
  const second = new Promise<void>((resolve) => {
    releaseSecond = resolve;
  });
  const holdingSecond = navigator.locks.request("vandra-drafts", () => second);
  let finish!: (blob: string) => void;
  const pending = new Promise<string>((resolve) => {
    finish = resolve;
  });
  const value = draft();
  value.uploads.set("b", { state: "uploading", file: picture, pending });
  a.keepDraft("node/s1", value, a.draftGeneration("node/s1"), true);
  await Promise.resolve();
  releaseFirst();
  await holdingFirst;
  await b.flushDrafts();
  a.draftGeneration("node/s1");
  const back = a.takeDraft("node/s1")!;
  expect(back.value).toEqual(
    value.value.map((part) =>
      typeof part !== "string" && part.type === "attachment"
        ? expect.objectContaining({ id: part.id })
        : part,
    ),
  );
  expect(back.uploads.get("b")).toMatchObject({ state: "uploading", file: picture, pending });
  releaseSecond();
  await holdingSecond;
  await a.flushDrafts();
  finish("upload/completed-after-remount");
  await pending;
  await a.flushDrafts();
  const restored = (await page()).takeDraft("node/s1")!;
  expect(attachmentsOf(restored.value, restored.uploads).map((file) => file.blob)).toEqual([
    "upload/n1",
    "upload/completed-after-remount",
  ]);
});

it("persists and guards drafts on HTTP pages without Web Locks", async () => {
  vi.stubGlobal("navigator", {});
  const a = await page();
  const owner = a.keepDraft(
    "node/s1",
    { value: ["Half written"], uploads: new Map() },
    a.draftGeneration("node/s1"),
    true,
  );
  await a.flushDrafts();
  const b = await page();
  expect(b.takeDraft("node/s1")?.value).toEqual(["Half written"]);
  b.keepDraft("node/s1", { value: [], uploads: new Map() }, b.draftGeneration("node/s1"), true);
  await b.flushDrafts();
  a.keepDraft("node/s1", { value: ["Half written"], uploads: new Map() }, owner);
  await a.flushDrafts();
  expect((await page()).takeDraft("node/s1")).toBeUndefined();
});
