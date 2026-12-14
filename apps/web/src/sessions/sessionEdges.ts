// Both endpoints are Node-scoped. Only ownership affects tree placement.
export type SessionEdge = {
  type: "parent" | "depends_on";
  from: string;
  to: string;
};

export function sessionParents(edges: SessionEdge[]) {
  const parents = new Map<string, string>();
  for (const edge of edges) {
    if (edge.type === "parent") parents.set(edge.from, edge.to);
  }
  return parents;
}
