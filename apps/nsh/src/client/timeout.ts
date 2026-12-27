import { type CommandOutcome, type Remote, Uncertain } from "@openvandra/keywire/state";

/** Default timeout for UI-initiated read queries (ms). */
export const READ_TIMEOUT_MS = 12_000;

/** Default timeout for normal UI-initiated write commands (ms). */
export const COMMAND_TIMEOUT_MS = 15_000;

/** Default timeout for local storage / outbox persistence waits (ms). */
export const STORE_TIMEOUT_MS = 3_000;

/** Error raised when a read or local wait exceeds its deadline; safe to retry. */
export class TimeoutError extends Error {
  constructor(message = "The request timed out. Try again.") {
    super(message);
    this.name = "TimeoutError";
  }
}

/** Error raised when an operation is explicitly cancelled via AbortSignal. */
export class CancelledError extends Error {
  constructor(message = "The request was cancelled.") {
    super(message);
    this.name = "CancelledError";
  }
}

export type WithinControlOptions<T> = {
  /** Deadline in milliseconds. Values <= 0 disable the timer (signal-only). */
  ms: number;
  signal?: AbortSignal;
  timeoutMessage?: string;
  cancelMessage?: string;
  /** Override the error thrown on timeout (defaults to TimeoutError). */
  onTimeout?: () => Error;
  /** Override the error thrown on cancellation (defaults to CancelledError). */
  onCancel?: () => Error;
  /** Called if work resolves after timeout/cancellation. */
  release?: (late: T) => unknown;
  /** Called if work rejects after timeout/cancellation. */
  onLateError?: (cause: unknown) => unknown;
};

export type WithinHandle<T> = {
  result: Promise<T>;
  settled: Promise<void>;
};

/**
 * Runs work bounded by a timeout and an optional AbortSignal.
 *
 * - Synchronous throws inside work become rejections and never leak timers.
 * - Late resolutions after timeout or cancellation are handed to release(late).
 * - settled resolves once work and any late release have completed.
 */
export function withinControl<T>(
  work: (left: () => boolean, signal: AbortSignal) => Promise<T>,
  opts: WithinControlOptions<T>,
): WithinHandle<T> {
  const controller = new AbortController();
  let left = false;
  let finished = false;
  const makeCancel = () =>
    opts.onCancel ? opts.onCancel() : new CancelledError(opts.cancelMessage);
  const makeTimeout = () =>
    opts.onTimeout ? opts.onTimeout() : new TimeoutError(opts.timeoutMessage);

  // Invoke work synchronously (matching native Promise/async semantics) while
  // turning synchronous throws into rejections so no path leaves the timer behind.
  let working: Promise<T>;
  if (opts.signal?.aborted) {
    left = true;
    const err = makeCancel();
    controller.abort(err);
    working = Promise.reject(err);
  } else {
    try {
      working = Promise.resolve(work(() => left, controller.signal));
    } catch (cause) {
      working = Promise.reject(cause);
    }
  }

  const settled = working
    .then(async (value) => {
      if (left && opts.release) await opts.release(value);
    })
    .catch(async (cause) => {
      if (left && opts.onLateError) await opts.onLateError(cause);
    });

  const result = new Promise<T>((resolve, reject) => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    const cleanup = () => {
      if (timer !== undefined) {
        clearTimeout(timer);
        timer = undefined;
      }
      opts.signal?.removeEventListener("abort", onAbort);
    };
    const leave = (err: Error) => {
      if (finished) return;
      finished = true;
      left = true;
      cleanup();
      controller.abort(err);
      reject(err);
    };
    const onAbort = () => leave(makeCancel());
    if (opts.ms > 0) {
      timer = setTimeout(() => leave(makeTimeout()), opts.ms);
    }
    opts.signal?.addEventListener("abort", onAbort, { once: true });
    if (opts.signal?.aborted) onAbort();
    working.then(
      (value) => {
        if (finished) return;
        finished = true;
        cleanup();
        resolve(value);
      },
      (cause) => {
        if (finished) return;
        finished = true;
        cleanup();
        reject(cause);
      },
    );
  });

  return { result, settled };
}

export type WithinOptions<T> = {
  ms?: number;
  signal?: AbortSignal;
  message?: string;
  cancelMessage?: string;
  release?: (late: T) => unknown;
};

/**
 * Shared timeout + cancellation helper for promises and async tasks.
 *
 * Accepts either `(promise, message, ms)` (compatible with outbox-storing) or
 * `(workFnOrPromise, options)`.
 */
export function within<T>(
  work: Promise<T> | ((signal: AbortSignal) => Promise<T>),
  messageOrOpts: string | WithinOptions<T>,
  ms?: number,
): Promise<T> {
  const opts: WithinOptions<T> =
    typeof messageOrOpts === "string"
      ? { message: messageOrOpts, ms: ms ?? STORE_TIMEOUT_MS }
      : messageOrOpts;
  const run =
    typeof work === "function" ? (_: () => boolean, sig: AbortSignal) => work(sig) : () => work;
  return withinControl(run, {
    ms: opts.ms ?? READ_TIMEOUT_MS,
    signal: opts.signal,
    timeoutMessage: opts.message,
    cancelMessage: opts.cancelMessage,
    release: opts.release,
  }).result;
}

/** Runs a UI-initiated read operation with default timeout and optional cancellation. */
export function readWithin<T>(
  work: (signal: AbortSignal) => Promise<T>,
  opts: {
    ms?: number;
    signal?: AbortSignal;
    message?: string;
    release?: (late: T) => unknown;
  } = {},
): Promise<T> {
  return withinControl((_, signal) => work(signal), {
    ms: opts.ms ?? READ_TIMEOUT_MS,
    signal: opts.signal,
    timeoutMessage: opts.message ?? "The Node did not answer in time. Try again.",
    release: opts.release,
  }).result;
}

type CommandIdTracker = {
  id?: Uint8Array;
  enqueued: boolean;
};

const signalTrackers = new WeakMap<AbortSignal, CommandIdTracker>();
const GUARDED_COMMAND = Symbol("guarded-command");

/** Marks a Remote.command wrapper (such as WriteGuard) that performs its own sync ID capture. */
export function markGuardedCommand<F extends (...args: never[]) => unknown>(fn: F): F {
  (fn as unknown as Record<symbol, boolean>)[GUARDED_COMMAND] = true;
  return fn;
}

/** Propagates any command ID tracker attached to `from` onto `to`. */
export function linkCommandSignal(from: AbortSignal | undefined, to: AbortSignal): void {
  if (!from) return;
  const tracker = signalTrackers.get(from);
  if (tracker) signalTrackers.set(to, tracker);
}

function mergeSignals(a?: AbortSignal, b?: AbortSignal): AbortSignal | undefined {
  if (!a) return b;
  if (!b) return a;
  if (a.aborted) return a;
  if (b.aborted) return b;
  const ac = new AbortController();
  linkCommandSignal(a, ac.signal);
  linkCommandSignal(b, ac.signal);
  const forward = (src: AbortSignal) => () => {
    ac.abort(src.reason);
    a.removeEventListener("abort", onA);
    b.removeEventListener("abort", onB);
  };
  const onA = forward(a);
  const onB = forward(b);
  a.addEventListener("abort", onA, { once: true });
  b.addEventListener("abort", onB, { once: true });
  return ac.signal;
}

function bytesHex(bytes: Uint8Array): string {
  let out = "";
  for (const b of bytes) out += b.toString(16).padStart(2, "0");
  return out;
}

/**
 * Captures the exact wire command ID added to `remote.pendingCommands()` by the
 * synchronous `invoke()` call — with zero `await` in between so concurrent
 * commands on the same Remote can never steal each other's IDs.
 */
export function captureSyncCommandId<T>(
  remote: { pendingCommands?: () => { id: Uint8Array }[] },
  signal: AbortSignal | undefined,
  invoke: () => T,
): T {
  const tracker = signal ? signalTrackers.get(signal) : undefined;
  if (!tracker) return invoke();
  const hasPending = typeof remote.pendingCommands === "function";
  const before = hasPending ? new Set(remote.pendingCommands!().map((p) => bytesHex(p.id))) : null;
  const result = invoke();
  if (hasPending && before) {
    const added = remote.pendingCommands!().filter((p) => !before.has(bytesHex(p.id)));
    if (added.length > 0) {
      tracker.id = added[0]!.id.slice();
      tracker.enqueued = true;
    }
  } else {
    tracker.enqueued = true;
  }
  return result;
}

/**
 * Returns a lightweight proxy over a Remote (or Remote subset) that forwards
 * `signal` to `query`, `command`, and `openChannel` calls without mutating the
 * underlying Remote, and binds the enqueued wire command ID to `signal`.
 */
export function withSignal<R extends object>(remote: R, signal?: AbortSignal): R {
  if (!signal) return remote;
  return new Proxy(remote, {
    get(target, prop, receiver) {
      const value = Reflect.get(target, prop, receiver);
      if (typeof value !== "function") return value;
      if (prop === "command") {
        const isGuarded = !!(value as unknown as Record<symbol, boolean>)[GUARDED_COMMAND];
        return (
          name: string,
          data?: Uint8Array,
          opts?: { signal?: AbortSignal; [key: string]: unknown },
        ) => {
          const merged = mergeSignals(signal, opts?.signal);
          const invoke = () => value.call(target, name, data, { ...opts, signal: merged });
          if (isGuarded) return invoke();
          return captureSyncCommandId(
            target as { pendingCommands?: () => { id: Uint8Array }[] },
            merged,
            invoke,
          );
        };
      }
      if (prop === "query" || prop === "openChannel") {
        return (
          name: string,
          data?: Uint8Array,
          opts?: { signal?: AbortSignal; [key: string]: unknown },
        ) => {
          const merged = mergeSignals(signal, opts?.signal);
          return value.call(target, name, data, { ...opts, signal: merged });
        };
      }
      return value.bind(target);
    },
  });
}

/**
 * Runs a write command with a timeout and aborts `signal` on timeout so
 * keywire's outbox stops automatic retries.
 *
 * - If the command was actually enqueued on the wire (captured synchronously
 *   via `withSignal` / `WriteGuard`), timeout turns into `Uncertain(wireId)`
 *   carrying that exact call's ID.
 * - If `opts.remote` was supplied and no command was ever enqueued before the
 *   timeout (e.g. preflight/admission or pre-send step timed out), timeout
 *   throws `TimeoutError` (unsent, safe to retry) instead of fabricating an ID.
 * - Late results after timeout are delivered to `onLate` / `onLateError`.
 */
export function commandWithin<T = CommandOutcome>(
  work: (signal: AbortSignal) => Promise<T>,
  opts: {
    ms?: number;
    signal?: AbortSignal;
    remote?: Pick<Remote, "pendingCommands">;
    message?: string;
    onLate?: (value: T) => void;
    onLateError?: (cause: unknown) => void;
  } = {},
): Promise<T> {
  const timeoutMs = opts.ms ?? COMMAND_TIMEOUT_MS;
  const tracker: CommandIdTracker = { enqueued: false };
  const timeoutMsg =
    opts.message ?? "The Node did not answer in time. Check the outcome before retrying.";
  const makeTimeoutError = (): Error => {
    if (tracker.enqueued && tracker.id) {
      return new Uncertain(tracker.id.slice(), timeoutMsg);
    }
    if (opts.remote && !tracker.enqueued) {
      return new TimeoutError(
        opts.message ?? "The request timed out before it was sent. Try again.",
      );
    }
    return new Uncertain(new Uint8Array(), timeoutMsg);
  };
  return withinControl(
    (_, signal) => {
      signalTrackers.set(signal, tracker);
      return work(signal);
    },
    {
      ms: timeoutMs,
      signal: opts.signal,
      onTimeout: makeTimeoutError,
      onCancel: () =>
        tracker.enqueued
          ? new Uncertain(
              tracker.id?.slice() ?? new Uint8Array(),
              "Stopped waiting. The Node may have applied the change. Check the outcome before retrying.",
            )
          : new CancelledError(),
      release: (late) => opts.onLate?.(late),
      onLateError: (cause) => opts.onLateError?.(cause),
    },
  ).result;
}
