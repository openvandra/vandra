import { newId } from "@vandra/app";
import type { ComposerAttachment, ComposerValue } from "@/components/composer";
import { t } from "../shared/messages.ts";
import { chips, newUploadId, type Upload } from "./attachments.ts";
import {
  current,
  draftOwner,
  forgetStoredDrafts,
  maxStoredBytes,
  type Owner,
  pendingText,
  persist,
  read,
  sameDevice,
  settled,
} from "./draftStorage.ts";

import { validDraftValue } from "./draftValue.ts";
import { said } from "./said.ts";
import { forgetTranslationEdits } from "./translationEdits.ts";
import { type Failed, uploadFailure } from "./uploadFailure.ts";

export const draftGeneration = (key?: string): Owner => draftOwner(key);

// A message box's draft is kept while the box is away, by its key: in
// memory, its files as they are, for the boxes shown last; and its text
// with its files already uploaded in this browser's storage, for after
// the page is opened again.

export type KeptDraft = { value: ComposerValue; uploads: Map<string, Upload> };

// The oldest held drafts are let go first; each stored draft is bounded in bytes.
const maxHeld = 32;
// storeAfterMs is how long a draft rests before it is stored.
const storeAfterMs = 300;

const pictures = new Set(["image/png", "image/jpeg", "image/gif", "image/webp"]);

type Stored = {
  value: ComposerValue;
  // blobs are the uploaded files' blobs, by their chips' ids.
  blobs: Record<string, { blob: string; ms: number }>;
  revision: string;
  ms: number;
};

const held = new Map<string, KeptDraft & { owner: Owner }>();
const followed = new WeakMap<Promise<string>, Partial<Upload>>();
const utf8 = new TextEncoder();

const unstored = new Map<string, ReturnType<typeof setTimeout>>();

const isEmpty = (value: ComposerValue) => said(value).trim() === "" && chips(value).length === 0;

// keepDraft keeps the draft of the box key, or lets it go if empty.
export function keepDraft(
  key: string,
  draft: KeptDraft,
  owner = held.get(key)?.owner ?? draftGeneration(key),
  edit = false,
): Owner {
  if (!sameDevice(owner)) return owner;
  if (edit) owner = draftOwner(key, true);
  if (!edit && !current(key, owner)) return owner;
  held.delete(key);
  if (isEmpty(draft.value)) {
    clearTimeout(unstored.get(key));
    unstored.delete(key);
    const cleared = { ...owner, token: newId(), claim: false };
    persist(key, cleared, { ms: Date.now() }, edit, true, owner);
    return cleared;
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
  held.set(key, { value, uploads, owner });
  for (const old of [...held.keys()].slice(0, Math.max(0, held.size - maxHeld))) {
    void store(old);
    held.delete(old);
  }
  clearTimeout(unstored.get(key));
  if (edit) {
    unstored.delete(key);
    void store(key);
    return owner;
  }
  unstored.set(
    key,
    setTimeout(() => {
      void store(key);
    }, storeAfterMs),
  );
  return owner;
}

// takeDraft is the draft kept for the box key, if any: its images shown
// again; one from storage under new chip ids, its files uploaded.
export function takeDraft(key: string): KeptDraft | undefined {
  const kept = held.get(key);
  if (kept && current(key, kept.owner)) {
    const previews = new Map<string, string>();
    const uploads = new Map(
      [...kept.uploads]
        .filter(
          ([, u]) =>
            u.state !== "done" || (u.uploadedAt !== undefined && protectedUpload(u.uploadedAt)),
        )
        .map(([id, u]): [string, Upload] => {
          if (!u.file || !pictures.has(u.file.type)) return [id, u];
          const preview = URL.createObjectURL(u.file);
          previews.set(id, preview);
          return [id, { ...u, preview }];
        }),
    );
    const value = kept.value
      .filter((p) => typeof p === "string" || p.type !== "attachment" || uploads.has(p.id))
      .map((p) =>
        typeof p !== "string" && p.type === "attachment" && previews.has(p.id)
          ? { ...p, preview: previews.get(p.id)! }
          : p,
      );
    return isEmpty(value) ? undefined : { value, uploads };
  }
  return stored(key);
}

// forgetDrafts lets go of every draft, as when this device is forgotten.
export function forgetDrafts(): void {
  forgetTranslationEdits();
  forgetStoredDrafts();
  held.clear();
  for (const timer of unstored.values()) clearTimeout(timer);
  unstored.clear();
}

// flushDrafts stores at once the drafts waiting to be.
export async function flushDrafts(): Promise<void> {
  await Promise.all([...unstored.keys()].map(store));
  await settled();
}

const withoutPreview = ({ preview: _, ...chip }: ComposerAttachment): ComposerAttachment => chip;

function store(key: string) {
  clearTimeout(unstored.get(key));
  unstored.delete(key);
  const kept = held.get(key);
  if (!kept) return;
  const blobs: Stored["blobs"] = {};
  const value = kept.value.filter((p) => {
    if (typeof p === "string" || p.type !== "attachment") return true;
    const upload = kept.uploads.get(p.id);
    const blob = upload?.blob;
    if (!blob || upload?.uploadedAt === undefined) return false;
    blobs[p.id] = { blob, ms: upload.uploadedAt };
    return true;
  });
  persist(key, kept.owner, { value, blobs, ms: Date.now() }, kept.owner.claim);
}

function stored(key: string): KeptDraft | undefined {
  let s: Stored;
  try {
    const raw = pendingText(key) ?? read(key);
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
    const entry = s.blobs[p.id];
    if (!entry || typeof entry.blob !== "string" || !entry.blob || !protectedUpload(entry.ms))
      return [];
    const { blob, ms: uploadedAt } = entry;
    // Ids are this page's own: those it stored may be another's now.
    const id = newUploadId();
    uploads.set(id, { state: "done", blob, uploadedAt });
    return [{ ...p, id }];
  });
  return isEmpty(value) ? undefined : { value, uploads };
}

const protectedUpload = (ms: number) =>
  Number.isFinite(ms) && ms <= Date.now() && Date.now() - ms < 24 * 60 * 60 * 1000;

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
      void store(key);
    }
  };
  void pending.then(
    (blob) => settle({ state: "done", blob, uploadedAt: Date.now() }),
    (err: Failed) => settle({ state: "error", error: uploadFailure(err) ?? t("files.failed") }),
  );
}

if (typeof window !== "undefined") window.addEventListener("pagehide", flushDrafts);
