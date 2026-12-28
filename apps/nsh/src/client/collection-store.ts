import type { Mirror, MirrorCopy, Remote, RowChanges } from "@openvandra/keywire/state";
import type { DecodingParticipant } from "./decoding.ts";
import { Decoding } from "./decoding.ts";
import { rememberUpdates } from "./list-updates.ts";
import { accessLost } from "./settings-mirrors.ts";

export interface CollectionMeta {
  readonly synced: boolean;
  readonly live: boolean;
  readonly error: string;
}

export interface RowCell<T> {
  readonly id: string;
  raw: Uint8Array;
  value?: T;
  error?: string;
}

export interface OrderIndexSpec<T> {
  filter?: (value: T) => boolean;
  /** Higher sortKey comes first; ties break by ascending id. */
  sortKey: (value: T) => number;
}

type CounterState<T> = {
  predicate: (value: T) => boolean;
  matched: Set<string>;
  lastNotified: number;
  listeners: Set<(count: number) => void>;
};

type IndexState<T> = {
  spec: OrderIndexSpec<T>;
  ids: string[];
  keys: Map<string, number>;
  dirty: boolean;
  listeners: Set<(ids: readonly string[]) => void>;
};

function sameBytes(a: Uint8Array, b: Uint8Array): boolean {
  if (a === b) return true;
  if (a.byteLength !== b.byteLength) return false;
  for (let i = 0; i < a.byteLength; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function compareEntry(aKey: number, aId: string, bKey: number, bId: string): number {
  if (aKey !== bKey) return bKey - aKey;
  if (aId < bId) return -1;
  if (aId > bId) return 1;
  return 0;
}

/**
 * Per-node, per-collection store backed by a single keywire Mirror.
 *
 * Enforces minimal-update invariants:
 * - Identical raw bytes skip decoding and emit zero notifications.
 * - Row listeners fire only for changed row ids.
 * - Order indexes fire only when membership or sorted position actually moves.
 * - O(1) counters update incrementally on single-row deltas.
 * - Per-row decode failures stay isolated to that row and collection meta.
 */
export class CollectionStore<T> implements DecodingParticipant {
  readonly collection: string;
  #remote: Remote;
  #mirror: Mirror;
  #decode: (data: Uint8Array) => T;
  #isBackground: () => boolean;
  #handle: { due: () => void; unregister: () => void };

  #rows = new Map<string, RowCell<T>>();
  #values = new Map<string, T>();
  #waiting = new Map<string, Uint8Array>();
  #failed = new Set<string>();
  #pendingRowIds = new Set<string>();
  // Rows held from an earlier connection the Node has not sent again yet.
  #unconfirmed: Set<string> | undefined;
  #list: T[] | undefined;
  #complete?: T[];
  #published = false;
  #previous?: T[];
  #changes: { before: T; after: T }[] = [];

  #synced = false;
  #live = false;
  #error = "";
  #dirty = false;
  #listDirty = false;
  #metaDirty = false;
  #closed = false;

  #rowListeners = new Map<string, Set<(value: T | undefined, error: string | undefined) => void>>();
  #changedIdListeners = new Set<(ids: readonly string[]) => void>();
  #listListeners = new Set<(store: CollectionStore<T>) => void>();
  #metaListeners = new Set<(meta: CollectionMeta) => void>();
  #counters = new Map<string, CounterState<T>>();
  #indexes = new Map<string, IndexState<T>>();
  #waiters = new Set<{ check: () => void; fail: (cause: Error) => void }>();

  // Lightweight instrumentation counters for automated verification tests.
  decodeCount = 0;
  upsertCount = 0;
  rowNotifyCount = 0;
  orderNotifyCount = 0;

  constructor(
    remote: Remote,
    collection: string,
    decode: (data: Uint8Array) => T,
    decoding: Decoding = new Decoding(),
    isBackground: () => boolean = () => false,
    copy?: MirrorCopy,
    held?: CollectionStore<T>,
    private retainOnReset = false,
  ) {
    this.#remote = remote;
    this.collection = collection;
    this.#decode = decode;
    this.#isBackground = isBackground;
    if (held) {
      this.#complete = held.#complete;
      this.#published = held.#published;
      this.#unconfirmed = new Set();
      for (const [id, row] of held.#rows) {
        if (row.value === undefined || row.error) continue;
        this.#rows.set(id, { ...row });
        this.#values.set(id, row.value);
        this.#unconfirmed.add(id);
      }
    }
    this.#handle = decoding.register(this);
    this.#mirror = remote.mirror(collection, (changes) => this.#take(changes), copy);
    if (copy) {
      this.#synced = this.#mirror.synced;
      this.#live = Boolean(this.#mirror.live);
    }
  }

  get background(): boolean {
    return this.#isBackground();
  }

  get closed(): boolean {
    return this.#closed;
  }

  get synced(): boolean {
    return !this.#closed && this.#synced && this.#mirror.synced;
  }

  get live(): boolean {
    return !this.#closed && this.#live;
  }

  get meta(): CollectionMeta {
    return { synced: this.synced, live: this.live, error: this.#error };
  }

  get failed(): ReadonlySet<string> {
    return this.#failed;
  }

  get size(): number {
    return this.#values.size;
  }

  get entries(): ReadonlyMap<string, T> {
    return this.#values;
  }

  get list(): T[] {
    if (!this.#list) {
      this.#list = [...this.#values.values()];
      rememberUpdates(this.#list, this.#previous, this.#changes);
      this.#changes = [];
      this.#previous = undefined;
    }
    return this.#list;
  }

  // A sidebar read can land between decoding turns, even when the wire is
  // synced. Keep the last complete projection through resets and reconnects.
  get completeList(): T[] {
    if (this.#isSettled()) {
      this.#complete = this.list;
      this.#published = true;
    }
    this.#complete ??= [];
    return this.#complete;
  }

  // Whether `completeList` is a real projection. It stays true while a later
  // batch decodes, so readers never skip the list that was already published.
  get completeReady(): boolean {
    return !this.#closed && (this.#published || this.#isSettled());
  }

  get allDecoded(): boolean {
    return this.#isSettled();
  }

  get(id: string): T | undefined {
    return this.#values.get(id);
  }

  rowError(id: string): string | undefined {
    return this.#rows.get(id)?.error;
  }

  copy(): MirrorCopy | undefined {
    return this.#closed ? undefined : this.#mirror.copy();
  }

  /** Subscribes to changes of a single row id only. */
  watchRow(
    id: string,
    fn: (value: T | undefined, error: string | undefined) => void,
    emitInitial = false,
  ): () => void {
    let set = this.#rowListeners.get(id);
    if (!set) {
      set = new Set();
      this.#rowListeners.set(id, set);
    }
    set.add(fn);
    if (emitInitial) fn(this.#values.get(id), this.#rows.get(id)?.error);
    return () => {
      set.delete(fn);
      if (set.size === 0) this.#rowListeners.delete(id);
    };
  }

  /** Subscribes to the exact row ids changed in each decoded batch (O(delta)). */
  watchChangedIds(fn: (ids: readonly string[]) => void): () => void {
    this.#changedIdListeners.add(fn);
    return () => {
      this.#changedIdListeners.delete(fn);
    };
  }

  /** Subscribes to collection-level list/sync updates (used by legacy projections). */
  watchList(fn: (store: CollectionStore<T>) => void): () => void {
    this.#listListeners.add(fn);
    return () => {
      this.#listListeners.delete(fn);
    };
  }

  watchMeta(fn: (meta: CollectionMeta) => void): () => void {
    this.#metaListeners.add(fn);
    return () => {
      this.#metaListeners.delete(fn);
    };
  }

  /** Defines an O(1) incrementally maintained count over decoded rows. */
  defineCounter(name: string, predicate: (value: T) => boolean): void {
    if (this.#counters.has(name)) return;
    const matched = new Set<string>();
    for (const [id, value] of this.#values) {
      if (predicate(value)) matched.add(id);
    }
    this.#counters.set(name, {
      predicate,
      matched,
      lastNotified: matched.size,
      listeners: new Set(),
    });
  }

  count(name: string): number {
    return this.#counters.get(name)?.matched.size ?? 0;
  }

  watchCount(name: string, fn: (count: number) => void, emitInitial = false): () => void {
    const state = this.#counters.get(name);
    if (!state) throw new Error(`Unknown counter: ${name}`);
    state.listeners.add(fn);
    if (emitInitial) fn(state.matched.size);
    return () => {
      state.listeners.delete(fn);
    };
  }

  /** Defines a sorted id index that notifies only when membership or rank changes. */
  defineIndex(name: string, spec: OrderIndexSpec<T>): void {
    if (this.#indexes.has(name)) return;
    const keys = new Map<string, number>();
    const ids: string[] = [];
    for (const [id, value] of this.#values) {
      if (spec.filter && !spec.filter(value)) continue;
      keys.set(id, spec.sortKey(value));
      ids.push(id);
    }
    ids.sort((a, b) => compareEntry(keys.get(a)!, a, keys.get(b)!, b));
    this.#indexes.set(name, {
      spec,
      ids,
      keys,
      dirty: false,
      listeners: new Set(),
    });
  }

  order(name: string): readonly string[] {
    return this.#indexes.get(name)?.ids ?? [];
  }

  watchOrder(name: string, fn: (ids: readonly string[]) => void, emitInitial = false): () => void {
    const state = this.#indexes.get(name);
    if (!state) throw new Error(`Unknown index: ${name}`);
    state.listeners.add(fn);
    if (emitInitial) fn(state.ids);
    return () => {
      state.listeners.delete(fn);
    };
  }

  #isSettled(): boolean {
    return (
      !this.#closed &&
      this.#synced &&
      this.#mirror.synced &&
      this.#waiting.size === 0 &&
      !this.#dirty
    );
  }

  /**
   * Resolves once the mirror is synced, no rows await decoding, and the latest
   * batch has been told. Fails on close, disconnect, link change, or timeout.
   */
  settled(timeoutMs = 3_000): Promise<void> {
    if (this.#closed) return Promise.reject(new Error("Mirror closed."));
    if (this.#remote.state !== undefined && this.#remote.state !== "connected")
      return Promise.reject(new Error("The Node is disconnected."));
    if (this.#isSettled()) return Promise.resolve();
    return new Promise<void>((resolve, reject) => {
      let done = false;
      let startLink: unknown;
      let hasStartLink = false;
      let unwatch: (() => void) | undefined;
      const cleanup = () => {
        clearTimeout(timer);
        this.#waiters.delete(waiter);
        unwatch?.();
      };
      const fail = (cause: Error) => {
        if (done) return;
        done = true;
        cleanup();
        reject(cause);
      };
      const check = () => {
        if (done || !this.#isSettled()) return;
        if (
          hasStartLink &&
          typeof this.#remote.linkIs === "function" &&
          !this.#remote.linkIs(startLink as never)
        ) {
          fail(new Error("The Node connection changed."));
          return;
        }
        done = true;
        cleanup();
        resolve();
      };
      const waiter = { check, fail };
      const timer = setTimeout(() => fail(new Error("Mirror did not settle in time.")), timeoutMs);
      this.#waiters.add(waiter);
      if (typeof this.#remote.watch === "function") {
        const stop = this.#remote.watch((state) => {
          if (state !== "connected") fail(new Error("The Node is disconnected."));
        });
        if (done) stop();
        else unwatch = stop;
      }
      if (!done && typeof this.#remote.nextLink === "function") {
        const ac = new AbortController();
        ac.abort();
        void this.#remote.nextLink(ac.signal).then(
          (cur) => {
            if (cur?.link !== undefined) {
              startLink = cur.link;
              hasStartLink = true;
            }
          },
          () => {},
        );
      }
    });
  }

  // Access failures can arrive without a final change notification.
  // Discard the retained copy too, so it cannot seed a new connection.
  checkAccess() {
    if (this.#closed || !accessLost(this.#mirror.error)) return;
    this.#waiting.clear();
    this.#unconfirmed = undefined;
    this.#listDirty = true;
    this.#complete = [];
    this.#published = false;
    this.#metaDirty = true;
    this.#take({ upserted: [], removed: [...this.#rows.keys()] } as RowChanges);
    this.tell();
    this.close();
  }

  #take({ upserted, removed }: RowChanges) {
    if (this.#closed) return;
    let changed = false;
    const mirrorSynced = this.#mirror.synced;
    const mirrorLive = Boolean(this.#mirror.live);
    if (!mirrorSynced && this.#synced) {
      this.#synced = false;
      this.#metaDirty = true;
      changed = true;
    }
    if (mirrorSynced !== this.#synced || mirrorLive !== this.#live) {
      this.#metaDirty = true;
      changed = true;
    }

    // A reset can report removals while the replacement is still in flight.
    // Defer only those removals until sync, never a permission loss.
    if (this.retainOnReset && !mirrorSynced && removed.length && !accessLost(this.#mirror.error)) {
      this.#unconfirmed ??= new Set();
      for (const id of removed) {
        this.#waiting.delete(id);
        this.#unconfirmed.add(id);
      }
      removed = [];
    }
    if (this.#unconfirmed) {
      for (const row of upserted) this.#unconfirmed.delete(row.id);
      if (mirrorSynced) {
        removed = [...removed, ...this.#unconfirmed];
        this.#unconfirmed = undefined;
      }
    }

    // Remove before upserting so a reset batch that re-adds an id keeps the new row.
    for (const id of removed) {
      this.#waiting.delete(id);
      if (this.#failed.delete(id)) this.#metaDirty = true;
      const hadRow = this.#rows.delete(id);
      const hadValue = this.#values.delete(id);
      if (hadRow || hadValue) {
        this.#list = this.#previous = undefined;
        this.#changes = [];
        this.#listDirty = true;
        this.#pendingRowIds.add(id);
        this.#removeFromCounters(id);
        this.#removeFromIndexes(id);
        changed = true;
      }
    }

    for (const row of upserted) {
      this.upsertCount++;
      const prevRaw = this.#waiting.get(row.id) ?? this.#rows.get(row.id)?.raw;
      if (prevRaw && !this.#failed.has(row.id) && sameBytes(prevRaw, row.data)) {
        continue;
      }
      if (this.#failed.delete(row.id)) this.#metaDirty = true;
      this.#waiting.set(row.id, row.data);
      changed = true;
    }

    if (!changed) return;
    this.#dirty = true;
    this.#handle.due();
  }

  work(until: number, errors: unknown[]): boolean {
    if (this.#closed) return true;
    for (const [id, data] of this.#waiting) {
      if (performance.now() >= until) return false;
      this.#waiting.delete(id);
      try {
        this.decodeCount++;
        const value = this.#decode(data);
        const existing = this.#rows.get(id);
        if (existing) {
          existing.raw = data;
          existing.value = value;
          existing.error = undefined;
        } else {
          this.#rows.set(id, { id, raw: data, value });
        }
        const before = this.#values.get(id);
        this.#previous ??= this.#list;
        if (this.#previous) {
          if (before === undefined || this.#changes.length >= 64) {
            this.#previous = undefined;
            this.#changes = [];
          } else this.#changes.push({ before, after: value });
        }
        this.#values.set(id, value);
        if (this.#failed.delete(id)) this.#metaDirty = true;
        this.#list = undefined;
        this.#listDirty = true;
        this.#pendingRowIds.add(id);
        this.#updateCounters(id, value);
        this.#updateIndexes(id, value);
      } catch (error) {
        const message = String(error);
        const existing = this.#rows.get(id);
        if (existing) {
          existing.raw = data;
          existing.error = message;
        } else {
          this.#rows.set(id, { id, raw: data, error: message });
        }
        this.#failed.add(id);
        this.#error = message;
        this.#metaDirty = true;
        this.#pendingRowIds.add(id);
        errors.push(error);
      }
    }
    return true;
  }

  tell(): void {
    if (this.#closed) return;
    const prevSynced = this.#synced;
    const prevLive = this.#live;
    const prevError = this.#error;
    this.#synced = this.#mirror.synced;
    this.#live = Boolean(this.#mirror.live);
    if (this.#failed.size === 0 && this.#error) this.#error = "";
    const metaChanged =
      this.#metaDirty ||
      prevSynced !== this.#synced ||
      prevLive !== this.#live ||
      prevError !== this.#error;
    this.#metaDirty = false;
    this.#dirty = this.#waiting.size > 0;
    // Another decode can begin before the sidebar frame runs. Preserve
    // this boundary for readers that requested a complete projection.
    if (this.#complete && this.#synced && !this.#dirty && (this.#listDirty || !prevSynced)) {
      this.#complete = this.list;
      this.#published = true;
    }

    // 1. Notify single-row subscribers and O(delta) changed-id listeners only for changed rows.
    if (this.#pendingRowIds.size > 0) {
      const changedIds = [...this.#pendingRowIds];
      this.#pendingRowIds.clear();
      for (const id of changedIds) {
        const listeners = this.#rowListeners.get(id);
        if (!listeners || listeners.size === 0) continue;
        const value = this.#values.get(id);
        const error = this.#rows.get(id)?.error;
        for (const fn of [...listeners]) {
          this.rowNotifyCount++;
          fn(value, error);
        }
      }
      if (this.#changedIdListeners.size > 0) {
        for (const fn of [...this.#changedIdListeners]) fn(changedIds);
      }
    }

    // 2. Notify O(1) counters whose count changed.
    for (const state of this.#counters.values()) {
      const next = state.matched.size;
      if (next !== state.lastNotified) {
        state.lastNotified = next;
        for (const fn of [...state.listeners]) fn(next);
      }
    }

    // 3. Notify sorted id indexes only when membership or rank actually moved.
    for (const state of this.#indexes.values()) {
      if (!state.dirty) continue;
      state.dirty = false;
      const snapshot = state.ids;
      for (const fn of [...state.listeners]) {
        this.orderNotifyCount++;
        fn(snapshot);
      }
    }

    // 4. Notify meta listeners if synced/live/error changed.
    if (metaChanged && this.#metaListeners.size > 0) {
      const meta = this.meta;
      for (const fn of [...this.#metaListeners]) fn(meta);
    }

    // 5. Notify collection-level list listeners only when rows or synced changed.
    const notifyList = this.#listDirty || prevSynced !== this.#synced;
    this.#listDirty = false;
    if (notifyList && this.#listListeners.size > 0) {
      for (const fn of [...this.#listListeners]) fn(this);
    }

    if (this.#isSettled()) {
      for (const waiter of [...this.#waiters]) waiter.check();
    }
  }

  #updateCounters(id: string, value: T): void {
    for (const state of this.#counters.values()) {
      if (state.predicate(value)) state.matched.add(id);
      else state.matched.delete(id);
    }
  }

  #removeFromCounters(id: string): void {
    for (const state of this.#counters.values()) {
      state.matched.delete(id);
    }
  }

  #updateIndexes(id: string, value: T): void {
    for (const state of this.#indexes.values()) {
      const included = !state.spec.filter || state.spec.filter(value);
      const had = state.keys.has(id);
      if (!included) {
        if (had) this.#removeFromIndex(state, id);
        continue;
      }
      const nextKey = state.spec.sortKey(value);
      if (!had) {
        state.keys.set(id, nextKey);
        this.#insertIntoIndex(state, id, nextKey);
        continue;
      }
      const prevKey = state.keys.get(id)!;
      if (prevKey === nextKey) continue;
      // Check if rank stayed identical relative to adjacent neighbors.
      const idx = state.ids.indexOf(id);
      state.keys.set(id, nextKey);
      const afterPrev =
        idx <= 0 ||
        compareEntry(state.keys.get(state.ids[idx - 1]!)!, state.ids[idx - 1]!, nextKey, id) <= 0;
      const beforeNext =
        idx < 0 ||
        idx >= state.ids.length - 1 ||
        compareEntry(nextKey, id, state.keys.get(state.ids[idx + 1]!)!, state.ids[idx + 1]!) <= 0;
      if (idx >= 0 && afterPrev && beforeNext) continue;
      // Rank moved: remove and binary-insert in a fresh array reference so observers see the move.
      const nextIds = state.ids.slice();
      if (idx >= 0) nextIds.splice(idx, 1);
      const pos = this.#findInsertPos(nextIds, state.keys, nextKey, id);
      nextIds.splice(pos, 0, id);
      state.ids = nextIds;
      state.dirty = true;
    }
  }

  #removeFromIndexes(id: string): void {
    for (const state of this.#indexes.values()) {
      if (state.keys.has(id)) this.#removeFromIndex(state, id);
    }
  }

  #removeFromIndex(state: IndexState<T>, id: string): void {
    state.keys.delete(id);
    const idx = state.ids.indexOf(id);
    if (idx < 0) return;
    const nextIds = state.ids.slice();
    nextIds.splice(idx, 1);
    state.ids = nextIds;
    state.dirty = true;
  }

  #insertIntoIndex(state: IndexState<T>, id: string, key: number): void {
    const nextIds = state.ids.slice();
    const pos = this.#findInsertPos(nextIds, state.keys, key, id);
    nextIds.splice(pos, 0, id);
    state.ids = nextIds;
    state.dirty = true;
  }

  #findInsertPos(
    ids: readonly string[],
    keys: ReadonlyMap<string, number>,
    key: number,
    id: string,
  ): number {
    let lo = 0;
    let hi = ids.length;
    while (lo < hi) {
      const mid = (lo + hi) >>> 1;
      const midId = ids[mid]!;
      const cmp = compareEntry(keys.get(midId)!, midId, key, id);
      if (cmp < 0) lo = mid + 1;
      else hi = mid;
    }
    return lo;
  }

  /** Stops for good. keepRows leaves what was read for a successor to hold. */
  close(keepRows = false): void {
    if (this.#closed) return;
    this.#closed = true;
    this.#synced = false;
    this.#live = false;
    this.#dirty = false;
    this.#waiting.clear();
    this.#failed.clear();
    this.#pendingRowIds.clear();
    this.#unconfirmed = undefined;
    this.#previous = undefined;
    this.#changes = [];
    if (!keepRows) {
      this.#complete = [];
      this.#published = false;
      this.#rows.clear();
      this.#values.clear();
      this.#list = undefined;
    }
    this.#rowListeners.clear();
    this.#changedIdListeners.clear();
    this.#listListeners.clear();
    this.#metaListeners.clear();
    for (const c of this.#counters.values()) {
      if (!keepRows) c.matched.clear();
      c.listeners.clear();
    }
    for (const idx of this.#indexes.values()) {
      if (!keepRows) {
        idx.ids = [];
        idx.keys.clear();
      }
      idx.listeners.clear();
    }
    const cause = new Error("Mirror closed.");
    for (const waiter of [...this.#waiters]) waiter.fail(cause);
    this.#waiters.clear();
    this.#handle.unregister();
    this.#mirror.close();
  }
}
