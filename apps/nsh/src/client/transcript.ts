import type { LogRange } from "@openvandra/keywire/state";
import { type Attachment, decodeItem, type Item, type Turn } from "@vandra/app";

import { promptEnd } from "../views/turnPrompts.ts";
import { measured } from "./profile.ts";
import { CancelledError, READ_TIMEOUT_MS, readWithin } from "./timeout.ts";

const MAX_ITEMS = 1000;
const MAX_BYTES = 8 * 1024 * 1024;
type Entry = { item: Item; bytes: number };
const decode = (data: Uint8Array): Entry => {
  if (data.byteLength > MAX_BYTES) throw new Error("A message exceeds the history limit.");
  return { item: measured("decode", () => decodeItem(data)), bytes: data.byteLength };
};
// A live reply can migrate to history while the two subscriptions replay in
// either order. Keep the last visible version until both have caught up.
// Transcript.items gives a recorded copy precedence over either live copy.
export class LiveHandoff {
  incoming: Item[] = [];
  historyPending = false;
  livePending = false;

  get syncing() {
    return this.historyPending || this.livePending;
  }

  restart(hasLive = true) {
    this.historyPending = true;
    this.livePending = hasLive;
  }

  clear(): Item[] {
    this.historyPending = this.livePending = false;
    this.incoming = [];
    return this.incoming;
  }

  visible(previous: Item[]): Item[] {
    if (!this.syncing || !previous.length || previous === this.incoming) return this.incoming;
    if (this.livePending || !this.incoming.length) return previous;
    // Updating an existing key keeps its place. The next reset starts from
    // this exact display, including any replies added during the replay.
    const shown = new Map(previous.map((item) => [item.id, item]));
    for (const item of this.incoming) shown.set(item.id, item);
    return [...shown.values()];
  }
}

export class Transcript {
  #entries: Entry[] = [];
  #bytes = 0;
  #base = 0n;
  #epoch: Uint8Array = new Uint8Array();
  #revision = 0;
  #limited = false;
  #loadingToken = 0;
  #activeLoad = 0;
  #loadAbort?: AbortController;
  #offsets?: ReadonlyMap<string, bigint>;
  get base(): bigint {
    return this.#base;
  }
  get bytes(): number {
    return this.#bytes;
  }
  get length(): number {
    return this.#entries.length;
  }
  get nextOffset(): bigint {
    return this.#base + BigInt(this.#entries.length);
  }
  /** A new tail can replace all loaded rows without changing the log epoch. */
  get revision(): number {
    return this.#revision;
  }
  get epoch(): Uint8Array {
    return this.#epoch;
  }
  /** Where to go on from, once anything was read. */
  get next(): { epoch: Uint8Array; offset: bigint } | undefined {
    if (!this.#epoch.length) return undefined;
    return { epoch: this.#epoch, offset: this.#base + BigInt(this.#entries.length) };
  }
  get offsets(): ReadonlyMap<string, bigint> {
    if (!this.#offsets)
      this.#offsets = new Map(
        this.#entries.map(({ item }, index) => [item.id, this.#base + BigInt(index)]),
      );
    return this.#offsets;
  }
  get more() {
    return this.#base > 0n && !this.#limited;
  }
  get limited() {
    return this.#limited;
  }
  get loading() {
    return this.#activeLoad !== 0;
  }
  cancelLoad() {
    this.#activeLoad = 0;
    this.#loadAbort?.abort();
    this.#loadAbort = undefined;
  }
  // Build a bounded replacement off-screen. Other mirrors can publish between
  // batches, so the displayed rows and their revision must change together.
  replacement(offset: bigint, epoch?: Uint8Array): Transcript {
    this.cancelLoad();
    const next = new Transcript();
    next.#revision = this.#revision;
    next.reset(offset, epoch);
    return next;
  }
  reset(offset = 0n, epoch: Uint8Array = new Uint8Array()) {
    this.cancelLoad();
    this.#entries = [];
    this.#attachments = undefined;
    this.#offsets = undefined;
    this.#bytes = 0;
    this.#base = offset;
    this.#epoch = epoch;
    this.#limited = false;
    this.#revision++;
  }
  append(offset: bigint, entries: Uint8Array[]) {
    if (offset !== this.#base + BigInt(this.#entries.length))
      throw new Error("History entries are not contiguous.");
    const decoded = entries.map(decode);
    this.#offsets = undefined;
    let evicted = 0;
    for (const entry of decoded) {
      this.#entries.push(entry);
      this.#bytes += entry.bytes;
      while (this.#entries.length - evicted > MAX_ITEMS || this.#bytes > MAX_BYTES) {
        this.#bytes -= this.#entries[evicted++]!.bytes;
        this.#base++;
        this.#limited = true;
      }
    }
    if (evicted) this.#entries = this.#entries.slice(evicted);
  }
  async earlier(
    read: (
      epoch: Uint8Array,
      before: bigint,
      limit: number,
      signal: AbortSignal,
    ) => Promise<LogRange>,
    starts?: (item: Item, offset: bigint) => boolean,
    timeoutMs = READ_TIMEOUT_MS,
  ): Promise<boolean> {
    if (this.loading || !this.more) return false;
    const token = ++this.#loadingToken;
    this.#activeLoad = token;
    const ac = new AbortController();
    this.#loadAbort = ac;
    const revision = this.#revision;
    const base = this.#base;
    const epoch = this.#epoch;
    try {
      const page = await readWithin((sig) => read(epoch, base, 100, sig), {
        ms: timeoutMs,
        signal: ac.signal,
        message: "Loading earlier messages timed out. Try again.",
      });
      if (this.#activeLoad !== token || revision !== this.#revision || base !== this.#base)
        return false;
      if (page.epoch.length !== epoch.length || page.epoch.some((b, i) => b !== epoch[i]))
        return false;
      if (
        page.entries.length > 100 ||
        page.offset < 0n ||
        page.offset + BigInt(page.entries.length) !== base ||
        !page.entries.length
      )
        throw new Error("The Node returned an invalid history range.");
      if (page.entries.reduce((bytes, data) => bytes + data.byteLength, 0) > MAX_BYTES)
        throw new Error("History page exceeds the memory limit.");
      const decoded = page.entries.map(decode);
      let startIndex = 0;
      if (starts && page.offset > 0n) {
        const cut = decoded.findIndex(({ item }, index) =>
          starts(item, page.offset + BigInt(index)),
        );
        if (cut > 0) startIndex = cut;
      }
      let bytes = 0;
      let count = 0;
      for (let i = decoded.length - 1; i >= startIndex; i--) {
        if (
          this.#entries.length + count >= MAX_ITEMS ||
          this.#bytes + bytes + decoded[i].bytes > MAX_BYTES
        ) {
          this.#limited = true;
          break;
        }
        bytes += decoded[i].bytes;
        count++;
      }
      this.#entries = [...decoded.slice(decoded.length - count), ...this.#entries];
      this.#base -= BigInt(count);
      this.#offsets = undefined;
      this.#bytes += bytes;
      return count > 0;
    } catch (cause) {
      if (
        this.#activeLoad !== token ||
        revision !== this.#revision ||
        cause instanceof CancelledError
      )
        return false;
      throw cause;
    } finally {
      if (this.#activeLoad === token) {
        this.#activeLoad = 0;
        if (this.#loadAbort === ac) this.#loadAbort = undefined;
      }
    }
  }
  attachments(turns: readonly Turn[]): Record<string, readonly Attachment[]> {
    if (this.#attachments?.turns === turns && this.#attachments.offsets === this.offsets)
      return this.#attachments.result;
    const result: Record<string, readonly Attachment[]> = {};
    for (const turn of turns) {
      if (
        !turn.attachments.length ||
        turn.start < this.#base ||
        turn.rewound ||
        turn.dismissed ||
        turn.epoch.length !== this.#epoch.length ||
        turn.epoch.some((b, i) => b !== this.#epoch[i])
      )
        continue;
      const until = promptEnd(turn, turns);
      const end =
        until === undefined
          ? this.#entries.length
          : Math.min(this.#entries.length, Number(until - this.#base));
      for (let i = Number(turn.start - this.#base); i < end; i++) {
        const item = this.#entries[i].item;
        if (item.kind.case !== "user" || item.kind.value.attachedTo || item.kind.value.steer)
          continue;
        result[item.id] = turn.attachments;
        break;
      }
    }
    this.#attachments = { turns, offsets: this.offsets, result };
    return result;
  }
  #attachments?: {
    turns: readonly Turn[];
    offsets: ReadonlyMap<string, bigint>;
    result: Record<string, readonly Attachment[]>;
  };
  liveIds(live: Item[]): string[] {
    const recorded = this.offsets;
    return live.filter((item) => !recorded.has(item.id)).map((item) => item.id);
  }
  items(live: Item[]): Item[] {
    return measured("transcriptMerge", () => {
      const result = new Map(this.#entries.map(({ item }) => [item.id, item]));
      for (const item of live) if (!result.has(item.id)) result.set(item.id, item);
      return Array.from(result.values()).slice(-MAX_ITEMS);
    });
  }
}
