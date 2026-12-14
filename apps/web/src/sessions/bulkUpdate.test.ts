import { create } from "@bufbuild/protobuf";
import { AgentOperationSchema, AgentPhase } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { advance, answered, bulkUpdate, confirm, confirming, updateScope } from "./bulkUpdate.ts";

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
});

it("counts only the installations included in the update", () => {
  expect(updateScope(2, 0)).toEqual({ count: 2, scope: "machine.updateVandra" });
  expect(updateScope(0, 3)).toEqual({ count: 3, scope: "machine.updateAgents" });
  expect(updateScope(2, 3)).toEqual({ count: 5, scope: "machine.updateAll" });
});
