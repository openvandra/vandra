import type {
  LogHandler,
  LogOptions,
  Mirror,
  MirrorCopy,
  Remote,
  Row,
  RowChanges,
} from "@bowl42/keywire/state";

// streamBudget bounds the long-lived streams (mirrors and logs) a page
// holds open on one Node's connection. The Node takes 64 streams on a
// connection and refuses the rest at once; these never end, so past the
// budget they wait for one to close, and the rest is left for commands,
// queries and reads, so that a message is never refused for a view.
export const streamBudget = 48;

// maxWaiting bounds the subscriptions waiting for a stream.
export const maxWaiting = 256;

// SharedMirror is a page's hold on a collection: every hold on the same
// collection of a Node shares one stream.
export type SharedMirror = Pick<
  Mirror,
  "collection" | "synced" | "live" | "error" | "size" | "get" | "rows" | "copy" | "close"
>;

// MirrorClient is a Node's client as Streams use it; a client that only
// mirrors has no log followed.
export type MirrorClient = Pick<Remote, "mirror"> & Partial<Pick<Remote, "log">>;

type Listener = (c: RowChanges) => void;

interface Held {
  collection: string;
  mirror?: Mirror;
  // copy shows until the mirror opens.
  copy?: MirrorCopy;
  listeners: Set<Listener>;
  stop: () => void;
  error?: Error;
}

// Streams are the long-lived streams a page holds on one Node: mirrors
// shared by collection, counted with logs against streamBudget.
export class Streams {
  #open = 0;
  #waiting: (() => void)[] = [];
  #mirrors = new Map<string, Held>();
  #watchers = new Set<(full: boolean) => void>();
  constructor(private readonly client: MirrorClient) {}

  // full says some subscription waits for a stream: the connection holds
  // as many as it may.
  get full(): boolean {
    return this.#waiting.length > 0;
  }

  // open is how many streams are held.
  get open(): number {
    return this.#open;
  }

  watch(f: (full: boolean) => void): () => void {
    this.#watchers.add(f);
    return () => this.#watchers.delete(f);
  }

  // mirror holds collection, told each change by onChange; copy shows
  // until the Node is heard from, if the collection is not held already.
  mirror(collection: string, onChange?: Listener, copy?: MirrorCopy): SharedMirror {
    let held = this.#mirrors.get(collection);
    const listener: Listener = (c) => onChange?.(c);
    if (!held) {
      const h: Held = { collection, listeners: new Set(), stop: () => {} };
      if (copy) h.copy = copy;
      held = h;
      this.#mirrors.set(collection, h);
      h.stop = this.#slot(
        () => {
          const tell = (c: RowChanges) => {
            for (const l of [...h.listeners]) l(c);
          };
          try {
            h.mirror = this.client.mirror(collection, tell, h.copy);
          } catch (e) {
            // A copy the mirror will not start from: it starts from nothing.
            if (!h.copy || !(e instanceof RangeError)) throw e;
            h.mirror = this.client.mirror(collection, tell);
          }
          delete h.copy;
        },
        () => {
          h.mirror?.close();
        },
        (e) => {
          h.error = e;
          // A later hold opens it afresh rather than sharing the failure.
          if (this.#mirrors.get(collection) === h) this.#mirrors.delete(collection);
        },
      );
    } else if (held.mirror?.synced || held.copy) {
      // A later hold is told what is already there, as the first was.
      const h = held;
      queueMicrotask(() => {
        if (h.listeners.has(listener)) listener({ upserted: [...rowsOf(h)], removed: [] });
      });
    }
    held.listeners.add(listener);
    const h = held;
    let closed = false;
    return {
      collection,
      get synced() {
        return h.mirror?.synced ?? false;
      },
      get live() {
        return h.mirror?.live ?? false;
      },
      get error() {
        return h.mirror?.error ?? h.error;
      },
      get size() {
        return h.mirror?.size ?? h.copy?.rows.length ?? 0;
      },
      get: (id: string) => h.mirror?.get(id) ?? h.copy?.rows.find((r) => r.id === id),
      rows: () => rowsOf(h),
      copy: () => h.mirror?.copy(),
      close: () => {
        if (closed) return;
        closed = true;
        h.listeners.delete(listener);
        if (h.listeners.size > 0) return;
        if (this.#mirrors.get(collection) === h) this.#mirrors.delete(collection);
        h.stop();
      },
    };
  }

  // log follows a log, as client.log does, once a stream is free.
  log(name: string, handler: LogHandler, opts?: LogOptions): { close(): void } {
    let sub: { close(): void } | undefined;
    const stop = this.#slot(
      () => {
        sub = (this.client as Pick<Remote, "log">).log(name, handler, opts);
      },
      () => sub?.close(),
      () => {},
    );
    return { close: stop };
  }

  // slot runs start once a stream is free, and answers what ends it:
  // end if it started, else it stops waiting. Past maxWaiting it fails.
  #slot(start: () => void, end: () => void, fail: (e: Error) => void): () => void {
    let state: "waiting" | "open" | "done" = "waiting";
    const go = () => {
      state = "open";
      this.#open++;
      try {
        start();
      } catch (e) {
        // A start that fails holds no stream, and is told so, not thrown
        // into whichever close let it start.
        state = "done";
        this.#release();
        fail(e instanceof Error ? e : new Error(String(e)));
      }
    };
    if (this.#open < streamBudget) go();
    else if (this.#waiting.length >= maxWaiting) {
      state = "done";
      fail(new Error("too many subscriptions waiting for this Node"));
    } else {
      this.#waiting.push(go);
      if (this.#waiting.length === 1) this.#tell();
    }
    return () => {
      if (state === "open") {
        state = "done";
        end();
        this.#release();
      } else if (state === "waiting") {
        state = "done";
        const i = this.#waiting.indexOf(go);
        if (i >= 0) this.#waiting.splice(i, 1);
        if (this.#waiting.length === 0) this.#tell();
      }
    };
  }

  #release() {
    this.#open--;
    const next = this.#waiting.shift();
    if (next) {
      next();
      if (this.#waiting.length === 0) this.#tell();
    }
  }

  #tell() {
    const full = this.full;
    for (const f of [...this.#watchers]) f(full);
  }
}

function* rowsOf(h: Held): IterableIterator<Row> {
  if (h.mirror) yield* h.mirror.rows();
  else if (h.copy) yield* h.copy.rows;
}

const all = new WeakMap<object, Streams>();

// streamsOf are the streams this page holds on client's Node.
export function streamsOf(client: MirrorClient): Streams {
  let s = all.get(client);
  if (!s) {
    s = new Streams(client);
    all.set(client, s);
  }
  return s;
}
