import type { AppConversation } from "@/components/agent-app/agent-app-sidebar";

// Visit children before their parents without spending a stack frame per level.
export function mapTree(
  roots: AppConversation[],
  transform: (row: AppConversation, children: AppConversation[]) => AppConversation,
): AppConversation[] {
  const rows = [...roots];
  for (const row of rows) {
    if (row.children) for (const child of row.children) rows.push(child);
  }
  const mapped = new Map<AppConversation, AppConversation>();
  const result = (row: AppConversation) => mapped.get(row)!;
  for (const row of rows.reverse())
    mapped.set(row, transform(row, row.children?.map(result) ?? []));
  return roots.map(result);
}

// Cache the nearest visible ancestor even for an entire archived chain.
// A cycle has no natural root, so retain the first visible member as one.
export function listedParents(listed: Set<string>, parentOf: (id: string) => string | undefined) {
  const nearest = new Map<string, string | undefined>();
  const parents = new Map<string, string>();
  for (const start of listed) {
    if (nearest.has(start)) continue;
    const path = new Set<string>();
    let id: string | undefined = start;
    while (id && !nearest.has(id) && !path.has(id)) {
      path.add(id);
      id = parentOf(id);
    }
    let ancestor = id ? nearest.get(id) : undefined;
    let root: string | undefined;
    if (id && path.has(id)) {
      let inCycle = false;
      for (const member of path) {
        inCycle ||= member === id;
        if (inCycle && listed.has(member)) {
          root = ancestor = member;
          break;
        }
      }
    }
    for (const member of [...path].reverse()) {
      if (listed.has(member)) {
        if (ancestor && member !== root) parents.set(member, ancestor);
        ancestor = member;
      }
      nearest.set(member, ancestor);
    }
  }
  return parents;
}
