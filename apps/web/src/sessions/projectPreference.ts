import type { ProjectRow } from "./projectsList.ts";

export type ProjectPick = { path: string; ms: number };

const key = (node: string) => `vandra.lastProject.${node}`;

export function readProjectPick(node: string): ProjectPick | undefined {
  try {
    const value: unknown = JSON.parse(localStorage.getItem(key(node)) ?? "null");
    if (
      value &&
      typeof value === "object" &&
      "path" in value &&
      typeof value.path === "string" &&
      "ms" in value &&
      typeof value.ms === "number" &&
      Number.isSafeInteger(value.ms) &&
      value.ms >= 0
    )
      return { path: value.path, ms: value.ms };
  } catch {
    return undefined;
  }
  return undefined;
}

// rememberProject keeps path as the project last chosen on node; "" for none.
export function rememberProject(node: string, path: string): void {
  try {
    localStorage.setItem(key(node), JSON.stringify({ path, ms: Date.now() }));
  } catch {
    // Picking a project still works when storage is unavailable.
  }
}

// rememberedProject is the project last chosen on node, among rows, while
// it is still there; null for none.
export function rememberedProject(rows: ProjectRow[], node: string): string | null {
  const path = readProjectPick(node)?.path;
  return rows.find((r) => r.node.key === node && r.path === path && !r.unavailable)?.path ?? null;
}
