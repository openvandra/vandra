import { type Agent, AgentState, type Provider, ProviderKind } from "@vandra/app";
import { type DefaultPermissionPreference, resolveUnifiedPermission } from "./defaultPermission.ts";
import type { MessageKey } from "./messages.ts";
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
  if (!agent?.agentAccounts) return undefined;
  if (!providerId) return agent.state === AgentState.SIGNED_OUT ? "signedOut" : undefined;
  const p = providersFor(providers, agent).find((x) => x.id === providerId);
  if (!p) return "missing";
  if (p.kind === ProviderKind.AGENT_ACCOUNT && p.state === AgentState.SIGNED_OUT)
    return "signedOut";
  return undefined;
}

// draftChoices is a draft's choices: those picked, else as the latest
// conversation that matches those before them chose (used, latest first),
// with any device-wide default permission taking precedence over used.
export function draftChoices(
  agents: Agent[],
  providers: Provider[],
  used: readonly DraftChoices[],
  chosen: Partial<DraftChoices> = {},
  noProject = false,
  defaultPermissionPref?: DefaultPermissionPreference,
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
    fallbacks.find((a) => a.id === fallbacks.map((candidate) => candidate.id).sort()[0]);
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
  const defaultAccountSignedOut =
    !provider &&
    !missingLocalAccount &&
    agent.agentAccounts &&
    agent.state === AgentState.SIGNED_OUT;
  const accountSignedOut =
    defaultAccountSignedOut ||
    (provider?.kind === ProviderKind.AGENT_ACCOUNT && provider.state === AgentState.SIGNED_OUT);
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
  const explicitPermission =
    picked.permission && agent.permissions.find((p) => p.id === picked.permission)?.id;
  const resolved = resolveUnifiedPermission(agent, defaultPermissionPref);
  const permission =
    explicitPermission ??
    (resolved.kind === "matched"
      ? resolved.id
      : resolved.kind === "unsupported"
        ? ""
        : picked.permission !== undefined
          ? defaultPermission(agent)
          : (agent.permissions.find((p) => p.id === ofAgent[0]?.permission)?.id ??
            defaultPermission(agent)));
  return {
    agent: agent.id,
    provider: providerKey,
    model,
    effort:
      bridged || models.find((m) => m.id === model)?.efforts.some((e) => e.id === effort)
        ? effort
        : "",
    permission,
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
  used: readonly DraftChoices[],
  choices: DraftChoices,
  field: keyof DraftChoices,
  value: string,
  defaultPermissionPref?: DefaultPermissionPreference,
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
  return draftChoices(agents, providers, used, next, false, defaultPermissionPref);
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
