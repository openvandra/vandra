import type { Item, Request } from "@vandra/app";
import { indexTranscript, type TranscriptIndex, type TurnRow, turns } from "../client/turns.ts";
import { type PlanStep, plans } from "./plan.ts";

export type ProjectedRow = {
  row: TurnRow;
  startedAt?: number;
  index: TranscriptIndex;
  projectedPlans: Map<string, PlanStep[]>;
};

export function needsPendingTurn(
  running: boolean,
  last: TurnRow | undefined,
  requests: readonly Request[],
): boolean {
  return running && !requests.some((request) => !request.answer) && (!last || !!last.user);
}

export function projectRows(
  items: readonly Item[],
  requests: readonly Request[],
  previous: ReadonlyMap<string, ProjectedRow>,
): ProjectedRow[] {
  const index = indexTranscript(items, requests);
  const allPlans = plans(items);
  let startedAt: number | undefined;
  return turns(items).map((row) => {
    if (row.user) startedAt = Number(row.user.atMs) || undefined;
    else if (row.items[0]?.kind.case === "compaction") startedAt = undefined;
    const rowStartedAt = row.user ? undefined : startedAt;
    const local: TranscriptIndex = { results: new Map(), calls: new Set(), waiting: new Set() };
    const projectedPlans = new Map<string, PlanStep[]>();
    const lastPlan = row.items.findLast((item) => item.kind.case === "plan");
    for (const item of row.items) {
      if (item === lastPlan) projectedPlans.set(item.id, allPlans.get(item.id) ?? []);
      if (item.kind.case !== "toolCall" && item.kind.case !== "toolResult") continue;
      const id = item.kind.value.callId;
      const result = index.results.get(id);
      if (result) local.results.set(id, result);
      if (index.calls.has(id)) local.calls.add(id);
      if (index.waiting.has(id)) local.waiting.add(id);
    }
    const old = previous.get(row.id);
    if (
      old &&
      old.startedAt === rowStartedAt &&
      old.row.user === row.user &&
      old.row.items.length === row.items.length &&
      old.row.items.every((item, i) => item === row.items[i]) &&
      sameIndex(old.index, local) &&
      samePlans(old.projectedPlans, projectedPlans)
    )
      return old;
    return { row, startedAt: rowStartedAt, index: local, projectedPlans };
  });
}
function sameIndex(a: TranscriptIndex, b: TranscriptIndex): boolean {
  return (
    a.results.size === b.results.size &&
    a.calls.size === b.calls.size &&
    a.waiting.size === b.waiting.size &&
    [...a.results].every(([id, value]) => b.results.get(id) === value) &&
    [...a.calls].every((id) => b.calls.has(id)) &&
    [...a.waiting].every((id) => b.waiting.has(id))
  );
}
function samePlans(
  a: ReadonlyMap<string, PlanStep[]>,
  b: ReadonlyMap<string, PlanStep[]>,
): boolean {
  return (
    a.size === b.size &&
    [...a].every(([id, steps]) => {
      const other = b.get(id);
      return (
        other &&
        steps.length === other.length &&
        steps.every(
          (step, i) =>
            step.key === other[i]?.key &&
            step.id === other[i]?.id &&
            step.text === other[i]?.text &&
            step.status === other[i]?.status,
        )
      );
    })
  );
}
