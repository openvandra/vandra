import { type FileChange, FileChangeKind } from "@vandra/app";
import type { AgentTurnPart } from "agentui/native";
import { unifiedDiff } from "../shared/diff.ts";

export type EditChange = {
  id: string;
  kind: "write" | "edit";
  path: string;
  diff?: string;
  truncated: boolean;
};
const diffs = new WeakMap<FileChange, string>();
function cachedDiff(change: FileChange) {
  const old = diffs.get(change);
  if (old !== undefined) return old;
  const value = unifiedDiff(change);
  diffs.set(change, value);
  return value;
}

export const editPartId = (id: string, index: number) => (index ? `${id}:${index}` : id);

export function editChanges(id: string, changes: readonly FileChange[]): EditChange[] {
  return changes.map((change, index) => ({
    id: editPartId(id, index),
    kind: change.kind === FileChangeKind.ADD ? "write" : "edit",
    path: change.movePath || change.path,
    ...(change.diff ? { diff: cachedDiff(change) } : {}),
    truncated: change.diffTruncated,
  }));
}

export function editToolParts(
  base: AgentTurnPart,
  changes: readonly EditChange[],
): AgentTurnPart[] {
  const { output: _output, outputTruncated: _truncated, slots: _slots, ...edit } = base;
  if (!changes.length) return [{ ...edit, kind: "edit" }];
  return changes.map((change) => ({
    ...edit,
    id: change.id,
    kind: change.kind,
    path: change.path,
    description: undefined,
    diff: change.diff,
  }));
}
