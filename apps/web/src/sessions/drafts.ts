import type { ComposerAttachment, ComposerValue } from "@/components/composer";
import { t } from "../shared/messages.ts";
import { chips, newUploadId, type Upload } from "./attachments.ts";
import { validDraftValue } from "./draftValue.ts";
import { said } from "./said.ts";
import { type Failed, uploadFailure } from "./uploadFailure.ts";

// A message box's draft is kept while the box is away, by its key: in
// memory, its files as they are, for the boxes shown last; and its text
// with its files already uploaded in this browser's storage, for after
// the page is opened again.

export type KeptDraft = { value: ComposerValue; uploads: Map<string, Upload> };

// maxHeld bounds the drafts kept in memory, maxStored those in storage,
// the oldest let go first; maxStoredBytes bounds one in storage.
const maxHeld = 32;
const maxStored = 64;
const maxStoredBytes = 256 << 10;
// storeAfterMs is how long a draft rests before it is stored.
const storeAfterMs = 300;

const prefix = "vandra.draft:";
const pictures = new Set(["image/png", "image/jpeg", "image/gif", "image/webp"]);

type Stored = {
  value: ComposerValue;
  // blobs are the uploaded files' blobs, by their chips' ids.
  blobs: Record<string, string>;
  ms: number;
};

const held = new Map<string, KeptDraft>();
const followed = new WeakMap<Promise<string>, Partial<Upload>>();
const utf8 = new TextEncoder();
let generation = 0;

// A box from a forgotten device cannot save its draft during cleanup.
export const draftGeneration = () => generation;

const unstored = new Map<string, ReturnType<typeof setTimeout>>();

const isEmpty = (value: ComposerValue) => said(value).trim() === "" && chips(value).length === 0;

// keepDraft keeps the draft of the box key, or lets it go if empty.
export function keepDraft(key: string, draft: KeptDraft, owner = generation): void {
  if (owner !== generation) return;
  held.delete(key);
  if (isEmpty(draft.value)) {
    clearTimeout(unstored.get(key));
    unstored.delete(key);
    remove(key);
    return;
  }
  // An image's preview is let go with the box that made it.
  const value = draft.value.map((p) =>
    typeof p !== "string" && p.type === "attachment" ? withoutPreview(p) : p,
  );
  const wanted = new Set(chips(value).map((c) => c.id));
  const uploads = new Map(
    [...draft.uploads]
      .filter(([id]) => wanted.has(id))
      .map(([id, { preview: _, ...u }]): [string, Upload] => {
        if (u.pending) follow(u.pending);
        return [id, { ...u, ...(u.pending ? followed.get(u.pending) : {}) }];
      }),
  );
  held.set(key, { value, uploads });
  for (const old of [...held.keys()].slice(0, Math.max(0, held.size - maxHeld))) {
    store(old);
    held.delete(old);
  }
  clearTimeout(unstored.get(key));
  unstored.set(
    key,
    setTimeout(() => store(key), storeAfterMs),
  );
}

// takeDraft is the draft kept for the box key, if any: its images shown
// again; one from storage under new chip ids, its files uploaded.
export function takeDraft(key: string): KeptDraft | undefined {
  const kept = held.get(key);
  if (kept) {
    const previews = new Map<string, string>();
    const uploads = new Map(
      [...kept.uploads].map(([id, u]): [string, Upload] => {
        if (!u.file || !pictures.has(u.file.type)) return [id, u];
        const preview = URL.createObjectURL(u.file);
        previews.set(id, preview);
        return [id, { ...u, preview }];
      }),
    );
    const value = kept.value.map((p) =>
      typeof p !== "string" && p.type === "attachment" && previews.has(p.id)
        ? { ...p, preview: previews.get(p.id)! }
        : p,
    );
    return { value, uploads };
  }
  return stored(key);
}

// forgetDrafts lets go of every draft, as when this device is forgotten.
export function forgetDrafts(): void {
  generation++;
  held.clear();
  for (const timer of unstored.values()) clearTimeout(timer);
  unstored.clear();
  for (const key of storedKeys()) remove(key.slice(prefix.length));
}

// flushDrafts stores at once the drafts waiting to be.
export function flushDrafts(): void {
  for (const key of [...unstored.keys()]) store(key);
}

const withoutPreview = ({ preview: _, ...chip }: ComposerAttachment): ComposerAttachment => chip;

function store(key: string) {
  clearTimeout(unstored.get(key));
  unstored.delete(key);
  const kept = held.get(key);
  if (!kept) return;
  const blobs: Record<string, string> = {};
  // A file not uploaded yet has nothing to come back as.
  const value = kept.value.filter((p) => {
    if (typeof p === "string" || p.type !== "attachment") return true;
    const blob = kept.uploads.get(p.id)?.blob;
    if (blob) blobs[p.id] = blob;
    return blob !== undefined;
  });
  const text = JSON.stringify({ value, blobs, ms: Date.now() } satisfies Stored);
  try {
    if (utf8.encode(text).byteLength > maxStoredBytes) return remove(key);
    localStorage.setItem(prefix + key, text);
    const all = storedKeys()
      .map((k) => ({ k, ms: storedAt(k) }))
      .sort((a, b) => a.ms - b.ms);
    for (const { k } of all.slice(0, Math.max(0, all.length - maxStored))) {
      localStorage.removeItem(k);
    }
  } catch {
    // Storage full or refused: kept in memory still.
  }
}

function stored(key: string): KeptDraft | undefined {
  let s: Stored;
  try {
    const raw = localStorage.getItem(prefix + key);
    if (!raw || utf8.encode(raw).byteLength > maxStoredBytes) return undefined;
    s = JSON.parse(raw) as Stored;
  } catch {
    return undefined;
  }
  if (
    !s ||
    !validDraftValue(s.value) ||
    !s.blobs ||
    typeof s.blobs !== "object" ||
    Array.isArray(s.blobs)
  )
    return undefined;
  const uploads = new Map<string, Upload>();
  const value = s.value.flatMap((p): ComposerValue => {
    if (typeof p === "string") return [p];
    if (p?.type !== "attachment") return [p];
    const blob = s.blobs?.[p.id];
    if (typeof blob !== "string" || !blob) return [];
    // Ids are this page's own: those it stored may be another's now.
    const id = newUploadId();
    uploads.set(id, { state: "done", blob });
    return [{ ...p, id }];
  });
  return isEmpty(value) ? undefined : { value, uploads };
}

// Completion belongs to the draft even while no box is mounted. Remember
// the outcome too, so an older React snapshot cannot overwrite it.
function follow(pending: Promise<string>) {
  if (followed.has(pending)) return;
  followed.set(pending, {});
  const settle = (change: Partial<Upload>) => {
    followed.set(pending, change);
    for (const [key, draft] of held) {
      const uploads = new Map(draft.uploads);
      let changed = false;
      for (const [id, u] of uploads) {
        if (u.pending !== pending) continue;
        uploads.set(id, { ...u, ...change });
        changed = true;
      }
      if (!changed) continue;
      held.set(key, { ...draft, uploads });
      store(key);
    }
  };
  void pending.then(
    (blob) => settle({ state: "done", blob }),
    (err: Failed) => settle({ state: "error", error: uploadFailure(err) ?? t("files.failed") }),
  );
}

function remove(key: string) {
  try {
    localStorage.removeItem(prefix + key);
  } catch {
    // Nothing kept to remove.
  }
}

// storedKeys are the drafts' keys in storage; none where storage is not
// to be had.
function storedKeys(): string[] {
  const keys: string[] = [];
  try {
    for (let i = 0; i < localStorage.length; i++) {
      const k = localStorage.key(i);
      if (k?.startsWith(prefix)) keys.push(k);
    }
  } catch {
    return [];
  }
  return keys;
}

function storedAt(k: string): number {
  try {
    const ms = (JSON.parse(localStorage.getItem(k) ?? "null") as Stored | null)?.ms;
    return typeof ms === "number" ? ms : 0;
  } catch {
    return 0;
  }
}

if (typeof window !== "undefined") window.addEventListener("pagehide", flushDrafts);
