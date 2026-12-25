import type { Row } from "@openvandra/keywire/state";
import {
  decodeModelCall,
  decodeModelCalls,
  MODEL_CALLS_SUM,
  type ModelCall,
  type ModelCalls,
  UnpricedReason,
} from "@vandra/app";

// Call is one request to the model as the Usage view shows it.
export interface Call {
  n: number;
  at: number;
  model: string;
  input: number;
  cacheRead: number;
  cacheWrite: number;
  output: number;
  // context is the request's whole prompt; change how much it grew or
  // shrank since the request before, unknown for the first one kept.
  context: number;
  change: number | undefined;
  // cost is undefined where it is not priced, and unpriced says why;
  // estimated, that it is at a reference's public prices.
  cost: number | undefined;
  estimated: boolean;
  unpriced: UnpricedReason;
  window: number;
}

export interface Calls {
  sum: ModelCalls | undefined;
  calls: Call[];
}

const prompt = (c: ModelCall) =>
  Number((c.usage?.input ?? 0n) + (c.usage?.cacheRead ?? 0n) + (c.usage?.cacheWrite ?? 0n));

// callsOf reads a session's "model-calls" rows: its sum and its requests,
// oldest first.
export function callsOf(rows: readonly Row[]): Calls {
  let sum: ModelCalls | undefined;
  const kept: ModelCall[] = [];
  for (const r of rows) {
    if (r.deleted) continue;
    if (r.id === MODEL_CALLS_SUM) sum = decodeModelCalls(r.data);
    else kept.push(decodeModelCall(r.data));
  }
  kept.sort((a, b) => Number(a.n - b.n));
  const calls = kept.map((c, i): Call => {
    const u = c.usage;
    const before = kept[i - 1];
    const context = prompt(c);
    return {
      n: Number(c.n),
      at: Number(c.atMs),
      model: u?.model ?? "",
      input: Number(u?.input ?? 0n),
      cacheRead: Number(u?.cacheRead ?? 0n),
      cacheWrite: Number(u?.cacheWrite ?? 0n),
      output: Number(u?.output ?? 0n),
      context,
      // Only from the request just before it.
      change: before && before.n === c.n - 1n ? context - prompt(before) : undefined,
      cost: u?.priced ? u.cost : undefined,
      estimated: u?.estimated ?? false,
      unpriced: u?.unpriced ?? UnpricedReason.UNSPECIFIED,
      window: Number(u?.window ?? 0n),
    };
  });
  return { sum, calls };
}

// cacheShare is how much of the prompts was read from the cache; undefined
// before any prompt.
export function cacheShare(sum: ModelCalls | undefined): number | undefined {
  const u = sum?.usage;
  if (!u) return undefined;
  const all = Number(u.input + u.cacheRead + u.cacheWrite);
  return all > 0 ? Number(u.cacheRead) / all : undefined;
}

// peak is the largest context of calls; 0 for none.
export const peak = (calls: readonly Call[]) => calls.reduce((m, c) => Math.max(m, c.context), 0);
