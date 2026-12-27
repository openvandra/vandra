// reuse returns next, sharing every part of it equal to previous's, and
// previous itself when nothing differs. Lists keyed by identity (nsh's Each,
// agentui's sidebar) then keep their rows, and memos holding the result
// notify no one, when a snapshot changes nothing they show.
export function reuse<T>(previous: unknown, next: T): T {
  if (Object.is(previous, next)) return next;
  if (typeof previous !== "object" || typeof next !== "object" || !previous || !next) return next;
  if (Array.isArray(next)) {
    if (!Array.isArray(previous)) return next;
    let same = previous.length === next.length;
    let fresh = true;
    const shared = next.map((value, index) => {
      const kept = reuse(previous[index], value);
      if (kept !== previous[index]) same = false;
      if (kept !== value) fresh = false;
      return kept;
    });
    return (same ? previous : fresh ? next : shared) as T;
  }
  if (next instanceof Map) {
    if (!(previous instanceof Map) || previous.size !== next.size) return next;
    for (const [key, value] of next)
      if (!previous.has(key) || reuse(previous.get(key), value) !== previous.get(key)) return next;
    return previous as T;
  }
  const prototype = Object.getPrototypeOf(next);
  if (
    (prototype !== Object.prototype && prototype !== null) ||
    Object.getPrototypeOf(previous) !== prototype
  )
    return next;
  const before = previous as Record<string, unknown>;
  const after = next as Record<string, unknown>;
  const keys = Object.keys(after);
  let same = keys.length === Object.keys(before).length;
  let fresh = true;
  const shared: Record<string, unknown> = {};
  for (const key of keys) {
    const kept = key in before ? reuse(before[key], after[key]) : after[key];
    if (kept !== before[key] || !(key in before)) same = false;
    if (kept !== after[key]) fresh = false;
    shared[key] = kept;
  }
  return (same ? before : fresh ? next : shared) as T;
}
