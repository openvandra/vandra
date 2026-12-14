export function someRow<T extends { children?: T[] }>(
  rows: readonly T[], matches: (row: T) => boolean
): boolean {
  const pending = [...rows]
  for (const row of pending) {
    if (matches(row)) return true
    if (row.children) for (const child of row.children) pending.push(child)
  }
  return false
}

/**
 * The rows a list of the sidebar shows: its first `shown`, and the one
 * the reader is at (or that holds it) where it is further down, so the
 * current row is always there to see.
 */
export function listed<T extends { id: string; children?: T[] }>(
  rows: T[],
  shown: number,
  current: string | undefined
): T[] {
  const first = rows.slice(0, shown)
  if (current === undefined) return first
  const later = rows.slice(shown).find((root) =>
    someRow([root], (row) => row.id === current)
  )
  return later ? [...first, later] : first
}

/** A complete list expands here; an incomplete one still needs its page. */
export function listExpansion(available: number, total: number, shown: number) {
  if (total > available) return "page"
  return available > shown ? "toggle" : undefined
}
