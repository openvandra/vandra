import { agentTurnFolds } from "@/components/agent-turn";
import { parts } from "./TurnView.tsx";
import type { Row } from "./turns.ts";

const noAsks: ReadonlySet<string> = new Set();

// callPlace is where a tool call shows in rows: the id of its turn's row,
// its own part's, and the keys of the folds to open to show it, its own
// details last.
export function callPlace(
  rows: Row[],
  call: string,
): { row: string; part: string; folds: string[] } | undefined {
  for (const row of rows) {
    if (row.kind !== "turn") continue;
    const entry = row.entries.find((e) => e.kind === "tool" && e.callId === call);
    if (!entry) continue;
    const ended = row.state === "stopped" || row.state === "error";
    const turn = {
      id: row.id,
      status: row.state,
      parts: parts(row.entries, row.state === "running", ended, noAsks),
    };
    return { row: row.id, part: entry.id, folds: [...agentTurnFolds(turn, entry.id), entry.id] };
  }
  return undefined;
}
