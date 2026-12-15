import { create } from "@bufbuild/protobuf";
import { AgentOperationSchema, AgentPhase } from "@vandra/app";
import { describe, expect, it } from "vitest";
import {
  advance,
  answered,
  bulkUpdate,
  confirm,
  confirming,
  dropGone,
  underway,
  updateScope,
} from "./bulkUpdate.ts";

const op = (id: string, phase: AgentPhase) => create(AgentOperationSchema, { id, phase });

describe("bulkUpdate", () => {
  it("keeps every confirmation pending as later machines are asked", () => {
    let plan = bulkUpdate([
      { key: "a", entry: false, update: true, waitFor: [] },
      { key: "b", entry: false, update: true, waitFor: ["op"] },
    ]);
    let running = [op("op", AgentPhase.RUNNING)];
    let step = advance(plan, () => running);
    expect(step.ask).toEqual([{ key: "a", force: false }]);
    plan = answered(step.plan, "a", { kind: "running" });
    running = [op("op", AgentPhase.SUCCEEDED)];
    step = advance(plan, () => running);
    expect(step.ask).toEqual([{ key: "b", force: false }]);
    plan = answered(step.plan, "b", { kind: "running" });
    expect(confirming(plan)).toEqual(["a", "b"]);
    step = advance(confirm(plan, ["a", "b"], true), () => running);
    expect(step.ask).toEqual([
      { key: "a", force: true },
      { key: "b", force: true },
    ]);
  });

  it("asks the entry Node last, once every other was asked and answered", () => {
    let plan = bulkUpdate([
      { key: "entry", entry: true, update: true, waitFor: [] },
      { key: "remote", entry: false, update: true, waitFor: ["op"] },
    ]);
    let ops = [op("op", AgentPhase.RUNNING)];
    let step = advance(plan, () => ops);
    // The remote's agent update runs: the entry, with nothing to wait
    // for of its own, still waits.
    expect(step.ask).toEqual([]);
    ops = [op("op", AgentPhase.FAILED)];
    step = advance(step.plan, () => ops);
    expect(step.ask).toEqual([{ key: "remote", force: false }]);
    // Asked, not answered; then needing a confirmation: the entry waits.
    expect(advance(step.plan, () => ops).ask).toEqual([]);
    plan = answered(step.plan, "remote", { kind: "running" });
    expect(advance(plan, () => ops).ask).toEqual([]);
    plan = confirm(plan, ["remote"], false);
    expect(advance(plan, () => ops).ask).toEqual([{ key: "entry", force: false }]);
  });

  it("waits for a machine's operations until its Node has told them", () => {
    const plan = bulkUpdate([{ key: "a", entry: false, update: true, waitFor: ["op"] }]);
    expect(advance(plan, () => undefined).ask).toEqual([]);
  });

  it("fails a machine removed while it waits to be confirmed, and lets the entry go", () => {
    const ended = () => [];
    let plan = bulkUpdate([
      { key: "a", entry: false, update: true, waitFor: [] },
      { key: "b", entry: false, update: true, waitFor: [] },
      { key: "entry", entry: true, update: true, waitFor: [] },
    ]);
    plan = advance(plan, ended).plan;
    plan = answered(plan, "a", { kind: "running" });
    plan = answered(plan, "b", { kind: "running" });
    expect(dropGone(plan, () => true, "gone")).toBe(plan);
    // One of two removed: the other still waits for the person.
    let listed = new Set(["b", "entry"]);
    plan = dropGone(plan, (k) => listed.has(k), "gone");
    expect(plan.a).toMatchObject({ step: "failed", error: "gone" });
    expect(confirming(plan)).toEqual(["b"]);
    expect(advance(plan, ended).ask).toEqual([]);
    // The last one to confirm removed too: nothing is left to ask about,
    // and the entry Node is asked.
    listed = new Set(["entry"]);
    plan = dropGone(plan, (k) => listed.has(k), "gone");
    expect(confirming(plan)).toEqual([]);
    expect(underway(plan, "b")).toBe(false);
    expect(advance(plan, ended).ask).toEqual([{ key: "entry", force: false }]);
  });

  it("keeps a machine removed while its update is asked until the answer comes", () => {
    let plan = bulkUpdate([{ key: "a", entry: false, update: true, waitFor: [] }]);
    plan = advance(plan, () => []).plan;
    expect(plan.a?.step).toBe("asking");
    // Removed in flight: the batch stays under way, so no second one for
    // the same machine can start and take the first one's answer.
    plan = dropGone(plan, () => false, "gone");
    expect(plan.a?.step).toBe("asking");
    expect(underway(plan)).toBe(true);
    // The answer comes while it is still gone: a confirmation it cannot
    // get is dropped then.
    plan = dropGone(answered(plan, "a", { kind: "running" }), () => false, "gone");
    expect(plan.a).toMatchObject({ step: "failed", error: "gone" });
    expect(underway(plan)).toBe(false);
  });
});

it("counts only the installations included in the update", () => {
  expect(updateScope(2, 0)).toEqual({ count: 2, scope: "machine.updateVandra" });
  expect(updateScope(0, 3)).toEqual({ count: 3, scope: "machine.updateAgents" });
  expect(updateScope(2, 3)).toEqual({ count: 5, scope: "machine.updateAll" });
});
