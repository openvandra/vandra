import type { AppConversation } from "@/components/agent-app/agent-app-sidebar";

// Both endpoints are Node-scoped. Edges point from a session to its owner
// or to one of its prerequisites.
export type SessionEdge = {
  type: "parent" | "depends_on";
  from: string;
  to: string;
};

export type Dependencies = Map<AppConversation, Set<AppConversation>>;

export function sessionRelations(edges: SessionEdge[], lists: AppConversation[][]) {
  const parents = new Map<string, string>();
  const dependencies: Dependencies = new Map();
  let visible: Map<string, AppConversation> | undefined;
  for (const edge of edges) {
    if (edge.type === "parent") {
      // Retain archived intermediates for the nearest listed ancestor.
      parents.set(edge.from, edge.to);
      continue;
    }
    visible ??= new Map(lists.flat().map((row) => [row.id, row]));
    const from = visible.get(edge.from);
    const to = visible.get(edge.to);
    if (!from || !to || from === to) continue;
    const targets = dependencies.get(from) ?? new Set<AppConversation>();
    targets.add(to);
    dependencies.set(from, targets);
  }
  return { parents, dependencies };
}
