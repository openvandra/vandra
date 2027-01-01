import { create } from "@bufbuild/protobuf";
import {
  AgentOwnProviderSchema,
  AgentSchema,
  AgentState,
  ModelSchema,
  ProviderKind,
  ProviderSchema,
} from "@vandra/app";
import { expect, it } from "vitest";
import { changeDraftChoice, draftAccountIssue, draftChoices, draftReason } from "./draftChoices.ts";

const agents = ["claude", "codex"].map((id) =>
  create(AgentSchema, {
    id,
    providerDialects: ["openai.responses"],
    permissions: [{ id: "ask" }, { id: "full" }],
    models: [
      { id: "", efforts: [{ id: "low" }, { id: "high" }], defaultEffort: "high" },
      { id: "fast" },
    ],
  }),
);
const providers = [
  create(ProviderSchema, {
    id: "relay",
    dialects: ["openai.responses"],
    models: { "openai.responses": { ids: ["relay-model"] } },
  }),
];
const used = (
  agent: string,
  provider: string,
  model: string,
  effort: string,
  permission: string,
) => ({
  agent,
  provider,
  model,
  effort,
  permission,
});

it("starts as the latest conversation did, and each choice as the latest that matches those before it", () => {
  const recent = [
    used("codex", "", "fast", "", "ask"),
    used("claude", "relay", "custom-relay-model", "", "full"),
    used("claude", "", "", "low", "ask"),
  ];
  let choice = draftChoices(agents, providers, recent);
  const choose = (field: Parameters<typeof changeDraftChoice>[4], value: string) => {
    choice = changeDraftChoice(agents, providers, recent, choice, field, value);
  };
  expect(choice).toMatchObject({ agent: "codex", model: "fast", permission: "ask" });
  choose("agent", "claude");
  expect(choice).toMatchObject({
    provider: "relay",
    model: "custom-relay-model",
    permission: "full",
  });
  // Its own configuration's latest model, and that model's effort.
  choose("provider", "");
  expect(choice).toMatchObject({ model: "", effort: "low", permission: "full" });
  choose("model", "fast");
  expect(choice.effort).toBe("");
  // With nothing started, an agent's first permission and default model.
  expect(draftChoices(agents, providers, [])).toMatchObject({
    agent: "claude",
    provider: "",
    model: "",
    permission: "ask",
  });
});
it("rejects unavailable agent/provider/permission/effort choices while allowing free model ids", () => {
  expect(
    draftChoices(agents, [], [], {
      agent: "gone",
      provider: "gone",
      model: "free",
      effort: "high",
      permission: "gone",
    }),
  ).toMatchObject({ agent: "claude", provider: "", model: "free", effort: "", permission: "ask" });
  expect(draftChoices([], [], [])).toMatchObject({ agent: "", permission: "" });
});

it("keeps Antigravity chosen when the Network switches its mode, without the other mode's model", () => {
  const modes = (id: string) => [
    agents[0]!,
    create(AgentSchema, { id, models: [{ id: "" }, { id: "gemini" }], permissions: [{ id: "x" }] }),
  ];
  const acp = { agent: "agy-acp", provider: "", model: "gemini", effort: "", permission: "x" };
  expect(draftChoices(modes("agy"), [], [], acp)).toMatchObject({ agent: "agy", model: "" });
  expect(draftChoices(modes("agy"), [], [used("agy-acp", "", "gemini", "", "x")])).toMatchObject({
    agent: "agy",
  });
  expect(draftChoices(modes("agy-acp"), [], [], { agent: "agy" }).agent).toBe("agy-acp");
});

it("lands outside a project on a native terminal only when it was picked", () => {
  const terminal = create(AgentSchema, { id: "agy", terminal: true });
  const both = [...agents, terminal];
  expect(draftChoices(both, [], [], {}, true).agent).toBe("claude");
  expect(draftChoices(both, [], [used("agy", "", "", "", "")], {}, true).agent).toBe("claude");
  expect(draftChoices(both, [], [], { agent: "agy-acp" }, true).agent).toBe("agy");
  expect(draftChoices(both, [], [], {}).agent).toBe("agy");
});

it("starts a signed-out agent on its first provider, not its own configuration", () => {
  const out = [create(AgentSchema, { ...agents[0]!, state: AgentState.SIGNED_OUT })];
  // Its first model named: through a provider, never the agent's default.
  expect(draftChoices(out, providers, [])).toMatchObject({
    provider: "relay",
    model: "relay-model",
  });
  // A choice made before it was known to be signed out moves too.
  expect(draftChoices(out, providers, [], { provider: "", model: "fast" })).toMatchObject({
    provider: "relay",
    model: "relay-model",
  });
  expect(draftChoices(out, [], [])).toMatchObject({ provider: "", model: "" });
});

it("starts an agent whose own configuration is off on its first provider", () => {
  const off = [create(AgentSchema, { ...agents[0]!, ownOff: true })];
  expect(draftChoices(off, providers, [], { provider: "", model: "fast" })).toMatchObject({
    provider: "relay",
    model: "relay-model",
  });
  expect(draftChoices(off, [], [used(off[0]!.id, "", "fast", "high", "ask")])).toMatchObject({
    provider: "",
    model: "",
    effort: "",
  });
  const draft = { synced: true, offline: false, hasAgent: true, creating: false, branch: "" };
  expect(draftReason({ ...draft, ownOff: true })).toBe("session.ownModelOff");
});

it("skips a hidden own provider in recent choices while keeping an explicit draft choice", () => {
  const hidden = create(AgentSchema, {
    ...agents[0]!,
    models: [create(ModelSchema, { id: "opaque/model/two", name: "Two" })],
    ownProvidersSupported: true,
    ownProviders: [
      create(AgentOwnProviderSchema, { id: "magpie", models: ["opaque/model/one"] }),
      create(AgentOwnProviderSchema, { id: "sanai", models: ["opaque/model/two"] }),
    ],
    ownHiddenProviders: ["magpie"],
  });
  const recent = used(hidden.id, "", "opaque/model/one", "", "ask");
  const earlier = used(hidden.id, "", "free", "", "ask");
  expect(draftChoices([hidden], [], [recent]).model).toBe("opaque/model/two");
  expect(draftChoices([hidden], [], [recent, earlier]).model).toBe("free");
  expect(draftChoices([hidden], [], [], { model: recent.model }).model).toBe(recent.model);
});

it("does not claim that an unknown agent catalog is empty or offline", () => {
  const pending = { synced: false, offline: false, hasAgent: false, creating: false, branch: "" };
  expect(draftReason(pending)).toBeUndefined();
  expect(draftReason({ ...pending, offline: true })).toBeUndefined();
  expect(draftReason({ ...pending, synced: true })).toBe("draft.noAgent");
  expect(draftReason({ ...pending, synced: true, hasAgent: true })).toBeUndefined();
  expect(draftReason({ ...pending, synced: true, offline: true })).toBe("draft.machineOffline");
});

it("lets a new worktree go unnamed, but not be named with spaces", () => {
  const draft = { synced: true, offline: false, hasAgent: true, creating: true, branch: "" };
  expect(draftReason(draft)).toBeUndefined();
  expect(draftReason({ ...draft, branch: "fix login" })).toBe("draft.branchSpaces");
});

it("keeps a bridge's engine default and effort rather than validating against local models", () => {
  const bridge = create(ProviderSchema, { id: "there", kind: ProviderKind.BRIDGE });
  const choices = draftChoices(agents, [bridge], []);
  const onBridge = changeDraftChoice(agents, [bridge], [], choices, "provider", "there");
  expect(onBridge).toMatchObject({
    provider: "there",
    model: "",
    effort: "",
  });
  // Changing effort on the bridge's default model ("") or a remote-only model
  // must not be dropped by local modelsWith() filtering out "" or lacking the model.
  expect(changeDraftChoice(agents, [bridge], [], onBridge, "effort", "xhigh")).toMatchObject({
    provider: "there",
    model: "",
    effort: "xhigh",
  });
  expect(
    draftChoices(agents, [bridge], [], {
      agent: "codex",
      provider: "there",
      model: "remote-only",
      effort: "max",
    }),
  ).toMatchObject({ provider: "there", model: "remote-only", effort: "max" });
  // Remembered effort from a recent bridged conversation is preserved too.
  expect(
    draftChoices(agents, [bridge], [used("claude", "there", "", "high", "ask")]),
  ).toMatchObject({ provider: "there", model: "", effort: "high" });
});

it("uses the level marked default rather than the first level", () => {
  const ordered = [
    create(AgentSchema, {
      id: "agy-acp",
      permissions: [
        { id: "plan" },
        { id: "default", default: true },
        { id: "accept-edits" },
        { id: "auto" },
      ],
    }),
  ];
  expect(draftChoices(ordered, [], [])).toMatchObject({ permission: "default" });
  expect(draftChoices(ordered, [], [], { permission: "gone" })).toMatchObject({
    permission: "default",
  });
});

it("applies a configured per-agent default permission over the last conversation", () => {
  const agents = [
    create(AgentSchema, {
      id: "claude",
      permissions: [{ id: "default", default: true }, { id: "dangerous" }],
    }),
    create(AgentSchema, {
      id: "codex",
      permissions: [{ id: "default", default: true }, { id: "full" }, { id: "dangerous" }],
    }),
  ];
  const used = [
    { agent: "claude", provider: "", model: "", effort: "", permission: "default" },
    { agent: "codex", provider: "", model: "", effort: "", permission: "full" },
  ];
  const defaults = { claude: "dangerous" };

  // Configured default overrides last conversation's permission for claude.
  const initial = draftChoices(agents, [], used, {}, false, defaults);
  expect(initial).toMatchObject({ agent: "claude", permission: "dangerous" });

  // An explicit pick in the current draft still wins over the configured default.
  expect(draftChoices(agents, [], used, { permission: "default" }, false, defaults)).toMatchObject({
    agent: "claude",
    permission: "default",
  });

  // Switching to an agent without a configured default falls back to its last conversation.
  const switched = changeDraftChoice(agents, [], used, initial, "agent", "codex", defaults);
  expect(switched).toMatchObject({ agent: "codex", permission: "full" });

  // Switching back to claude restores claude's configured default.
  expect(changeDraftChoice(agents, [], used, switched, "agent", "claude", defaults)).toMatchObject({
    agent: "claude",
    permission: "dangerous",
  });

  // An unsupported configured level falls back to the agent's default permission.
  expect(draftChoices(agents, [], used, {}, false, { claude: "removed" })).toMatchObject({
    agent: "claude",
    permission: "default",
  });
});

it("never auto-stands-in a local agent account when default is signed out or turned off", () => {
  const agyOut = create(AgentSchema, {
    id: "agy-acp",
    agentAccounts: true,
    state: AgentState.SIGNED_OUT,
    models: [{ id: "default-model" }],
    permissions: [{ id: "default", default: true }],
  });
  const agyOff = create(AgentSchema, { ...agyOut, state: AgentState.READY, ownOff: true });
  const acct = create(ProviderSchema, {
    id: "acct-a",
    name: "Work",
    kind: ProviderKind.AGENT_ACCOUNT,
    local: true,
    agent: "agy-acp",
    state: AgentState.READY,
    accountModels: [{ id: "acct-model" }],
  });
  expect(draftChoices([agyOut], [acct], [])).toMatchObject({ agent: "agy-acp", provider: "" });
  expect(draftChoices([agyOff], [acct], [])).toMatchObject({
    agent: "agy-acp",
    provider: "",
    model: "",
  });
  // Choosing the local agent account explicitly picks its own model (or "" if empty).
  expect(draftChoices([agyOut], [acct], [], { provider: "acct-a" })).toMatchObject({
    agent: "agy-acp",
    provider: "acct-a",
    model: "acct-model",
  });
  const emptyAcct = create(ProviderSchema, { ...acct, id: "acct-b", accountModels: [] });
  expect(draftChoices([agyOut], [emptyAcct], [], { provider: "acct-b" })).toMatchObject({
    agent: "agy-acp",
    provider: "acct-b",
    model: "",
  });
});

it("keeps a deleted or signed-out local agent account id without borrowing default models", () => {
  const agy = create(AgentSchema, {
    id: "agy-acp",
    agentAccounts: true,
    state: AgentState.READY,
    models: [{ id: "default-model", name: "Default Model" }],
    permissions: [{ id: "default", default: true }],
  });
  const signedOutAcct = create(ProviderSchema, {
    id: "acct-out",
    name: "Signed Out",
    kind: ProviderKind.AGENT_ACCOUNT,
    local: true,
    agent: "agy-acp",
    state: AgentState.SIGNED_OUT,
    accountModels: [],
  });
  // Deleted remembered account: keep original id, never fall back to "" or borrow default models.
  expect(
    draftChoices([agy], [], [used("agy-acp", "acct-gone", "old-model", "", "default")]),
  ).toMatchObject({
    agent: "agy-acp",
    provider: "acct-gone",
    model: "",
    effort: "",
  });
  // Signed-out remembered account: keep id, no model borrowed.
  expect(
    draftChoices([agy], [signedOutAcct], [used("agy-acp", "acct-out", "old-model", "", "default")]),
  ).toMatchObject({
    agent: "agy-acp",
    provider: "acct-out",
    model: "",
    effort: "",
  });
  const baseDraft = { synced: true, offline: false, hasAgent: true, creating: false, branch: "" };
  expect(draftAccountIssue(agy, [], "acct-gone")).toBe("missing");
  expect(draftReason({ ...baseDraft, accountIssue: draftAccountIssue(agy, [], "acct-gone") })).toBe(
    "draft.accountRemoved",
  );
  expect(draftAccountIssue(agy, [signedOutAcct], "acct-out")).toBe("signedOut");
  expect(
    draftReason({
      ...baseDraft,
      accountIssue: draftAccountIssue(agy, [signedOutAcct], "acct-out"),
    }),
  ).toBe("draft.accountSignedOut");
  // Agents without local agent accounts keep existing fallback behavior.
  expect(draftAccountIssue(agents[0], [], "gone")).toBeUndefined();
});

it("falls back to the last conversation when a configured default permission is no longer offered", () => {
  const recent = [used("claude", "", "", "", "full")];
  expect(draftChoices(agents, [], recent, {}, false, { claude: "removed-level" })).toMatchObject({
    agent: "claude",
    permission: "full",
  });
});
