import { create } from "@bufbuild/protobuf";
import { AgentSchema, ProviderSchema, TurnViaSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { nameTurnVia } from "./turn-via.ts";

const catalog = {
  nodeResourceId: "node-resource-a",
  nodeName: "Synthetic A",
  machines: [{ node: "node-resource-b", name: "Synthetic B" }],
  agents: [create(AgentSchema, { id: "other", name: "Local agent" })],
  providers: [create(ProviderSchema, { id: "provider", name: "Local provider" })],
};

test("turn origin resolves resource IDs without leaking another Node's catalog", () => {
  const via = create(TurnViaSchema, {
    node: "node-resource-a",
    agent: "other",
    provider: "provider",
  });
  expect(nameTurnVia(via, "other", catalog)).toBeUndefined();
  expect(nameTurnVia(via, "original", catalog)).toMatchObject({
    short: "Local agent",
    full: "Synthetic A · Local agent · Local provider",
  });
  via.node = "node-resource-b";
  expect(nameTurnVia(via, "original", catalog)).toMatchObject({
    short: "Synthetic B · other",
    full: "Synthetic B · other",
  });
  expect(nameTurnVia(via, "original", { ...catalog, machines: [] })?.short).toBe(
    "Another machine · other",
  );
});
