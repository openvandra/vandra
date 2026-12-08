import type { CacheSlot, CacheWindow } from "@vandra/app";
import { numberFormat } from "../shared/format.ts";

// A window needs this much prompt cache, read and written, before its
// rewrite rate is judged: below it one new conversation swings the rate.
export const MIN_CACHE_TOKENS = 100_000;
// Above this share rewritten a window is a warning; healthy is about 4%.
export const HIGH_REWRITE_RATE = 0.1;

const hour = 3_600_000;
const slot = 600_000;

export interface CacheSum {
  requests: number;
  read: number;
  write: number;
}

export const noCache: CacheSum = { requests: 0, read: 0, write: 0 };

export const cacheSum = (w: CacheWindow | undefined): CacheSum => ({
  requests: Number(w?.requests ?? 0n),
  read: Number(w?.cacheRead ?? 0n),
  write: Number(w?.cacheWrite ?? 0n),
});

export const plusCache = (a: CacheSum, b: CacheSum): CacheSum => ({
  requests: a.requests + b.requests,
  read: a.read + b.read,
  write: a.write + b.write,
});

// Rewrite is a window's rewrite rate: "none" without requests, "little"
// with too little cache to judge, else "ok" or "high" with the rate.
export type Rewrite =
  | { kind: "none" }
  | { kind: "little"; rate: number }
  | { kind: "ok" | "high"; rate: number };

export function rewrite(s: CacheSum): Rewrite {
  const all = s.read + s.write;
  if (all <= 0) return { kind: "none" };
  const rate = s.write / all;
  if (all < MIN_CACHE_TOKENS) return { kind: "little", rate };
  return { kind: rate > HIGH_REWRITE_RATE ? "high" : "ok", rate };
}

// slotWindows sums a borrower's ten-minute slots into the last hour and
// the last 24 hours before now, each slot counted where any of it falls.
export function slotWindows(
  slots: readonly CacheSlot[],
  now: number,
): { hour: CacheSum; day: CacheSum } {
  let h = noCache;
  let d = noCache;
  for (const s of slots) {
    const end = Number(s.startMs) + slot;
    if (end <= now - 24 * hour) continue;
    const sum = cacheSum(s.cache);
    d = plusCache(d, sum);
    if (end > now - hour) h = plusCache(h, sum);
  }
  return { hour: h, day: d };
}

export const ratePercent = numberFormat({ style: "percent", maximumFractionDigits: 1 });

export interface ExitCache {
  id: string;
  name: string;
  hour: CacheSum;
  day: CacheSum;
}

// byExit sums each Exit's slots over the Nodes borrowing it, those with
// requests in the last 24 hours, the most cache written first.
export function byExit(
  statuses: readonly { id: string; cache: readonly CacheSlot[] }[],
  name: (id: string) => string,
  now: number,
): ExitCache[] {
  const sums = new Map<string, { hour: CacheSum; day: CacheSum }>();
  for (const s of statuses) {
    const w = slotWindows(s.cache, now);
    const had = sums.get(s.id);
    sums.set(s.id, had ? { hour: plusCache(had.hour, w.hour), day: plusCache(had.day, w.day) } : w);
  }
  return [...sums]
    .filter(([, w]) => w.day.requests > 0)
    .map(([id, w]) => ({ id, name: name(id), ...w }))
    .sort((a, b) => b.day.write - a.day.write);
}
