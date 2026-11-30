import { Failure, type Remote } from "@bowl42/keywire/state";
import { decodeShownPrepare, PREPARES, PreparePhase, prepareShown } from "@vandra/app";

// PrepareClient asks a Node to prepare files and mirrors how far it is.
export type PrepareClient = Pick<Remote, "command" | "mirror">;

// prepare has the Node hash the file shown as blob, which it keeps by
// reference, so that it can be read, resolving once it is ready; hashed
// is told the bytes hashed as the Node tells them. It fails with a
// Failure: "gone" for a file changed since it was shown, "failed" for a
// prepare the Node ended otherwise, or the Node's refusal.
export async function prepare(
  client: PrepareClient,
  blob: string,
  hashed: (n: number) => void,
  signal?: AbortSignal,
): Promise<void> {
  signal?.throwIfAborted();
  let look = () => {};
  const mirror = client.mirror(PREPARES, () => look());
  const watch = (f: () => void) => {
    look = f;
  };
  try {
    await until(watch, () => mirror.synced, signal);
    // Only what the Node writes after this command tells how it ends: a
    // row left from before tells of an earlier one.
    const before = mirror.get(blob)?.version ?? 0n;
    const outcome = await abortable(prepareShown(client, blob), signal);
    if (!outcome.accepted) throw new Failure(outcome.code, outcome.message);
    await until(
      watch,
      () => {
        const row = mirror.get(blob);
        if (!row || row.deleted || row.version <= before) return false;
        const p = decodeShownPrepare(row.data);
        switch (p.phase) {
          case PreparePhase.READY:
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
  } finally {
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
