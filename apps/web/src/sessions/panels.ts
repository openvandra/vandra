// kept is all with key's value changed by change, as the one used last:
// past max, those used longest ago go.
export function kept<V>(
  all: Map<string, V>,
  key: string,
  empty: V,
  change: (v: V) => V,
  max: number,
): Map<string, V> {
  const next = new Map(all);
  next.delete(key);
  next.set(key, change(all.get(key) ?? empty));
  for (const old of next.keys()) {
    if (next.size <= max) break;
    next.delete(old);
  }
  return next;
}

// Visit is a page shown in a panel, and when it was last.
export interface Visit<P> {
  page: P;
  at: number;
}

// visited is visits with the pages now shown that were not before, newest
// first, a page once by its id; past max, the oldest go.
export function visited<P extends { id: string }>(
  visits: readonly Visit<P>[],
  before: readonly P[],
  now: readonly P[],
  at: number,
  max: number,
): Visit<P>[] {
  const was = new Set(before.map((p) => p.id));
  const fresh = now.filter((p) => !was.has(p.id));
  if (fresh.length === 0) return visits as Visit<P>[];
  const ids = new Set(fresh.map((p) => p.id));
  return [
    ...fresh.map((page) => ({ page, at })),
    ...visits.filter((v) => !ids.has(v.page.id)),
  ].slice(0, max);
}
