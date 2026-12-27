import type { Remote, RowChanges } from "@openvandra/keywire/state";

/**
 * A mirror for tests and probes, of a Node that has rows and tells of them at
 * once: what it says later is given to say.
 */
export function toldMirror(rows: readonly { id: string; data: Uint8Array }[] = []) {
  const mirror = { synced: true, closed: false, close: () => {} };
  let told: ((changes: RowChanges) => void) | undefined;
  const say = (upserted: readonly { id: string; data: Uint8Array }[], removed: string[] = []) =>
    told?.({ upserted, removed } as RowChanges);
  mirror.close = () => {
    mirror.closed = true;
  };
  const open: Remote["mirror"] = (_, changed) => {
    told = changed;
    queueMicrotask(() => say(rows));
    return mirror as unknown as ReturnType<Remote["mirror"]>;
  };
  return { open, say, mirror };
}

/** Long enough for what was told to be decoded and told on. */
export const toldOn = () => new Promise<void>((resolve) => setTimeout(resolve, 60));
