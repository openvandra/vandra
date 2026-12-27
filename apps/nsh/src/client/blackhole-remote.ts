import {
  type CommandOutcome,
  Failure,
  type LogRange,
  type PendingCommand,
  type Remote,
  Uncertain,
} from "@openvandra/keywire/state";
import { answering } from "../fixture-remote.ts";
import { toldMirror } from "./told-mirror.ts";

type RemoteOutcome = Awaited<ReturnType<Remote["outcome"]>>;

export type HeldCall = {
  kind: "query" | "command" | "openChannel" | "readLog" | "readBlob" | "writeBlob" | "outcome";
  name: string;
  data?: Uint8Array;
  id?: Uint8Array;
  signal?: AbortSignal;
  aborted: boolean;
  resolve: (value: unknown) => void;
  reject: (cause: unknown) => void;
};

export type BlackholeOptions = {
  /** Initial rows per collection name, delivered immediately through toldMirror. */
  collections?: Record<string, readonly { id: string; data: Uint8Array }[]>;
  /** Initial behavior: "blackhole" holds all RPCs indefinitely; "answer" delegates to `answer`. */
  mode?: "blackhole" | "answer";
  /** Optional handler used when mode === "answer" or for allowed method names. */
  answer?: (name: string, data: Uint8Array) => Promise<Uint8Array>;
  /** Method names that should still use `answer` even while mode === "blackhole". */
  allow?: readonly string[];
  /**
   * When true, aborting a call's signal immediately rejects it (simulating real keywire
   * Remote aborting with Uncertain after a command is on the wire). When false, the raw
   * promise stays pending unless manually resolved/rejected (useful to test late arrivals).
   */
  rejectOnAbort?: boolean;
};

function makeId(n: number): Uint8Array {
  const id = new Uint8Array(16);
  id[0] = (n >>> 24) & 0xff;
  id[1] = (n >>> 16) & 0xff;
  id[2] = (n >>> 8) & 0xff;
  id[3] = n & 0xff;
  id[15] = 0x42;
  return id;
}

function hexOf(bytes: Uint8Array): string {
  let out = "";
  for (const b of bytes) out += b.toString(16).padStart(2, "0");
  return out;
}

/**
 * Reusable "never-reply" (blackhole) fake Remote built on `fixture-remote.ts`
 * (`answering`) and `told-mirror.ts` (`toldMirror`).
 *
 * Other pages and suites can reuse this to seed cached mirror state, then flip
 * to blackhole mode so queries/commands/channels never answer while asserting
 * dialogs close cleanly, unrelated controls stay usable, and timeouts unlock
 * without losing late replies.
 */
export function createBlackholeRemote(opts: BlackholeOptions = {}) {
  let mode: "blackhole" | "answer" = opts.mode ?? "blackhole";
  const allowed = new Set<string>(opts.allow ?? []);
  const held = new Set<string>();
  const calls: HeldCall[] = [];
  const outcomeQueries: Uint8Array[] = [];
  const pending = new Map<string, PendingCommand>();
  const outcomes = new Map<string, RemoteOutcome>();
  let defaultOutcome: RemoteOutcome = { state: "unknown", epoch: new Uint8Array([1]) };
  let nextCmdId = 1;

  const mirrorRows = new Map<string, Map<string, { id: string; data: Uint8Array }>>();
  const mirrors = new Map<string, ReturnType<typeof toldMirror>>();
  const ensureMirror = (
    name: string,
    initial: readonly { id: string; data: Uint8Array }[] = [],
  ) => {
    let m = mirrors.get(name);
    let store = mirrorRows.get(name);
    if (!store) {
      store = new Map(initial.map((r) => [r.id, r]));
      mirrorRows.set(name, store);
    }
    if (!m) {
      m = toldMirror(initial);
      const rowsStore = store;
      Object.assign(m.mirror, {
        rows: () => [...rowsStore.values()],
        get: (id: string) => rowsStore.get(id),
      });
      mirrors.set(name, m);
    }
    return { m, store };
  };
  for (const [name, rows] of Object.entries(opts.collections ?? {})) {
    ensureMirror(name, rows);
  }

  const baseAnswer = opts.answer
    ? answering(opts.answer)
    : answering(async (name) => {
        throw new Failure("not_found", `unhandled ${name}`);
      });

  const shouldHold = (name: string) =>
    held.has(name) || (mode === "blackhole" && !allowed.has(name));

  const watchListeners = new Set<(state: "connected" | "waiting" | "closed") => void>();
  let state: "connected" | "waiting" | "closed" = "connected";

  const makeHeld = <T>(
    kind: HeldCall["kind"],
    name: string,
    extra: { data?: Uint8Array; id?: Uint8Array; signal?: AbortSignal } = {},
  ): Promise<T> => {
    return new Promise<T>((resolve, reject) => {
      const entry: HeldCall = {
        kind,
        name,
        data: extra.data,
        id: extra.id,
        signal: extra.signal,
        aborted: !!extra.signal?.aborted,
        resolve: (value) => {
          if (extra.id) pending.delete(hexOf(extra.id));
          resolve(value as T);
        },
        reject: (cause) => {
          if (extra.id) pending.delete(hexOf(extra.id));
          reject(cause);
        },
      };
      calls.push(entry);
      if (extra.signal) {
        const onAbort = () => {
          entry.aborted = true;
          if (extra.id) pending.delete(hexOf(extra.id));
          if (opts.rejectOnAbort) {
            if (kind === "command" && extra.id) {
              reject(new Uncertain(extra.id.slice(), "aborted after it was sent"));
            } else {
              reject(extra.signal!.reason ?? new Error("aborted"));
            }
          }
        };
        if (extra.signal.aborted) onAbort();
        else extra.signal.addEventListener("abort", onAbort, { once: true });
      }
    });
  };

  const remote = {
    get state() {
      return state;
    },
    watch(fn: (next: "connected" | "waiting" | "closed") => void) {
      watchListeners.add(fn);
      fn(state);
      return () => {
        watchListeners.delete(fn);
      };
    },
    mirror(name: string, changed: Parameters<Remote["mirror"]>[1]) {
      const { m } = ensureMirror(name);
      return m.open(name, changed);
    },
    query(name: string, data: Uint8Array = new Uint8Array(), qOpts?: { signal?: AbortSignal }) {
      if (!shouldHold(name)) return baseAnswer.query(name, data);
      return makeHeld<Uint8Array>("query", name, { data, signal: qOpts?.signal });
    },
    command(
      name: string,
      data: Uint8Array = new Uint8Array(),
      cOpts?: { signal?: AbortSignal },
    ): Promise<CommandOutcome> {
      if (!shouldHold(name)) return baseAnswer.command(name, data);
      const id = makeId(nextCmdId++);
      pending.set(hexOf(id), {
        id: id.slice(),
        name,
        payload: data.slice(),
        sinceMs: Date.now(),
      });
      return makeHeld<CommandOutcome>("command", name, {
        data,
        id,
        signal: cOpts?.signal,
      });
    },
    pendingCommands(): PendingCommand[] {
      return [...pending.values()].map((p) => ({
        ...p,
        id: p.id.slice(),
        payload: p.payload.slice(),
      }));
    },
    async outcome(id: Uint8Array): Promise<RemoteOutcome> {
      outcomeQueries.push(id.slice());
      const key = hexOf(id);
      if (held.has("outcome")) return makeHeld<RemoteOutcome>("outcome", "outcome", { id });
      return outcomes.get(key) ?? defaultOutcome;
    },
    openChannel(
      name: string,
      data: Uint8Array = new Uint8Array(),
      cOpts?: { signal?: AbortSignal },
    ) {
      return makeHeld<unknown>("openChannel", name, { data, signal: cOpts?.signal });
    },
    log() {
      return { close() {} };
    },
    readLog(name: string) {
      return makeHeld<LogRange>("readLog", name);
    },
    readBlob(name: string) {
      return makeHeld<unknown>("readBlob", name);
    },
    writeBlob(prefix: string, data: Uint8Array = new Uint8Array()) {
      return makeHeld<string>("writeBlob", prefix, { data });
    },
    close() {
      state = "closed";
      for (const fn of watchListeners) fn(state);
    },
  } as unknown as Remote;

  return {
    remote,
    calls,
    outcomeQueries,
    setMode(next: "blackhole" | "answer") {
      mode = next;
    },
    allow(name: string) {
      held.delete(name);
      allowed.add(name);
    },
    hold(name: string) {
      allowed.delete(name);
      held.add(name);
    },
    setOutcome(id: Uint8Array | "default", result: RemoteOutcome) {
      if (id === "default") defaultOutcome = result;
      else outcomes.set(hexOf(id), result);
    },
    say(
      collection: string,
      upserted: readonly { id: string; data: Uint8Array }[],
      removed: string[] = [],
    ) {
      const { m, store } = ensureMirror(collection);
      for (const id of removed) store.delete(id);
      for (const row of upserted) store.set(row.id, row);
      m.say(upserted, removed);
    },
    pendingCount: () => pending.size,
  };
}

type TimerEntry = {
  id: number;
  at: number;
  fn: () => void;
};

/**
 * Deterministic fake clock for timeout tests without external test libraries.
 * Supports `advance(ms)` which fires timers in chronological order and flushes
 * microtasks between firings.
 */
export function installFakeClock(startMs = 1_700_000_000_000) {
  const realSetTimeout = globalThis.setTimeout;
  const realClearTimeout = globalThis.clearTimeout;
  const realNow = Date.now;
  let now = startMs;
  let nextId = 1;
  const timers = new Map<number, TimerEntry>();

  const flushMicrotasks = async () => {
    for (let i = 0; i < 8; i++) await Promise.resolve();
  };

  globalThis.Date.now = () => now;
  globalThis.setTimeout = ((fn: () => void, ms = 0) => {
    const id = nextId++;
    timers.set(id, { id, at: now + Math.max(0, ms), fn });
    return id as unknown as ReturnType<typeof setTimeout>;
  }) as typeof setTimeout;
  globalThis.clearTimeout = ((id: ReturnType<typeof setTimeout>) => {
    timers.delete(id as unknown as number);
  }) as typeof clearTimeout;

  return {
    now: () => now,
    pendingTimers: () => timers.size,
    async advance(ms: number) {
      const target = now + ms;
      for (;;) {
        let earliest: TimerEntry | undefined;
        for (const entry of timers.values()) {
          if (entry.at <= target && (!earliest || entry.at < earliest.at)) {
            earliest = entry;
          }
        }
        if (!earliest) break;
        timers.delete(earliest.id);
        now = earliest.at;
        earliest.fn();
        await flushMicrotasks();
      }
      now = target;
      await flushMicrotasks();
    },
    restore() {
      globalThis.setTimeout = realSetTimeout;
      globalThis.clearTimeout = realClearTimeout;
      globalThis.Date.now = realNow;
      timers.clear();
    },
  };
}
