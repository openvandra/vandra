import { type Item, type Request, ToolKind } from "@vandra/app";
import { indexTranscript, type TranscriptIndex, type TurnRow, turns } from "../client/turns.ts";
import { editPartId } from "./editChanges.ts";
import { type PlanStep, plans } from "./plan.ts";

export type ProjectedRow = {
  row: TurnRow;
  partOwners?: Map<string, string>;
  startedAt?: number;
  index: TranscriptIndex;
  projectedPlans: Map<string, PlanStep[]>;
};

export function needsPendingTurn(
  running: boolean,
  last: TurnRow | undefined,
  requests: readonly Request[],
  ended = false,
): boolean {
  return running && !requests.some((request) => !request.answer) && (!last || !!last.user || ended);
}

export function projectRows(
  items: readonly Item[],
  requests: readonly Request[],
  previous: ReadonlyMap<string, ProjectedRow>,
  starts?: ReadonlySet<string>,
): ProjectedRow[] {
  const index = indexTranscript(items, requests);
  const allPlans = plans(items);
  let startedAt: number | undefined;
  return turns(items, starts).map((row) => {
    if (row.user) startedAt = Number(row.user.atMs) || undefined;
    else if (row.items[0]?.kind.case === "compaction" || starts?.has(row.id)) startedAt = undefined;
    const rowStartedAt = row.user ? undefined : startedAt;
    const local: TranscriptIndex = { results: new Map(), calls: new Set(), waiting: new Set() };
    const projectedPlans = new Map<string, PlanStep[]>();
    const lastPlan = row.items.findLast((item) => item.kind.case === "plan");
    let partOwners: Map<string, string> | undefined;
    for (const item of row.items) {
      if (item === lastPlan) projectedPlans.set(item.id, allPlans.get(item.id) ?? []);
      if (item.kind.case !== "toolCall" && item.kind.case !== "toolResult") continue;
      // A tool id can itself contain colons. Index split file parts while
      // projecting tools, so recording a scroll never has to scan a turn.
      if (item.kind.case === "toolCall" && item.kind.value.kind === ToolKind.EDIT) {
        for (let i = 1; i < item.kind.value.changes.length; i++) {
          partOwners ??= new Map();
          partOwners.set(editPartId(item.id, i), item.id);
        }
      }
      const id = item.kind.value.callId;
      const result = index.results.get(id);
      if (result) local.results.set(id, result);
      if (index.calls.has(id)) local.calls.add(id);
      if (index.waiting.has(id)) local.waiting.add(id);
    }
    // Loading the start of a partial reply must not rename the row being
    // read. Only reuse a key from this group, after all turn boundaries.
    if (!row.user && !previous.has(row.id) && row.items.length > 1) {
      const retained = row.items.find((item) => previous.has(item.id));
      if (retained) row.id = retained.id;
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
    return { row, startedAt: rowStartedAt, index: local, projectedPlans, partOwners };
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
