import type { DraftChoices } from "./draftChoices.ts";

const key = (node: string) => `vandra.draftPick.${node}`;
const fields = ["agent", "provider", "model", "effort", "permission"] as const;

export type DraftPick = { pick: Partial<DraftChoices>; ms: number };

// readDraftPick is what a draft on node last picked, and when.
export function readDraftPick(node: string): DraftPick {
  try {
    const value: unknown = JSON.parse(localStorage.getItem(key(node)) ?? "null");
    if (!value || typeof value !== "object" || !("ms" in value) || typeof value.ms !== "number")
      return { pick: {}, ms: 0 };
    const pick: Partial<DraftChoices> = {};
    for (const f of fields) {
      const v = (value as Record<string, unknown>)[f];
      if (typeof v === "string") pick[f] = v;
    }
    return { pick, ms: value.ms };
  } catch {
    return { pick: {}, ms: 0 };
  }
}

export function rememberDraftPick(node: string, pick: Partial<DraftChoices>): DraftPick {
  const ms = Date.now();
  try {
    localStorage.setItem(key(node), JSON.stringify({ ...pick, ms }));
  } catch {
    // Picking still works for this page when storage is unavailable.
  }
  return { pick, ms };
}
