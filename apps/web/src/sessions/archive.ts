import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import { type SharedMirror as Mirror, streamsOf } from "../node/streams.ts";

// Traverse archived intermediates too. Only listed rows need confirmation.
export function archiveDescendants<T extends { unlisted: boolean }>(
  root: string,
  parents: ReadonlyMap<string, string>,
  sessions: { id: string; row: T }[],
) {
  const children = new Map<string, string[]>();
  for (const [child, parent] of parents) {
    const list = children.get(parent) ?? [];
    list.push(child);
    children.set(parent, list);
  }
  const seen = new Set([root]);
  for (const id of seen) {
    for (const child of children.get(id) ?? []) seen.add(child);
  }
  return sessions.flatMap(({ id, row }) =>
    id !== root && seen.has(id) && !row.unlisted ? [row] : [],
  );
}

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
  mirror = streamsOf(client).mirror(collection, () => {
    if (!mirror.synced) return;
    const row = mirror.get(id);
    if (!row || stopped(row.data)) resolve();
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
  commands: { cancelForArchive(): Promise<CommandOutcome>; archive(): Promise<CommandOutcome> },
  observe?: () => { ready: Promise<void>; close(): void },
  signal?: AbortSignal,
): Promise<CommandOutcome> {
  const waiting = observe?.();
  let timeout: ReturnType<typeof setTimeout> | undefined;
  try {
    if (waiting) {
      const out = await commands.cancelForArchive();
      if (!out.accepted) return out;
      const expired = new Promise<CommandOutcome>((resolve) => {
        timeout = setTimeout(
          () =>
            resolve({
              accepted: false,
              code: "timeout",
              message: "Timed out waiting for the session to stop. Try archiving again.",
            }),
          30_000,
        );
      });
      const outcome = await Promise.race([waiting.ready, expired]);
      if (outcome) return outcome;
    }
    signal?.throwIfAborted();
    return await commands.archive();
  } finally {
    clearTimeout(timeout);
    waiting?.close();
  }
}
