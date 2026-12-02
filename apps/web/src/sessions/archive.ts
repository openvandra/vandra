import type { CommandOutcome, Mirror, Remote } from "@bowl42/keywire/state";

// Observe a fresh Node mirror, never a cached row or a command ack.
export function observeStopped(
  client: Remote,
  collection: string,
  id: string,
  stopped: (data: Uint8Array) => boolean,
  signal: AbortSignal,
) {
  let mirror: Mirror;
  let resolve: () => void;
  const ready = new Promise<void>((done) => {
    resolve = done;
  });
  mirror = client.mirror(collection, () => {
    if (!mirror.synced) return;
    const row = mirror.get(id);
    if (row && stopped(row.data)) resolve();
  });
  let closed = false;
  const close = () => {
    if (closed) return;
    closed = true;
    signal.removeEventListener("abort", aborted);
    mirror.close();
  };
  const aborted = () => {
    close();
    resolve();
  };
  signal.addEventListener("abort", aborted, { once: true });
  if (signal.aborted) aborted();
  return { ready, close };
}

export async function stopAndArchive(
  commands: { cancel(): Promise<CommandOutcome>; archive(): Promise<CommandOutcome> },
  observe?: () => { ready: Promise<void>; close(): void },
  signal?: AbortSignal,
): Promise<CommandOutcome> {
  const waiting = observe?.();
  try {
    if (waiting) {
      const out = await commands.cancel();
      if (!out.accepted) return out;
      await waiting.ready;
    }
    signal?.throwIfAborted();
    return await commands.archive();
  } finally {
    waiting?.close();
  }
}
