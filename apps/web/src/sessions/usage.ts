import type { HourUsage, ModelUsage } from "@vandra/app";
import { formatPercent, numberFormat } from "../shared/format.ts";
import { projectDir } from "./projects.ts";
import { noUnpriced, plusUnpriced, type Unpriced, unpricedOf } from "./unpriced.ts";

// Spent is what some requests used and cost.
export interface Spent {
  requests: number;
  input: number;
  cacheRead: number;
  cacheWrite: number;
  output: number;
  // cost is in US dollars, of the requests priced, estimated the part of
  // it at a reference's public prices; unpriced counts the others, why
  // them by why.
  cost: number;
  estimated: number;
  unpriced: number;
  why: Unpriced;
}

const nothing: Spent = {
  requests: 0,
  input: 0,
  cacheRead: 0,
  cacheWrite: 0,
  output: 0,
  cost: 0,
  estimated: 0,
  unpriced: 0,
  why: noUnpriced,
};

function spentOf(m: ModelUsage): Spent {
  return {
    requests: Number(m.requests),
    input: Number(m.tokens?.input ?? 0n),
    cacheRead: Number(m.tokens?.cacheRead ?? 0n),
    cacheWrite: Number(m.tokens?.cacheWrite ?? 0n),
    output: Number(m.tokens?.output ?? 0n),
    cost: m.cost,
    estimated: m.estimated,
    unpriced: Number(m.unpriced),
    why: unpricedOf(m.unpriced, m.why),
  };
}

function plus(a: Spent, b: Spent): Spent {
  return {
    requests: a.requests + b.requests,
    input: a.input + b.input,
    cacheRead: a.cacheRead + b.cacheRead,
    cacheWrite: a.cacheWrite + b.cacheWrite,
    output: a.output + b.output,
    cost: a.cost + b.cost,
    estimated: a.estimated + b.estimated,
    unpriced: a.unpriced + b.unpriced,
    why: plusUnpriced(a.why, b.why),
  };
}

export const tokens = (s: Spent) => s.input + s.cacheRead + s.cacheWrite + s.output;

export const total = (ms: ModelUsage[]) => ms.map(spentOf).reduce(plus, nothing);

// dayOf is the local midnight a moment falls in.
export function dayOf(ms: number): number {
  const d = new Date(ms);
  d.setHours(0, 0, 0, 0);
  return d.getTime();
}

// daysBack is the local midnight n days before the one now falls in.
export function daysBack(now: number, n: number): number {
  const d = new Date(dayOf(now));
  d.setDate(d.getDate() - n);
  return d.getTime();
}

// since sums the hours from a moment on.
export function since(hours: HourUsage[], from: number): Spent {
  return hours
    .filter((h) => Number(h.hourMs) >= from)
    .map((h) => (h.usage ? spentOf(h.usage) : nothing))
    .reduce(plus, nothing);
}

// by sums the hours from a moment on by a key, largest cost first.
export function by(
  hours: HourUsage[],
  from: number,
  key: (h: HourUsage) => string,
): { key: string; spent: Spent }[] {
  const sums = new Map<string, Spent>();
  for (const h of hours) {
    if (Number(h.hourMs) < from || !h.usage) continue;
    const k = key(h);
    sums.set(k, plus(sums.get(k) ?? nothing, spentOf(h.usage)));
  }
  return [...sums]
    .map(([key, spent]) => ({ key, spent }))
    .sort((a, b) => b.spent.cost - a.spent.cost || tokens(b.spent) - tokens(a.spent));
}

// byProject sums the hours from a moment on by project, a worktree's with
// its checkout's, those of conversations in no project together under "".
export const byProject = (hours: HourUsage[], from: number, loose: Set<string>) =>
  by(hours, from, (h) => (loose.has(h.cwd) ? "" : projectDir(h)));

// byDay sums the hours by local day, for each of the last n days to today,
// oldest first, a day without any as nothing.
export function byDay(hours: HourUsage[], now: number, n: number): { day: number; spent: Spent }[] {
  const sums = new Map(
    by(hours, daysBack(now, n - 1), (h) => String(dayOf(Number(h.hourMs)))).map(
      ({ key, spent }) => [Number(key), spent],
    ),
  );
  return Array.from({ length: n }, (_, i) => {
    const day = daysBack(now, n - 1 - i);
    return { day, spent: sums.get(day) ?? nothing };
  });
}

// share is how full a context is, as a fraction; undefined if unknown.
export function share(context: bigint, window: bigint): number | undefined {
  if (window <= 0n || context <= 0n) return undefined;
  return Math.min(1, Number(context) / Number(window));
}

// money shows dollars to the cent, every amount alike; a little under a
// cent shows as under one rather than as nothing.
const cents = numberFormat({ style: "currency", currency: "USD" });
export function money(dollars: number): string {
  return dollars > 0 && dollars < 0.01 ? `<${cents(0.01)}` : cents(dollars);
}

export const compact = numberFormat({ notation: "compact", maximumFractionDigits: 1 });

// percent shows a share in whole percent, a little as under one.
export function percent(f: number): string {
  return f > 0 && f < 0.01 ? `<${formatPercent(0.01)}` : formatPercent(f);
}

// names gives each directory its shortest trailing path that no other one
// shares, so two "src" read as "a/src" and "b/src".
export function names(dirs: string[]): Map<string, string> {
  const parts = new Map(dirs.map((d) => [d, d.split(/[\\/]/).filter(Boolean)]));
  const out = new Map<string, string>();
  for (const [dir, segs] of parts) {
    let n = 1;
    const tail = (s: string[], k: number) => s.slice(-k).join("/");
    while (
      n < segs.length &&
      [...parts].some(([other, o]) => other !== dir && tail(o, n) === tail(segs, n))
    )
      n++;
    out.set(dir, tail(segs, n) || dir);
  }
  return out;
}
