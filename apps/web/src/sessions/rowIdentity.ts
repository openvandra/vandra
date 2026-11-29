import type { Row } from "./turns.ts";

// rowId names a row across updates.
const rowId = (row: Row): string => (row.kind === "turn" ? row.id : row.entry.id);

// keepRows returns next with each row equal to the one of its id in prev
// replaced by that one, so a live update leaves unchanged rows as they
// were and only the rows it changed render again.
export function keepRows(prev: Row[], next: Row[]): Row[] {
  if (prev.length === 0) return next;
  const before = new Map(prev.map((row) => [rowId(row), row]));
  return next.map((row) => {
    const old = before.get(rowId(row));
    return old && same(old, row) ? old : row;
  });
}

// same compares the plain data rows are made of: objects, arrays and
// typed arrays by content, everything else by identity.
function same(a: unknown, b: unknown): boolean {
  if (Object.is(a, b)) return true;
  if (typeof a !== "object" || typeof b !== "object" || a === null || b === null) return false;
  if (Object.getPrototypeOf(a) !== Object.getPrototypeOf(b)) return false;
  if (ArrayBuffer.isView(a)) {
    const x = a as unknown as ArrayLike<number>;
    const y = b as unknown as ArrayLike<number>;
    if (x.length !== y.length) return false;
    for (let i = 0; i < x.length; i++) if (x[i] !== y[i]) return false;
    return true;
  }
  if (Array.isArray(a)) {
    const y = b as unknown[];
    if (a.length !== y.length) return false;
    for (let i = 0; i < a.length; i++) if (!same(a[i], y[i])) return false;
    return true;
  }
  if (a instanceof Map || a instanceof Set || a instanceof Date) return false;
  const ka = Object.keys(a);
  const kb = Object.keys(b);
  if (ka.length !== kb.length) return false;
  for (const k of ka) {
    if (!Object.hasOwn(b, k)) return false;
    if (!same((a as Record<string, unknown>)[k], (b as Record<string, unknown>)[k])) return false;
  }
  return true;
}
