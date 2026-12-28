import { create } from "@bufbuild/protobuf";
import {
  type Agent,
  type AgentOwnProvider,
  AgentState,
  type Model,
  ModelSchema,
  type Provider,
  ProviderKind,
  ProviderModelMode,
} from "@vandra/app";
import { maskText, placeholder } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import {
  formatContextWindow,
  isFreeModel,
  patternMatchedIds,
  sortModelIdsNewestFirst,
} from "./modelOrder.ts";

type ProviderAccess = Pick<Provider, "kind" | "dialects"> & Partial<Pick<Provider, "agent">>;

// bridgeDialects are those a bridge's fronts speak.
const bridgeDialects = ["anthropic.messages", "openai.responses"];

// serves lists the dialects an endpoint or a bridge is reached through.
function serves(p: ProviderAccess): string[] {
  return p.kind === ProviderKind.BRIDGE ? bridgeDialects : p.dialects;
}

// dialectOf is the dialect agent reaches p through, the one it prefers of
// those p serves.
function dialectOf(agent: Agent, p: ProviderAccess): string | undefined {
  const served = serves(p);
  return agent.providerDialects.find((d) => served.includes(d));
}

// canUse says whether sessions of agent can use p.
function canUse(agent: Agent, p: ProviderAccess): boolean {
  if (p.kind === ProviderKind.ACCOUNT) return agent.claudeAccount;
  if (p.kind === ProviderKind.AGENT_ACCOUNT)
    return Boolean(agent.agentAccounts && p.agent === agent.id);
  return dialectOf(agent, p) !== undefined;
}

// usesProviders says whether agent can do without its own configuration.
export const usesProviders = (agent: Agent) =>
  agent.providerDialects.length > 0 || agent.claudeAccount || agent.agentAccounts;

// providersFor lists the providers agent can use, by name.
export function providersFor(providers: Provider[], agent: Agent | undefined): Provider[] {
  if (!agent) return [];
  return byName(providers.filter((p) => canUse(agent, p)));
}

export function byName(providers: Provider[]): Provider[] {
  return providers.toSorted((a, b) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id));
}

// usersOf lists the agents that can use p.
export function usersOf(p: ProviderAccess, agents: Agent[]): Agent[] {
  return agents.filter((a) => canUse(a, p));
}

// agentsOf lists the agents that reach providers through dialect.
export function agentsOf(dialect: string, agents: Agent[]): Agent[] {
  return agents.filter((a) => a.providerDialects.includes(dialect));
}

export const agentNames = (agents: Agent[]): string => agents.map((a) => a.name || a.id).join(", ");

// spokenDialects are the dialects some of agents speak, in their order.
export const spokenDialects = (agents: Agent[]): string[] => [
  ...new Set(agents.flatMap((a) => a.providerDialects)),
];

// offeredTo are the model ids p offers agent through the dialect agent
// reaches it through, honoring modelMode and modelPatterns, sorted newest first.
function offeredTo(agent: Agent, p: Provider): string[] {
  const d = dialectOf(agent, p);
  const mode = p.modelMode;
  const metaMap = p.modelMeta;
  if (mode === ProviderModelMode.NONE) return [];
  if (d === undefined) {
    return sortModelIdsNewestFirst(
      [...new Set(Object.values(p.models).flatMap((m) => m.ids))],
      metaMap,
    );
  }
  const listed = p.listed[d]?.ids ?? [];
  if (mode === ProviderModelMode.FREE) {
    return sortModelIdsNewestFirst(
      listed.filter((id) => isFreeModel(id, metaMap[id])),
      metaMap,
    );
  }
  if (mode === ProviderModelMode.PICKED) {
    const chosen = p.models[d]?.ids ?? [];
    if (p.modelPatterns.length === 0) return chosen;
    const matched = patternMatchedIds(p.modelPatterns, listed, metaMap);
    const extra = sortModelIdsNewestFirst(
      listed.filter((id) => matched.has(id) && !chosen.includes(id)),
      metaMap,
    );
    return [...chosen, ...extra];
  }
  return sortModelIdsNewestFirst(listed, metaMap);
}

// modelsWith are the models a session of agent can use with provider: the
// ones it lists, after the default, or else the agent's own when the provider
// has not narrowed the selection (NONE, FREE, and PICKED keep empty results).
// A local agent account uses strictly its own observed models and never
// borrows agent.models.
export function modelsWith(agent: Agent, provider: Provider | undefined): Model[] {
  if (!provider) return agent.models;
  if (provider.kind === ProviderKind.AGENT_ACCOUNT) return provider.accountModels;
  if (provider.modelMode === ProviderModelMode.NONE) return [];
  // Through a provider a model is named: the agent's default is the
  // account's to choose, which the Node does not know.
  const offered = offeredTo(agent, provider);
  if (offered.length === 0) {
    if (
      provider.modelMode === ProviderModelMode.FREE ||
      provider.modelMode === ProviderModelMode.PICKED
    ) {
      return [];
    }
    return agent.models.filter((m) => m.id !== "");
  }
  return offered.map((id) => {
    const meta = provider.modelMeta[id];
    const cw = formatContextWindow(meta?.contextWindow);
    const detail = [cw, meta?.price].filter(Boolean).join(" · ");
    return create(ModelSchema, {
      id,
      name: id,
      family: provider.families[id] ?? "",
      ...(meta?.price ? { price: detail } : cw ? { description: cw } : {}),
    });
  });
}

// modelsForChoice returns the models for choice's provider id: agent's own
// when empty, the matching provider's models when present, or none when a
// non-empty provider is missing or deleted.
export function modelsForChoice(agent: Agent, providers: Provider[], providerId: string): Model[] {
  if (!providerId) return agent.models;
  const provider = providers.find((p) => p.id === providerId);
  return provider ? modelsWith(agent, provider) : [];
}

// ownModelProviders follows the agent's declared associations for opaque model IDs.
export function ownModelProviders(agent: Agent): Map<string, AgentOwnProvider> {
  const byModel = new Map<string, AgentOwnProvider>();
  if (agent.ownProvidersSupported) {
    for (const provider of agent.ownProviders) {
      for (const model of provider.models) byModel.set(model, provider);
    }
  }
  return byModel;
}

export function hiddenOwnModelIds(agent: Agent): Set<string> {
  const hidden = new Set(agent.ownHiddenProviders);
  return new Set(
    agent.ownProvidersSupported
      ? agent.ownProviders.filter((p) => hidden.has(p.id)).flatMap((p) => p.models)
      : [],
  );
}

// providerAddress says where p is: a catalogued provider by its catalog
// id, site and region, a relay by its URL, or a local agent account by its
// tier/email or signed-out status.
export function providerAddress(
  p: Pick<Provider, "kind" | "target"> & Partial<Pick<Provider, "account" | "state">>,
): string {
  if (p.kind === ProviderKind.ACCOUNT) return t("providers.accountCommand");
  if (p.kind === ProviderKind.AGENT_ACCOUNT) {
    if (p.state === AgentState.SIGNED_OUT) return t("providers.ownSignedOut");
    return [p.account?.label, p.account?.email].filter(Boolean).join(" · ");
  }
  const target = p.target?.target;
  if (target?.case === "manual")
    return target.value.baseUrl.replace(/^https?:\/\//, "").replace(/\/+$/, "");
  if (target?.case === "catalog")
    return [target.value.provider, target.value.site, target.value.region]
      .filter(Boolean)
      .join(" · ");
  return "";
}

// providerReach says which machines hold a provider: all of the Network's,
// or node, the one it is kept on, alone.
export const providerReach = (node: string | undefined, masked = false): string =>
  node === undefined
    ? t("providers.everywhere")
    : t("providers.onlyOn", { node: masked ? placeholder : node });

export const providerLabel = (name: string, machine: boolean, masked: boolean) =>
  masked ? (machine ? placeholder : maskText(name)) : name;

// A continuation can carry a nested, escaped callback. Match the Node's
// decoding limit and reject deeper nesting.
function safeVerificationFields(raw: string): boolean {
  for (let depth = 0; depth < 4; depth++) {
    for (const field of raw.split(/[?#&;]/)) {
      const name = field.split("=", 1)[0]!.replace(/[_-]/g, "").toLowerCase();
      if (/^(?:(?:auth|authorization|device|user)?code|codeverifier)$/.test(name)) return false;
      if (/^(?:access|refresh|id|oauth|auth|bearer|session)?token$/.test(name)) return false;
      if (/^(?:clientsecret|apikey|password|passwd)$/.test(name)) return false;
    }
    if (!/%[\da-f]{2}/i.test(raw)) return true;
    raw = decodeURIComponent(raw);
  }
  return false;
}

export function providerAccountLink(
  raw: string,
  kind: "challenge" | "verification",
): URL | undefined {
  if (kind === "verification" && !raw.startsWith("https://accounts.google.com/")) return;
  if (!/^https:\/\//i.test(raw) || /[\s\\\p{Cc}\p{Cf}]/u.test(raw)) return;
  if (raw.length > 2048 || new TextEncoder().encode(raw).length > 2048) return;
  try {
    if (kind === "verification" && !safeVerificationFields(raw)) return;
    const link = new URL(raw);
    return link.username || link.password ? undefined : link;
  } catch {
    return undefined;
  }
}

// everyAgent is each agent the Network's machines run, once: the
// providers are the Network's, for any of them.
export function everyAgent(lists: Agent[][]): Agent[] {
  const seen = new Map<string, Agent>();
  for (const agent of lists.flat()) if (!seen.has(agent.id)) seen.set(agent.id, agent);
  return [...seen.values()];
}
