import { Failure, type Remote } from "@openvandra/keywire/state";
import { decodeShownPrepare, PREPARES, PreparePhase, prepareShown } from "@vandra/app";
import { streamsOf } from "../node/streams.ts";

// PrepareClient asks a Node to prepare files and mirrors how far it is.
export type PrepareClient = Pick<Remote, "command" | "mirror">;

// recheckMs is how long a prepare waits for its row before it takes its
// outcome as lost: a row let go of, or a reconnection's reset, before the
// client saw how it ended.
const recheckMs = 15_000;

// prepare has the Node hash the file shown as blob, which it keeps by
// reference, so that it can be read; hashed is told the bytes hashed as
// the Node tells them. It resolves "ready" once the Node says so, and
// "lost" once its row is let go of, or not seen within recheck, before
// it ended: then only reading the blob tells whether it is prepared. It
// fails with a Failure: "gone" for a file changed since it was shown,
// "failed" for a prepare the Node ended otherwise, or the Node's refusal.
export async function prepare(
  client: PrepareClient,
  blob: string,
  hashed: (n: number) => void,
  signal?: AbortSignal,
  recheck = recheckMs,
): Promise<"ready" | "lost"> {
  signal?.throwIfAborted();
  let look = () => {};
  let removed = false;
  const mirror = streamsOf(client).mirror(PREPARES, (c) => {
    if (c?.removed.includes(blob)) removed = true;
    look();
  });
  const watch = (f: () => void) => {
    look = f;
  };
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    await until(watch, () => mirror.synced, signal);
    // Only what the Node writes after this command tells how it ends: a
    // row left from before tells of an earlier one.
    const before = mirror.get(blob)?.version ?? 0n;
    const outcome = await abortable(prepareShown(client, blob), signal);
    if (!outcome.accepted) throw new Failure(outcome.code, outcome.message);
    removed = false;
    let seen = false;
    let late = false;
    timer = setTimeout(() => {
      late = true;
      look();
    }, recheck);
    let ended: "ready" | "lost" = "lost";
    await until(
      watch,
      () => {
        const row = mirror.get(blob);
        const fresh = row && !row.deleted && row.version > before;
        if (!fresh) {
          // Its row gone, or not seen in time: how it ended is not known.
          return removed || (late && !seen);
        }
        seen = true;
        const p = decodeShownPrepare(row.data);
        switch (p.phase) {
          case PreparePhase.READY:
            ended = "ready";
            return true;
          case PreparePhase.QUEUED:
            return false;
          case PreparePhase.HASHING:
            hashed(Number(p.hashed));
            return false;
          case PreparePhase.CHANGED:
            throw new Failure("gone", "the file changed or is gone");
          default:
            throw new Failure("failed", "the file could not be prepared");
        }
      },
      signal,
    );
    return ended;
  } finally {
    clearTimeout(timer);
    void mirror.close();
  }
}

// until resolves once check is true, looked at as watch tells of each
// change; it fails as check throws, or as signal aborts.
function until(
  watch: (look: () => void) => void,
  check: () => boolean,
  signal?: AbortSignal,
): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) return reject(signal.reason);
    const end = (f: () => void) => {
      signal?.removeEventListener("abort", abort);
      watch(() => {});
      f();
    };
    const abort = () => end(() => reject(signal?.reason));
    const look = () => {
      try {
        if (check()) end(resolve);
      } catch (e) {
        end(() => reject(e));
      }
    };
    signal?.addEventListener("abort", abort, { once: true });
    watch(look);
    look();
  });
}

// abortable is p, or its failure as signal aborts, whichever comes first;
// p goes on unheeded.
function abortable<T>(p: Promise<T>, signal?: AbortSignal): Promise<T> {
  if (!signal) return p;
  return new Promise((resolve, reject) => {
    if (signal.aborted) return reject(signal.reason);
    const abort = () => reject(signal.reason);
    signal.addEventListener("abort", abort, { once: true });
    p.then(resolve, reject).finally(() => signal.removeEventListener("abort", abort));
  });
}
