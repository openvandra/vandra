import { Held } from "./held.ts";
import { LOG_TIMES, LOGS, transaction } from "./storage.ts";

// KeptLog is the latest entries of a log as last read: from offset base on,
// under epoch.
export interface KeptLog {
  node: Uint8Array;
  collection: string;
  entries: Uint8Array[];
  base: bigint;
  epoch: Uint8Array;
}

// maxLogs bounds the logs kept, the least lately read let go first, and
// maxEntries and maxBytes what is kept of each.
const maxLogs = 30;
const maxEntries = 400;
const maxBytes = 4 << 20;

// maxHeldBytes bounds what this page holds of logs in memory.
const maxHeldBytes = 32 << 20;

const held = new Held<KeptLog>(maxLogs, maxHeldBytes, (log) =>
  log.entries.reduce((n, e) => n + e.length, 0),
);

// letGoHeldLogs lets go of every log this page holds.
export const letGoHeldLogs = () => held.clear();

// heldLog is what this page last showed of log, at once.
export const heldLog = (key: string): KeptLog | undefined => held.get(key);

// holdLog holds the latest of log in this page's memory, as key.
export function holdLog(key: string, log: KeptLog): void {
  held.set(key, trimmed(log));
}

// loadLog is what was kept of log, if anything: what this page holds, or
// else what storage does.
export async function loadLog(key: string): Promise<KeptLog | undefined> {
  const h = held.get(key);
  if (h) return h;
  try {
    return (await transaction([LOGS], "readonly", (tx) => tx.objectStore(LOGS).get(key))) as
      | KeptLog
      | undefined;
  } catch {
    return undefined;
  }
}

// trimmed is the latest of log, within maxEntries and maxBytes.
export function trimmed(log: KeptLog): KeptLog {
  let start = Math.max(0, log.entries.length - maxEntries);
  let bytes = 0;
  for (let i = log.entries.length - 1; i >= start; i--) {
    bytes += log.entries[i]!.length;
    if (bytes > maxBytes) {
      start = i + 1;
      break;
    }
  }
  return {
    ...log,
    entries: log.entries.slice(start),
    base: log.base + BigInt(start),
    epoch: log.epoch,
  };
}

// saveLog keeps the latest of log as key, letting the least lately read
// go beyond maxLogs.
export async function saveLog(key: string, log: KeptLog, now = Date.now()): Promise<void> {
  try {
    const times = await transaction([LOG_TIMES], "readonly", (tx) =>
      tx.objectStore(LOG_TIMES).getAllKeys(),
    );
    const ats = (await transaction([LOG_TIMES], "readonly", (tx) =>
      tx.objectStore(LOG_TIMES).getAll(),
    )) as number[];
    const others = times
      .map((k, i) => ({ k: String(k), at: ats[i] ?? 0 }))
      .filter(({ k }) => k !== key)
      .sort((a, b) => b.at - a.at);
    const gone = others.slice(maxLogs - 1).map(({ k }) => k);
    await transaction([LOGS, LOG_TIMES], "readwrite", (tx) => {
      for (const k of gone) {
        tx.objectStore(LOGS).delete(k);
        tx.objectStore(LOG_TIMES).delete(k);
      }
      tx.objectStore(LOGS).put(trimmed(log), key);
      return tx.objectStore(LOG_TIMES).put(now, key);
    });
  } catch {
    // Not kept this time; the next change tries again.
  }
}
