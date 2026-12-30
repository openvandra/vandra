import type { Item, QueuedMessage, SentMessage, Turn } from "@vandra/app";
import type { TranscriptMedia } from "./media.ts";
import type { Transcript } from "./transcript.ts";

export const DEFAULT_MAX_CACHED_SESSIONS = 16;
export const DEFAULT_MAX_CACHED_BYTES = 32 * 1024 * 1024;

type Anchor = { id: string; offset: number };
// id identifies the row, itemId the original transcript item. item.id is
// only a layout key: one edit can have a different part for each file.
export type ScrollPosition =
  | { atEnd: true }
  | ({ atEnd: false; itemId?: string; item?: Anchor } & Anchor);

export function readingTarget<T>(at: ScrollPosition, find: (id: string) => T | undefined) {
  if (at.atEnd) return;
  const owner = at.itemId && find(at.itemId);
  if (owner) return { row: owner, item: at.item };
  const row = find(at.id);
  if (row) return { row, item: undefined };
}

export interface SessionCacheOptions {
  maxSessions?: number;
  maxBytes?: number;
}

export interface CachedSession {
  readonly networkId: string;
  readonly nodeKey: string;
  readonly sessionId: string;
  readonly transcript: Transcript;
  readonly turnRecords: Turn[];
  readonly turnsSynced: boolean;
  readonly liveItems: Item[];
  media?: TranscriptMedia;
  readonly queued?: number;
  readonly queueStarting?: QueuedMessage;
  readonly sent?: readonly SentMessage[];
  readonly queueEntries?: readonly QueuedMessage[];
  readonly scrollPosition?: ScrollPosition;
  bytes: number;
}

function cacheKey(networkId: string, nodeKey: string, sessionId: string): string {
  return `${networkId}\0${nodeKey}\0${sessionId}`;
}

// JS strings occupy 2 bytes per UTF-16 code unit in memory.
const strBytes = (text: string) => text.length * 2;

function estimateItemBytes(item: Item): number {
  let bytes = 64 + strBytes(item.id);
  switch (item.kind.case) {
    case "user":
      bytes += strBytes(item.kind.value.text);
      for (const img of item.kind.value.images) {
        bytes += strBytes(img.blob) + strBytes(img.mediaType) + 32;
      }
      break;
    case "agent":
      bytes += strBytes(item.kind.value.text);
      break;
    case "reasoning":
      bytes += strBytes(item.kind.value.text);
      break;
    case "toolCall":
      bytes += strBytes(item.kind.value.title) + strBytes(item.kind.value.input) + 32;
      break;
    case "toolResult":
      bytes += strBytes(item.kind.value.output) + 32;
      for (const img of item.kind.value.images) {
        bytes += strBytes(img.blob) + strBytes(img.mediaType) + 32;
      }
      break;
    case "compaction":
      bytes += strBytes(item.kind.value.summary);
      break;
    default:
      break;
  }
  return bytes;
}

function estimateTurnsBytes(turns: readonly Turn[]): number {
  let bytes = 0;
  for (const turn of turns) {
    bytes += 64 + strBytes(turn.id) + strBytes(turn.prompt) + turn.epoch.byteLength;
    for (const att of turn.attachments) {
      bytes += 32 + strBytes(att.name) + strBytes(att.blob);
    }
  }
  return bytes;
}

function estimateQueueBytes(entries: readonly QueuedMessage[] | undefined): number {
  if (!entries?.length) return 0;
  let bytes = 0;
  for (const entry of entries) {
    bytes += 48 + strBytes(entry.text);
    for (const att of entry.attachments) {
      bytes += 32 + strBytes(att.name) + strBytes(att.blob);
    }
  }
  return bytes;
}

function estimateBaseBytes(
  entry: Pick<
    CachedSession,
    "transcript" | "turnRecords" | "liveItems" | "queueEntries" | "queueStarting" | "sent"
  >,
): number {
  let liveBytes = 0;
  for (const item of entry.liveItems) liveBytes += estimateItemBytes(item);
  for (const receipt of entry.sent ?? []) {
    liveBytes += 64 + strBytes(receipt.sentId) + strBytes(receipt.sender) + strBytes(receipt.turn);
  }
  return Math.max(
    1,
    entry.transcript.bytes +
      liveBytes +
      estimateTurnsBytes(entry.turnRecords) +
      estimateQueueBytes(entry.queueEntries) +
      estimateQueueBytes(entry.queueStarting ? [entry.queueStarting] : undefined),
  );
}

/**
 * Bounded in-memory LRU cache of recently viewed conversations keyed by
 * (networkId, nodeKey, sessionId). Tracks both entry count and total bytes
 * (including decoded image data URIs in TranscriptMedia).
 */
export class SessionCache {
  readonly #maxSessions: number;
  readonly #maxBytes: number;
  #entries = new Map<string, CachedSession>();
  #totalBytes = 0;

  constructor(options?: SessionCacheOptions) {
    this.#maxSessions = Math.max(1, options?.maxSessions ?? DEFAULT_MAX_CACHED_SESSIONS);
    this.#maxBytes = Math.max(1, options?.maxBytes ?? DEFAULT_MAX_CACHED_BYTES);
  }

  get size(): number {
    return this.#entries.size;
  }

  get totalBytes(): number {
    return this.#totalBytes;
  }

  has(networkId: string, nodeKey: string, sessionId: string): boolean {
    if (!networkId || !nodeKey || !sessionId) return false;
    return this.#entries.has(cacheKey(networkId, nodeKey, sessionId));
  }

  /** Removes and returns the cached session so it becomes the active live session. */
  take(networkId: string, nodeKey: string, sessionId: string): CachedSession | undefined {
    if (!networkId || !nodeKey || !sessionId) return undefined;
    const key = cacheKey(networkId, nodeKey, sessionId);
    const entry = this.#entries.get(key);
    if (!entry) return undefined;
    this.#entries.delete(key);
    this.#totalBytes -= entry.bytes;
    return entry;
  }

  /** Parks a session into the LRU cache, evicting least-recently-used entries past limits. */
  put(input: Omit<CachedSession, "bytes">): boolean {
    if (!input.networkId || !input.nodeKey || !input.sessionId) {
      input.media?.close(false);
      return false;
    }
    const key = cacheKey(input.networkId, input.nodeKey, input.sessionId);
    const existing = this.#entries.get(key);
    if (existing) {
      this.#entries.delete(key);
      this.#totalBytes -= existing.bytes;
      if (existing.media && existing.media !== input.media) existing.media.close(false);
    }

    const baseBytes = estimateBaseBytes(input);
    let media = input.media;
    let total = baseBytes + (media?.bytes ?? 0);
    // Drop cached images first if keeping them would exceed the entire cache byte budget.
    if (total > this.#maxBytes && media) {
      media.close(false);
      media = undefined;
      total = baseBytes;
    }
    if (total > this.#maxBytes) return false;

    while (
      this.#entries.size > 0 &&
      (this.#entries.size >= this.#maxSessions || this.#totalBytes + total > this.#maxBytes)
    ) {
      const oldestKey = this.#entries.keys().next().value;
      if (oldestKey === undefined) break;
      const oldest = this.#entries.get(oldestKey)!;
      this.#entries.delete(oldestKey);
      this.#totalBytes -= oldest.bytes;
      oldest.media?.close(false);
    }

    if (this.#entries.size >= this.#maxSessions || this.#totalBytes + total > this.#maxBytes) {
      media?.close(false);
      return false;
    }

    const stored: CachedSession = {
      ...input,
      media,
      bytes: total,
    };
    this.#entries.set(key, stored);
    this.#totalBytes += total;
    return true;
  }

  delete(networkId: string, nodeKey: string, sessionId: string): boolean {
    if (!networkId || !nodeKey || !sessionId) return false;
    const key = cacheKey(networkId, nodeKey, sessionId);
    const entry = this.#entries.get(key);
    if (!entry) return false;
    this.#entries.delete(key);
    this.#totalBytes -= entry.bytes;
    entry.media?.close(false);
    return true;
  }

  clearNode(networkId: string, nodeKey: string): void {
    for (const [key, entry] of [...this.#entries]) {
      if (entry.networkId === networkId && entry.nodeKey === nodeKey) {
        this.#entries.delete(key);
        this.#totalBytes -= entry.bytes;
        entry.media?.close(false);
      }
    }
  }

  /** Drops all cached entries for nodes no longer present in the network roster. */
  pruneNodes(networkId: string, presentNodeKeys: ReadonlySet<string>): void {
    for (const [key, entry] of [...this.#entries]) {
      if (entry.networkId === networkId && !presentNodeKeys.has(entry.nodeKey)) {
        this.#entries.delete(key);
        this.#totalBytes -= entry.bytes;
        entry.media?.close(false);
      }
    }
  }

  clearOtherNetworks(activeNetworkId: string): void {
    for (const [key, entry] of [...this.#entries]) {
      if (entry.networkId !== activeNetworkId) {
        this.#entries.delete(key);
        this.#totalBytes -= entry.bytes;
        entry.media?.close(false);
      }
    }
  }

  clear(): void {
    for (const entry of this.#entries.values()) {
      entry.media?.close(false);
    }
    this.#entries.clear();
    this.#totalBytes = 0;
  }
}
