import type { Remote } from "@openvandra/keywire/state";
import type { Image } from "@vandra/app";
import { signal } from "nsh";
import { encodeFile } from "./base64.ts";
import { readWithin } from "./timeout.ts";

export type ImageErrorCode = "timeout" | "too-large" | "unsupported" | "incomplete" | "failed";

export type ImageState = {
  status: "unavailable" | "deferred" | "queued" | "loading" | "loaded";
  src?: string;
  error?: ImageErrorCode;
};
// Keep missing entries and automatic opens short. A deliberate press can
// wait longer for the server to start sending an unscaled GIF or WebP.
const OPEN_MS = 8_000;
const RETRY_OPEN_MS = 30_000;
const IDLE_MS = 30_000;
export const MAX_IMAGE = 4 * 1024 * 1024;
const SUPPORTED_IMAGE_TYPES = new Set(["image/png", "image/jpeg", "image/gif", "image/webp"]);

class ImageReadError extends Error {
  constructor(readonly code: ImageErrorCode) {
    super(code);
  }
}

export function sniffImageType(data: Uint8Array, declared = ""): string {
  if (data.length >= 2 && data[0] === 0xff && data[1] === 0xd8) return "image/jpeg";
  if (data.length >= 2 && data[0] === 0x89 && data[1] === 0x50) return "image/png";
  if (
    data.length >= 6 &&
    data[0] === 0x47 &&
    data[1] === 0x49 &&
    data[2] === 0x46 &&
    data[3] === 0x38 &&
    (data[4] === 0x37 || data[4] === 0x39) &&
    data[5] === 0x61
  )
    return "image/gif";
  if (
    data.length >= 12 &&
    data[0] === 0x52 &&
    data[1] === 0x49 &&
    data[2] === 0x46 &&
    data[3] === 0x46 &&
    data[8] === 0x57 &&
    data[9] === 0x45 &&
    data[10] === 0x42 &&
    data[11] === 0x50
  )
    return "image/webp";
  return declared.split(";")[0]?.trim().toLowerCase() ?? "";
}

export async function readImageDataUri(
  remote: Pick<Remote, "readBlob">,
  blob: string,
  options: {
    declaredType?: string;
    variant?: Uint8Array;
    maxSize?: number;
    signal?: AbortSignal;
    timeoutMs?: number;
  } = {},
): Promise<{ src: string; mediaType: string; size: number }> {
  const maxSize = options.maxSize ?? MAX_IMAGE;
  const timeoutMs = options.timeoutMs ?? RETRY_OPEN_MS;
  const read = await readWithin(
    () =>
      remote.readBlob(blob, {
        maxSize,
        ...(options.variant ? { variant: options.variant } : {}),
      }),
    { signal: options.signal, ms: timeoutMs, release: (late) => late.stream.cancel() },
  );
  const reader = read.stream.getReader();
  try {
    if (!Number.isSafeInteger(read.size) || read.size < 0 || read.size > maxSize)
      throw new ImageReadError("too-large");
    const data = new Uint8Array(read.size);
    let length = 0;
    for (;;) {
      const { done, value } = await readWithin(() => reader.read(), {
        signal: options.signal,
        ms: IDLE_MS,
      });
      if (done) break;
      if (!value.byteLength) continue;
      if (length + value.byteLength > data.length) throw new ImageReadError("incomplete");
      data.set(value, length);
      length += value.byteLength;
    }
    if (length !== read.size) throw new ImageReadError("incomplete");
    const type = sniffImageType(data, options.declaredType);
    if (!SUPPORTED_IMAGE_TYPES.has(type)) throw new ImageReadError("unsupported");
    const encoded = await encodeFile(data, () => !options.signal?.aborted);
    if (encoded === undefined) throw new ImageReadError("failed");
    return { src: `data:${type};base64,${encoded}`, mediaType: type, size: read.size };
  } finally {
    void reader.cancel().catch(() => {});
  }
}

// Budget from the start of the read, including open and encoding. Allow
// 64 KiB/s automatically or 26 KiB/s on retry (72 s or about 188 s at
// the 4 MiB limit). Tiny previews get little extra time for a trickle.
function readBudget(size: number, manual: boolean) {
  const rate = (manual ? 26 : 64) * 1024;
  return (manual ? RETRY_OPEN_MS : OPEN_MS) + Math.ceil((size * 1000) / rate);
}

const CACHE_SIZE = 8;
// Reserve a worst-case data URI before starting either read, even if a
// dense viewport needs more than the usual eight sources.
const MAX_SOURCE = 4 * Math.ceil(MAX_IMAGE / 3) + 32;
const MAX_SOURCE_BYTES = 64 * 1024 * 1024;
export const offlineMediaRemote: Pick<Remote, "readBlob"> = {
  readBlob: () => Promise.reject(new Error("The Node is disconnected.")),
};

export function automaticPreview(image: { size: number | bigint; mediaType: string }) {
  return image.size < 5 * 1024 * 1024 && image.mediaType.startsWith("image/");
}

// Only the view reading this blob subscribes. The scheduler inspects plain
// state so a viewport effect cannot subscribe to every image it schedules.
class Preview {
  readonly read = signal<ImageState>({ status: "deferred" });
  state: ImageState = { status: "deferred" };
  request?: AbortController;
  constructor(
    public image: Image,
    public index: number,
  ) {}
  set(state: ImageState) {
    this.state = state;
    this.read.set(state);
  }
}

type ManualRead = { resolve: () => void; deadline?: ReturnType<typeof setTimeout> };
type WindowEntry = { blobs: readonly string[]; visible: boolean };

export class TranscriptMedia {
  #images = new Map<string, Preview>();
  #states: Record<string, ImageState> = Object.create(null);
  // Every states object produced by this instance stays recognized across
  // frame-coalesced UI updates, while another session's instance never matches.
  #ownedStates = new WeakSet<object>();
  #loaded = new Set<Preview>();
  #views = new Map<object, WindowEntry>();
  #manual = new Map<string, ManualRead>();
  #queued = new Set<Preview>();
  #pending = 0;
  #reads = 0;
  #timeouts = 0;
  #recoveries = 0;
  #peak = 0;

  // Sample on demand. Do not keep identities, names or a per-event history.
  diagnostics() {
    return {
      registered: this.#images.size,
      watchers: this.#views.size,
      queued: this.#queued.size + this.#manual.size,
      reading: this.#pending,
      loaded: this.#loaded.size,
      reads: this.#reads,
      timeouts: this.#timeouts,
      recoveries: this.#recoveries,
      peak: this.#peak,
    };
  }

  #online = true;
  #closed = false;
  #scheduled = false;
  constructor(
    private remote: Pick<Remote, "readBlob">,
    private changed: () => void = () => {},
    held?: TranscriptMedia,
  ) {
    this.#online = remote !== offlineMediaRemote;
    this.#ownedStates.add(this.#states);
    if (!held) return;
    // A parked conversation owns no viewport or connection. Its decoded
    // previews are immediately available, even before history catches up.
    for (const preview of held.#loaded) this.#register(preview);
  }

  #register(preview: Preview) {
    this.#images.set(preview.image.blob, preview);
    if (preview.state.src) this.#loaded.add(preview);
    Object.defineProperty(this.#states, preview.image.blob, {
      enumerable: true,
      get: preview.read,
    });
  }

  get states(): Readonly<Record<string, ImageState>> {
    return this.#states;
  }
  owns(states: object): boolean {
    return !this.#closed && this.#ownedStates.has(states);
  }
  get bytes(): number {
    let total = 0;
    for (const preview of this.#loaded) total += preview.state.src?.length ?? 0;
    return total;
  }

  #full() {
    return this.bytes + (this.#pending + 1) * MAX_SOURCE > MAX_SOURCE_BYTES;
  }

  setConnected(online: boolean) {
    if (this.#closed || this.remote === offlineMediaRemote || this.#online === online) return;
    this.#online = online;
    for (const preview of this.#images.values()) {
      if (!online) preview.request?.abort();
      else if (preview.state.status === "unavailable") preview.set({ status: "deferred" });
    }
    this.#drain();
  }

  setImages(images: readonly Image[]) {
    if (this.#closed) return;
    const next = new Map<string, Preview>();
    let changed = false;
    for (const image of images) {
      if (!image.blob || next.has(image.blob)) continue;
      const old = this.#images.get(image.blob);
      const preview = old ?? new Preview(image, next.size);
      if (!old) changed = true;
      preview.index = next.size;
      preview.image = image;
      next.set(image.blob, preview);
    }
    if (changed || next.size !== this.#images.size) {
      for (const [blob, preview] of this.#images) {
        if (next.has(blob)) continue;
        preview.request?.abort();
        this.#loaded.delete(preview);
      }
      this.#states = Object.create(null);
      this.#ownedStates.add(this.#states);
      this.#images.clear();
      for (const preview of next.values()) this.#register(preview);
    }
    this.#drain();
  }

  // A watcher replaces its own demand, including when a row is recycled.
  // Remember the ids even if the transcript mirror has not registered them yet.
  near(blobs: readonly string[], watcher: object = this, visible = true, recover = false) {
    if (this.#closed) return;
    if (recover) this.#recoveries++;
    const entry = { blobs, visible };
    if (blobs.length) this.#views.set(watcher, entry);
    else this.#views.delete(watcher);
    if (watcher === this) this.#drain();
    else this.#schedule();
    return () => {
      if (this.#views.get(watcher) !== entry) return;
      this.#views.delete(watcher);
      this.#schedule();
    };
  }

  // Coalesce enter/leave and the two margins of a single scroll measurement.
  #schedule() {
    if (this.#scheduled) return;
    this.#scheduled = true;
    queueMicrotask(() => {
      this.#scheduled = false;
      this.#drain();
    });
  }

  #drain() {
    if (this.#closed) return;
    const visible = new Set<Preview>();
    const near = new Set<Preview>();
    for (const view of this.#views.values()) {
      for (const blob of view.blobs) {
        const preview = this.#images.get(blob);
        if (!preview) continue;
        near.add(preview);
        if (view.visible) visible.add(preview);
      }
    }
    // Use measured bands first and distance in transcript image order
    // within a band. Decide admission before eviction, independent of which
    // request finishes first. A visible row never competes for a warm slot.
    const anchors = visible.size ? visible : near;
    const distance = (p: Preview) => {
      let d = Infinity;
      for (const a of anchors) d = Math.min(d, Math.abs(a.index - p.index));
      return d;
    };
    const nearest = (a: Preview, b: Preview) => distance(a) - distance(b);
    const candidates = [...near]
      .filter((p) => !visible.has(p) && (p.state.src || automaticPreview(p.image)))
      .sort(nearest);
    const capacity = Math.max(CACHE_SIZE, visible.size + 2);
    const wanted = new Set(visible);
    // Leave room for every visible read before prefetch. A changed viewport
    // can displace prefetches, but their completion cannot change priority.
    let budget = MAX_SOURCE_BYTES;
    for (const p of visible) budget -= p.state.src?.length ?? MAX_SOURCE;
    for (const p of candidates) {
      budget -= p.state.src?.length ?? MAX_SOURCE;
      if (wanted.size >= capacity || budget < 0) break;
      wanted.add(p);
    }
    if (this.#loaded.size > capacity || this.#full()) {
      const cold = [...this.#loaded].filter((p) => !wanted.has(p)).sort(nearest);
      while (cold.length && (this.#loaded.size > capacity || this.#full())) {
        const p = cold.pop()!;
        this.#loaded.delete(p);
        p.set({ status: "deferred" });
      }
    }
    // A deliberate press gets the next free slot. Never read a blob on
    // a watcher's authority alone: wait for the matching transcript entry.
    for (const [blob, entry] of this.#manual) {
      const preview = this.#images.get(blob);
      // Only a press that has never seen its entry may wait for registration.
      // Once registered, removal settles the press even if the row lingers.
      if (entry.deadline !== undefined) {
        if (!preview && this.#watched(blob) && this.#online) continue;
        clearTimeout(entry.deadline);
        entry.deadline = undefined;
      }
      if (preview && this.#online && this.#busy()) {
        if (preview.state.status !== "loading") preview.set({ status: "loading" });
        continue;
      }
      this.#manual.delete(blob);
      if (!preview || preview.request || preview.state.src) entry.resolve();
      else if (!this.#online || this.#full()) {
        preview.set(
          this.#online ? { status: "unavailable", error: "failed" } : { status: "deferred" },
        );
        entry.resolve();
      } else void this.#read(preview, true).then(entry.resolve);
    }
    // Publish only actual queue membership. A row that left the viewport
    // or lost its slot to the byte budget must not look busy forever.
    const queued = new Set<Preview>();
    if (this.#online) {
      for (const preview of wanted) {
        const status = preview.state.status;
        if ((status !== "deferred" && status !== "queued") || !automaticPreview(preview.image))
          continue;
        if (this.#busy()) {
          queued.add(preview);
          if (status !== "queued") preview.set({ status: "queued" });
        } else if (!this.#full()) void this.#read(preview, false);
      }
    }
    for (const preview of this.#queued) {
      if (!queued.has(preview) && preview.state.status === "queued")
        preview.set({ status: "deferred" });
    }
    this.#queued = queued;
  }

  #busy() {
    return this.#pending >= 2 || (this.#pending > 0 && this.#full());
  }

  #watched(blob: string) {
    for (const view of this.#views.values()) if (view.blobs.includes(blob)) return true;
    return false;
  }

  unavailable(blob: string, error: ImageErrorCode = "failed") {
    const preview = this.#images.get(blob);
    if (!this.#closed && preview && !preview.request && !preview.state.src)
      preview.set({ status: "unavailable", error });
  }

  async load(blob: string) {
    if (this.#closed || this.#manual.has(blob)) return;
    const preview = this.#images.get(blob);
    if (!preview && !this.#watched(blob)) throw new Error("Unknown preview.");
    if (preview?.request || preview?.state.src) return;
    return new Promise<void>((resolve) => {
      const entry: ManualRead = { resolve };
      if (!preview) {
        entry.deadline = setTimeout(() => {
          this.#manual.delete(blob);
          this.#timeouts++;
          resolve();
        }, OPEN_MS);
      }
      this.#manual.set(blob, entry);
      this.#drain();
    });
  }

  async #read(preview: Preview, manual: boolean) {
    const blob = preview.image.blob;
    this.#pending++;
    this.#reads++;
    this.#peak = Math.max(this.#peak, this.#pending);
    const image = preview.image;
    const request = new AbortController();
    preview.request = request;
    const signal = request.signal;
    const current = () => !signal.aborted && this.#images.get(blob) === preview;
    let expired = false;
    const started = Date.now();
    const expire = () => {
      if (!current()) return;
      expired = true;
      this.#timeouts++;
      request.abort();
    };
    let deadline = setTimeout(expire, manual ? RETRY_OPEN_MS : OPEN_MS);
    let idle: ReturnType<typeof setTimeout> | undefined;
    let reader: ReadableStreamDefaultReader<Uint8Array> | undefined;
    try {
      preview.set({ status: "loading" });
      this.changed();
      const read = await readWithin(
        () =>
          this.remote.readBlob(blob, {
            maxSize: MAX_IMAGE,
            variant: new TextEncoder().encode("512"),
          }),
        { signal, ms: 0, release: (late) => late.stream.cancel() },
      );
      if (!current()) {
        void read.stream.cancel().catch(() => {});
        return;
      }
      reader = read.stream.getReader();
      if (read.size > MAX_IMAGE) throw new ImageReadError("too-large");
      clearTimeout(deadline);
      const remaining = readBudget(read.size, manual) - (Date.now() - started);
      deadline = setTimeout(expire, Math.max(0, remaining));
      idle = setTimeout(expire, IDLE_MS);
      let length = 0;
      const data = new Uint8Array(read.size);
      for (;;) {
        const { done, value } = await readWithin(() => reader!.read(), { signal, ms: 0 });
        if (done) break;
        if (!value.byteLength) continue;
        clearTimeout(idle);
        idle = setTimeout(expire, IDLE_MS);
        if (length + value.byteLength > data.length) throw new ImageReadError("incomplete");
        data.set(value, length);
        length += value.byteLength;
      }
      clearTimeout(idle);
      if (!current()) return;
      if (length !== read.size) throw new ImageReadError("incomplete");
      const type = sniffImageType(data, image.mediaType);
      if (!SUPPORTED_IMAGE_TYPES.has(type)) throw new ImageReadError("unsupported");
      const encoded = await encodeFile(data, current);
      if (encoded === undefined || !current()) return;
      this.#loaded.add(preview);
      preview.set({ status: "loaded", src: `data:${type};base64,${encoded}` });
    } catch (cause) {
      if (current()) {
        const code: ImageErrorCode = cause instanceof ImageReadError ? cause.code : "failed";
        preview.set({ status: "unavailable", error: code });
      }
    } finally {
      clearTimeout(deadline);
      if (idle !== undefined) clearTimeout(idle);
      if (reader) void reader.cancel().catch(() => {});
      preview.request = undefined;
      this.#pending--;
      if (!this.#closed) {
        if (signal.aborted && this.#images.get(blob) === preview)
          preview.set(
            expired ? { status: "unavailable", error: "timeout" } : { status: "deferred" },
          );
        this.#drain();
        this.changed();
      }
    }
  }
  close(keep = false) {
    this.#closed = true;
    for (const preview of this.#images.values()) preview.request?.abort();
    for (const { resolve, deadline } of this.#manual.values()) {
      if (deadline !== undefined) clearTimeout(deadline);
      resolve();
    }
    this.#manual.clear();
    this.#queued.clear();
    this.#views.clear();
    this.#images.clear();
    this.remote = offlineMediaRemote;
    this.changed = () => {};
    if (!keep) this.#loaded.clear();
    this.#states = Object.create(null);
    for (const preview of this.#loaded) this.#register(preview);
  }
}
