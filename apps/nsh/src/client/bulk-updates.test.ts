import { create, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { AgentOperationSchema, AgentPhase, UpdateSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { answering } from "../fixture-remote.ts";
import type { AssistantData } from "./assistant-install.ts";
import { agentResult, UpdateMachine, updateMachines } from "./bulk-updates.ts";
import { NetworkSettingsClient } from "./network-settings.ts";

test("an accepted update waits for every matching terminal operation", () => {
  const data: AssistantData = {
    catalog: [],
    configs: [],
    agents: [],
    installations: new Map(),
    operations: [],
  };
  const ids = ["first", "second"];
  data.operations.push(create(AgentOperationSchema, { id: "first", phase: AgentPhase.SUCCEEDED }));
  expect(agentResult(data, ids)).toBeUndefined();
  const second = create(AgentOperationSchema, {
    id: "second",
    agent: "sample",
    phase: AgentPhase.RUNNING,
  });
  data.operations.push(second);
  expect(agentResult(data, ids)).toBeUndefined();
  second.phase = AgentPhase.INTERRUPTED;
  expect(agentResult(data, ids)?.error).toBe("sample");
  second.phase = AgentPhase.SUCCEEDED;
  expect(agentResult(data, ids)?.error).toBe("");
});

function machine(key: string, sent: string[]) {
  const remote = {
    state: "connected",
    mirror: () => ({ synced: true, rows: () => [], close() {} }),
    ...answering(async (name) => {
      sent.push(`${key}:${name}`);
      return toBinary(UpdateSchema, create(UpdateSchema, { available: "2.0.0" }));
    }),
  } as unknown as Remote;
  return new UpdateMachine(remote, new NetworkSettingsClient(), key, false, () => {});
}

test("check all refreshes both catalogs and installs the entry last, skipping refused offers", async () => {
  const sent: string[] = [];
  const machines = new Map(["entry", "peer", "refused"].map((key) => [key, machine(key, sent)]));
  try {
    for (const target of machines.values()) await target.check();
    expect(sent.filter((name) => name.endsWith("agent.refresh")).length).toBe(3);
    machines.get("refused")!.manager.snapshot.update!.availableRefused = true;
    sent.length = 0;
    await updateMachines(machines, "entry");
    expect(sent).toEqual(["peer:node.installUpdate", "entry:node.installUpdate"]);
  } finally {
    for (const target of machines.values()) target.close();
  }
});

test("closing a machine during a batch cancels its deferred install", async () => {
  const sent: string[] = [];
  const target = machine("peer", sent);
  await target.check();
  sent.length = 0;
  const batch = updateMachines(new Map([["peer", target]]), "peer");
  target.close();
  await batch;
  expect(sent).toEqual([]);
});
