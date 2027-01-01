import { create } from "@bufbuild/protobuf";
import { AgentSchema, ProviderKind, ProviderLimitsSchema, ProviderSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import {
  buildModelPicker,
  catalogModelName,
  compatibleProviders,
  modelGroups,
  modelKey,
  selectModel,
} from "./agentModels.ts";

test("provider choices follow agent dialect and keep same-named models distinct", () => {
  const agent = create(AgentSchema, {
    id: "sample",
    providerDialects: ["openai.responses", "anthropic.messages"],
    models: [{ id: "model", name: "Model", efforts: [{ id: "high", name: "High" }] }],
  });
  const endpoint = create(ProviderSchema, {
    id: "acme",
    name: "Acme",
    kind: ProviderKind.ENDPOINT,
    dialects: ["anthropic.messages", "openai.responses"],
    models: { "openai.responses": { ids: ["model"] }, "anthropic.messages": { ids: ["other"] } },
  });
  const unavailable = create(ProviderSchema, {
    id: "other",
    name: "Other",
    kind: ProviderKind.ENDPOINT,
    dialects: ["unknown"],
  });
  const account = create(ProviderSchema, { id: "account", kind: ProviderKind.ACCOUNT });
  expect(
    compatibleProviders(agent, [endpoint, unavailable, account]).map((item) => item.id),
  ).toEqual(["acme"]);
  const groups = modelGroups(agent, [endpoint], "Own", "Default");
  expect(groups[1].models.map((model) => model.label)).toEqual(["model"]);
  expect(selectModel(groups, modelKey("acme", "model"), "high")).toEqual({
    provider: "acme",
    model: "model",
    effort: "",
  });
  expect(selectModel(groups, modelKey("", "model"), "high")).toEqual({
    provider: "",
    model: "model",
    effort: "high",
  });
  expect(selectModel(groups, modelKey("other", "model"), "")).toBe(undefined);
});

test("default model choices retain their resolved name and effort metadata", () => {
  const agent = create(AgentSchema, {
    models: [
      {
        id: "",
        name: "Default",
        standsFor: "Sonnet",
        defaultEffort: "medium",
        efforts: [{ id: "medium", name: "Medium" }],
      },
      { id: "catalog-model", name: "Catalog name" },
    ],
  });
  const choice = modelGroups(agent, [], "Own", "Default")[0].models[0];
  expect(choice.label).toBe("Default · Sonnet");
  expect(choice.defaultEffort).toBe("medium");
  expect(catalogModelName(agent, "catalog-model")).toBe("Catalog name");
  expect(catalogModelName(agent, "claude-sonnet-5-5")).toBe("Sonnet 5.5");
  expect(catalogModelName(agent, "unknown")).toBe("unknown");
});

const efforts = [
  { id: "low", name: "Low" },
  { id: "high", name: "High" },
];
const first = create(AgentSchema, {
  id: "first",
  name: "First",
  providerDialects: ["openai.responses"],
  models: [{ id: "one", name: "One", defaultEffort: "low", efforts }],
});
const second = create(AgentSchema, {
  id: "second",
  name: "Second",
  models: [{ id: "two", name: "Two", defaultEffort: "low", efforts }],
});
const words = { ownLabel: "Own", defaultLabel: "Default" };

test("each agent's models are its own scope, and a pick says its agent", () => {
  const picker = buildModelPicker({
    ...words,
    agent: first,
    agents: [first, second],
    providers: [],
    value: { provider: "", model: "one", effort: "high" },
  });
  expect(picker.scopes.map((scope) => scope.id)).toEqual(["first", "second"]);
  expect(picker.valueLabel).toBe("One");
  expect(picker.showEffort).toBe(true);
  const other = picker.groups.find((group) => group.scope === "second")!.models[0]!;
  expect(picker.select(other.id, "high")).toEqual({
    agent: "second",
    choice: { provider: "", model: "two", effort: "" },
  });
  // The effort said with it is that model's, where it has it.
  const two = { provider: "", model: "two", effort: "" };
  expect(picker.keepEffort("second", two, "high")).toBe("high");
  expect(picker.keepEffort("second", two, "none")).toBe("");
});

test("an Exit's models are under its machine, shown first when chosen", () => {
  const exit = create(ProviderSchema, {
    id: "bridge",
    name: "Far · First · Own",
    kind: ProviderKind.BRIDGE,
    engine: "first",
    node: "far",
    exitId: "far-exit",
    dialects: ["openai.responses"],
    models: { "openai.responses": { ids: ["one"] } },
  });
  const picker = buildModelPicker({
    ...words,
    agent: first,
    providers: [exit],
    nodeResourceId: "here",
    nodeName: "Here",
    value: { provider: "bridge", model: "one", effort: "" },
  });
  expect(picker.places.map((place) => place.id)).toEqual(["here", "far"]);
  expect(picker.activePlace).toBe("far");
  // A typed model is never sent through another machine.
  expect(picker.resolveCustom("typed", { place: "far" })).toBe(undefined);
});

test("a borrowed plan never uses the runner's local sign-in or its previous account", () => {
  const exit = create(ProviderSchema, {
    id: "borrowed",
    kind: ProviderKind.BRIDGE,
    engine: first.id,
    exitId: "remote",
  });
  const limits = new Map(
    ["previous", "home:first"].map((provider) => [
      provider,
      create(ProviderLimitsSchema, { provider, windows: [{ usedFraction: 0.59 }] }),
    ]),
  );
  const pick = () =>
    buildModelPicker({
      ...words,
      agent: first,
      providers: [exit],
      value: { provider: exit.id, model: "one", effort: "" },
      limits,
    });
  expect(pick().triggerWindow).toBeUndefined();
  expect(pick().groupLimits.get(exit.id)?.window).toBe(null);
  limits.set(
    exit.id,
    create(ProviderLimitsSchema, { provider: exit.id, windows: [{ usedFraction: 0.23 }] }),
  );
  expect(pick().triggerWindow?.usedFraction).toBe(0.23);
  expect(pick().groupLimits.get(exit.id)?.window?.usedFraction).toBe(0.23);
});

test("agents include Herdr/Rex host labels and disambiguate duplicate display names by id", () => {
  const herdr = create(AgentSchema, {
    id: "agy-herdr",
    name: "Antigravity",
    models: [{ id: "neon", name: "Gemini Neon" }],
  });
  const rex = create(AgentSchema, {
    id: "agy-rex",
    name: "Antigravity",
    models: [{ id: "neon", name: "Gemini Neon" }],
  });
  const customA = create(AgentSchema, {
    id: "custom-a",
    name: "Custom",
    models: [{ id: "m1", name: "M1" }],
  });
  const customB = create(AgentSchema, {
    id: "custom-b",
    name: "Custom",
    models: [{ id: "m1", name: "M1" }],
  });
  const claude = create(AgentSchema, {
    id: "claude",
    name: "Claude",
    models: [{ id: "sonnet", name: "Sonnet" }],
  });
  const picker = buildModelPicker({
    ...words,
    agent: herdr,
    agents: [herdr, rex, customA, customB, claude],
    providers: [],
    value: { provider: "", model: "neon", effort: "" },
  });
  expect(picker.scopes).toEqual([
    { id: "agy-herdr", label: "Antigravity · Herdr" },
    { id: "agy-rex", label: "Antigravity · Rex" },
    { id: "custom-a", label: "Custom (custom-a)" },
    { id: "custom-b", label: "Custom (custom-b)" },
    { id: "claude", label: "Claude" },
  ]);
});

test("groupProvider resolves catalogued provider vendors and Claude accounts only", () => {
  const agent = create(AgentSchema, {
    id: "pi",
    name: "pi",
    claudeAccount: true,
    providerDialects: ["openai.responses"],
    models: [{ id: "m1", name: "M1" }],
  });
  const deepseek = create(ProviderSchema, {
    id: "ds",
    name: "DeepSeek",
    kind: ProviderKind.ENDPOINT,
    dialects: ["openai.responses"],
    target: { target: { case: "catalog", value: { provider: "deepseek" } } },
    models: { "openai.responses": { ids: ["deepseek-chat"] } },
  });
  const manual = create(ProviderSchema, {
    id: "custom",
    name: "Custom",
    kind: ProviderKind.ENDPOINT,
    dialects: ["openai.responses"],
    target: { target: { case: "manual", value: { baseUrl: "https://example.invalid" } } },
    models: { "openai.responses": { ids: ["local"] } },
  });
  const claudeAccount = create(ProviderSchema, {
    id: "acct",
    name: "Claude account",
    kind: ProviderKind.ACCOUNT,
    models: { "anthropic.messages": { ids: ["claude-sonnet"] } },
  });
  const picker = buildModelPicker({
    ...words,
    agent,
    providers: [deepseek, manual, claudeAccount],
    value: { provider: "", model: "m1", effort: "" },
  });
  expect(picker.groupProvider.get("ds")).toBe("deepseek");
  expect(picker.groupProvider.get("acct")).toBe("claude");
  expect(picker.groupProvider.get("custom")).toBeUndefined();
  expect(picker.groupProvider.get("own")).toBeUndefined();
});
