import type { AppCommands, SentFile } from "@vandra/app";
import { useCallback, useEffect, useRef, useState } from "react";
import type { ComposerAttachment, ComposerValue } from "@/components/composer";
import type { MessageFile } from "../node/keptCommands.ts";
import { withProgress } from "../node/uploadProgress.ts";
import { numberFormat } from "../shared/format.ts";
import { t } from "../shared/messages.ts";
import { filesAt, textIndex } from "./said.ts";
import type { Failed } from "./uploadFailure.ts";

// Upload is a file added to a message being written, by its chip's id:
// uploading, uploaded as blob, or failed. A file of any size is taken: it
// is streamed to the Node, which refuses one only if its disk is full.
export type Upload = {
  uploadedAt?: number;
  // Restored blobs need no local File.
  file?: File;
  // preview is an object URL of an image, while the chip may show it.
  preview?: string;
  state: "uploading" | "done" | "error";
  // progress is the share of it sent while it uploads; null while that is
  // not known yet.
  progress?: number | null;
  // pending is its upload while under way.
  pending?: Promise<string>;
  // A restored box follows the same stream's progress.
  progressListeners?: Set<(share: number | null) => void>;
  blob?: string;
  error?: string;
};

const pictures = new Set(["image/png", "image/jpeg", "image/gif", "image/webp"]);

let ids = 0;

// newUploadId names a file added to a message, unique in this page.
export const newUploadId = () => `upload-${++ids}`;

// uploadedAttachments restores files already held by the Node, without uploading.
export function uploadedAttachments(attachments: SentFile[]) {
  const value: ComposerAttachment[] = [];
  const uploads = new Map<string, Upload>();
  for (const { blob, name } of attachments) {
    const id = newUploadId();
    value.push({ type: "attachment", id, name });
    uploads.set(id, { state: "done", blob });
  }
  return { value, uploads };
}

// Uploader gives the Node a file to send, telling progress how far it is,
// and resolves with the blob that names it.
export type Uploader = (file: File, progress: (share: number | null) => void) => Promise<string>;

// uploader uploads through commands.
export const uploader =
  (commands: Pick<AppCommands, "upload">): Uploader =>
  (file, progress) =>
    commands.upload(withProgress(file, progress));

// chips are the files in a message: its attachment chips, in order.
export const chips = (value: ComposerValue): ComposerAttachment[] =>
  value.filter((p): p is ComposerAttachment => typeof p !== "string" && p.type === "attachment");

// useUploads uploads each file added to a message as it is added. The
// message's chips say which go with it: one removed from the message is
// let go once the message changes.
// Uploads kept while the box was away are followed again.
export function useUploads(
  upload: Uploader,
  failed: (err: Failed) => string,
  scope = "",
  kept?: Map<string, Upload>,
) {
  const [uploads, setUploads] = useState<Map<string, Upload>>(() => kept ?? new Map());
  const live = useRef(uploads);
  live.current = uploads;
  const target = useRef(scope);
  target.current = scope;
  const previous = useRef(scope);
  const update = useCallback((id: string, change: Partial<Upload>) => {
    setUploads((us) => {
      const u = us.get(id);
      return u ? new Map(us).set(id, { ...u, ...change }) : us;
    });
  }, []);
  // start uploads u's file, telling its chip how far it is in whole
  // percent, and how it ends, while the message is for scope still.
  const start = useCallback(
    (id: string, u: Upload, file: File) => {
      let shown: number | null = null;
      u.progress = null;
      const listeners = new Set<(share: number | null) => void>();
      u.progressListeners = listeners;
      u.pending = upload(file, (share) => {
        const p = share === null ? null : Math.floor(share * 100) / 100;
        if (p === shown || target.current !== scope) return;
        shown = p;
        u.progress = p;
        for (const listener of listeners) listener(p);
        update(id, { progress: p });
      });
      void u.pending.then(
        (blob) => {
          if (target.current === scope) update(id, { state: "done", blob, uploadedAt: Date.now() });
        },
        (err: Error) => {
          if (target.current === scope) update(id, { state: "error", error: failed(err) });
        },
      );
    },
    [upload, failed, update, scope],
  );
  // A restored box follows completion and progress without restarting the stream.
  useEffect(() => {
    let mounted = true;
    const subscriptions: (() => void)[] = [];
    for (const [id, u] of kept ?? []) {
      if (u.state === "done") continue;
      const progress = (share: number | null) => {
        if (target.current === scope) update(id, { progress: share });
      };
      u.progressListeners?.add(progress);
      subscriptions.push(() => u.progressListeners?.delete(progress));
      void u.pending?.then(
        (blob) => {
          if (mounted && target.current === scope)
            update(id, { state: "done", blob, uploadedAt: Date.now() });
        },
        (err: Failed) => {
          if (mounted && target.current === scope)
            update(id, { state: "error", error: failed(err) });
        },
      );
    }
    return () => {
      mounted = false;
      for (const unsubscribe of subscriptions) unsubscribe();
    };
  }, [kept, scope, update, failed]);
  useEffect(() => {
    if (previous.current === scope) return;
    previous.current = scope;
    const moved = new Map<string, Upload>();
    for (const [id, u] of live.current) {
      const next: Upload = { ...u, state: "error", error: t("files.changedMachine") };
      delete next.blob;
      moved.set(id, next);
      if (!u.file) continue;
      next.state = "uploading";
      delete next.error;
      start(id, next, u.file);
    }
    setUploads(moved);
  }, [scope, start]);
  // add starts uploading files and returns their chips.
  const add = useCallback(
    (files: File[]): ComposerAttachment[] => {
      const added = files.map((file) => {
        const id = newUploadId();
        const u: Upload = {
          file,
          state: "uploading",
          ...(pictures.has(file.type) ? { preview: URL.createObjectURL(file) } : {}),
        };
        return { id, u, file };
      });
      setUploads((us) => {
        const next = new Map(us);
        for (const { id, u } of added) next.set(id, u);
        return next;
      });
      for (const { id, u, file } of added) start(id, u, file);
      return added.map(({ id, u, file }) => ({
        type: "attachment",
        id,
        name: file.name,
        ...(file.type ? { mediaType: file.type } : {}),
        ...(u.preview ? { preview: u.preview } : {}),
        detail: fileSize(file.size),
      }));
    },
    [start],
  );
  // keep lets go of the uploads value no longer has.
  const keep = useCallback((value: ComposerValue) => {
    const wanted = new Set(chips(value).map((c) => c.id));
    setUploads((us) => {
      if ([...us.keys()].every((id) => wanted.has(id))) return us;
      const next = new Map<string, Upload>();
      for (const [id, u] of us) {
        if (wanted.has(id)) next.set(id, u);
        else if (u.preview) URL.revokeObjectURL(u.preview);
      }
      return next;
    });
  }, []);
  // take takes a message's uploads, as sending it does; restore puts them
  // back if it is not accepted, and release lets go of them once it is.
  const take = (value: ComposerValue) => {
    const taken = new Map<string, Upload>();
    for (const c of chips(value)) {
      const u = live.current.get(c.id);
      if (u) taken.set(c.id, u);
    }
    setUploads((us) => {
      const next = new Map(us);
      for (const id of taken.keys()) next.delete(id);
      return next;
    });
    return taken;
  };
  const restore = (taken: Map<string, Upload>) => setUploads((us) => new Map([...taken, ...us]));
  const load = (attachments: SentFile[]) => {
    const restored = uploadedAttachments(attachments);
    restore(restored.uploads);
    return restored.value;
  };
  const release = (taken: Map<string, Upload>) => {
    for (const u of taken.values()) if (u.preview) URL.revokeObjectURL(u.preview);
  };
  useEffect(
    () => () => {
      for (const u of live.current.values()) if (u.preview) URL.revokeObjectURL(u.preview);
    },
    [],
  );
  // A render on another Node precedes the effect that transfers its files.
  const currentUploads = previous.current === scope ? uploads : new Map<string, Upload>();
  return { uploads: currentUploads, add, keep, take, restore, release, load };
}

// ready says whether the files of a message can go with it: all uploaded.
export const ready = (value: ComposerValue, uploads: Map<string, Upload>) =>
  chips(value).every((c) => uploads.get(c.id)?.state === "done");

// queueable says whether the files of a message can go with it, some
// perhaps to be uploaded after: each uploaded, or here to upload.
export const queueable = (value: ComposerValue, uploads: Map<string, Upload>) =>
  chips(value).every((c) => {
    const u = uploads.get(c.id);
    return u?.state === "done" || u?.file !== undefined;
  });

// messageFiles are the files of a message to send, each where it sits:
// uploaded, or its data with its upload if under way.
export const messageFiles = (value: ComposerValue, uploads: Map<string, Upload>): MessageFile[] => {
  const at = filesAt(value);
  return chips(value).flatMap((c): MessageFile[] => {
    const u = uploads.get(c.id);
    const where = { name: c.name, at: at.get(c.id) ?? 0 };
    if (u?.blob) return [{ ...where, blob: u.blob }];
    if (u?.file) return [{ ...where, data: u.file, ...(u.pending && { upload: u.pending }) }];
    return [];
  });
};

// attachmentsOf are the files of a message to send, each where it sits.
export const attachmentsOf = (value: ComposerValue, uploads: Map<string, Upload>): SentFile[] => {
  const at = filesAt(value);
  return chips(value).flatMap((c) => {
    const blob = uploads.get(c.id)?.blob;
    return blob ? [{ blob, name: c.name, at: at.get(c.id) ?? 0 }] : [];
  });
};

// placeFiles is text with the chips of files put back where they sat.
export function placeFiles(
  text: string,
  files: SentFile[],
  chips: ComposerAttachment[],
): ComposerValue {
  const placed = chips
    .map((chip, i) => ({ chip, at: textIndex(text, files[i]?.at ?? 0) }))
    .sort((a, b) => a.at - b.at);
  const out: ComposerValue = [];
  let pos = 0;
  for (const { chip, at } of placed) {
    if (at > pos) out.push(text.slice(pos, at));
    pos = Math.max(pos, at);
    out.push(chip);
  }
  if (pos < text.length) out.push(text.slice(pos));
  return out;
}

const whole = numberFormat({ maximumFractionDigits: 0 });
const tenth = numberFormat({ minimumFractionDigits: 1, maximumFractionDigits: 1 });

// fileSize words a file's size. The files viewer counts in powers of 1024.
export function fileSize(bytes: number, binary = false): string {
  const base = binary ? 1024 : 1000;
  const units = binary ? ["B", "KB", "MB", "GB", "TB"] : ["B", "KB", "MB", "GB"];
  let n = bytes;
  let i = 0;
  while (n >= base && i < units.length - 1) {
    n /= base;
    i++;
  }
  return `${i > 0 && n < (binary ? 100 : 10) ? tenth(n) : whole(n)} ${units[i]}`;
}
