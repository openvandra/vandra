const key = "vandra.lastNode";

// entryNode returns the paired entry Node while it remains in the roster, else
// the first surviving owner so settings and network views keep working after
// the original (e.g. genesis) Node is removed.
export function entryNode<T extends { entry: { key: string } }>(
  nodes: readonly T[],
  entryKey: string,
): T | undefined {
  return nodes.find((n) => n.entry.key === entryKey) ?? nodes[0];
}

export function lastNode(keys: string[], entry: string, stored: string | null): string {
  return stored && keys.includes(stored) ? stored : entry;
}

export function preferredNode(keys: string[], entry: string): string {
  try {
    return lastNode(keys, entry, localStorage.getItem(key));
  } catch {
    return entry;
  }
}

export function rememberNode(node: string): void {
  try {
    localStorage.setItem(key, node);
  } catch {
    // The choice still works for this page when storage is unavailable.
  }
}
