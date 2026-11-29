import { type AgentOperation, AgentPhase } from "@vandra/app";

const final = new Set([
  AgentPhase.SUCCEEDED,
  AgentPhase.FAILED,
  AgentPhase.CANCELED,
  AgentPhase.INTERRUPTED,
]);

// operationsEnded says whether every operation of ids has ended, as the
// Node's rows say: one not in them yet has not.
export function operationsEnded(ids: readonly string[], ops: readonly AgentOperation[]): boolean {
  return ids.every((id) => {
    const op = ops.find((o) => o.id === id);
    return op !== undefined && final.has(op.phase);
  });
}
