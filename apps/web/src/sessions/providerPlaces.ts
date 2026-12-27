import { ApiIcon } from "@hugeicons/core-free-icons";
import type { IconSvgElement } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import {
  type Agent,
  discoverAgentModels,
  type Provider,
  ProviderKind,
  refreshAgents,
} from "@vandra/app";
import { t } from "../shared/messages.ts";
import { type ProviderPreset, presetOf } from "./providerCatalog.ts";
import { byName, usesProviders } from "./providers.ts";
import type { ProviderSelection, Route } from "./route.ts";

// ProviderPlace is a provider set up, or one to set up, as the providers
// are listed.
export type ProviderPlace = {
  selection: ProviderSelection;
  name: string;
  icon: IconSvgElement;
  provider?: Provider;
  preset?: ProviderPreset;
  // node is the Node whose agents' own configurations it is.
  node?: OwnNode;
};

// OwnNode is a Node as its agents' own configurations are listed: route
// names it in a route, none for the entry Node's.
export type OwnNode = { key: string; route?: string; name: string; os?: string; agents: Agent[] };

// ownAgents are a Node's agents that could do without their own
// configuration, through a provider.
export const ownAgents = (agents: Agent[]) => agents.filter(usesProviders);

export type ProviderPlaces = {
  services: ProviderPlace[];
  compatible: ProviderPlace[];
  accounts: ProviderPlace[];
  // own: each Node whose agents could do without their own configuration.
  own: ProviderPlace[];
  // add: what can be set up next; a service once, an endpoint or an
  // account any number of times.
  add: ProviderPlace[];
};

// providerPlaces groups the Network's providers, and each Node whose
// agents' own configurations they can stand in for. Bridges are not
// listed: each is made for a conversation, by the Node that runs it.
export function providerPlaces(
  providers: Provider[],
  presets: ProviderPreset[],
  nodes: OwnNode[] = [],
): ProviderPlaces {
  const shown = byName(providers.filter((p) => p.kind !== ProviderKind.BRIDGE));
  const offered = (p: Provider) => presetOf(p, presets);
  const saved = (provider: Provider): ProviderPlace => {
    const preset = offered(provider);
    return {
      selection: { id: provider.id },
      name: provider.name,
      icon: preset?.icon ?? ApiIcon,
      provider,
      ...(preset ? { preset } : {}),
    };
  };
  const endpoints = presets.filter((p) => p.kind === ProviderKind.ENDPOINT);
  const toAdd = (preset: ProviderPreset): ProviderPlace => ({
    selection: { preset: preset.id },
    name: preset.name,
    icon: preset.icon,
    preset,
  });
  const accountPresets = presets.filter(
    (p) => p.kind === ProviderKind.ACCOUNT || p.kind === ProviderKind.AGENT_ACCOUNT,
  );
  return {
    services: endpoints.flatMap((preset) => shown.filter((p) => offered(p) === preset).map(saved)),
    compatible: shown.filter((p) => p.kind === ProviderKind.ENDPOINT && !offered(p)).map(saved),
    accounts: shown
      .filter((p) => p.kind === ProviderKind.ACCOUNT || p.kind === ProviderKind.AGENT_ACCOUNT)
      .map(saved),
    own: nodes
      .filter((node) => ownAgents(node.agents).length > 0)
      .map((node) => ({ selection: { own: true }, name: node.name, icon: ApiIcon, node })),
    add: [
      ...endpoints.filter((preset) => !shown.some((p) => offered(p) === preset)).map(toAdd),
      { selection: { preset: "endpoint" }, name: t("providers.endpointName"), icon: ApiIcon },
      ...accountPresets.map(toAdd),
    ],
  };
}

// placeKey tells places apart.
export const placeKey = ({ selection: s, node }: ProviderPlace) =>
  "id" in s ? s.id : "own" in s ? `own/${node?.key}` : `new/${s.preset}`;

// placeRoute is the route that shows place, on the Node at, if another
// than the entry, unless it is a Node's own.
export const placeRoute = (place: ProviderPlace, at?: string): Route => {
  const node = place.node ? place.node.route : at;
  return { kind: "providers", selection: place.selection, ...(node ? { node } : {}) };
};

// Antigravity discovers models on demand without a provider catalog.
export const canDiscoverModels = (agent: Agent) =>
  (agent.ownProvidersSupported || agent.id === "agy-acp") &&
  !agent.newWorkDisabled &&
  !agent.ownOff &&
  !agent.terminal;

// A picker can close or switch agents before discovery finishes. The
// Node may still publish models, but its reply belongs to the old view.
export function discoverForPicker(
  client: Pick<Remote, "command">,
  agent: string,
  finish: (status: "ready" | "failed") => void,
) {
  let live = true;
  void discoverAgentModels(client, agent).then(
    () => live && finish("ready"),
    () => live && finish("failed"),
  );
  return () => {
    live = false;
  };
}

// The Node refreshes session-based catalogs with the agent. Only provider
// extensions need a separate discovery request here.
export async function refreshOwnConfiguration(client: Pick<Remote, "command">, agent: Agent) {
  const out = await refreshAgents(client, agent.id);
  if (out.accepted && agent.ownProvidersSupported && canDiscoverModels(agent)) {
    await discoverAgentModels(client, agent.id);
  }
  return out;
}

// A touch picker keeps its machine and agent choices private until Done.
// Offer the host Node's own settings, where the reader chooses which
// agent to refresh. Shared conversations have no workspace Node here.
export function modelRefreshRoute(node: string | undefined, agents: Agent[]): Route | undefined {
  if (!node || !agents.some((a) => !a.terminal && a.ownProvidersSupported && usesProviders(a)))
    return undefined;
  return { kind: "providers", node, selection: { own: true } };
}

// ownOffLabel says how many of a Node's own configurations are off: "Off"
// for all.
export const ownOffLabel = (node: OwnNode) => {
  const n = ownOffCount(node);
  return n === ownAgents(node.agents).length
    ? t("providers.ownOff")
    : t("providers.ownOffSome", { n });
};

// ownOffCount says how many of a Node's agents' own configurations are off.
export const ownOffCount = (node: OwnNode) => ownAgents(node.agents).filter((a) => a.ownOff).length;

// placeSections are the places under their headings, in order, leaving
// out a heading with nothing under it.
export function placeSections(
  places: ProviderPlaces,
): { id: keyof ProviderPlaces; title: string; places: ProviderPlace[] }[] {
  const order = ["services", "compatible", "accounts", "own", "add"] as const;
  return order
    .map((id) => ({ id, title: t(`providers.${id}`), places: places[id] }))
    .filter((s) => s.places.length > 0);
}
