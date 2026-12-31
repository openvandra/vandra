import type { ComposerPart } from "agentui/native";
import type { Attached } from "./files.ts";
import { STORE_TIMEOUT_MS, within } from "./timeout.ts";

export type Draft = { value: ComposerPart[]; files: ReadonlyMap<string, Attached> };
export interface DraftStorage {
  read(): Promise<string | null>;
  write(value: string): Promise<void>;
}
// version changes with what the draft says or carries, not each time it is kept.
type Held = Draft & { ms: number; version: number; recovered?: string[] };
type Stored = { key: string; ms: number; value: ComposerPart[]; recovered?: string[] };

const MAX_DRAFTS = 64;
const MAX_BYTES = 256 * 1024;
// A quoted 26-character message ID and its separator. Never evict IDs still needed for a retry.
const MAX_RECOVERIES = Math.floor(MAX_BYTES / 29);
// Files stay in memory alone, for the drafts written last.
const MAX_WITH_FILES = 4;
const STORE_AFTER_MS = 300;
// Writing on without a stop does not put storing off for longer than this.
const STORE_WITHIN_MS = 2000;

const isEmpty = (value: readonly ComposerPart[]) =>
  value.every(
    (part) => !part.attachment && !part.mention && !part.link && !part.quote && !part.text?.trim(),
  );
const withoutFiles = (value: readonly ComposerPart[]) => value.filter((part) => !part.attachment);
const same = (a: readonly ComposerPart[], b: readonly ComposerPart[]) =>
  a === b || JSON.stringify(a) === JSON.stringify(b);
const sameFiles = (a: ReadonlyMap<string, Attached>, b: ReadonlyMap<string, Attached>) =>
  a.size === b.size && [...a].every(([id, file]) => b.get(id) === file);
const bytes = (text: string) => new TextEncoder().encode(text).length;

// Drafts keeps what was written in each message box and not sent, by the box's
// key: with its files while the app runs, and its text for the next start.
export class Drafts {
  #held = new Map<string, Held>();
  #storedRecoveries = new Set<string>();
  #loadFailed = false;
  #removedNetworks = new Set<string>();
  #touched = new Set<string>();
  #version = 0;
  #timer?: ReturnType<typeof setTimeout>;
  #dirty = false;
  #due?: number;
  #tail: Promise<void> = Promise.resolve();
  #listeners = new Set<(key: string) => void>();
  readonly loaded: Promise<void>;

  constructor(
    private storage?: DraftStorage,
    private now = Date.now,
  ) {
    this.loaded = this.#load();
  }

  take(key: string): Draft | undefined {
    return this.#held.get(key);
  }

  keep(key: string, value: ComposerPart[], files: ReadonlyMap<string, Attached>) {
    this.#touched.add(key);
    const last = this.#held.get(key);
    const kept = last && same(last.value, value) && sameFiles(last.files, files);
    this.#held.delete(key);
    if (!isEmpty(value))
      this.#held.set(key, {
        value,
        files: new Map(files),
        ms: this.now(),
        version: kept ? last.version : ++this.#version,
        recovered: last?.recovered,
      });
    this.#bound();
    this.#dirty = true;
    const now = this.now();
    this.#due ??= now + STORE_WITHIN_MS;
    clearTimeout(this.#timer);
    this.#timer = setTimeout(
      () => void this.flush(),
      Math.max(0, Math.min(STORE_AFTER_MS, this.#due - now)),
    );
  }

  // sending is called as a box's draft goes out. What it returns lets that draft
  // go once it was delivered, unless the draft was changed since, even back to
  // what it was; the box may be away by then. It goes from the device at once: a start after a sudden end
  // must not offer again what was sent.
  sending(key: string): () => void {
    const sent = this.#held.get(key)?.version;
    return () => {
      if (!sent || this.#held.get(key)?.version !== sent) return;
      this.keep(key, [], new Map());
      void this.flush();
      for (const listener of this.#listeners) listener(key);
    };
  }

  // watch says which draft was delivered, for a box that shows it again.
  watch(listener: (key: string) => void): () => void {
    this.#listeners.add(listener);
    return () => {
      this.#listeners.delete(listener);
    };
  }

  // flush stores what changed now, for a box or an app that is going away.
  async flush(): Promise<void> {
    try {
      await this.#store();
    } catch {
      // The draft is still held; the next change or flush stores it again.
    }
  }

  async recovered(): Promise<ReadonlySet<string>> {
    await this.loaded;
    return this.#storedRecoveries;
  }

  // A removed Node's text can outlive a failed write or an interrupted outbox
  // cleanup. Merge it once and acknowledge only rows that fit and were stored.
  async recover(
    key: string,
    texts: ReadonlyMap<string, string>,
    merge: (text: string) => void,
    current: () => boolean = () => true,
    signal?: AbortSignal,
  ) {
    if (!texts.size) return true;
    await within(this.loaded, { signal, ms: STORE_TIMEOUT_MS });
    if (!current() || signal?.aborted) return false;
    if (this.#loadFailed) {
      await this.#load(current, signal);
      if (this.#loadFailed || !current() || signal?.aborted) return false;
    }
    const ids = [...texts.keys()];
    const held = new Set(this.#held.get(key)?.recovered);
    const fresh = ids.filter((id) => !held.has(id) && !this.#storedRecoveries.has(id));
    if (held.size + fresh.length > MAX_RECOVERIES) return false;
    if (fresh.length) {
      merge(fresh.map((id) => texts.get(id)).join("\n\n"));
      const draft = this.#held.get(key);
      if (!draft) return false;
      draft.recovered = [...held, ...fresh];
    }
    await this.flush();
    return !this.storage || ids.every((id) => this.#storedRecoveries.has(id));
  }

  // A caller can stop waiting before committing a deletion, without queuing
  // a late clear behind a blocked recovery write.
  async settled(): Promise<void> {
    await this.loaded;
    await this.#tail;
  }

  async clearNetwork(network: string): Promise<void> {
    await this.loaded;
    for (const key of this.#held.keys()) {
      if (key.startsWith(`${network}/`)) this.#held.delete(key);
    }
    // A later successful read must not bring revoked drafts back.
    if (this.#loadFailed) this.#removedNetworks.add(network);
    this.#dirty = true;
    await this.#store();
  }

  // clear forgets every draft. It fails when they could not be taken off the
  // device, and storing anything after that takes them off.
  async clear(): Promise<void> {
    await this.loaded;
    this.#loadFailed = false;
    this.#removedNetworks.clear();
    this.#held.clear();
    this.#dirty = true;
    await this.#store();
  }

  async #store(): Promise<void> {
    clearTimeout(this.#timer);
    this.#timer = undefined;
    this.#due = undefined;
    await this.loaded;
    const stored = this.#tail.then(async () => {
      if (!this.#dirty) return;
      if (this.#loadFailed) {
        await this.#load(() => true);
        if (this.#loadFailed) throw new Error("Cannot preserve unread drafts");
      }
      this.#dirty = false;
      try {
        const recovered = new Set<string>();
        await this.storage?.write(this.#text(recovered));
        this.#storedRecoveries = recovered;
      } catch (cause) {
        this.#dirty = true;
        throw cause;
      }
    });
    this.#tail = stored.catch(() => {});
    await stored;
  }

  #bound() {
    for (const key of [...this.#held.keys()].slice(0, -MAX_DRAFTS)) this.#held.delete(key);
    const withFiles = [...this.#held].filter(([, draft]) => draft.files.size);
    for (const [key, draft] of withFiles.slice(0, -MAX_WITH_FILES)) {
      const value = withoutFiles(draft.value);
      if (isEmpty(value)) this.#held.delete(key);
      else this.#held.set(key, { ...draft, value, files: new Map() });
    }
  }

  // The drafts written last are stored first; one that does not fit is left out.
  #text(recovered: Set<string>): string {
    const rows: string[] = [];
    let size = 2;
    for (const [key, draft] of [...this.#held].reverse()) {
      const value = withoutFiles(draft.value);
      if (isEmpty(value)) continue;
      const { ms, recovered: ids } = draft;
      const row = JSON.stringify({ key, ms, value, recovered: ids } satisfies Stored);
      size += bytes(row) + 1;
      if (size > MAX_BYTES) {
        size -= bytes(row) + 1;
        continue;
      }
      for (const id of ids ?? []) recovered.add(id);
      rows.unshift(row);
    }
    return `[${rows.join(",")}]`;
  }

  async #load(current?: () => boolean, signal?: AbortSignal) {
    let rows: Stored[] = [];
    try {
      const raw =
        current && this.storage
          ? await within(this.storage.read(), { signal, ms: STORE_TIMEOUT_MS })
          : await this.storage?.read();
      // Another Node may have recovered the file, or the Network may have closed.
      if (current && (!this.#loadFailed || !current() || signal?.aborted)) return;
      if (raw && bytes(raw) <= MAX_BYTES) {
        const parsed: unknown = JSON.parse(raw);
        if (Array.isArray(parsed)) rows = parsed.filter(validRow).slice(-MAX_DRAFTS);
      }
    } catch {
      // Starting the UI is safe, merging into an unknown draft file is not.
      if (!current) this.#loadFailed = true;
      return;
    }
    this.#loadFailed = false;
    // What was written while this loaded is newer.
    const newer = this.#held;
    this.#held = new Map();
    for (const { key, ms, value, recovered } of rows) {
      if (this.#removedNetworks.has(key.split("/", 1)[0])) continue;
      for (const id of recovered ?? []) this.#storedRecoveries.add(id);
      if (!this.#touched.has(key))
        this.#held.set(key, { value, files: new Map(), ms, version: ++this.#version, recovered });
    }
    this.#removedNetworks.clear();
    for (const [key, draft] of newer) this.#held.set(key, draft);
    this.#bound();
  }
}

// Storage is a boundary: a malformed chip must never reach the composer.
function validRow(row: unknown): row is Stored {
  const r = row as Partial<Stored> | null;
  return (
    typeof r?.key === "string" &&
    typeof r.ms === "number" &&
    (r.recovered === undefined ||
      (Array.isArray(r.recovered) &&
        r.recovered.length <= MAX_RECOVERIES &&
        r.recovered.every((id) => typeof id === "string" && id.length === 26))) &&
    Array.isArray(r.value) &&
    r.value.every(validPart)
  );
}

function validPart(part: unknown): boolean {
  if (!part || typeof part !== "object") return false;
  const p = part as Record<string, unknown>;
  const chip = (value: unknown, ...keys: string[]) =>
    !!value &&
    typeof value === "object" &&
    keys.every((key) => typeof (value as Record<string, unknown>)[key] === "string");
  const kinds = Object.keys(p).filter((key) => p[key] !== undefined && p[key] !== null);
  if (kinds.length !== 1) return false;
  switch (kinds[0]) {
    case "text":
      return typeof p.text === "string";
    case "mention":
      return chip(p.mention, "trigger", "id", "label");
    case "link":
      return chip(p.link, "url");
    case "quote":
      return chip(p.quote, "text");
    default:
      return false;
  }
}
