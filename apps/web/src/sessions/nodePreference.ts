const key = "vandra.lastNode";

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
