import { type Agent, AgentState, type Provider, ProviderKind } from "@vandra/app";
import type { MessageKey } from "../shared/messages.ts";
import type { Used } from "./lastChoices.ts";
import { defaultAgent } from "./model.ts";
import { hiddenOwnModelIds, modelsWith, providersFor } from "./providers.ts";

export type DraftChoices = {
  agent: string;
  provider: string;
  model: string;
  effort: string;
  permission: string;
};

// Antigravity is one agent offered in one mode at a time: a choice of
// either stands for the other once only that one is offered.
const otherMode: Record<string, string> = { agy: "agy-acp", "agy-acp": "agy" };

// offeredAgent is the id among agents that a choice of id stands for.
export function offeredAgent(agents: Agent[], id: string | undefined) {
  if (id === undefined || agents.some((a) => a.id === id)) return id;
  const other = otherMode[id];
  return other && agents.some((a) => a.id === other) ? other : id;
}

export function draftAccountIssue(
  agent: Agent | undefined,
  providers: Provider[],
  providerId: string,
): "missing" | "signedOut" | undefined {
  if (!agent?.agentAccounts || !providerId) return undefined;
  const p = providersFor(providers, agent).find((x) => x.id === providerId);
  if (!p) return "missing";
  if (p.kind === ProviderKind.AGENT_ACCOUNT && p.state === AgentState.SIGNED_OUT)
    return "signedOut";
  return undefined;
}

// draftChoices is a draft's choices: those picked, else as the latest
// conversation that matches those before them chose (used, latest first),
// with any per-agent default permission taking precedence over used.
export function draftChoices(
  agents: Agent[],
  providers: Provider[],
  used: readonly Used[],
  chosen: Partial<DraftChoices> = {},
  noProject = false,
  defaultPermissions?: Readonly<Record<string, string>>,
): DraftChoices {
  // What was picked for one mode is not the other's.
  const offered = offeredAgent(agents, chosen.agent);
  const picked = offered === undefined || offered === chosen.agent ? chosen : { agent: offered };
  // Outside a project only a pick lands on an agent that needs one (a
  // native terminal), for the draft to say so rather than swap it.
  const fallbacks = noProject ? agents.filter((a) => !a.terminal) : agents;
  const agent =
    (picked.agent !== undefined
      ? agents.find((a) => a.id === picked.agent)
      : fallbacks.find((a) => a.id === offeredAgent(fallbacks, used[0]?.agent))) ??
    fallbacks.find((a) => a.id === defaultAgent(fallbacks));
  if (!agent) return { agent: "", provider: "", model: "", effort: "", permission: "" };
  const ofAgent = used.filter((u) => u.agent === agent.id);
  const providerId = picked.provider ?? ofAgent[0]?.provider;
  const usable = providersFor(providers, agent);
  // A signed-out agent's own configuration cannot run, nor one turned
  // off: its first non-local-account provider stands in. Local agent accounts
  // are explicit choices only and never stand in for the default sign-in.
  // For an agent with local accounts, a remembered or picked non-empty account
  // that was deleted stays pinned by id (never falling back to default) so the
  // draft can block sending until the user explicitly chooses another account.
  const missingLocalAccount = Boolean(
    agent.agentAccounts && providerId && !usable.some((p) => p.id === providerId),
  );
  const standIns = usable.filter((p) => p.kind !== ProviderKind.AGENT_ACCOUNT);
  const provider =
    usable.find((p) => p.id === providerId) ??
    (!missingLocalAccount && (agent.ownOff || agent.state === AgentState.SIGNED_OUT)
      ? standIns[0]
      : undefined);
  const providerKey = missingLocalAccount ? providerId! : (provider?.id ?? "");
  // A model picked for the own configuration is not the stand-in's.
  const kept = provider && provider.id !== providerId ? {} : picked;
  const ownUnavailable = !provider && !missingLocalAccount && agent.ownOff;
  const accountSignedOut =
    provider?.kind === ProviderKind.AGENT_ACCOUNT && provider.state === AgentState.SIGNED_OUT;
  const accountUnavailable = missingLocalAccount || accountSignedOut;
  const hidden = provider ? undefined : hiddenOwnModelIds(agent);
  const models =
    ownUnavailable || accountUnavailable
      ? []
      : modelsWith(agent, provider).filter((m) => !hidden?.has(m.id));
  // Free model ids are valid choices, even when absent from the catalog.
  const ofProvider = ofAgent.filter((u) => u.provider === providerKey);
  const remembered = kept.model ?? ofProvider.find((u) => !hidden?.has(u.model))?.model;
  // Through a provider a model is named, never the agent's default; a
  // bridge's or local agent account's models include its own default.
  const bridged = provider?.kind === ProviderKind.BRIDGE;
  const agentAccount = provider?.kind === ProviderKind.AGENT_ACCOUNT;
  const model =
    ownUnavailable || accountUnavailable
      ? ""
      : bridged
        ? (remembered ?? "")
        : agentAccount
          ? (remembered ?? (models.find((m) => m.id === "") ?? models[0])?.id ?? "")
          : provider
            ? remembered || models[0]?.id || ""
            : (remembered ?? (models.find((m) => m.id === "") ?? models[0])?.id ?? "");
  const effort = accountUnavailable
    ? ""
    : (kept.effort ?? ofProvider.find((u) => u.model === model)?.effort ?? "");
  const fixed = defaultPermissions?.[agent.id];
  const permission =
    picked.permission ??
    (agent.permissions.some((p) => p.id === fixed) ? fixed : ofAgent[0]?.permission);
  return {
    agent: agent.id,
    provider: providerKey,
    model,
    effort:
      bridged || models.find((m) => m.id === model)?.efforts.some((e) => e.id === effort)
        ? effort
        : "",
    permission: agent.permissions.find((p) => p.id === permission)?.id ?? defaultPermission(agent),
  };
}

// defaultPermission is the level a new session starts at: the one marked
// default, else the agent's first.
export function defaultPermission(agent: Agent): string {
  return agent.permissions.find((p) => p.default)?.id ?? agent.permissions[0]?.id ?? "";
}

export function changeDraftChoice(
  agents: Agent[],
  providers: Provider[],
  used: readonly Used[],
  choices: DraftChoices,
  field: keyof DraftChoices,
  value: string,
  defaultPermissions?: Readonly<Record<string, string>>,
): DraftChoices {
  const { agent, provider } = choices;
  const next =
    field === "agent"
      ? { agent: value }
      : field === "provider"
        ? { agent, permission: choices.permission, provider: value }
        : field === "model"
          ? { agent, provider, permission: choices.permission, model: value }
          : { ...choices, [field]: value };
  return draftChoices(agents, providers, used, next, false, defaultPermissions);
}

// applyDraftPick computes the partial pick to persist after applying changes:
// permission is persisted only when explicitly chosen by the user (and retained
// across provider/model/effort changes, cleared on agent switch), so inherited
// defaults stay live when Settings change.
export function applyDraftPick(
  agents: Agent[],
  providers: Provider[],
  used: readonly Used[],
  currentPick: Partial<DraftChoices>,
  changes: readonly (readonly [keyof DraftChoices, string])[],
  defaultPermissions?: Readonly<Record<string, string>>,
  noProject = false,
): Partial<DraftChoices> {
  let now = draftChoices(agents, providers, used, currentPick, noProject, defaultPermissions);
  let explicitPermission =
    currentPick.agent && currentPick.agent !== now.agent ? undefined : currentPick.permission;
  for (const [field, value] of changes) {
    now = changeDraftChoice(agents, providers, used, now, field, value, defaultPermissions);
    if (field === "agent") {
      explicitPermission = undefined;
    } else if (field === "permission") {
      explicitPermission = now.permission;
    }
  }
  const next: Partial<DraftChoices> = {
    agent: now.agent,
    provider: now.provider,
    model: now.model,
    effort: now.effort,
  };
  if (explicitPermission !== undefined) {
    next.permission = explicitPermission;
  }
  return next;
}

export function draftReason({
  synced,
  offline,
  hasAgent,
  ownOff,
  accountIssue,
  creating,
  branch,
  needsProject,
}: {
  synced: boolean;
  offline: boolean;
  hasAgent: boolean;
  ownOff?: boolean;
  accountIssue?: "missing" | "signedOut" | undefined;
  creating: boolean;
  branch: string;
  needsProject?: boolean;
}): MessageKey | undefined {
  if (!synced) return undefined;
  if (offline) return "draft.machineOffline";
  if (!hasAgent) return "draft.noAgent";
  if (ownOff) return "session.ownModelOff";
  if (accountIssue === "missing") return "draft.accountRemoved";
  if (accountIssue === "signedOut") return "draft.accountSignedOut";
  if (needsProject) return "draft.terminalNeedsProject";
  if (creating && /\s/.test(branch)) return "draft.branchSpaces";
  return undefined;
}
