import type { AgentOperation } from "@vandra/app";
import { operationsEnded } from "./updateAll.ts";

// Step is where a machine's own update is in "Update all":
// waiting: on the agent updates asked of it to end;
// ready: to be asked (with force, once confirmed);
// asking: asked, the answer not back;
// confirm: refused for running turns, until the person answers;
// done: asked and taken, or skipped; failed: refused otherwise.
type Step = "waiting" | "ready" | "asking" | "confirm" | "done" | "failed";

export interface PlanMachine {
  // entry is the Node this client reaches the others through.
  entry: boolean;
  // update says the machine's own release is to be installed.
  update: boolean;
  // waitFor are the agent operations asked of it, which its restart
  // would cut off.
  waitFor: string[];
  step: Step;
  force: boolean;
  error?: string;
}

// BulkUpdate is one "Update all": a queue of every machine it targets, by
// key. It lives as long as the page: a reload drops it, and since the
// entry Node is asked last, only once every other machine has been, what
// a reload drops was never asked of any Node, so nothing restarts out of
// order.
export type BulkUpdate = Record<string, PlanMachine>;

export function bulkUpdate(
  targets: { key: string; entry: boolean; update: boolean; waitFor: string[] }[],
): BulkUpdate {
  return Object.fromEntries(
    targets.map((t) => [
      t.key,
      {
        entry: t.entry,
        update: t.update,
        waitFor: t.waitFor,
        step: (t.waitFor.length > 0 ? "waiting" : t.update ? "ready" : "done") as Step,
        force: false,
      },
    ]),
  );
}

const unsettled = (m: PlanMachine) =>
  m.step === "waiting" || m.step === "ready" || m.step === "asking" || m.step === "confirm";

// advance moves on what the Node's operations allow, and says which
// machines to ask now, each marked asking so as to be asked once. The
// entry Node goes only once no other machine is unsettled, as its
// restart cuts the way to them.
export function advance(
  plan: BulkUpdate,
  ops: (key: string) => readonly AgentOperation[] | undefined,
): { plan: BulkUpdate; ask: { key: string; force: boolean }[] } {
  const next: BulkUpdate = { ...plan };
  for (const [key, m] of Object.entries(next)) {
    const seen = ops(key);
    if (m.step === "waiting" && seen && operationsEnded(m.waitFor, seen))
      next[key] = { ...m, step: m.update ? "ready" : "done" };
  }
  const othersSettled = Object.values(next).every((m) => m.entry || !unsettled(m));
  const ask: { key: string; force: boolean }[] = [];
  for (const [key, m] of Object.entries(next)) {
    if (m.step !== "ready" || (m.entry && !othersSettled)) continue;
    next[key] = { ...m, step: "asking" };
    ask.push({ key, force: m.force });
  }
  return { plan: next, ask };
}

// dropGone fails, with error, the machines not settled that are no longer
// listed: no confirmation can come for one, and the entry Node would wait
// on it for good. One asked is left until its answer comes, through the
// entry Node, which may still give it: settled before, the answer would
// land on a later plan's same machine. It returns plan itself when none
// is dropped.
export function dropGone(
  plan: BulkUpdate,
  listed: (key: string) => boolean,
  error: string,
): BulkUpdate {
  let next = plan;
  for (const [key, m] of Object.entries(plan)) {
    if (!unsettled(m) || m.step === "asking" || listed(key)) continue;
    if (next === plan) next = { ...plan };
    next[key] = { ...m, step: "failed", error };
  }
  return next;
}

// answered records how a machine's Node answered: taken, refused for
// running turns, or refused otherwise.
export function answered(
  plan: BulkUpdate,
  key: string,
  outcome: { kind: "taken" } | { kind: "running" } | { kind: "failed"; error: string },
): BulkUpdate {
  const m = plan[key];
  if (!m) return plan;
  const step: Step =
    outcome.kind === "taken" ? "done" : outcome.kind === "running" ? "confirm" : "failed";
  return {
    ...plan,
    [key]: { ...m, step, ...(outcome.kind === "failed" ? { error: outcome.error } : {}) },
  };
}

// confirming are the machines waiting for the person to say whether to
// update over running turns, every one so far.
export const confirming = (plan: BulkUpdate) =>
  Object.keys(plan).filter((key) => plan[key]!.step === "confirm");

// confirm asks those machines again, with force; skip leaves them be.
export function confirm(plan: BulkUpdate, keys: string[], go: boolean): BulkUpdate {
  const next = { ...plan };
  for (const key of keys) {
    const m = next[key];
    if (m?.step === "confirm") next[key] = { ...m, step: go ? "ready" : "done", force: go };
  }
  return next;
}

// underway says the plan has machines still to settle; with key, that
// machine.
export const underway = (plan: BulkUpdate, key?: string) =>
  key === undefined ? Object.values(plan).some(unsettled) : !!plan[key] && unsettled(plan[key]);

export function updateScope(vandra: number, agents: number) {
  const scope = !vandra
    ? "machine.updateAgents"
    : !agents
      ? "machine.updateVandra"
      : "machine.updateAll";
  return { count: vandra + agents, scope } as const;
}
