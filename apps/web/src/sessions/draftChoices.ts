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

// draftChoices is a draft's choices: those picked, else as the latest
// conversation that matches those before them chose (used, latest first).
export function draftChoices(
  agents: Agent[],
  providers: Provider[],
  used: readonly Used[],
  picked: Partial<DraftChoices> = {},
): DraftChoices {
  const agentId = picked.agent ?? used[0]?.agent;
  const agent =
    agents.find((a) => a.id === agentId) ?? agents.find((a) => a.id === defaultAgent(agents));
  if (!agent) return { agent: "", provider: "", model: "", effort: "", permission: "" };
  const ofAgent = used.filter((u) => u.agent === agent.id);
  const providerId = picked.provider ?? ofAgent[0]?.provider;
  const usable = providersFor(providers, agent);
  // A signed-out agent's own configuration cannot run, nor one turned
  // off: its first provider stands in.
  const provider =
    usable.find((p) => p.id === providerId) ??
    (agent.ownOff || agent.state === AgentState.SIGNED_OUT ? usable[0] : undefined);
  const providerKey = provider?.id ?? "";
  // A model picked for the own configuration is not the stand-in's.
  const kept = provider && provider.id !== providerId ? {} : picked;
  const ownUnavailable = !provider && agent.ownOff;
  const hidden = provider ? undefined : hiddenOwnModelIds(agent);
  const models = ownUnavailable
    ? []
    : modelsWith(agent, provider).filter((m) => !hidden?.has(m.id));
  // Free model ids are valid choices, even when absent from the catalog.
  const ofProvider = ofAgent.filter((u) => u.provider === providerKey);
  const remembered = kept.model ?? ofProvider.find((u) => !hidden?.has(u.model))?.model;
  // Through a provider a model is named, never the agent's default; a
  // bridge's models are its engine's, whose default is one.
  const model =
    ownUnavailable
      ? ""
      : provider?.kind === ProviderKind.BRIDGE
        ? (remembered ?? "")
        : provider
          ? remembered || models[0]?.id || ""
          : (remembered ?? (models.find((m) => m.id === "") ?? models[0])?.id ?? "");
  const effort = kept.effort ?? ofProvider.find((u) => u.model === model)?.effort ?? "";
  const permission = picked.permission ?? ofAgent[0]?.permission;
  return {
    agent: agent.id,
    provider: providerKey,
    model,
    effort: models.find((m) => m.id === model)?.efforts.some((e) => e.id === effort) ? effort : "",
    permission:
      agent.permissions.find((p) => p.id === permission)?.id ?? agent.permissions[0]?.id ?? "",
  };
}

export function changeDraftChoice(
  agents: Agent[],
  providers: Provider[],
  used: readonly Used[],
  choices: DraftChoices,
  field: keyof DraftChoices,
  value: string,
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
  return draftChoices(agents, providers, used, next);
}

export function draftReason({
  synced,
  offline,
  hasAgent,
  ownOff,
  creating,
  branch,
}: {
  synced: boolean;
  offline: boolean;
  hasAgent: boolean;
  ownOff?: boolean;
  creating: boolean;
  branch: string;
}): MessageKey | undefined {
  if (!synced) return undefined;
  if (offline) return "draft.machineOffline";
  if (!hasAgent) return "draft.noAgent";
  if (ownOff) return "session.ownModelOff";
  if (creating && /\s/.test(branch)) return "draft.branchSpaces";
  return undefined;
}
