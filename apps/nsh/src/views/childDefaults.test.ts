import { create } from "@bufbuild/protobuf";
import { ChildDefaultsSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import {
  withAgentEffort,
  withAgentModel,
  withDefaultAgent,
  withoutAgentDefault,
} from "./childDefaults.ts";

test("changing one agent default preserves other rows and clears only unset fields", () => {
  const held = create(ChildDefaultsSchema, {
    agent: "sample",
    agents: [
      { agent: "sample", model: { provider: "acme", model: "model" }, effort: "high" },
      { agent: "other", effort: "low" },
    ],
  });
  expect(withDefaultAgent(held, "").agents?.length).toBe(2);
  expect(withoutAgentDefault(held, "sample").agents?.map((row) => row.agent)).toEqual(["other"]);
  const cleared = withAgentModel(held, "sample", undefined);
  const rows = cleared.agents!;
  expect(rows.find((row) => row.agent === "sample")?.effort).toBe("high");
  expect(rows.find((row) => row.agent === "sample")?.model).toBe(undefined);
  const next = create(ChildDefaultsSchema, cleared);
  expect(withAgentEffort(next, "sample", "").agents?.map((row) => row.agent)).toEqual(["other"]);
});
