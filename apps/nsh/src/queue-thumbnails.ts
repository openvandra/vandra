import { cleanup, signal } from "nsh";
import { encodeFile } from "./client/base64.ts";
import { type Attached, HELD_FILE_BYTES } from "./client/files.ts";
import { sniffImageType } from "./client/media.ts";

// Match HELD_FILE_BYTES so ordinary local Files selected on Mac/iPhone can
// display thumbnails in ComposerQueue while keeping memory strictly bounded.
export const MAX_QUEUE_THUMB_FILE_BYTES = HELD_FILE_BYTES;
export const MAX_QUEUE_THUMB_COUNT = 16;
export const MAX_QUEUE_THUMB_DATA_BYTES = 32 * 1024 * 1024;
const MAX_QUEUE_THUMB_URI_LENGTH = 4 * Math.ceil(MAX_QUEUE_THUMB_FILE_BYTES / 3) + 64;
const SUPPORTED_QUEUE_IMAGE_TYPES = new Set(["image/png", "image/jpeg", "image/gif", "image/webp"]);
const QUEUE_IMAGE_EXT = /\.(png|jpe?g|gif|webp)$/i;
const QUEUE_IMAGE_ANY_EXT = /\.(png|jpe?g|gif|webp|avif|heic|heif|bmp)$/i;

export function isQueuedImageAttachment(name: string, mediaType: string): boolean {
  return mediaType.startsWith("image/") || QUEUE_IMAGE_ANY_EXT.test(name);
}

function isDecodableLocalImage(file: Pick<Attached, "name" | "type">): boolean {
  const mime = file.type.split(";")[0]?.trim().toLowerCase() ?? "";
  if (SUPPORTED_QUEUE_IMAGE_TYPES.has(mime)) return true;
  return (!mime || mime === "application/octet-stream") && QUEUE_IMAGE_EXT.test(file.name);
}

function isEligibleLocalImage(file: Attached): boolean {
  if (!isDecodableLocalImage(file)) return false;
  if ("open" in file) return typeof file.preview === "function";
  return (
    Number.isSafeInteger(file.size) && file.size > 0 && file.size <= MAX_QUEUE_THUMB_FILE_BYTES
  );
}

// A streamed file's preview has no known size until it has been built once.
const previewBytes = new WeakMap<Attached, number>();

function estimateUriBytes(file: Attached): number {
  if ("open" in file) return previewBytes.get(file) ?? 0;
  return 4 * Math.ceil(file.size / 3) + 64;
}

export function queueThumbnailKey(scope: string, sentId: string, index: number): string {
  return `${scope}\0${sentId}\0${index}`;
}

export type QueueThumbnailBinding = {
  scope: string;
  sentId: string;
  index: number;
  file: Attached;
};

type Entry = {
  file: Attached;
  src?: string;
  bytes: number;
  reserved: number;
  active: boolean;
};

async function buildThumbnailUri(
  file: Attached,
  isCurrent: () => boolean,
): Promise<string | undefined> {
  if (!isEligibleLocalImage(file)) return undefined;
  if ("open" in file) {
    const uri = await file.preview!();
    if (!isCurrent()) return undefined;
    return uri.startsWith("data:image/") && uri.length <= MAX_QUEUE_THUMB_URI_LENGTH
      ? uri
      : undefined;
  }
  const bytes = new Uint8Array(await file.arrayBuffer());
  if (!isCurrent() || bytes.byteLength === 0 || bytes.byteLength > MAX_QUEUE_THUMB_FILE_BYTES)
    return undefined;
  const type = sniffImageType(bytes, file.type);
  if (!SUPPORTED_QUEUE_IMAGE_TYPES.has(type)) return undefined;
  const encoded = await encodeFile(bytes, isCurrent);
  if (!encoded || !isCurrent()) return undefined;
  const uri = `data:${type};base64,${encoded}`;
  return uri.length <= MAX_QUEUE_THUMB_URI_LENGTH ? uri : undefined;
}

// Asynchronous, bounded data-URI thumbnails for this device's own queued
// image attachments. Bound by (scope, sentId, index) and released as soon as
// an entry leaves the queue, the scope changes, or access is lost.
export class QueueThumbnailCache {
  readonly #wanted = new Map<string, Attached>();
  readonly #entries = new Map<string, Entry>();
  readonly #rejected = new WeakSet<Attached>();
  #usedBytes = 0;
  #reservedBytes = 0;

  constructor(private readonly onChange: () => void = () => {}) {}

  get size(): number {
    return this.#entries.size;
  }

  get totalBytes(): number {
    return this.#usedBytes;
  }

  get(scope: string, sentId: string, index: number): string | undefined {
    return this.#entries.get(queueThumbnailKey(scope, sentId, index))?.src;
  }

  sync(bindings: readonly QueueThumbnailBinding[]): void {
    this.#wanted.clear();
    for (const binding of bindings) {
      if (!binding.scope || !binding.sentId || binding.index < 0) continue;
      if (!isEligibleLocalImage(binding.file) || this.#rejected.has(binding.file)) continue;
      this.#wanted.set(
        queueThumbnailKey(binding.scope, binding.sentId, binding.index),
        binding.file,
      );
    }

    let removed = false;
    for (const [key, entry] of this.#entries) {
      const next = this.#wanted.get(key);
      if (!next || next !== entry.file) {
        entry.active = false;
        this.#usedBytes -= entry.bytes;
        this.#reservedBytes -= entry.reserved;
        this.#entries.delete(key);
        removed = true;
      }
    }

    this.#schedule();
    if (removed) this.onChange();
  }

  #schedule(): void {
    // Smallest first, so that one large picture never costs several small ones.
    const wanted = [...this.#wanted].sort(
      ([, a], [, b]) => estimateUriBytes(a) - estimateUriBytes(b),
    );
    for (const [key, file] of wanted) {
      if (this.#entries.has(key) || this.#rejected.has(file)) continue;
      if (this.#entries.size >= MAX_QUEUE_THUMB_COUNT) break;
      const estimated = estimateUriBytes(file);
      if (this.#usedBytes + this.#reservedBytes + estimated > MAX_QUEUE_THUMB_DATA_BYTES) continue;

      const entry: Entry = { file, bytes: 0, reserved: estimated, active: true };
      this.#entries.set(key, entry);
      this.#reservedBytes += estimated;
      const isCurrent = () => entry.active && this.#entries.get(key) === entry;
      void buildThumbnailUri(file, isCurrent)
        .then((src) => {
          if (!isCurrent()) return;
          this.#reservedBytes -= entry.reserved;
          entry.reserved = 0;
          if (!src) {
            this.#rejected.add(file);
            this.#entries.delete(key);
            this.#wanted.delete(key);
            this.#schedule();
            return;
          }
          if ("open" in file) previewBytes.set(file, src.length);
          if (this.#usedBytes + src.length > MAX_QUEUE_THUMB_DATA_BYTES) {
            // Keep in #wanted so releasing an earlier queued item retries it.
            this.#entries.delete(key);
            return;
          }
          entry.src = src;
          entry.bytes = src.length;
          this.#usedBytes += src.length;
          this.onChange();
          this.#schedule();
        })
        .catch(() => {
          if (!isCurrent()) return;
          this.#reservedBytes -= entry.reserved;
          entry.reserved = 0;
          this.#rejected.add(file);
          this.#entries.delete(key);
          this.#wanted.delete(key);
          this.#schedule();
        });
    }
  }

  clear(): void {
    this.#wanted.clear();
    if (!this.#entries.size) return;
    for (const entry of this.#entries.values()) entry.active = false;
    this.#entries.clear();
    this.#usedBytes = 0;
    this.#reservedBytes = 0;
    this.onChange();
  }
}

export function createQueueThumbnails() {
  const revision = signal(0);
  const cache = new QueueThumbnailCache(() => revision.set(revision() + 1));
  cleanup(() => cache.clear());
  return {
    sync: (bindings: readonly QueueThumbnailBinding[]) => cache.sync(bindings),
    get: (scope: string, sentId: string, index: number) => {
      revision();
      return cache.get(scope, sentId, index);
    },
    clear: () => cache.clear(),
  };
}
