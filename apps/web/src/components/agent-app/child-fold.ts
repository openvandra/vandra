import type { ConversationStatus } from "./conversation-status"

export type ChildSummary = {
  total: number
  running: number
  current: boolean
  attention: "waiting" | "error" | undefined
}

type Child = {
  id: string
  status?: ConversationStatus
  running?: boolean
  summary?: ChildSummary
  inline?: boolean
}

// Summaries are built bottom up. A folded row never scans grandchildren.
export function childSummary(children: Child[], current?: string): ChildSummary {
  const summary: ChildSummary = {
    total: 0, running: 0, current: false, attention: undefined,
  }
  for (const child of children) {
    summary.current ||= child.id === current || !!child.summary?.current
    if (child.inline) continue
    summary.total += 1 + (child.summary?.total ?? 0)
    summary.running += Number(child.running ?? child.status === "running") + (child.summary?.running ?? 0)
    if (child.status === "waiting" || child.summary?.attention === "waiting")
      summary.attention = "waiting"
    else if (child.status === "error" || child.summary?.attention === "error")
      summary.attention ??= "error"
  }
  return summary
}

export function childFold<T extends Child>(children: T[], open: boolean, current?: string) {
  // Navigation reveals the selected path without changing the saved choice.
  return open ? children : children.filter(
    (child) => child.inline || child.id === current || child.summary?.current
  )
}
