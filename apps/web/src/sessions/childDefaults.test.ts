import { create } from "@bufbuild/protobuf";
import { AgentSchema, ChildDefaultsSchema, ProviderKind, ProviderSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import {
  factOf,
  formOf,
  initOf,
  levelsOf,
  networkChoices,
  withModel,
  withRow,
} from "./childDefaults.ts";

const codex = create(AgentSchema, {
  id: "codex",
  name: "codex",
  models: [
    { id: "", name: "Default" },
    {
      id: "astra",
      name: "gpt-6-astra",
      efforts: [
        { id: "low", name: "Low" },
        { id: "high", name: "High" },
      ],
    },
    { id: "mini", name: "mini", efforts: [{ id: "minimal", name: "Minimal" }] },
  ],
});
const agy = create(AgentSchema, { id: "agy", name: "agy", models: [{ id: "", name: "Default" }] });

const network = formOf(
  create(ChildDefaultsSchema, {
    agent: "codex",
    agents: [{ agent: "codex", model: { provider: "", model: "astra" }, effort: "high" }],
  }),
);

describe("child defaults", () => {
  it("sends only the rows that set something", () => {
    const form = withRow(withRow(network, "agy", { effort: "" }), "codex", { effort: "" });
    expect(initOf(form)).toEqual({ agent: "codex", agents: [] });
  });

  it("says what a project's started sessions run on, and how much it sets", () => {
    const none = formOf(undefined);
    expect(factOf(none, network, [codex, agy], [])).toMatchObject({
      agent: "codex",
      model: "gpt-6-astra",
      effort: "High",
      network: true,
      custom: 0,
    });
    // The project's effort over the Network's model; another agent's row
    // counts as custom.
    const project = withRow(withRow(none, "codex", { effort: "low" }), "agy", {
      model: { provider: "", model: "" },
      effort: "",
    });
    expect(factOf(project, network, [codex, agy], [])).toMatchObject({
      model: "gpt-6-astra",
      effort: "Low",
      network: false,
      custom: 1,
    });
  });

  it("offers a chosen model's own efforts only, and with none chosen every one its agent has", () => {
    expect(levelsOf(codex, [], { provider: "", model: "astra" }).map((l) => l.value)).toEqual([
      "low",
      "high",
    ]);
    expect(levelsOf(codex, []).map((l) => l.value)).toEqual(["low", "high", "minimal"]);
    // A chosen model offers its own levels only, none if it has none.
    expect(levelsOf(codex, [], { provider: "", model: "" })).toEqual([]);
    expect(levelsOf(codex, [], { provider: "", model: "unlisted" })).toEqual([]);
    expect(levelsOf(agy, [])).toEqual([]);
  });

  it("drops an effort the newly chosen model does not offer", () => {
    const row = { model: { provider: "", model: "astra" }, effort: "high" };
    expect(withModel(codex, [], row, { provider: "", model: "mini" })).toEqual({
      model: { provider: "", model: "mini" },
      effort: "",
    });
    expect(withModel(codex, [], { effort: "low" }, { provider: "", model: "astra" }).effort).toBe(
      "low",
    );
  });

  it("excludes local agent accounts and bridges from shared child default providers", () => {
    const shared = create(ProviderSchema, { id: "shared", kind: ProviderKind.ENDPOINT });
    const bridge = create(ProviderSchema, { id: "br", kind: ProviderKind.BRIDGE });
    const localAcct = create(ProviderSchema, {
      id: "local-agy",
      kind: ProviderKind.AGENT_ACCOUNT,
      local: true,
      agent: "agy-acp",
    });
    const choices = networkChoices([{ agents: [codex], providers: [shared, bridge, localAcct] }]);
    expect(choices.providers.map((p) => p.id)).toEqual(["shared"]);
  });
});
