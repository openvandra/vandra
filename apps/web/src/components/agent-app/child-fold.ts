type Child<T> = { id: string; status?: unknown; children?: T[] }

/**
 * A conversation's children as the sidebar lists them, in their order:
 * always those that want the reader (a status, theirs or one under them)
 * and the one that holds the current; the others, `folded`, only while
 * it is `open`. `folded` is how many it folds.
 */
export function childFold<T extends Child<T>>(
  children: readonly T[],
  open: boolean,
  current: string | undefined
): { shown: { child: T; folded: boolean }[]; folded: number } {
  const wants = (row: T): boolean =>
    row.status !== undefined ||
    row.id === current ||
    (row.children ?? []).some(wants)
  const rows = children.map((child) => ({ child, folded: !wants(child) }))
  return {
    shown: open ? rows : rows.filter((row) => !row.folded),
    folded: rows.filter((row) => row.folded).length,
  }
}
