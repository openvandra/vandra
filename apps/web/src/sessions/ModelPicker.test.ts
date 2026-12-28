import { create } from "@bufbuild/protobuf";
import {
  AgentSchema,
  AgentState,
  ProviderKind,
  ProviderModelMode,
  ProviderSchema,
} from "@vandra/app";
import { describe, expect, it } from "vitest";
import { t } from "../shared/messages.ts";
import { choiceLabel } from "./choiceLabel.ts";
import {
  agentGroups,
  customTarget,
  effortName,
  pickedId,
  pickerGroups,
  typedTarget,
} from "./ModelPicker.tsx";
import { effortFor } from "./modelChoice.ts";

const agent = create(AgentSchema, {
  id: "a",
  models: [
    { id: "", name: "Default", efforts: [{ id: "low", name: "Low" }] },
    { id: "big", name: "Big", efforts: [{ id: "high", name: "High" }] },
    { id: "plain", name: "" },
  ],
});

describe("model choice", () => {
  it("keeps an effort only for a model that has it", () => {
    expect(effortFor(agent.models[1], "high")).toBe("high");
    expect(effortFor(agent.models[0], "high")).toBe("");
    expect(effortFor(undefined, "high")).toBe("");
  });

  it("names the model and the effort chosen", () => {
    expect(choiceLabel(agent, [], { provider: "", model: "big", effort: "high" })).toBe(
      "Big · High",
    );
    expect(choiceLabel(agent, [], { provider: "", model: "", effort: "" })).toBe("Default");
    expect(choiceLabel(agent, [], { provider: "", model: "plain", effort: "" })).toBe("plain");
    expect(choiceLabel(agent, [], { provider: "", model: "gone", effort: "x" })).toBe("gone");
  });

  it("does not fall back to own models when a chosen provider is missing", () => {
    const own = create(AgentSchema, {
      id: "a",
      models: [
        {
          id: "",
          name: "Default",
          standsFor: "Big 2",
          defaultEffort: "low",
          efforts: [{ id: "low", name: "Low" }],
        },
        {
          id: "big",
          name: "Big 2",
          defaultEffort: "high",
          efforts: [
            { id: "low", name: "Low" },
            { id: "high", name: "High" },
          ],
        },
      ],
    });
    const missing = { provider: "deleted-provider", model: "big", effort: "high" };
    expect(effortName(own, [], missing)).toBe("");
    const label = choiceLabel(own, [], missing);
    expect(label).toBe(`${t("model.unknownProvider")} · ${own.models[1]!.name}`);
    expect(label).not.toContain(own.models[1]!.efforts[1]!.name);
    expect(pickedId(own, [], missing)).toBe("deleted-provider\u0000big");
  });

  it("uses the collapsed default row's effort consistently for its target model", () => {
    const own = create(AgentSchema, {
      id: "a",
      models: [
        {
          id: "",
          name: "Default",
          standsFor: "Big 2",
          defaultEffort: "low",
          efforts: [
            { id: "low", name: "Low" },
            { id: "high", name: "High" },
          ],
        },
        {
          id: "big",
          name: "Big 2",
          defaultEffort: "high",
          efforts: [
            { id: "low", name: "Low" },
            { id: "high", name: "High" },
          ],
        },
      ],
    });
    expect(effortName(own, [], { provider: "", model: "big", effort: "" })).toBe(
      own.models[0]!.efforts[0]!.name,
    );
  });
});

describe("picker groups", () => {
  it("lists the agent's models, each provider's, and a model named by the user", () => {
    const providers = [
      create(ProviderSchema, {
        id: "r",
        name: "Relay",
        modelMode: ProviderModelMode.PICKED,
        models: { "anthropic.messages": { ids: ["kimi-k2"] } },
      }),
    ];
    const groups = pickerGroups(agent, providers, { provider: "r", model: "glm-5", effort: "" });
    expect(
      groups.map((g) => [
        g.label,
        g.models.map((m) => [m.label, m.efforts?.filter((e) => e.value).length ?? 0]),
      ]),
    ).toEqual([
      [
        "a's own configuration",
        [
          ["Default", 1],
          ["Big", 1],
          ["plain", 0],
        ],
      ],
      [
        "Relay",
        [
          ["glm-5", 0],
          ["kimi-k2", 0],
        ],
      ],
    ]);
    // Ids keep a provider's model apart from the agent's of the same name.
    expect(new Set(groups.flatMap((g) => g.models.map((m) => m.id))).size).toBe(5);
  });

  it("can select the lowest effort separately from an unspecified default", () => {
    const own = create(AgentSchema, {
      models: [{ id: "neon", efforts: [{ id: "low" }, { id: "medium" }, { id: "high" }] }],
    });
    const [group] = pickerGroups(own, [], { provider: "", model: "neon", effort: "" });
    const row = group?.models[0];
    expect(row?.defaultEffort).toBe("");
    expect(row?.efforts?.map((e) => e.value)).toEqual(["", "low", "medium", "high"]);
  });

  it("shows the default as the model it stands for, marked", () => {
    const own = create(AgentSchema, {
      id: "a",
      models: [
        {
          id: "",
          name: "Default",
          standsFor: "Big 2",
          defaultEffort: "low",
          efforts: [{ id: "low" }],
        },
        { id: "big", name: "Big 2", description: "For hard work", price: "$4/$20 per Mtok" },
        { id: "small", name: "Small 1", description: "For quick answers" },
        { id: "long", name: "Long 1", price: "$1/$5 per Mtok ($2/$10 for prompts over 100k)" },
      ],
    });
    const [group] = pickerGroups(own, [], { provider: "", model: "", effort: "" });
    expect(group?.models.map((m) => [m.label, m.detail, m.defaultEffort])).toEqual([
      ["Big 2", "$4/$20 per Mtok", "low"],
      ["Small 1", "For quick answers", undefined],
      ["Long 1", "$1/$5 per Mtok", undefined],
    ]);
    // Picking the row picks the default; the model itself chosen shows there.
    const row = group?.models[0]?.id;
    expect(pickedId(own, [], { provider: "", model: "", effort: "" })).toBe(row);
    expect(pickedId(own, [], { provider: "", model: "big", effort: "" })).toBe(row);
    expect(pickedId(own, [], { provider: "", model: "small", effort: "" })).not.toBe(row);
  });

  it("leaves out a signed-out agent's own configuration unless it is chosen", () => {
    const out = create(AgentSchema, { ...agent, state: AgentState.SIGNED_OUT });
    const relay = create(ProviderSchema, { id: "r", name: "Relay" });
    const on = (provider: string) =>
      pickerGroups(out, [relay], { provider, model: "", effort: "" }).map((g) => g.id);
    expect(on("r")).toEqual(["r"]);
    expect(on("")).toEqual(["own", "r"]);
    expect(pickerGroups(out, [], { provider: "x", model: "", effort: "" })).toHaveLength(1);
  });

  it("leaves out the choices of an own configuration turned off", () => {
    const off = create(AgentSchema, { ...agent, ownOff: true });
    const relay = create(ProviderSchema, { id: "r", name: "Relay" });
    const on = (provider: string) =>
      pickerGroups(off, [relay], { provider, model: "", effort: "" }).map((g) => g.id);
    expect(on("r")).toEqual(["r"]);
    expect(on("")).toEqual(["r"]);
  });

  it("keeps a default row when what it stands for is not listed", () => {
    const own = create(AgentSchema, {
      id: "a",
      models: [
        { id: "", name: "Default", standsFor: "Gone" },
        { id: "big", name: "Big 2" },
      ],
    });
    const [group] = pickerGroups(own, [], { provider: "", model: "", effort: "" });
    expect(group?.models.map((m) => m.label)).toEqual(["Default · Gone", "Big 2"]);
  });

  it("locks account switching for started local-account sessions while keeping same-account models", () => {
    const agy = create(AgentSchema, {
      id: "agy-acp",
      name: "Antigravity",
      agentAccounts: true,
      models: [{ id: "def-1", name: "Def 1" }],
    });
    const acctA = create(ProviderSchema, {
      id: "acct-a",
      name: "Acct A",
      kind: ProviderKind.AGENT_ACCOUNT,
      local: true,
      agent: "agy-acp",
      state: AgentState.READY,
      accountModels: [
        { id: "m-a1", name: "A1" },
        { id: "m-a2", name: "A2" },
      ],
    });
    const acctB = create(ProviderSchema, {
      id: "acct-b",
      name: "Acct B",
      kind: ProviderKind.AGENT_ACCOUNT,
      local: true,
      agent: "agy-acp",
      state: AgentState.READY,
      accountModels: [{ id: "m-b1", name: "B1" }],
    });
    const signedOut = create(ProviderSchema, {
      id: "acct-out",
      name: "Signed Out",
      kind: ProviderKind.AGENT_ACCOUNT,
      local: true,
      agent: "agy-acp",
      state: AgentState.SIGNED_OUT,
    });

    // Draft (unlocked): shows own + ready accounts, hides signed-out account.
    const unlocked = pickerGroups(
      agy,
      [acctA, acctB, signedOut],
      { provider: "acct-a", model: "m-a1", effort: "" },
      undefined,
      false,
    );
    expect(unlocked.map((g) => g.id)).toEqual(["own", "acct-a", "acct-b"]);

    // Started (locked on acct-a): only acct-a remains, with all its models selectable.
    const lockedAcct = pickerGroups(
      agy,
      [acctA, acctB, signedOut],
      { provider: "acct-a", model: "m-a1", effort: "" },
      undefined,
      true,
    );
    expect(lockedAcct.map((g) => g.id)).toEqual(["acct-a"]);
    expect(lockedAcct[0]!.models.map((m) => m.label)).toEqual(["A1", "A2"]);

    // Started (locked on default): only own remains.
    const lockedOwn = pickerGroups(
      agy,
      [acctA, acctB],
      { provider: "", model: "def-1", effort: "" },
      undefined,
      true,
    );
    expect(lockedOwn.map((g) => g.id)).toEqual(["own"]);

    // Started with agentAccountSwitch enabled (unlocked): lists own and ready same-agent accounts.
    const switchable = create(AgentSchema, { ...agy, agentAccountSwitch: true });
    const unlockedStarted = pickerGroups(
      switchable,
      [acctA, acctB, signedOut],
      { provider: "acct-a", model: "m-a1", effort: "" },
      undefined,
      false,
    );
    expect(unlockedStarted.map((g) => g.id)).toEqual(["own", "acct-a", "acct-b"]);
  });
});

describe("agent groups", () => {
  it("names an agent's groups by it among others, and keeps its models apart from theirs", () => {
    const other = create(AgentSchema, {
      id: "b",
      name: "Bee",
      models: [{ id: "big", name: "Big" }],
    });
    const marked = agentGroups(other, [], { provider: "", model: "", effort: "" }, true);
    expect(marked.map((g) => g.label)).toEqual(["Bee"]);
    expect(marked[0]!.icon).toBeDefined();
    const ids = [agent, other].flatMap((a) =>
      agentGroups(a, [], { provider: "", model: "", effort: "" }, true).flatMap((g) =>
        g.models.map((m) => m.id),
      ),
    );
    expect(ids.filter((id) => id.endsWith("big"))).toHaveLength(2);
    expect(new Set(ids).size).toBe(ids.length);
    expect(agentGroups(agent, [], { provider: "", model: "", effort: "" }, false)[0]!.label).toBe(
      "a's own configuration",
    );
  });

  it("keeps the agent's name when its account lists every provider it signs in to", () => {
    const pi = create(AgentSchema, {
      id: "pi",
      name: "pi",
      models: [{ id: "m", name: "Model" }],
      account: { label: "anthropic (API key), magpie (API key), sanai (API key)" },
    });
    const none = { provider: "", model: "", effort: "" };
    expect(agentGroups(pi, [], none, false)[0]!.label).toBe("pi's own configuration");
    expect(agentGroups(pi, [], none, true)[0]!.label).toBe("pi");
    // One own provider is still detail, not the agent's name.
    const one = create(AgentSchema, {
      id: "pi",
      name: "pi",
      models: [{ id: "m", name: "Model" }],
      account: { label: "magpie (API key)" },
    });
    expect(agentGroups(one, [], none, false)[0]!.label).toBe("pi's own configuration");
    // A label that reads as a name still names the group.
    const named = create(AgentSchema, {
      id: "c",
      models: [{ id: "m", name: "Model" }],
      account: { label: "Claude Max" },
    });
    expect(agentGroups(named, [], none, false)[0]!.label).toBe("Claude Max");
  });
});

describe("an endpoint's models", () => {
  it("are under their families as the Node names them, and its agent's name among others", () => {
    const pi = create(AgentSchema, {
      id: "pi",
      name: "pi",
      providerDialects: ["openai.responses"],
    });
    const endpoint = create(ProviderSchema, {
      id: "e",
      name: "Endpoint",
      kind: ProviderKind.ENDPOINT,
      dialects: ["openai.responses"],
      listed: { "openai.responses": { ids: ["odd-1", "gpt-x", "claude-y"] } },
      families: { "gpt-x": "gpt", "claude-y": "claude-opus" },
    });
    const none = { provider: "", model: "", effort: "" };
    const [group] = agentGroups(pi, [endpoint], none, true, undefined, [endpoint]);
    expect(group?.section).toBe("pi");
    expect(group?.models.map((m) => [m.label, m.section])).toEqual([
      ["gpt-x", "GPT"],
      ["claude-y", "Claude Opus"],
      ["odd-1", "Other"],
    ]);
  });
});

describe("a provider listing no models", () => {
  it("routes a typed id to the only local catalogue while a bridge still needs an offer", () => {
    const own = create(AgentSchema, { id: "pi", ownProvidersSupported: true });
    const value = { provider: "", model: "", effort: "" };
    const [source] = agentGroups(own, [], value, true);
    expect(customTarget({ group: source!.id }, { agent: "other", provider: "r" })).toEqual({
      agent: "pi",
      provider: "",
    });
    expect(agentGroups(own, [], value, true, undefined, [])).toEqual([]);
    own.ownOff = true;
    expect(agentGroups(own, [], value, true)).toEqual([]);
  });

  it("stays a tab for a signed-out agent with none of its own, where one is named", () => {
    const out = create(AgentSchema, { id: "p", state: AgentState.SIGNED_OUT });
    const bare = create(ProviderSchema, { id: "r", name: "Relay" });
    const value = { provider: "r", model: "", effort: "" };
    const groups = agentGroups(out, [bare], value, false, undefined, [bare]);
    expect(groups.map((g) => g.label)).toEqual(["Relay"]);
    expect(customTarget({ group: groups[0]!.id }, { agent: "p", provider: "r" })).toEqual({
      agent: "p",
      provider: "r",
    });
  });
});

describe("typed model ids", () => {
  const none = { provider: "", model: "", effort: "" };
  const relay = create(ProviderSchema, {
    id: "r",
    name: "Relay",
    modelMode: ProviderModelMode.PICKED,
    models: { "anthropic.messages": { ids: ["kimi-k2"] } },
  });
  const here = { agent: "a", provider: "" };

  it("go to the source of the group they were typed under", () => {
    const [own, viaRelay] = agentGroups(agent, [relay], none, false, undefined, [relay]);
    expect(customTarget({ group: own!.id }, here)).toEqual({ agent: "a", provider: "" });
    expect(customTarget({ group: viaRelay!.id }, here)).toEqual({ agent: "a", provider: "r" });
  });

  it("go to the current choice's source under no group only on this machine, never a bridge", () => {
    const bridged = { bridge: { node: "n", engine: "c", engineProvider: "" } };
    expect(customTarget({}, here)).toEqual(here);
    expect(customTarget({ place: "here" }, here, "here")).toEqual(here);
    expect(customTarget({ place: "n" }, here, "here")).toBe(undefined);
    expect(customTarget({ place: "n" }, bridged, "n")).toBe(undefined);
    // Typed in another agent's scope: its own sign-in, on this machine,
    // not on the machine the current choice bridges to.
    expect(typedTarget({ scope: "b", place: "n" }, "a", bridged, "here")).toBe(undefined);
    expect(typedTarget({ scope: "b", place: "here" }, "a", bridged, "here")).toEqual({
      agent: "b",
      provider: "",
    });
    expect(typedTarget({ place: "n" }, "a", bridged, "here")).toBe(undefined);
  });
});
