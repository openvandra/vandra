import { create } from "@bufbuild/protobuf";
import { AgentSchema, AgentState, ProviderKind, ProviderSchema, SessionSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { draftAccountIssue, draftReason } from "../shared/draftChoices.ts";
import { nativeDraftChoices } from "./draft-choices.ts";

const agents = [
  create(AgentSchema, { id: "fake", ownOff: true, providerDialects: ["openai.responses"] }),
];
const providers = [
  create(ProviderSchema, {
    id: "synthetic-provider",
    dialects: ["openai.responses"],
    models: { "openai.responses": { ids: ["synthetic-model"] } },
  }),
];
test("scratch drafts use a compatible provider when the agent's own configuration is off", () => {
  const choices = nativeDraftChoices(agents, providers, [], [], undefined, {});
  expect(choices.agent).toBe("fake");
  expect(choices.provider).toBe("synthetic-provider");
  expect(choices.model).toBe("synthetic-model");
  expect(nativeDraftChoices(agents, [], [], [], undefined, {}).provider).toBe("");
});
test("draft choices follow the project's latest conversation then the Node and other Nodes", () => {
  const sessions = [
    create(SessionSchema, {
      agent: "fake",
      cwd: "/synthetic/project",
      model: "project-model",
      provider: "synthetic-provider",
      createdMs: 1n,
    }),
    create(SessionSchema, {
      agent: "fake",
      model: "recent-model",
      provider: "synthetic-provider",
      createdMs: 2n,
    }),
  ];
  expect(nativeDraftChoices(agents, providers, sessions, [], undefined, {}).model).toBe(
    "recent-model",
  );
  expect(nativeDraftChoices(agents, providers, sessions, [], "/synthetic/project", {}).model).toBe(
    "project-model",
  );
  expect(nativeDraftChoices(agents, providers, [], sessions, undefined, {}).model).toBe(
    "recent-model",
  );
});

test("without a project a draft does not fall on an agent that needs one, unless it is picked", () => {
  const terminal = create(AgentSchema, { id: "a-terminal", terminal: true });
  const agents = [terminal, create(AgentSchema, { id: "fake" })];
  const sessions = [create(SessionSchema, { agent: terminal.id, createdMs: 1n })];
  const chosen = (project?: string, agent?: string) =>
    nativeDraftChoices(agents, [], sessions, [], project, agent ? { agent } : {}).agent;
  expect(chosen()).toBe("fake");
  expect(chosen("/synthetic/project")).toBe(terminal.id);
  expect(chosen(undefined, terminal.id)).toBe(terminal.id);
});

test("local agent accounts never stand in for the default sign-in and stay pinned when unavailable", () => {
  const agyOut = create(AgentSchema, {
    id: "agy-acp",
    agentAccounts: true,
    state: AgentState.SIGNED_OUT,
    models: [{ id: "default-model" }],
    permissions: [{ id: "default", default: true }],
  });
  const agyOff = create(AgentSchema, { ...agyOut, state: AgentState.READY, ownOff: true });
  const agyReady = create(AgentSchema, { ...agyOut, state: AgentState.READY });
  const acct = create(ProviderSchema, {
    id: "acct-a",
    name: "Work",
    kind: ProviderKind.AGENT_ACCOUNT,
    local: true,
    agent: "agy-acp",
    state: AgentState.READY,
    accountModels: [{ id: "acct-model" }],
  });
  const signedOutAcct = create(ProviderSchema, {
    ...acct,
    id: "acct-out",
    state: AgentState.SIGNED_OUT,
    accountModels: [],
  });
  expect(nativeDraftChoices([agyOut], [acct], [], [], undefined, {})).toMatchObject({
    agent: "agy-acp",
    provider: "",
  });
  expect(nativeDraftChoices([agyOff], [acct], [], [], undefined, {})).toMatchObject({
    agent: "agy-acp",
    provider: "",
    model: "",
  });
  expect(
    nativeDraftChoices([agyOut], [acct], [], [], undefined, { provider: "acct-a" }),
  ).toMatchObject({
    agent: "agy-acp",
    provider: "acct-a",
    model: "acct-model",
  });
  const goneHistory = [
    create(SessionSchema, {
      agent: "agy-acp",
      provider: "acct-gone",
      model: "old-model",
      permission: "default",
      createdMs: 1n,
    }),
  ];
  expect(nativeDraftChoices([agyReady], [], goneHistory, [], undefined, {})).toMatchObject({
    agent: "agy-acp",
    provider: "acct-gone",
    model: "",
    effort: "",
  });
  const signedOutHistory = [
    create(SessionSchema, {
      agent: "agy-acp",
      provider: "acct-out",
      model: "old-model",
      permission: "default",
      createdMs: 1n,
    }),
  ];
  expect(
    nativeDraftChoices([agyReady], [signedOutAcct], signedOutHistory, [], undefined, {}),
  ).toMatchObject({
    agent: "agy-acp",
    provider: "acct-out",
    model: "",
    effort: "",
  });
  const baseDraft = { synced: true, offline: false, hasAgent: true, creating: false, branch: "" };
  expect(draftAccountIssue(agyReady, [], "acct-gone")).toBe("missing");
  expect(
    draftReason({ ...baseDraft, accountIssue: draftAccountIssue(agyReady, [], "acct-gone") }),
  ).toBe("draft.accountRemoved");
  expect(draftAccountIssue(agyReady, [signedOutAcct], "acct-out")).toBe("signedOut");
  expect(
    draftReason({
      ...baseDraft,
      accountIssue: draftAccountIssue(agyReady, [signedOutAcct], "acct-out"),
    }),
  ).toBe("draft.accountSignedOut");
});
