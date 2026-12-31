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
import { type AssistantData, assistantRows } from "./assistant-install.ts";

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
