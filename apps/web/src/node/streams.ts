import type {
  LogHandler,
  LogOptions,
  Mirror,
  MirrorCopy,
  Remote,
  Row,
  RowChanges,
} from "@openvandra/keywire/state";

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

// Streams are the long-lived streams a page holds on one Node: a mirror
// shared by every hold on its collection. keywire schedules the streams
// themselves, a command never waiting on a view.
export class Streams {
  #mirrors = new Map<string, Held>();
  constructor(private readonly client: MirrorClient) {}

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
      const tell = (c: RowChanges) => {
        for (const l of [...h.listeners]) l(c);
      };
      try {
        try {
          h.mirror = this.client.mirror(collection, tell, h.copy);
        } catch (e) {
          // A copy the mirror will not start from: it starts from nothing.
          if (!h.copy || !(e instanceof RangeError)) throw e;
          h.mirror = this.client.mirror(collection, tell);
        }
        delete h.copy;
        h.stop = () => h.mirror?.close();
      } catch (e) {
        h.error = e instanceof Error ? e : new Error(String(e));
        // A later hold opens it afresh rather than sharing the failure.
        this.#mirrors.delete(collection);
      }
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

  // log follows a log, as client.log does. One that fails to start (the
  // client stopped, or holding too many) follows nothing, rather than
  // throwing into the view that asked.
  log(name: string, handler: LogHandler, opts?: LogOptions): { close(): void } {
    try {
      return (this.client as Pick<Remote, "log">).log(name, handler, opts);
    } catch {
      return { close: () => {} };
    }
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
