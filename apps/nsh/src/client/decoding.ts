import type { Mirror, MirrorCopy, Remote, RowChanges } from "@openvandra/keywire/state";
import { accessLost } from "./settings-mirrors.ts";

// A turn of decoding ends after this many milliseconds, for the app to answer.
const turn = 8;
// What changes within a frame is told of once.
const frame = 16;
// How often an unsynced mirror is checked for a terminal mirror.error
// (keywire's Mirror sets mirror.error and ends its stream without calling onChange).
const errorPollMs = 100;

export type FollowOptions = {
  /** Emit once after the first decode turn while syncing so large collections show early. */
  progressive?: boolean;
};

/** A mirror's rows as the app reads them; one that did not change stays the same object. */
export class DecodedRows<T> {
  readonly mirror: Mirror;
  #remote: Remote;
  #synced = false;
  #dirty = false;
  #items = new Map<string, T>();
  #waiting = new Map<string, Uint8Array>();
  #failed = new Set<string>();
  #list: T[] | undefined;
  #closed = false;
  #progressive: boolean;
  #progressiveTold = false;
  #errorTimer: ReturnType<typeof setInterval> | undefined;
  #errorTold: Error | undefined;
  #waiters = new Set<{ check: () => void; fail: (cause: Error) => void }>();

  constructor(
    remote: Remote,
    collection: string,
    private decode: (data: Uint8Array) => T,
    private changed: (rows: DecodedRows<T>) => void,
    private due: (rows: DecodedRows<T>) => void,
    private over: (rows: DecodedRows<T>) => void,
    readonly background = false,
    options?: FollowOptions,
  ) {
    this.#remote = remote;
    this.#progressive = options?.progressive === true;
    this.mirror = remote.mirror(collection, (changes) => this.#take(changes));
    if (!this.mirror.synced && !this.mirror.error) this.#startErrorWatch();
  }

  /** Whether list holds all the Node had once it was caught up with. */
  get synced(): boolean {
    return !this.#closed && this.#synced && this.mirror.synced;
  }

  /** Terminal error reported by keywire's Mirror, if any. */
  get error(): Error | undefined {
    return this.#closed && this.#errorTold ? this.#errorTold : this.mirror.error;
  }

  /** Whether the unsynced mirror error guard timer is currently armed. */
  get watchingError(): boolean {
    return this.#errorTimer !== undefined;
  }

  get list(): T[] {
    this.#list ??= [...this.#items.values()];
    return this.#list;
  }

  /** The rows by their ids, as the Node has them. */
  get entries(): ReadonlyMap<string, T> {
    return this.#items;
  }

  /** Row ids whose latest bytes failed to decode; cleared on retry or removal. */
  get failed(): ReadonlySet<string> {
    return this.#failed;
  }

  copy(): MirrorCopy | undefined {
    return this.#closed ? undefined : this.mirror.copy();
  }

  #isSettled(): boolean {
    return (
      !this.#closed &&
      this.#synced &&
      this.mirror.synced &&
      this.#waiting.size === 0 &&
      !this.#dirty
    );
  }

  /**
   * Resolves once the mirror is synced, no rows await decoding, and the latest
   * batch has been told. Fails on close, disconnect, link change, or timeout.
   */
  settled(timeoutMs = 3_000): Promise<void> {
    if (this.error) return Promise.reject(this.error);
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

  close(): void {
    if (this.#closed) return;
    this.#closed = true;
    this.#stopErrorWatch();
    this.#synced = false;
    this.#dirty = false;
    this.#progressiveTold = false;
    this.#waiting.clear();
    this.#failed.clear();
    this.#items.clear();
    this.#list = undefined;
    const cause = this.error ?? new Error("Mirror closed.");
    for (const waiter of [...this.#waiters]) waiter.fail(cause);
    this.#waiters.clear();
    this.over(this);
    this.mirror.close();
  }

  // A terminal denial can arrive after the last onChange, even for a
  // fully synced collection. Publish the removal once, with the cause.
  checkAccess(): boolean {
    if (this.#closed || !accessLost(this.mirror.error)) return false;
    this.#errorTold = this.mirror.error;
    this.close();
    this.changed(this);
    return true;
  }

  #startErrorWatch() {
    if (this.#closed || this.#errorTimer !== undefined || this.mirror.synced || this.mirror.error)
      return;
    this.#errorTimer = setInterval(() => this.#checkError(), errorPollMs);
  }

  #stopErrorWatch() {
    if (this.#errorTimer === undefined) return;
    clearInterval(this.#errorTimer);
    this.#errorTimer = undefined;
  }

  #checkError() {
    if (this.#closed || this.mirror.synced) {
      this.#stopErrorWatch();
      return;
    }
    const cause = this.mirror.error;
    if (!cause) return;
    this.#stopErrorWatch();
    if (this.#errorTold === cause) return;
    this.#errorTold = cause;
    for (const waiter of [...this.#waiters]) waiter.fail(cause);
    this.#waiters.clear();
    this.due(this);
  }

  #take({ upserted, removed }: RowChanges) {
    if (this.#closed) return;
    if (this.mirror.synced || this.mirror.error) {
      this.#stopErrorWatch();
    } else {
      this.#synced = false;
      this.#startErrorWatch();
    }
    this.#dirty = true;
    // Remove before upserting so a batch that resets and re-adds an id keeps the new row.
    for (const id of removed) {
      this.#waiting.delete(id);
      this.#failed.delete(id);
      if (this.#items.delete(id)) this.#list = undefined;
    }
    for (const row of upserted) {
      this.#failed.delete(row.id);
      this.#waiting.set(row.id, row.data);
    }
    this.due(this);
  }

  /** Whether to publish one partial batch after the first decode turn while syncing. */
  shouldProgressiveTell(): boolean {
    if (
      !this.#progressive ||
      this.#progressiveTold ||
      this.#closed ||
      this.mirror.synced ||
      this.#items.size === 0
    )
      return false;
    this.#progressiveTold = true;
    return true;
  }

  /** Decodes what waits, and says whether that was all by the time until. */
  work(until: number, errors: unknown[]): boolean {
    for (const [id, data] of this.#waiting) {
      if (performance.now() >= until) return false;
      this.#waiting.delete(id);
      try {
        this.#items.set(id, this.decode(data));
        this.#failed.delete(id);
        this.#list = undefined;
      } catch (error) {
        this.#failed.add(id);
        errors.push(error);
      }
    }
    return true;
  }

  tell(): void {
    if (this.#closed || this.checkAccess()) return;
    if (this.mirror.synced || this.mirror.error) this.#stopErrorWatch();
    this.#synced = this.mirror.synced;
    if (this.#synced) this.#progressiveTold = false;
    this.#dirty = this.#waiting.size > 0;
    this.changed(this);
    if (this.#isSettled()) {
      for (const waiter of [...this.#waiters]) waiter.check();
    }
  }
}

export interface DecodingParticipant {
  readonly background: boolean;
  readonly failed: ReadonlySet<string>;
  work(until: number, errors: unknown[]): boolean;
  tell(): void;
  // Says once that what is read so far is worth telling before all of it is.
  shouldProgressiveTell?(): boolean;
}

export type Decoder = Pick<Decoding, "follow" | "register">;

/**
 * Decodes the rows of mirrors as they change, a little at a time, and tells of
 * what came within a frame at once: together is given all of it to run.
 */
export class Decoding {
  // Of any type: it only has them work and tell.
  #due = new Set<DecodingParticipant>();
  #followed = new Set<DecodingParticipant>();
  #hadFailed = { primary: false, background: false };
  #timer: ReturnType<typeof setTimeout> | undefined;
  #access = new Set<() => void>();
  #accessTimer?: ReturnType<typeof setInterval>;
  constructor(
    private together: (tell: () => void) => void = (tell) => tell(),
    private onError?: (error: unknown, background: boolean) => void,
    private onRecovered?: (background: boolean) => void,
  ) {}

  // Keep one permission check per decoder, shared across all Nodes and
  // collections. The per-mirror initial error guard still ends on sync.
  watchAccess(check: () => void): () => void {
    this.#access.add(check);
    this.#accessTimer ??= setInterval(() => {
      for (const poll of this.#access) poll();
    }, errorPollMs);
    return () => {
      this.#access.delete(check);
      if (this.#access.size) return;
      clearInterval(this.#accessTimer);
      this.#accessTimer = undefined;
    };
  }

  /** A view that tags followed mirrors as background (other machines). */
  background(): Decoder {
    return {
      follow: (remote, collection, decode, changed, options) =>
        this.#follow(remote, collection, decode, changed, true, options),
      register: (participant) => this.register(participant),
    };
  }

  /** Registers an external incremental decoder (such as CollectionStore) on this frame scheduler. */
  register(participant: DecodingParticipant): { due: () => void; unregister: () => void } {
    this.#followed.add(participant);
    return {
      due: () => {
        this.#due.add(participant);
        this.#timer ??= setTimeout(this.#work, frame);
      },
      unregister: () => {
        const bg = participant.background;
        this.#due.delete(participant);
        this.#followed.delete(participant);
        this.#checkRecovered(bg);
        this.#checkRecovered(!bg);
      },
    };
  }

  /** Re-evaluates primary/background decode error recovery after active-node focus changes. */
  recheckErrors(): void {
    this.#checkRecovered(false);
    this.#checkRecovered(true);
  }

  follow<T>(
    remote: Remote,
    collection: string,
    decode: (data: Uint8Array) => T,
    changed: (rows: DecodedRows<T>) => void,
    options?: FollowOptions,
  ): DecodedRows<T> {
    return this.#follow(remote, collection, decode, changed, false, options);
  }

  #follow<T>(
    remote: Remote,
    collection: string,
    decode: (data: Uint8Array) => T,
    changed: (rows: DecodedRows<T>) => void,
    background: boolean,
    options?: FollowOptions,
  ): DecodedRows<T> {
    const rows = new DecodedRows(
      remote,
      collection,
      decode,
      changed,
      (item) => {
        this.#due.add(item);
        this.#timer ??= setTimeout(this.#work, frame);
      },
      (item) => {
        unwatch();
        this.#due.delete(item);
        this.#followed.delete(item);
        this.#checkRecovered(background);
      },
      background,
      options,
    );
    const unwatch = this.watchAccess(() => rows.checkAccess());
    this.#followed.add(rows);
    return rows;
  }

  #hasFailed(background: boolean): boolean {
    for (const rows of this.#followed)
      if (rows.background === background && rows.failed.size > 0) return true;
    return false;
  }

  #checkRecovered(background: boolean) {
    const key = background ? "background" : "primary";
    if (this.#hadFailed[key] && !this.#hasFailed(background)) {
      this.#hadFailed[key] = false;
      this.onRecovered?.(background);
    }
  }

  #work = () => {
    this.#timer = undefined;
    const until = performance.now() + turn;
    const done: { tell(): void }[] = [];
    const primaryErrors: unknown[] = [];
    const backgroundErrors: unknown[] = [];
    for (const rows of this.#due) {
      const errors = rows.background ? backgroundErrors : primaryErrors;
      if (!rows.work(until, errors)) {
        if (rows.shouldProgressiveTell?.()) done.push(rows);
        break;
      }
      this.#due.delete(rows);
      done.push(rows);
    }
    if (this.#due.size) this.#timer = setTimeout(this.#work, 1);
    if (primaryErrors.length) this.#hadFailed.primary = true;
    if (backgroundErrors.length) this.#hadFailed.background = true;
    const recoveredPrimary = this.#hadFailed.primary && !this.#hasFailed(false);
    const recoveredBackground = this.#hadFailed.background && !this.#hasFailed(true);
    if (recoveredPrimary) this.#hadFailed.primary = false;
    if (recoveredBackground) this.#hadFailed.background = false;
    if (
      done.length ||
      primaryErrors.length ||
      backgroundErrors.length ||
      recoveredPrimary ||
      recoveredBackground
    )
      this.together(() => {
        for (const rows of done) rows.tell();
        if (primaryErrors.length) this.onError?.(primaryErrors[0], false);
        else if (recoveredPrimary) this.onRecovered?.(false);
        if (backgroundErrors.length) this.onError?.(backgroundErrors[0], true);
        else if (recoveredBackground) this.onRecovered?.(true);
      });
  };
}
