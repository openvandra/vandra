import {
  ApiIcon,
  ChatGptIcon,
  ClaudeIcon,
  DeepseekIcon,
  KimiAiIcon,
  RouteIcon,
} from "@hugeicons/core-free-icons";
import type { IconSvgElement } from "@hugeicons/react";
import {
  type Agent,
  type CatalogProvider,
  type Provider,
  type ProviderCatalog,
  ProviderKind,
} from "@vandra/app";
import { t } from "../shared/messages.ts";
import { agentMark } from "./agentIcon.tsx";

// ProviderPreset is a kind of provider to set up: a Claude account, a local
// agent account, or a provider the Node's model catalog describes.
export type ProviderPreset = {
  // id is "claude" for a Claude account, "agent-account:<agent>" for a local
  // agent account, else the catalog's provider id.
  id: string;
  name: string;
  kind: ProviderKind;
  icon: IconSvgElement;
  catalog?: CatalogProvider;
  agent?: string;
};

const accountPreset: ProviderPreset = {
  id: "claude",
  name: "Claude account",
  kind: ProviderKind.ACCOUNT,
  icon: ClaudeIcon,
};

// icons are the marks of the catalogued providers that have one.
const icons: Record<string, IconSvgElement> = {
  anthropic: ClaudeIcon,
  openai: ChatGptIcon,
  openrouter: RouteIcon,
  deepseek: DeepseekIcon,
  moonshot: KimiAiIcon,
};

// catalogPresets are what can be set up: a Claude account where an agent
// can use one, local agent accounts for agents that declare agentAccounts,
// and every provider of the catalog.
export function catalogPresets(
  catalog: ProviderCatalog | undefined,
  agents: Agent[],
  providers: Provider[],
): ProviderPreset[] {
  const account =
    agents.some((a) => a.claudeAccount) || providers.some((p) => p.kind === ProviderKind.ACCOUNT);
  const accountAgents = new Map<string, string>();
  for (const a of agents) {
    if (a.agentAccounts) accountAgents.set(a.id, a.name || a.id);
  }
  for (const p of providers) {
    if (p.kind === ProviderKind.AGENT_ACCOUNT && p.agent && !accountAgents.has(p.agent)) {
      const a = agents.find((x) => x.id === p.agent);
      accountAgents.set(p.agent, a?.name || p.agent);
    }
  }
  const localAccountPresets: ProviderPreset[] = [...accountAgents.entries()].map(
    ([agentId, agentName]) => ({
      id: `agent-account:${agentId}`,
      name: t("providers.agentAccountName", { agent: agentName }),
      kind: ProviderKind.AGENT_ACCOUNT,
      icon: agentMark(agentId),
      agent: agentId,
    }),
  );
  return [
    ...(catalog?.providers ?? []).map((p) => ({
      id: p.id,
      name: p.name || p.id,
      kind: ProviderKind.ENDPOINT,
      icon: icons[p.id] ?? ApiIcon,
      catalog: p,
    })),
    ...(account ? [accountPreset] : []),
    ...localAccountPresets,
  ];
}

// presetAccess is a preset as an agent could use it: through every
// dialect the catalogued provider serves.
export const presetAccess = (preset: ProviderPreset) => ({
  kind: preset.kind,
  dialects: [
    ...new Set(preset.catalog?.sites.flatMap((s) => s.endpoints.flatMap((e) => e.dialects)) ?? []),
  ],
  ...(preset.agent ? { agent: preset.agent } : {}),
  target: undefined,
});

// presetOf is the preset provider was set up from, of presets: the
// account's, the local agent account's, or the catalogued provider its
// target names.
export function presetOf(
  provider: Provider,
  presets: ProviderPreset[],
): ProviderPreset | undefined {
  if (provider.kind === ProviderKind.ACCOUNT) return presets.find((p) => p === accountPreset);
  if (provider.kind === ProviderKind.AGENT_ACCOUNT)
    return presets.find((p) => p.kind === ProviderKind.AGENT_ACCOUNT && p.agent === provider.agent);
  const target = provider.target?.target;
  if (provider.kind !== ProviderKind.ENDPOINT || target?.case !== "catalog") return undefined;
  return presets.find((p) => p.catalog?.id === target.value.provider);
}
