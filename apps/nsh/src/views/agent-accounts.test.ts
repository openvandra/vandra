import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import {
  AgentSchema,
  AgentState,
  LimitKind,
  LimitStatus,
  ModelSchema,
  ProviderKind,
  ProviderLimitsSchema,
  ProviderSchema,
  SessionSchema,
  SessionState,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { draftAgentFallback, nativeDraftChoices } from "../client/draft-choices.ts";
import { boundDraftChoices, NewStarts, sessionMatchesDraft } from "../client/new-start.ts";
import {
  canSubmitSessionModelChange,
  isAccountSignedOut,
  isSessionAccountLocked,
  sessionAccountIssue,
} from "../client/own-model.ts";
import { sendBlocked } from "../send-blocked.ts";
import { draftAccountIssue } from "../shared/draftChoices.ts";
import {
  buildModelPicker,
  canCustomModelFor,
  catalogModelName,
  choiceDisplayLabel,
  compatibleProviders,
  draftSelectableAgents,
  fitsRailEnd,
  isSourceSignedOut,
  modelGroups,
  modelKey,
  scopedId,
  selectModel,
  sourceModelNotice,
} from "./agentModels.ts";
import { childDefaultProviders } from "./childDefaults.ts";
import { disambiguatedMachineNames } from "./MachinePicker.tsx";
import { providerPresets, providerSections } from "./providerSections.ts";
import { quotaRows } from "./usage.ts";

const agy = create(AgentSchema, {
  id: "agy-acp",
  name: "Antigravity",
  agentAccounts: true,
  state: AgentState.READY,
  account: { label: "Google AI Ultra", email: "default@example.invalid" },
  models: [
    { id: "", name: "Default", standsFor: "Gemini 2.5 Pro" },
    { id: "default-only", name: "Default Only" },
  ],
  permissions: [{ id: "default", default: true }],
});

const agyCliDisabled = create(AgentSchema, {
  id: "agy",
  name: "Antigravity CLI",
  newWorkDisabled: true,
  state: AgentState.READY,
  models: [{ id: "legacy", name: "Legacy" }],
});

const terminalAgent = create(AgentSchema, {
  id: "shell",
  name: "Shell",
  terminal: true,
  state: AgentState.READY,
});

const claude = create(AgentSchema, {
  id: "claude",
  name: "Claude Code",
  claudeAccount: true,
  providerDialects: ["anthropic.messages"],
  state: AgentState.READY,
  models: [{ id: "sonnet", name: "Sonnet" }],
  permissions: [{ id: "ask", default: true }],
});

const codex = create(AgentSchema, {
  id: "codex",
  name: "Codex",
  providerDialects: ["openai.responses"],
  state: AgentState.READY,
  models: [{ id: "codex-1", name: "Codex 1" }],
});

const workAccount = create(ProviderSchema, {
  id: "acct-work",
  name: "Work",
  kind: ProviderKind.AGENT_ACCOUNT,
  local: true,
  agent: "agy-acp",
  state: AgentState.READY,
  account: { label: "Google AI Ultra", email: "work@example.invalid" },
  accountModels: [
    { id: "acct-pro", name: "Gemini 2.5 Pro" },
    { id: "acct-flash", name: "Gemini 2.5 Flash" },
  ],
});

const signedOutAccount = create(ProviderSchema, {
  id: "acct-out",
  name: "Expired",
  kind: ProviderKind.AGENT_ACCOUNT,
  local: true,
  agent: "agy-acp",
  state: AgentState.SIGNED_OUT,
  account: { label: "Google AI Ultra", email: "old@example.invalid" },
  accountModels: [],
});

const words = {
  ownLabel: "Own configuration",
  defaultLabel: "Default",
  defaultSignInLabel: "Default sign-in",
  signedOutLabel: "Signed out · Sign in again",
};

test("protocol encodes and decodes AGENT_ACCOUNT and defaults safely for legacy bytes", () => {
  const agentBytes = toBinary(AgentSchema, agy);
  const decodedAgent = fromBinary(AgentSchema, agentBytes);
  expect(decodedAgent.agentAccounts).toBe(true);
  expect(decodedAgent.agentAccountSwitch).toBe(false);
  const switchable = fromBinary(AgentSchema, new Uint8Array([0x80, 0x02, 0x01]));
  expect(switchable.agentAccountSwitch).toBe(true);

  const providerBytes = toBinary(ProviderSchema, workAccount);
  const decodedProvider = fromBinary(ProviderSchema, providerBytes);
  expect(decodedProvider.kind).toBe(ProviderKind.AGENT_ACCOUNT);
  expect(decodedProvider.agent).toBe("agy-acp");
  expect(decodedProvider.local).toBe(true);
  expect(decodedProvider.state).toBe(AgentState.READY);
  expect(decodedProvider.account?.email).toBe("work@example.invalid");
  expect(decodedProvider.accountModels.map((m) => m.id)).toEqual(["acct-pro", "acct-flash"]);

  const legacyAgent = fromBinary(AgentSchema, new Uint8Array());
  const legacyProvider = fromBinary(ProviderSchema, new Uint8Array());
  expect(legacyAgent.agentAccounts).toBe(false);
  expect(legacyProvider.agent).toBe("");
  expect(legacyProvider.account).toBeUndefined();
  expect(legacyProvider.state).toBe(AgentState.UNSPECIFIED);
  expect(legacyProvider.accountModels).toEqual([]);
});

test("two-account picker distinguishes same-tier accounts, isolates models/limits, and formats trigger", () => {
  const noAccounts = create(AgentSchema, { ...agy, agentAccounts: false });
  expect(compatibleProviders(agy, [workAccount, signedOutAccount]).map((p) => p.id)).toEqual([
    "acct-out",
    "acct-work",
  ]);
  expect(compatibleProviders(claude, [workAccount])).toEqual([]);
  expect(compatibleProviders(noAccounts, [workAccount])).toEqual([]);

  const limits = new Map([
    [
      "home:agy-acp",
      create(ProviderLimitsSchema, {
        provider: "home:agy-acp",
        windows: [
          { id: "5h", kind: LimitKind.FIVE_HOUR, usedFraction: 0.15, status: LimitStatus.OK },
        ],
      }),
    ],
    [
      "acct-work",
      create(ProviderLimitsSchema, {
        provider: "acct-work",
        windows: [
          { id: "5h", kind: LimitKind.FIVE_HOUR, usedFraction: 0.72, status: LimitStatus.WARNING },
        ],
      }),
    ],
  ]);

  const picker = buildModelPicker({
    ...words,
    agent: agy,
    agents: [agy, claude],
    providers: [workAccount],
    limits,
    nodeResourceId: "here",
    nodeName: "linux-box",
    value: { provider: "acct-work", model: "acct-pro", effort: "" },
  });

  // Both accounts share "Google AI Ultra" but are named "Default" (rail/trigger)
  // with "Default sign-in" header vs "Work", and short labels fit alongside compact quota.
  const agyGroups = picker.groups.filter((g) => g.scope === "agy-acp");
  expect(agyGroups.map((g) => g.label)).toEqual(["Default", "Work"]);
  expect(picker.groupTitles.get(agyGroups[0]!.id)).toBe("Default sign-in");
  expect(picker.groupTitles.get(agyGroups[1]!.id)).toBe("Work");
  expect(picker.groupSubtitles.get(agyGroups[0]!.id)).toBe("Google AI Ultra");
  expect(picker.groupSubtitles.get(agyGroups[1]!.id)).toBe("Google AI Ultra");
  expect(fitsRailEnd("Default", "96%")).toBe(true);
  expect(fitsRailEnd("Work", "64%")).toBe(true);
  expect(fitsRailEnd("默认登录", "96%")).toBe(true);
  expect(fitsRailEnd("A very long custom account name", "96%")).toBe(false);

  // Trigger includes the account name via triggerAccount (lead) when two or more accounts exist.
  expect(picker.valueLabel).toBe("Gemini 2.5 Pro · Work");
  expect(picker.triggerAccount).toBe("Work");
  expect(picker.showGroup).toBe(false);

  // Models and limits stay strictly isolated per account.
  expect(agyGroups[0]!.models.map((m) => m.label)).toEqual(["Gemini 2.5 Pro", "Default Only"]);
  expect(agyGroups[0]!.models[0]!.detail).toBe("Default");
  expect(agyGroups[1]!.models.map((m) => m.label)).toEqual(["Gemini 2.5 Pro", "Gemini 2.5 Flash"]);
  expect(picker.groupLimits.get(agyGroups[0]!.id)?.window?.usedFraction).toBe(0.15);
  expect(picker.groupLimits.get(agyGroups[1]!.id)?.window?.usedFraction).toBe(0.72);
  expect(picker.triggerWindow?.usedFraction).toBe(0.72);
  expect(picker.groups.some((g) => g.scope === "claude" && g.label === "Work")).toBe(false);

  // Single-account mode stays identical to legacy behavior.
  const single = buildModelPicker({
    ...words,
    agent: agy,
    providers: [],
    limits,
    value: { provider: "", model: "", effort: "" },
  });
  expect(single.groups.map((g) => g.label)).toEqual(["Google AI Ultra"]);
  expect(single.valueLabel).toBe("Default · Gemini 2.5 Pro");
  expect(single.showGroup).toBe(true);
  expect(single.hasLockedHeader).toBe(false);
});

test("drafts remember account choice, display account name, and fall back safely across agent/machine switches", () => {
  expect(
    choiceDisplayLabel(agy, [workAccount], { provider: "acct-work", model: "acct-pro" }, "Default"),
  ).toBe("Gemini 2.5 Pro · Work");
  expect(
    choiceDisplayLabel(agy, [workAccount], { provider: "", model: "default-only" }, "Default"),
  ).toBe("Default Only · Default");
  expect(catalogModelName(agy, "acct-pro", workAccount)).toBe("Gemini 2.5 Pro");

  const starts = new NewStarts();
  const start = starts.of("net-1", "new");
  start.pick("node-a", { agent: "agy-acp", provider: "acct-work", model: "acct-pro" });
  expect(start.picked("node-a")).toEqual({
    agent: "agy-acp",
    provider: "acct-work",
    model: "acct-pro",
  });
  expect(start.picked("node-b")).toEqual({});

  const picked = nativeDraftChoices(
    [agy, claude],
    [workAccount],
    [],
    undefined,
    start.picked("node-a"),
  );
  expect(picked).toMatchObject({ agent: "agy-acp", provider: "acct-work", model: "acct-pro" });

  const switchedAgent = nativeDraftChoices([agy, claude], [workAccount], [], undefined, {
    agent: "claude",
  });
  expect(switchedAgent).toMatchObject({ agent: "claude", provider: "", model: "sonnet" });

  const otherMachineAccount = create(ProviderSchema, {
    ...workAccount,
    id: "acct-other",
    name: "Other",
  });
  const onOtherMachine = nativeDraftChoices(
    [agy],
    [otherMachineAccount],
    [],
    undefined,
    start.picked("node-b"),
  );
  expect(onOtherMachine.provider).toBe("");
  expect(onOtherMachine.model).toBe("");

  const agySignedOut = create(AgentSchema, { ...agy, state: AgentState.SIGNED_OUT });
  expect(
    nativeDraftChoices([agySignedOut], [otherMachineAccount], [], undefined, {}).provider,
  ).toBe("");
});

test("signed-out account is visible but unselectable and blocks drafts and existing sessions without silent fallback", () => {
  const picker = buildModelPicker({
    ...words,
    agent: agy,
    agents: [agy, claude],
    providers: [workAccount, signedOutAccount],
    value: { provider: "acct-out", model: "old-model", effort: "" },
  });

  const outGroup = picker.groups.find((g) => g.label === "Expired");
  expect(outGroup).toBeDefined();
  // Signed-out account lists no runnable models and lands first in its rail.
  expect(outGroup!.models).toEqual([]);
  expect(picker.groups.filter((g) => g.scope === "agy-acp")[0]?.label).toBe("Expired");
  // Trigger shows concise account name + warning icon without a duplicate top banner,
  // and the hidden trigger group uses an empty label so search can never match it.
  expect(picker.currentSignedOut).toBe(true);
  expect(picker.valueLabel).toBe("Expired");
  expect(picker.triggerWindow).toBeUndefined();
  expect(picker.signedOutTriggerGroup?.label).toBe("");
  expect(picker.signedOutTriggerGroup?.models[0]?.label).toBe("");
  expect(picker.signedOutTriggerLabel).toBe("Expired");
  expect(picker.showGroupIcon).toBe(true);
  expect(picker.groupSignedOut.get(outGroup!.id)).toContain("Expired");
  expect(picker.select(scopedId("agy-acp", modelKey("acct-out", "old-model")), "")).toBeUndefined();
  expect(
    picker.resolveCustom("custom-model", { group: outGroup!.id, scope: "agy-acp" }),
  ).toBeUndefined();

  const flat = modelGroups(
    agy,
    [signedOutAccount],
    "Own",
    "Default",
    "Other",
    words.signedOutLabel,
  );
  const flatOut = flat.find((g) => g.id === "acct-out")!;
  expect(flatOut.models).toEqual([]);
  expect(selectModel(flat, modelKey("acct-out", ""), "")).toBeUndefined();

  const recentSignedOut = create(SessionSchema, {
    id: "s-out",
    agent: "agy-acp",
    provider: "acct-out",
    model: "old-model",
    createdMs: 20n,
  });
  const draftOut = nativeDraftChoices(
    [agy],
    [workAccount, signedOutAccount],
    [recentSignedOut],
    undefined,
    {},
  );
  expect(draftOut.provider).toBe("acct-out");
  const issueOut = draftAccountIssue(agy, [workAccount, signedOutAccount], draftOut.provider);
  expect(issueOut).toBe("signedOut");
  expect(
    sendBlocked({
      connected: true,
      disabled: false,
      work: "",
      ownBlocked: false,
      accountIssue: issueOut,
    }),
  ).toContain("signed out");

  expect(sessionAccountIssue(agy, [workAccount, signedOutAccount], "acct-out")).toBe("signedOut");
  expect(sessionAccountIssue(agy, [workAccount, signedOutAccount], "acct-work")).toBeUndefined();

  const workPick = scopedId("agy-acp", modelKey("acct-work", "acct-flash"));
  expect(picker.select(workPick, "")).toEqual({
    agent: "agy-acp",
    choice: { provider: "acct-work", model: "acct-flash", effort: "" },
  });
});

test("quota rows, provider sections, presets, and child defaults follow local-only rules synchronously", () => {
  const sections = providerSections([workAccount, signedOutAccount], []);
  expect(sections.map((s) => [s.id, s.providers.map((p) => p.id)])).toEqual([
    ["accounts", ["acct-out", "acct-work"]],
  ]);
  const herdr = create(AgentSchema, { id: "agy-herdr", name: agy.name, agentAccounts: true });
  const legacy = create(AgentSchema, { id: "legacy", name: agy.name });
  const presets = providerPresets([workAccount], [], [agy, herdr, legacy]);
  expect(presets.map((p) => p.agent)).toEqual([undefined, "agy-acp", "agy-herdr"]);
  expect(presets[1].name === presets[2].name).toBe(false);

  const limits = new Map([
    [
      "acct-work",
      create(ProviderLimitsSchema, {
        provider: "acct-work",
        windows: [
          { id: "5h", kind: LimitKind.FIVE_HOUR, usedFraction: 0.42, status: LimitStatus.OK },
        ],
      }),
    ],
  ]);
  const rows = quotaRows({
    agents: [agy],
    providers: [workAccount, signedOutAccount],
    limits,
    nodeName: "linux-box",
    onlyOnLabel: "Only on {node}",
    everywhereLabel: "Everywhere",
    localOnlyLabel: "This machine only",
    signedOutLabel: "Signed out · Sign in again",
  });
  expect(
    rows.map((r) => ({ id: r.id, reach: r.reach, localOnly: r.localOnly, signedOut: r.signedOut })),
  ).toEqual([
    { id: "acct-out", reach: "Only on linux-box", localOnly: true, signedOut: true },
    { id: "acct-work", reach: "Only on linux-box", localOnly: true, signedOut: false },
  ]);
  expect(rows.find((r) => r.id === "acct-work")?.limits?.windows[0]?.usedFraction).toBe(0.42);
  expect(
    quotaRows({
      agents: [agy],
      providers: [],
      onlyOnLabel: "Only on {node}",
      everywhereLabel: "Everywhere",
      localOnlyLabel: "This machine only",
      signedOutLabel: "Signed out · Sign in again",
    }),
  ).toEqual([]);

  const sharedEndpoint = create(ProviderSchema, {
    id: "shared-ep",
    name: "Shared",
    kind: ProviderKind.ENDPOINT,
  });
  const bridge = create(ProviderSchema, { id: "br", name: "Bridge", kind: ProviderKind.BRIDGE });
  expect(childDefaultProviders([sharedEndpoint, bridge, workAccount]).map((p) => p.id)).toEqual([
    "shared-ep",
  ]);
});

test("newWorkDisabled and terminal agents are hidden from new drafts/picker and fall back visibly", () => {
  expect(
    draftSelectableAgents([agy, agyCliDisabled, terminalAgent, claude]).map((a) => a.id),
  ).toEqual(["agy-acp", "claude"]);

  const picker = buildModelPicker({
    ...words,
    agent: agy,
    agents: [agy, agyCliDisabled, terminalAgent, claude],
    providers: [workAccount],
    value: { provider: "", model: "", effort: "" },
  });
  expect(picker.scopes.map((s) => s.id)).toEqual(["agy-acp", "claude"]);

  // Draft pointing to disabled Antigravity CLI switches specifically to usable
  // Antigravity (even when Claude is listed first) with a visible notice.
  const all = [claude, agyCliDisabled, agy];
  const choices = nativeDraftChoices(
    draftSelectableAgents(all),
    [],
    [],
    undefined,
    { agent: "agy" },
    all,
  );
  expect(choices.agent).toBe("agy-acp");
  expect(draftAgentFallback(all, "agy", choices.agent)).toEqual({
    from: "Antigravity CLI",
    to: "Antigravity",
  });
});

test("empty-model agents keep a padded empty group and hide custom input when unsupported", () => {
  expect(canCustomModelFor(agy)).toBe(false);
  expect(canCustomModelFor(agy, workAccount)).toBe(false);
  expect(canCustomModelFor(terminalAgent)).toBe(false);
  expect(canCustomModelFor(agyCliDisabled)).toBe(false);
  expect(canCustomModelFor(claude)).toBe(true);

  const emptyAgy = create(AgentSchema, {
    id: "agy-acp",
    name: "Antigravity",
    agentAccounts: true,
    state: AgentState.READY,
    models: [],
  });
  const emptyClaude = create(AgentSchema, {
    id: "claude",
    name: "Claude Code",
    providerDialects: ["anthropic.messages"],
    state: AgentState.READY,
    models: [],
  });
  const emptyPicker = buildModelPicker({
    ...words,
    agent: emptyAgy,
    agents: [emptyAgy, emptyClaude],
    providers: [],
    nodeResourceId: "here",
    value: { provider: "", model: "", effort: "" },
  });
  // Both scopes keep an empty own group so the right pane renders cleanly without collapsing.
  expect(emptyPicker.groups.filter((g) => g.scope === "agy-acp").length).toBe(1);
  expect(emptyPicker.groups.filter((g) => g.scope === "claude").length).toBe(1);
  expect(emptyPicker.canCustomFor("agy-acp", "here")).toBe(false);
  expect(emptyPicker.canCustomFor("claude", "here")).toBe(true);
  expect(emptyPicker.resolveCustom("typed-id", { scope: "agy-acp" })).toBeUndefined();
});

test("locked existing session isolates account/limits and distinguishes unavailable vs unconfirmed", () => {
  const limits = new Map([
    [
      "home:agy-acp",
      create(ProviderLimitsSchema, {
        provider: "home:agy-acp",
        windows: [
          { id: "week", kind: LimitKind.WEEK, usedFraction: 0.96, status: LimitStatus.WARNING },
        ],
      }),
    ],
    [
      "acct-work",
      create(ProviderLimitsSchema, {
        provider: "acct-work",
        windows: [
          { id: "5h", kind: LimitKind.FIVE_HOUR, usedFraction: 0.64, status: LimitStatus.OK },
        ],
      }),
    ],
  ]);

  // Locked session on Work lists ONLY Work, shows its own 64% quota, and never falsely reports unavailable.
  const locked = buildModelPicker({
    ...words,
    agent: agy,
    providers: [workAccount],
    limits,
    accountLocked: true,
    value: { provider: "acct-work", model: "acct-pro", effort: "" },
  });
  expect(locked.groups.map((g) => g.id)).toEqual(["acct-work"]);
  // Locked single-account popup omits duplicate small heading row and puts account in trigger lead.
  expect(locked.groups[0]!.label).toBe("");
  expect(locked.showGroup).toBe(false);
  expect(locked.hasLockedHeader).toBe(true);
  expect(locked.triggerAccount).toBe("Work");
  expect(locked.groupTitles.get("acct-work")).toBe("Work");
  expect(locked.groupSubtitles.get("acct-work")).toBe("Google AI Ultra");
  expect(locked.triggerWindow?.usedFraction).toBe(0.64);
  expect(locked.notice).toBeUndefined();
  expect(locked.select(modelKey("", "default-only"), "")).toBeUndefined();
  expect(locked.select(modelKey("acct-work", "acct-flash"), "")).toEqual({
    agent: "agy-acp",
    choice: { provider: "acct-work", model: "acct-flash", effort: "" },
  });

  // Model genuinely absent from Work's accountModels names Work in the unavailable notice.
  const missingModel = sourceModelNotice({
    agent: agy,
    providers: [workAccount],
    providerId: "acct-work",
    modelId: "missing-model",
    defaultSignInLabel: "Default sign-in",
    signedOutNamed: (a) => `${a} signed out`,
    modelUnavailable: (m, a) => `${m} is not listed by ${a}.`,
    unconfirmed: (s) => `Unable to confirm source (${s}).`,
  });
  expect(missingModel).toEqual({
    kind: "modelUnavailable",
    accountName: "Work",
    message: "missing-model is not listed by Work.",
  });

  // Unknown source (e.g. old Node where agentAccounts=false or unrecognized provider) reports unconfirmed
  // and NEVER borrows default sign-in's models or 96% limits.
  const oldNodeAgy = create(AgentSchema, { ...agy, agentAccounts: false });
  const unconfirmedPicker = buildModelPicker({
    ...words,
    agent: oldNodeAgy,
    providers: [],
    limits,
    accountLocked: true,
    value: { provider: "acct-unknown", model: "acct-pro", effort: "" },
  });
  expect(unconfirmedPicker.notice?.kind).toBe("unconfirmed");
  expect(unconfirmedPicker.notice?.message).toContain("Unable to confirm");
  expect(unconfirmedPicker.triggerWindow).toBeUndefined();
  expect(unconfirmedPicker.groupLimits.get("acct-unknown")).toBeUndefined();

  const switchable = create(AgentSchema, { ...agy, agentAccountSwitch: true });
  const started = create(SessionSchema, {
    native: "existing",
    state: SessionState.IDLE,
    provider: workAccount.id,
    userSent: true,
  });
  const device = { temporary: false };
  const unlocked = buildModelPicker({
    ...words,
    agent: switchable,
    providers: [workAccount],
    limits,
    accountLocked: isSessionAccountLocked(switchable, started, device),
    value: { provider: workAccount.id, model: "acct-pro", effort: "" },
  });
  expect(unlocked.groups.map((group) => group.id)).toEqual(["own", "acct-work"]);
  expect(unlocked.select(modelKey("", "default-only"), "")).toEqual({
    agent: "agy-acp",
    choice: { provider: "", model: "default-only", effort: "" },
  });
  expect(canSubmitSessionModelChange(switchable, started, "", device)).toBe(true);
  expect(canSubmitSessionModelChange(agy, started, "", device)).toBe(false);
  expect(canSubmitSessionModelChange(agy, started, workAccount.id, device)).toBe(true);
  expect(canSubmitSessionModelChange(switchable, started, "")).toBe(false);
  expect(canSubmitSessionModelChange(switchable, started, "", { temporary: true })).toBe(false);
  for (const state of [SessionState.RUNNING, SessionState.CANCELLING]) {
    const busy = { ...started, state };
    expect(canSubmitSessionModelChange(switchable, busy, "", device)).toBe(false);
  }
});

test("machine places merge same provider.node, disambiguate duplicates, filter by agent, and label offline", () => {
  const exitClaudeA = create(ProviderSchema, {
    id: "exit-claude-a",
    name: "Studio Mac mini · Claude Code · Own",
    kind: ProviderKind.BRIDGE,
    node: "host-a",
    engine: "claude",
    exitId: "exit-a1",
    dialects: ["anthropic.messages"],
    models: { "anthropic.messages": { ids: ["sonnet"] } },
  });
  const exitCodexA = create(ProviderSchema, {
    id: "exit-codex-a",
    name: "Studio Mac mini · Codex · Own",
    kind: ProviderKind.BRIDGE,
    node: "host-a",
    engine: "codex",
    exitId: "exit-a2",
    dialects: ["openai.responses"],
    models: { "openai.responses": { ids: ["codex-1"] } },
  });
  const exitClaudeB = create(ProviderSchema, {
    id: "exit-claude-b",
    name: "Studio Mac mini · Claude Code · Own",
    kind: ProviderKind.BRIDGE,
    node: "host-b",
    engine: "claude",
    exitId: "exit-b1",
    dialects: ["anthropic.messages"],
    models: { "anthropic.messages": { ids: ["sonnet"] } },
  });
  const exitNoNode = create(ProviderSchema, {
    id: "exit-anon",
    name: "Studio Mac mini · Claude Code · Own",
    kind: ProviderKind.BRIDGE,
    node: "",
    engine: "claude",
    exitId: "exit-anon-1",
    dialects: ["anthropic.messages"],
    models: { "anthropic.messages": { ids: ["sonnet"] } },
  });

  const picker = buildModelPicker({
    ...words,
    agent: claude,
    agents: [claude, codex, agy],
    providers: [exitClaudeA, exitCodexA, exitClaudeB, exitNoNode],
    machines: [
      { node: "host-a", name: "Studio Mac mini" },
      { node: "host-b", name: "Studio Mac mini", offline: true },
    ],
    nodeResourceId: "here",
    nodeName: "linux-box",
    value: { provider: "exit-claude-b", model: "sonnet", effort: "" },
  });

  // Same provider.node merges into one place ("host-a"); different node ("host-b") and missing node stay separate.
  const claudePlaces = picker.placesForScope("claude");
  expect(claudePlaces.map((p) => p.id)).toEqual(["here", "host-a", "host-b", "exit:exit-anon-1"]);
  // Duplicate display names are disambiguated; offline machine is marked Offline and never hidden even when selected.
  expect(claudePlaces.find((p) => p.id === "host-a")?.label).toBe("Studio Mac mini (host-a)");
  expect(claudePlaces.find((p) => p.id === "host-b")?.label).toBe(
    "Studio Mac mini (host-b) · Offline",
  );
  expect(picker.activePlace).toBe("host-b");

  // Inside host-a, Claude and Codex bridges are grouped under the same place with agent sections.
  const codexOnHostA = picker.groups.find((g) => g.scope === "codex" && g.place === "host-a");
  expect(codexOnHostA?.section).toBe("Codex");

  // Antigravity scope has no remote bridges -> hides Claude/Codex-only remote machines from places bar.
  expect(picker.placesForScope("agy-acp")).toEqual([]);

  // MachinePicker helper also disambiguates duplicate names (falling back to suffix on shared prefix).
  const names = disambiguatedMachineNames([
    { id: "node111111", name: "Studio Mac mini" },
    { id: "node222222", name: "Studio Mac mini" },
    { id: "shared-alpha", name: "Office Mac" },
    { id: "shared-bravo", name: "Office Mac" },
    { id: "node333333", name: "Laptop" },
  ]);
  expect(names.get("node111111")).toBe("Studio Mac mini (node11)");
  expect(names.get("node222222")).toBe("Studio Mac mini (node22)");
  expect(names.get("shared-alpha")).toBe("Office Mac (-alpha)");
  expect(names.get("shared-bravo")).toBe("Office Mac (-bravo)");
  expect(names.get("node333333")).toBe("Laptop");
});

test("first-message retry binds displayed account to created session, detects mismatch, and caps draft picks", () => {
  const createdOnProject1 = {
    id: "sess-1",
    place: "p1",
    node: "node-a",
    path: "/proj-1",
    agent: "agy-acp",
    provider: "",
    model: "default-only",
  };
  const project2PickedChoices = {
    agent: "agy-acp",
    provider: "acct-work",
    model: "acct-pro",
    effort: "",
    permission: "default",
  };
  // Returning to project 1 after picking Work in project 2 must keep the UI bound to sess-1's account.
  const bound = boundDraftChoices(project2PickedChoices, createdOnProject1);
  expect(bound).toMatchObject({ agent: "agy-acp", provider: "", model: "default-only" });

  // Live session metadata overrides cached Created values and detects any mismatch on retry.
  const serverSession = create(SessionSchema, {
    id: "sess-1",
    agent: "agy-acp",
    provider: "",
    model: "default-only",
  });
  expect(sessionMatchesDraft(serverSession, bound)).toBe(true);
  expect(sessionMatchesDraft(serverSession, project2PickedChoices)).toBe(false);

  // NewStart.#draftPicks stays bounded at MAX_CHOICES (8) with LRU eviction.
  const starts = new NewStarts();
  const start = starts.of("net-lru", "new");
  for (let i = 0; i < 10; i++) {
    start.pick(`node-${i}`, { agent: "agy-acp", provider: `acct-${i}`, model: `m-${i}` });
  }
  expect(start.picked("node-0")).toEqual({});
  expect(start.picked("node-1")).toEqual({});
  expect(start.picked("node-2")).toEqual({ agent: "agy-acp", provider: "acct-2", model: "m-2" });
  expect(start.picked("node-9")).toEqual({ agent: "agy-acp", provider: "acct-9", model: "m-9" });
});

test("queued or running first message locks account switching and submit-time check rejects stale picks", () => {
  const idleUntouched = create(SessionSchema, {
    id: "s-idle",
    agent: "agy-acp",
    provider: "",
    native: "",
    turns: 0n,
    userSent: false,
    state: SessionState.IDLE,
  });
  const queuedFirst = create(SessionSchema, {
    id: "s-queued",
    agent: "agy-acp",
    provider: "",
    native: "",
    turns: 0n,
    userSent: true,
    state: SessionState.IDLE,
  });
  const runningFirst = create(SessionSchema, {
    id: "s-running",
    agent: "agy-acp",
    provider: "",
    native: "",
    turns: 0n,
    userSent: false,
    state: SessionState.RUNNING,
  });

  expect(isSessionAccountLocked(agy, idleUntouched)).toBe(false);
  expect(isSessionAccountLocked(agy, queuedFirst)).toBe(true);
  expect(isSessionAccountLocked(agy, runningFirst)).toBe(true);
  expect(isSessionAccountLocked(claude, queuedFirst)).toBe(false);

  // Submit-time guard blocks switching account once queued/running, but permits same-account model changes.
  expect(canSubmitSessionModelChange(agy, idleUntouched, "acct-work")).toBe(true);
  expect(canSubmitSessionModelChange(agy, queuedFirst, "acct-work")).toBe(false);
  expect(canSubmitSessionModelChange(agy, queuedFirst, "")).toBe(true);
  expect(canSubmitSessionModelChange(agy, runningFirst, "acct-work")).toBe(false);
  const switchable = create(AgentSchema, { ...agy, agentAccountSwitch: true });
  const device = { temporary: false };
  expect(canSubmitSessionModelChange(switchable, queuedFirst, "acct-work", device)).toBe(false);
  const started = { ...queuedFirst, turns: 1n };
  expect(canSubmitSessionModelChange(switchable, started, "acct-work", device)).toBe(true);
  expect(isSessionAccountLocked(switchable, idleUntouched, { temporary: true })).toBe(true);
});

test("default sign-in SIGNED_OUT uses unified predicate, blocks selection/send, and stays visible in rail", () => {
  const agySignedOut = create(AgentSchema, {
    ...agy,
    state: AgentState.SIGNED_OUT,
  });
  const limits = new Map([
    [
      "home:agy-acp",
      create(ProviderLimitsSchema, {
        provider: "home:agy-acp",
        windows: [
          { id: "5h", kind: LimitKind.FIVE_HOUR, usedFraction: 0.4, status: LimitStatus.OK },
        ],
      }),
    ],
  ]);

  expect(isAccountSignedOut(agySignedOut, [workAccount], "")).toBe(true);
  expect(isSourceSignedOut(agySignedOut, undefined)).toBe(true);
  expect(draftAccountIssue(agySignedOut, [workAccount], "")).toBe("signedOut");
  expect(sessionAccountIssue(agySignedOut, [workAccount], "")).toBe("signedOut");
  expect(draftAccountIssue(agySignedOut, [workAccount], "acct-work")).toBeUndefined();

  // Signed-out default sign-in with cached models removes runnable rows and blocks selection.
  const onDefault = buildModelPicker({
    ...words,
    agent: agySignedOut,
    agents: [agySignedOut, claude],
    providers: [workAccount],
    limits,
    value: { provider: "", model: "default-only", effort: "" },
  });
  const defaultGroup = onDefault.groups.find((g) => g.scope === "agy-acp" && g.label === "Default");
  expect(defaultGroup).toBeDefined();
  expect(defaultGroup!.models).toEqual([]);
  expect(onDefault.currentSignedOut).toBe(true);
  expect(onDefault.triggerWindow).toBeUndefined();
  expect(onDefault.groupSignedOut.has(defaultGroup!.id)).toBe(true);
  expect(onDefault.select(scopedId("agy-acp", modelKey("", "default-only")), "")).toBeUndefined();

  // Even when Work is selected, signed-out default sign-in stays visible in the left rail (never dropped by ownless)
  // while Work remains selectable.
  const onWork = buildModelPicker({
    ...words,
    agent: agySignedOut,
    agents: [agySignedOut, claude],
    providers: [workAccount],
    value: { provider: "acct-work", model: "acct-pro", effort: "" },
  });
  expect(onWork.groups.some((g) => g.scope === "agy-acp" && g.label === "Default")).toBe(true);
  expect(onWork.currentSignedOut).toBe(false);
  expect(onWork.select(scopedId("agy-acp", modelKey("acct-work", "acct-flash")), "")).toEqual({
    agent: "agy-acp",
    choice: { provider: "acct-work", model: "acct-flash", effort: "" },
  });
});

test("named AGENT_ACCOUNT and unconfirmed providerId never borrow agent.models names", () => {
  const agyCustomName = create(AgentSchema, {
    ...agy,
    models: [
      create(ModelSchema, { id: "shared-id", name: "Default-Only Display Name" }),
      create(ModelSchema, { id: "nameless-id", name: "Default Nameless Override" }),
    ],
  });
  const partialWork = create(ProviderSchema, {
    ...workAccount,
    accountModels: [create(ModelSchema, { id: "nameless-id", name: "" })],
  });
  const emptyWork = create(ProviderSchema, {
    ...workAccount,
    id: "acct-empty",
    name: "Empty",
    accountModels: [],
  });

  expect(catalogModelName(agyCustomName, "shared-id", partialWork, "acct-work")).toBe("shared-id");
  expect(catalogModelName(agyCustomName, "nameless-id", partialWork, "acct-work")).toBe(
    "nameless-id",
  );
  expect(
    choiceDisplayLabel(
      agyCustomName,
      [partialWork],
      { provider: "acct-work", model: "shared-id" },
      "Default",
    ),
  ).toBe("shared-id · Work");
  expect(
    choiceDisplayLabel(
      agyCustomName,
      [emptyWork],
      { provider: "acct-empty", model: "shared-id" },
      "Default",
    ),
  ).toBe("shared-id · Empty");
  // Unknown non-empty providerId also skips agent.models.
  expect(catalogModelName(agyCustomName, "shared-id", undefined, "acct-removed")).toBe("shared-id");
  expect(
    choiceDisplayLabel(
      agyCustomName,
      [],
      { provider: "acct-removed", model: "shared-id" },
      "Default",
    ),
  ).toBe("acct-removed · shared-id");
});

test("single-scope signed-out suppresses duplicate header, offline hides limits, and empty models stay empty", () => {
  // Single-scope existing session (no agents[], no places): suppresses duplicate right-pane notice
  // while keeping groupSignedOut set for rail badge / limit hiding.
  const singleScopeSignedOut = buildModelPicker({
    ...words,
    agent: agy,
    providers: [workAccount, signedOutAccount],
    accountLocked: true,
    value: { provider: "acct-out", model: "old-model", effort: "" },
  });
  expect(singleScopeSignedOut.signedOutTriggerGroup).toBeUndefined();
  expect(singleScopeSignedOut.suppressSignedOutHeaderGroup).toBe("acct-out");
  expect(singleScopeSignedOut.groupSignedOut.has("acct-out")).toBe(true);

  // Single-account locked session does not duplicate identical title and subtitle.
  const singleLocked = buildModelPicker({
    ...words,
    agent: agy,
    providers: [],
    accountLocked: true,
    value: { provider: "", model: "", effort: "" },
  });
  expect(singleLocked.groupTitles.get("own")).toBe("Google AI Ultra");
  expect(singleLocked.groupSubtitles.get("own")).toBeUndefined();

  // Ready AGENT_ACCOUNT with empty accountModels does not fabricate a selectable "Default" row,
  // and empty default sign-in stays visible alongside another AGENT_ACCOUNT.
  const emptyAgy = create(AgentSchema, { ...agy, models: [] });
  const emptyReadyAccount = create(ProviderSchema, {
    ...workAccount,
    id: "acct-empty-ready",
    name: "EmptyReady",
    accountModels: [],
  });
  const emptyBoth = buildModelPicker({
    ...words,
    agent: emptyAgy,
    providers: [emptyReadyAccount],
    value: { provider: "acct-empty-ready", model: "stale-model", effort: "" },
  });
  expect(emptyBoth.groups.find((g) => g.id === "own")?.models).toEqual([]);
  expect(emptyBoth.groups.find((g) => g.id === "acct-empty-ready")?.models).toEqual([]);

  // Offline bridge machine omits cached limits, stays visible as a single remote place,
  // and viewing "This machine" restores custom-model capability.
  const offlineExit = create(ProviderSchema, {
    id: "exit-offline",
    name: "Studio Mac mini · Claude Code · Own",
    kind: ProviderKind.BRIDGE,
    node: "host-off",
    engine: "claude",
    exitId: "exit-off-1",
    dialects: ["anthropic.messages"],
    models: { "anthropic.messages": { ids: ["sonnet"] } },
  });
  const claudeOwnOff = create(AgentSchema, { ...claude, ownOff: true });
  const bridgeLimits = new Map([
    [
      "exit-offline",
      create(ProviderLimitsSchema, {
        provider: "exit-offline",
        windows: [
          { id: "5h", kind: LimitKind.FIVE_HOUR, usedFraction: 0.88, status: LimitStatus.WARNING },
        ],
      }),
    ],
  ]);
  const offlinePicker = buildModelPicker({
    ...words,
    agent: claudeOwnOff,
    providers: [offlineExit],
    limits: bridgeLimits,
    machines: [{ node: "host-off", name: "Studio Mac mini", offline: true }],
    nodeResourceId: "here",
    nodeName: "linux-box",
    value: { provider: "exit-offline", model: "sonnet", effort: "" },
  });
  expect(offlinePicker.placesForScope("claude")).toEqual([
    { id: "host-off", label: "Studio Mac mini · Offline", dot: false },
  ]);
  expect(offlinePicker.groupLimits.get("exit-offline")).toBeUndefined();
  expect(offlinePicker.triggerWindow).toBeUndefined();

  // Switching back to "This machine" while active choice is on a remote bridge enables custom input.
  const localCustomPicker = buildModelPicker({
    ...words,
    agent: claude,
    providers: [offlineExit],
    machines: [{ node: "host-off", name: "Studio Mac mini", offline: true }],
    nodeResourceId: "here",
    nodeName: "linux-box",
    value: { provider: "exit-offline", model: "sonnet", effort: "" },
  });
  expect(localCustomPicker.canCustomFor("claude", "here")).toBe(true);
  expect(localCustomPicker.canCustomFor("claude", "host-off")).toBe(false);
});

test("disabled agent in a new conversation offers the sole remaining selectable agent while existing sessions keep their own", () => {
  const draftPicker = buildModelPicker({
    ...words,
    agent: agyCliDisabled,
    agents: [agyCliDisabled, claude],
    providers: [],
    nodeResourceId: "here",
    value: { provider: "", model: "legacy", effort: "" },
  });
  expect(draftPicker.scopes).toEqual([]);
  expect(draftPicker.groups).toHaveLength(1);
  expect(draftPicker.groupAgent.get(draftPicker.groups[0]!.id)).toBe("claude");
  expect(draftPicker.groups[0]!.models.map((m) => m.label)).toEqual(["Sonnet"]);
  expect(draftPicker.select(modelKey("", "sonnet"), "")).toEqual({
    agent: "claude",
    choice: { provider: "", model: "sonnet", effort: "" },
  });

  const existingPicker = buildModelPicker({
    ...words,
    agent: agyCliDisabled,
    providers: [],
    nodeResourceId: "here",
    value: { provider: "", model: "legacy", effort: "" },
  });
  expect(existingPicker.groups).toHaveLength(1);
  expect(existingPicker.groupAgent.get(existingPicker.groups[0]!.id)).toBe("agy");
  expect(existingPicker.groups[0]!.models.map((m) => m.label)).toEqual(["Legacy"]);
});

test("removed provider reports unconfirmed rather than signed-out when the default sign-in is signed out", () => {
  const agySignedOut = create(AgentSchema, { ...agy, state: AgentState.SIGNED_OUT });

  const removed = buildModelPicker({
    ...words,
    agent: agySignedOut,
    providers: [],
    value: { provider: "acct-removed", model: "acct-pro", effort: "" },
  });
  expect(removed.currentSignedOut).toBe(false);
  expect(removed.notice?.kind).toBe("unconfirmed");
  expect(removed.signedOutTriggerGroup).toBeUndefined();
  expect(removed.suppressSignedOutHeaderGroup).toBeUndefined();
  expect(removed.groupNotices.get("acct-removed")?.kind).toBe("unconfirmed");

  const onDefault = buildModelPicker({
    ...words,
    agent: agySignedOut,
    providers: [],
    value: { provider: "", model: "default-only", effort: "" },
  });
  expect(onDefault.currentSignedOut).toBe(true);
  expect(onDefault.notice?.kind).toBe("signedOut");
});

test("canCustomFor checks the viewed group's sources so a compatible endpoint stays editable while a local account is active", () => {
  const hybrid = create(AgentSchema, {
    id: "hybrid",
    name: "Hybrid",
    agentAccounts: true,
    providerDialects: ["anthropic.messages"],
    ownOff: true,
    state: AgentState.READY,
    models: [],
  });
  const hybridAccount = create(ProviderSchema, {
    id: "acct-hybrid",
    name: "Work",
    kind: ProviderKind.AGENT_ACCOUNT,
    local: true,
    agent: "hybrid",
    state: AgentState.READY,
    accountModels: [{ id: "acct-m", name: "Account Model" }],
  });
  const endpoint = create(ProviderSchema, {
    id: "ep-anthropic",
    name: "Acme",
    kind: ProviderKind.ENDPOINT,
    dialects: ["anthropic.messages"],
    models: { "anthropic.messages": { ids: ["ep-m"] } },
  });

  const withEndpoint = buildModelPicker({
    ...words,
    agent: hybrid,
    providers: [hybridAccount, endpoint],
    nodeResourceId: "here",
    value: { provider: "acct-hybrid", model: "acct-m", effort: "" },
  });
  expect(withEndpoint.canCustomFor("hybrid", "here")).toBe(true);
  expect(
    withEndpoint.resolveCustom("custom-id", {
      group: "ep-anthropic",
      scope: "hybrid",
      place: "here",
    }),
  ).toEqual({
    agent: "hybrid",
    choice: { provider: "ep-anthropic", model: "custom-id", effort: "" },
  });
  expect(
    withEndpoint.resolveCustom("custom-id", {
      group: "acct-hybrid",
      scope: "hybrid",
      place: "here",
    }),
  ).toBeUndefined();

  const accountOnly = buildModelPicker({
    ...words,
    agent: hybrid,
    providers: [hybridAccount],
    nodeResourceId: "here",
    value: { provider: "acct-hybrid", model: "acct-m", effort: "" },
  });
  expect(accountOnly.canCustomFor("hybrid", "here")).toBe(false);

  const locked = buildModelPicker({
    ...words,
    agent: hybrid,
    providers: [hybridAccount, endpoint],
    nodeResourceId: "here",
    accountLocked: true,
    value: { provider: "acct-hybrid", model: "acct-m", effort: "" },
  });
  expect(locked.canCustomFor("hybrid", "here")).toBe(false);
});
