import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { ComposerValue } from "@/components/composer";
import type { Upload } from "./attachments.ts";

// A page's storage, kept across the page's modules loaded again.
const stored = new Map<string, string>();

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
afterEach(() => vi.unstubAllGlobals());

// page loads the drafts module as a page opened anew would.
async function page() {
  vi.resetModules();
  return import("./drafts.ts");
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
