import { create } from "@bufbuild/protobuf";
import {
  AgentConfigSchema,
  AgentInstallationsSchema,
  AgentOperationSchema,
  AgentPhase,
  AgentRecipeSchema,
  InstallMethod,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { type AssistantData, assistantRows, customAssistant } from "./assistant-install.ts";

function machine(): AssistantData {
  return {
    catalog: [
      create(AgentRecipeSchema, { id: "sample", methods: [{ method: InstallMethod.NPM }] }),
    ],
    configs: [
      create(AgentConfigSchema, {
        id: "local",
        revision: 3n,
        source: { case: "recipe", value: "sample" },
      }),
    ],
    installations: new Map(),
    operations: [],
    agents: [],
  };
}

test("removed recipes reclaim their own ID and require a supported method to install", () => {
  const data = machine();
  data.configs[0]!.removed = true;
  expect(assistantRows(data).map((row) => [row.id, row.action])).toEqual([["local", "add"]]);
  data.configs[0]!.removed = false;
  expect(assistantRows(data)[0]?.action).toBe("action");
  data.catalog[0]!.methods = [];
  expect(assistantRows(data)[0]?.action).toBeUndefined();
});

test("only the selected installation can update and a running operation blocks another write", () => {
  const data = machine();
  data.configs[0]!.installation = "second";
  data.installations.set(
    "local",
    create(AgentInstallationsSchema, {
      candidates: [
        { id: "first" },
        { id: "second", version: "1", latest: { version: "2", newer: true }, updatable: true },
      ],
    }),
  );
  expect(assistantRows(data)[0]?.version).toBe("1 → 2");
  expect(assistantRows(data)[0]?.action).toBe("update");
  data.operations.push(
    create(AgentOperationSchema, { agent: "local", phase: AgentPhase.RUNNING, revision: 2n }),
  );
  expect(assistantRows(data)[0]?.action).toBeUndefined();
});

test("a custom executable never takes a catalog action even with the same ID", () => {
  const data = machine();
  data.configs[0]!.id = "sample";
  data.configs[0]!.source = create(AgentConfigSchema, {
    source: { case: "custom", value: { executable: "/opt/sample" } },
  }).source;
  expect(assistantRows(data).map((row) => [row.id, row.action])).toEqual([
    ["sample", undefined],
    ["sample-2", "add"],
  ]);
});

test("only retry a matching permission failure with a supported user prefix", () => {
  const data = machine();
  const method = data.catalog[0]!.methods[0]!;
  method.userPrefix = true;
  expect(assistantRows(data)[0]?.userPrefix).toBe(false);
  const failure = create(AgentOperationSchema, {
    agent: "local",
    revision: 3n,
    method: InstallMethod.NPM,
    phase: AgentPhase.FAILED,
    endedMs: 1n,
    error: { code: "prefix_not_writable" },
  });
  data.operations.push(failure);
  expect(assistantRows(data)[0]?.userPrefix).toBe(true);
  failure.revision = 2n;
  expect(assistantRows(data)[0]?.userPrefix).toBe(false);
  failure.revision = 3n;
  method.userPrefix = false;
  expect(assistantRows(data)[0]?.userPrefix).toBe(false);
});

test("AGY uses an explicit backend independent of ID and keeps paths with spaces intact", () => {
  const path = "/opt/Agent Tools/vandra-agy-plugin";
  for (const backend of ["herdr", "rex"] as const) {
    const config = customAssistant("work", path, backend);
    expect(config.source.value).toEqual({ executable: path, args: [`--backend=${backend}`] });
  }
  expect(customAssistant("agy-rex", path, "custom").source.value.args).toEqual([]);
});
