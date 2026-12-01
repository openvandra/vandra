type SortRow = {
  kind: "project" | "conversation"
  list: string
  id: string
  beyond?: boolean
}

// The active row remains a candidate so picking it up alone is a no-op.
export const fits = (active: SortRow, target: SortRow | undefined) =>
  target !== undefined &&
  target.kind === active.kind &&
  target.list === active.list &&
  (target.id === active.id || !target.beyond)

// Let the dragged centre reach every row, even when their heights differ.
export function centerReach(
  own: { top: number; bottom: number },
  rows: { top: number; bottom: number }[]
) {
  const center = (own.top + own.bottom) / 2
  return {
    up: Math.min(...rows.map((row) => row.top)) - center,
    down: Math.max(...rows.map((row) => row.bottom)) - center,
  }
}

export function nextCenter(current: number, centers: number[], direction: -1 | 1) {
  return centers
    .filter((center) => (center - current) * direction > 1)
    .sort((a, b) => Math.abs(a - current) - Math.abs(b - current))[0]
}
