import { create } from "@bufbuild/protobuf";
import { AgentSchema, ProviderKind, ProviderSchema } from "@vandra/app";
import { expect, it } from "vitest";
import { choiceLabel } from "./choiceLabel.ts";

const agent = create(AgentSchema, {
  id: "claude",
  name: "Claude",
  models: [{ id: "opus", name: "Opus" }],
});
const choice = { provider: "aaaaaaaaaaaaaaaaaaaaaaaaaa", model: "", effort: "" };

it("names a removed provider without exposing its identifier", () => {
  expect(choiceLabel(agent, [], choice)).toBe("Unknown provider · Default");
  expect(choiceLabel(agent, [], { ...choice, model: "opus" })).toBe("Unknown provider · Opus");
});

it("keeps the saved bridge name when its machine is absent", () => {
  const bridge = create(ProviderSchema, {
    id: choice.provider,
    kind: ProviderKind.BRIDGE,
    name: "Studio · Claude",
  });
  expect(choiceLabel(agent, [bridge], choice)).toBe("Studio · Claude · Default");
});
