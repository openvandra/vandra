import { create } from "@bufbuild/protobuf";
import {
  AgentSchema,
  AgentState,
  ModelIdsSchema,
  ProviderKind,
  ProviderModelMode,
  ProviderSchema,
} from "@vandra/app";
import { describe, expect, it } from "vitest";
import { choiceLabel } from "./choiceLabel.ts";
import { modelId } from "./modelId.ts";
import {
  agentNames,
  modelsWith,
  providerAccountLink,
  providerAddress,
  providerLabel,
  providerReach,
  providersFor,
  usersOf,
  usesProviders,
} from "./providers.ts";

const agent = create(AgentSchema, {
  id: "claude",
  name: "Claude Code",
  providerDialects: ["anthropic.messages"],
  claudeAccount: true,
  models: [
    { id: "", name: "Default" },
    { id: "opus", name: "Opus", efforts: [{ id: "high", name: "High" }] },
  ],
});
const codex = create(AgentSchema, {
  id: "codex",
  name: "Codex",
  providerDialects: ["openai.responses"],
});
const ids = (...ids: string[]) => create(ModelIdsSchema, { ids });
const relay = create(ProviderSchema, {
  id: "r",
  name: "Relay",
  kind: ProviderKind.ENDPOINT,
  dialects: ["anthropic.messages", "openai.responses"],
  modelMode: ProviderModelMode.PICKED,
  models: { "anthropic.messages": ids("kimi-k2", "glm"), "openai.responses": ids("gpt-x") },
});
const own = create(ProviderSchema, {
  id: "o",
  name: "Own key",
  kind: ProviderKind.ENDPOINT,
  dialects: ["anthropic.messages"],
});
const other = create(ProviderSchema, {
  id: "x",
  name: "A Responses one",
  kind: ProviderKind.ENDPOINT,
  dialects: ["openai.responses"],
});
const account = create(ProviderSchema, { id: "a", name: "Max", kind: ProviderKind.ACCOUNT });

it("allows other HTTPS providers for challenges but only Google for verification", () => {
  const challenge = "https://LOGIN.example.org/authorize?response_type=code";
  expect(providerAccountLink(challenge, "challenge")?.href).toBe(
    "https://login.example.org/authorize?response_type=code",
  );
  expect(providerAccountLink(challenge, "verification")).toBeUndefined();
  expect(providerAccountLink("javascript:alert(1)", "challenge")).toBeUndefined();
  const url =
    "https://accounts.google.com/v3/signin/continue?state=synthetic&response_type=code&code_challenge=example&client_id=test&next=100%25";
  expect(providerAccountLink(url, "verification")?.href).toBe(url);
  for (const unsafe of [
    "http://accounts.google.com/",
    "https://accounts.google.com.example.org/",
    "https://accounts.google.com@example.org/",
    "https://accounts.google.com:443/",
    "https://example.org@accounts.google.com/",
    "https://accounts.google.com\\@example.org/",
    `${url}&clientSecret=test`,
    `${url}#state=ok&ID_TOKEN=test`,
    `${url};code%2D_verifier=test`,
    "https://accounts.google.com/?next=%253Frefresh_token%253Dtest",
    `${url}\n`,
    url + "é".repeat(1024),
  ]) {
    expect(providerAccountLink(unsafe, "verification")).toBeUndefined();
  }
});

describe("providers", () => {
  it("serve every agent that speaks one of their dialects, by name", () => {
    const all = [relay, other, own, account];
    expect(providersFor(all, agent).map((p) => p.id)).toEqual(["a", "o", "r"]);
    expect(providersFor(all, codex).map((p) => p.id)).toEqual(["x", "r"]);
    expect(providersFor(all, undefined)).toEqual([]);
  });

  it("offer their models, or else the agent's", () => {
    // Never the agent's default: through a provider a model is named.
    expect(modelsWith(agent, relay).map((m) => m.id)).toEqual(["kimi-k2", "glm"]);
    // Each agent those offered through the dialect it speaks.
    expect(modelsWith(codex, relay).map((m) => m.id)).toEqual(["gpt-x"]);
    expect(modelsWith(agent, account).some((m) => m.id === "")).toBe(false);
    expect(modelsWith(agent, own)).toEqual(agent.models.filter((m) => m.id !== ""));
    expect(modelsWith(agent, undefined)).toBe(agent.models);
  });

  it("offer the models listed while none are chosen", () => {
    const listing = create(ProviderSchema, {
      ...other,
      listed: { "openai.responses": ids("gpt-a", "gpt-b") },
    });
    expect(modelsWith(codex, listing).map((m) => m.id)).toEqual(["gpt-a", "gpt-b"]);
    const chosen = create(ProviderSchema, {
      ...listing,
      modelMode: ProviderModelMode.PICKED,
      models: { "openai.responses": ids("gpt-b") },
    });
    expect(modelsWith(codex, chosen).map((m) => m.id)).toEqual(["gpt-b"]);
  });

  it("preserves intentionally empty NONE, FREE, and PICKED selections without falling back to agent models", () => {
    const noneProvider = create(ProviderSchema, {
      ...own,
      modelMode: ProviderModelMode.NONE,
      listed: { "anthropic.messages": ids("claude-paid") },
    });
    expect(modelsWith(agent, noneProvider)).toEqual([]);

    const freeBefore = create(ProviderSchema, {
      ...own,
      modelMode: ProviderModelMode.FREE,
      listed: { "anthropic.messages": ids("qwen:free", "claude-paid") },
    });
    expect(modelsWith(agent, freeBefore).map((m) => m.id)).toEqual(["qwen:free"]);

    const freeAfterRemoval = create(ProviderSchema, {
      ...freeBefore,
      listed: { "anthropic.messages": ids("claude-paid") },
    });
    expect(modelsWith(agent, freeAfterRemoval)).toEqual([]);

    const emptyPicked = create(ProviderSchema, {
      ...own,
      modelMode: ProviderModelMode.PICKED,
      listed: { "anthropic.messages": ids("claude-paid") },
    });
    expect(modelsWith(agent, emptyPicked)).toEqual([]);
  });

  it("name the provider with the model", () => {
    const providers = [relay, own];
    expect(choiceLabel(agent, providers, { provider: "r", model: "kimi-k2", effort: "" })).toBe(
      "Relay · kimi-k2",
    );
    expect(choiceLabel(agent, providers, { provider: "o", model: "opus", effort: "high" })).toBe(
      "Own key · Opus · High",
    );
    expect(choiceLabel(agent, providers, { provider: "", model: "", effort: "" })).toBe("Default");
    const standing = { ...agent, models: [{ ...agent.models[0]!, standsFor: "Opus 4.6" }] };
    expect(choiceLabel(standing, [], { provider: "", model: "", effort: "" })).toBe(
      "Default · Opus 4.6",
    );
  });

  it("list only the agents that can use each endpoint or account", () => {
    const agents = [agent, codex];
    expect(agentNames(usersOf(relay, agents))).toBe("Claude Code, Codex");
    expect(usersOf(account, agents)).toEqual([agent]);
    expect(usersOf(other, [agent])).toEqual([]);
    expect(agentNames([{ ...agent, name: "" }])).toBe("claude");
  });

  it("scopes local agent accounts to their owning agent and never borrows default models", () => {
    const agy = create(AgentSchema, {
      id: "agy-acp",
      name: "Antigravity",
      agentAccounts: true,
      models: [{ id: "default-only", name: "Default Only" }],
    });
    const noAccounts = create(AgentSchema, { id: "agy-acp", agentAccounts: false });
    const readyAcct = create(ProviderSchema, {
      id: "acct-a",
      name: "Work",
      kind: ProviderKind.AGENT_ACCOUNT,
      local: true,
      agent: "agy-acp",
      state: AgentState.READY,
      account: { label: "Google AI Pro", email: "work@example.com" },
      accountModels: [{ id: "gemini-2.5-pro", name: "Gemini 2.5 Pro" }],
    });
    const emptyAcct = create(ProviderSchema, {
      id: "acct-b",
      name: "Empty",
      kind: ProviderKind.AGENT_ACCOUNT,
      local: true,
      agent: "agy-acp",
      state: AgentState.SIGNED_OUT,
    });
    expect(usesProviders(agy)).toBe(true);
    expect(usesProviders(noAccounts)).toBe(false);
    expect(providersFor([readyAcct, account], agy).map((p) => p.id)).toEqual(["acct-a"]);
    expect(providersFor([readyAcct], codex)).toEqual([]);
    expect(providersFor([readyAcct], noAccounts)).toEqual([]);
    expect(modelsWith(agy, readyAcct).map((m) => m.id)).toEqual(["gemini-2.5-pro"]);
    expect(modelsWith(agy, emptyAcct)).toEqual([]);
    expect(providerAddress(readyAcct)).toBe("Google AI Pro · work@example.com");
    expect(providerAddress(emptyAcct)).toBe("Signed out");
  });
});

describe("other models", () => {
  it("take ids as the Node does", () => {
    for (const id of ["claude-next", "opus[1m]", "qwen/coder:free", "a@b"])
      expect(modelId.test(id)).toBe(true);
    for (const id of ["", "has space", "x".repeat(129), "é"]) expect(modelId.test(id)).toBe(false);
  });

  it("show by their id", () => {
    expect(choiceLabel(agent, [], { provider: "", model: "claude-next", effort: "" })).toBe(
      "claude-next",
    );
  });
});

it("masks provider accounts and machine identifiers without hiding scope", () => {
  expect(providerLabel("Example · help@example.invalid", false, true)).toBe("Example · ***");
  expect(providerLabel("Sample", true, true)).toBe("***");
  expect(providerReach("Sample", true)).toBe(providerReach("***"));
  expect(providerReach(undefined, true)).toBe(providerReach(undefined));
});
