import {
  type Agent,
  AgentState,
  type LimitWindow,
  type Model,
  type Provider,
  ProviderKind,
  type ProviderLimits,
} from "@vandra/app";
import type {
  ModelOption,
  ModelPlace,
  ModelScope,
  ModelGroup as NativeGroup,
} from "agentui/native";
import { accountName, bridgeOf } from "../../../web/src/sessions/bridge.ts";
import { effortFor, effortSteps } from "../../../web/src/sessions/modelChoice.ts";
import { familyHeading } from "../../../web/src/sessions/modelFamily.ts";
import { modelId as modelIdPattern } from "../../../web/src/sessions/modelId.ts";
import { modelLabel } from "../../../web/src/sessions/modelLabel.ts";
import { agentFolds, viaLabel } from "../../../web/src/sessions/modelVia.ts";
import {
  accountWindow,
  limitsFor,
  noPlanLimits,
  type PlanLimits,
  tightestWindow,
} from "../../../web/src/sessions/planLimits.ts";
import {
  hiddenOwnModelIds,
  modelsForChoice,
  modelsWith,
  ownModelProviders,
  providersFor,
  usesProviders,
} from "../shared/providers.ts";

export function pickerLimits(
  limits: PlanLimits,
  choice: { provider: string; agent: string },
  providers: Provider[],
) {
  const source = providers.find((p) => p.id === choice.provider);
  return source?.kind === ProviderKind.BRIDGE && source.exitId
    ? limits.get(source.id)
    : limitsFor(limits, choice, providers);
}

export type ModelGroup = NativeGroup & { models: ModelOption[] };
export type ModelSelection = { provider: string; model: string; effort: string };
export type ModelMachine = { node: string; name: string };
export type GroupLimitInfo = {
  row?: ProviderLimits;
  window?: LimitWindow | null;
};

const SCOPE_SEP = "\u0004";
export const modelKey = (provider: string, model: string) => JSON.stringify([provider, model]);

export function scopedId(scope: string, id: string): string {
  return `${scope}${SCOPE_SEP}${id}`;
}

export function fromScopedId(id: string): { scope?: string; id: string } {
  const at = id.indexOf(SCOPE_SEP);
  return at < 0 ? { id } : { scope: id.slice(0, at), id: id.slice(at + 1) };
}

function dialect(agent: Agent, provider: Provider): string | undefined {
  const served =
    provider.kind === ProviderKind.BRIDGE
      ? ["anthropic.messages", "openai.responses"]
      : provider.dialects;
  return agent.providerDialects.find((name) => served.includes(name));
}

export function compatibleProviders(agent: Agent, providers: readonly Provider[]): Provider[] {
  return providers
    .filter((provider) =>
      provider.kind === ProviderKind.ACCOUNT
        ? agent.claudeAccount
        : dialect(agent, provider) !== undefined,
    )
    .sort((a, b) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id));
}

function defaultOf(listed: readonly Model[]): Model | undefined {
  const own = listed.find((m) => m.id === "" && m.standsFor);
  return own && listed.find((m) => m.id !== "" && m.name === own.standsFor);
}

function resolvedModel(listed: readonly Model[], id: string): Model | undefined {
  const target = defaultOf(listed);
  if (target && id === target.id) return listed.find((m) => m.id === "") ?? target;
  return listed.find((m) => m.id === id);
}

function pickedModelKey(agent: Agent, providers: Provider[], value: ModelSelection): string {
  const target = defaultOf(modelsForChoice(agent, providers, value.provider));
  return modelKey(value.provider, target && value.model === target.id ? "" : value.model);
}

function stripPriceParens(price: string): string {
  return price.replace(/\s*\(.*\)$/, "");
}

function buildOptionsForSource(
  agent: Agent,
  provider: Provider | undefined,
  current: ModelSelection | undefined,
  defaultLabel: string,
  otherFamily: string,
): ModelOption[] {
  const srcId = provider?.id ?? "";
  const listed = modelsWith(agent, provider);
  const target = defaultOf(listed);
  const own = listed.find((m) => m.id === "");
  const families = listed.some((m) => m.family);
  const native = srcId === "" ? ownModelProviders(agent) : new Map();
  const hidden = srcId === "" ? hiddenOwnModelIds(agent) : new Set<string>();
  const sectionOf = (m: Model) =>
    !families || m === target || m.id === ""
      ? {}
      : { section: m.family ? familyHeading(m.family) : otherFamily };

  const models: ModelOption[] = listed
    .filter((m) => !(target && m === own))
    .map((m) => {
      const picks = m === target && own ? own : m;
      const detail = stripPriceParens(m.price) || m.description;
      const route = srcId === "" ? native.get(m.id) : undefined;
      return {
        id: modelKey(srcId, picks.id),
        label:
          m.id === "" && m.standsFor
            ? `${defaultLabel} · ${m.standsFor}`
            : m.name || m.id || defaultLabel,
        ...(route ? { badge: route.name || route.id } : {}),
        ...(detail && detail !== route?.id && detail !== route?.name ? { detail } : {}),
        ...sectionOf(m),
        ...effortSteps(picks, defaultLabel),
      };
    });

  const rank = (m: ModelOption) =>
    m.section === undefined ? 0 : m.section === otherFamily ? 2 : 1;
  models.sort((a, b) => rank(a) - rank(b));

  if (
    current &&
    srcId === current.provider &&
    current.model &&
    !listed.some((m) => m.id === current.model) &&
    (srcId !== "" || !hidden.has(current.model))
  ) {
    const route = srcId === "" ? native.get(current.model) : undefined;
    models.unshift({
      id: modelKey(srcId, current.model),
      label: current.model,
      ...(route ? { badge: route.name || route.id } : {}),
    });
  }
  return models;
}

function bridgePlaceId(provider: Provider): string {
  return provider.exitId ? `exit:${provider.exitId}` : provider.node || provider.id;
}

function bridgePlaceName(provider: Provider, machineNames: ReadonlyMap<string, string>): string {
  const id = bridgePlaceId(provider);
  const known =
    machineNames.get(id) ?? (provider.node ? machineNames.get(provider.node) : undefined);
  if (known) return known;
  const parts = provider.name
    .split(" · ")
    .map((s) => s.trim())
    .filter(Boolean);
  if (parts.length >= 2) return parts[0]!;
  return provider.exitId ? `Exit ${provider.exitId}` : provider.name || id;
}

function shortBridgeLabel(
  provider: Provider,
  placeName: string,
  agentName: string,
  ownLabel: string,
): string {
  let parts = provider.name
    .split(" · ")
    .map((s) => s.trim())
    .filter(Boolean);
  if (parts.length > 1 && parts[0]?.toLowerCase() === placeName.toLowerCase()) {
    parts = parts.slice(1);
  }
  if (
    parts.length > 1 &&
    (parts[0]?.toLowerCase() === agentName.toLowerCase() ||
      parts[0]?.toLowerCase() === provider.engine.toLowerCase())
  ) {
    parts = parts.slice(1);
  }
  if (parts.length === 0) return provider.engineProvider || agentName || ownLabel;
  return parts.join(" · ");
}

/**
 * Legacy flat-compatible helper kept for callers and tests that only pass
 * `(agent, providers, ownLabel, defaultLabel)`. Now enriches every option with
 * price-first detail, model families, native route badges, and collapsed defaults.
 */
export function modelGroups(
  agent: Agent,
  providers: readonly Provider[],
  ownLabel: string,
  defaultLabel: string,
  otherFamily = "Other",
): ModelGroup[] {
  const list = [...providers];
  const ownName = accountName(agent) ?? ownLabel;
  const ownless =
    agent.ownOff ||
    (agent.state === AgentState.SIGNED_OUT && compatibleProviders(agent, list).length > 0);
  const groups: ModelGroup[] = [];
  if (!ownless) {
    groups.push({
      id: "",
      label: ownName,
      models: buildOptionsForSource(agent, undefined, undefined, defaultLabel, otherFamily),
    });
  }
  for (const provider of compatibleProviders(agent, list)) {
    groups.push({
      id: provider.id,
      label: provider.name || ownLabel,
      models: buildOptionsForSource(agent, provider, undefined, defaultLabel, otherFamily),
    });
  }
  return groups;
}

export interface ModelPickerModel {
  groups: ModelGroup[];
  places: ModelPlace[];
  scopes: ModelScope[];
  here: string;
  activePlace: string;
  value: string | null;
  valueLabel: string;
  showGroup: boolean;
  showGroupIcon: boolean;
  showEffort: boolean;
  canProvide: boolean;
  triggerWindow?: LimitWindow;
  groupAgent: Map<string, string>;
  sectionAgent: Map<string, string>;
  groupLimits: Map<string, GroupLimitInfo>;
  bridgeGroupIds: Set<string>;
  closedSectionsFor: (place: string, scope: string, folded: Record<string, boolean>) => string[];
  select: (
    pickedId: string,
    currentEffort: string,
  ) => { agent: string; choice: ModelSelection } | undefined;
  /** The effort asked for if that agent's model has it, else its default. */
  keepEffort: (agent: string, choice: ModelSelection, effort: string) => string;
  resolveCustom: (
    rawId: string,
    at: { group?: string | null; scope?: string | null; place?: string | null },
  ) => { agent: string; choice: ModelSelection } | undefined;
}

export function buildModelPicker(input: {
  agent: Agent;
  agents?: readonly Agent[];
  providers: readonly Provider[];
  limits?: PlanLimits;
  machines?: readonly ModelMachine[];
  nodeResourceId?: string;
  nodeName?: string;
  value: ModelSelection;
  unsetChosen?: boolean;
  unsetLabel?: string;
  ownLabel: string;
  defaultLabel: string;
  otherFamily?: string;
  localMachineLabel?: string;
  terminalLabel?: string;
}): ModelPickerModel {
  const {
    agent,
    providers,
    value,
    ownLabel,
    defaultLabel,
    otherFamily = "Other",
    localMachineLabel = "This machine",
    terminalLabel = defaultLabel,
  } = input;
  const allProviders = [...providers];
  const limits = input.limits ?? noPlanLimits;
  const choosing = input.agents && input.agents.length > 1 ? [...input.agents] : [agent];
  const multiScope = choosing.length > 1;
  const knownAgents = new Map<string, Agent>(
    [...(input.agents ?? []), agent].map((a) => [a.id, a]),
  );
  const here = input.nodeResourceId || "local";
  const hereName = input.nodeName || localMachineLabel;
  const machineNames = new Map<string, string>([[here, hereName]]);
  for (const m of input.machines ?? []) {
    if (m.node && m.name) machineNames.set(m.node, m.name);
  }

  const bridgeProviders = allProviders.filter((p) => p.kind === ProviderKind.BRIDGE);
  const placeOrder: string[] = [here];
  const seenPlaces = new Set<string>([here]);
  for (const bp of bridgeProviders) {
    const pid = bridgePlaceId(bp);
    if (!seenPlaces.has(pid)) {
      seenPlaces.add(pid);
      placeOrder.push(pid);
      if (!machineNames.has(pid)) machineNames.set(pid, bridgePlaceName(bp, machineNames));
    }
  }
  const hasPlaces = placeOrder.length > 1;
  const marked = multiScope || hasPlaces;

  const groupAgent = new Map<string, string>();
  const sectionAgent = new Map<string, string>();
  const groupLimits = new Map<string, GroupLimitInfo>();
  const bridgeGroupIds = new Set<string>();
  const groups: ModelGroup[] = [];

  for (const runner of choosing) {
    const mine = runner.id === agent.id;
    const runnerName = runner.name || runner.id;
    sectionAgent.set(runnerName, runner.id);
    // A terminal agent chooses its own model: its one row starts it.
    if (runner.terminal) {
      const gid = multiScope ? scopedId(runner.id, "own") : "own";
      const id = modelKey("", "");
      groupAgent.set(gid, runner.id);
      groups.push({
        id: gid,
        label: runnerName,
        ...(multiScope ? { scope: runner.id } : {}),
        ...(hasPlaces ? { place: here } : {}),
        models: [{ id: multiScope ? scopedId(runner.id, id) : id, label: terminalLabel }],
      });
      continue;
    }

    const localProviders = providersFor(allProviders, runner).filter(
      (p) => p.kind !== ProviderKind.BRIDGE,
    );
    const ownName = accountName(runner) ?? (marked ? runnerName : ownLabel);
    const ownless =
      runner.ownOff ||
      ((mine ? value.provider !== "" : false) &&
        runner.state === AgentState.SIGNED_OUT &&
        localProviders.length > 0);

    const localSources: (Provider | undefined)[] = [
      ...(ownless ? [] : [undefined]),
      ...localProviders,
    ];
    for (const src of localSources) {
      const rawGroupId = src?.id ?? "";
      const models = buildOptionsForSource(
        runner,
        src,
        mine ? value : undefined,
        defaultLabel,
        otherFamily,
      );
      if (rawGroupId === "" && models.length === 0) continue;
      const gid = multiScope ? scopedId(runner.id, rawGroupId || "own") : rawGroupId || "own";
      const choiceKey = { agent: runner.id, provider: rawGroupId };
      const row = limitsFor(limits, choiceKey, allProviders);
      const win = accountWindow(limits, choiceKey, allProviders);
      if (row || win !== undefined) groupLimits.set(gid, { row, window: win });
      groupAgent.set(gid, runner.id);

      groups.push({
        id: gid,
        label: src ? src.name || src.id : ownName,
        ...(marked ? { section: runnerName } : {}),
        ...(multiScope ? { scope: runner.id } : {}),
        ...(hasPlaces ? { place: here } : {}),
        models: multiScope ? models.map((m) => ({ ...m, id: scopedId(runner.id, m.id) })) : models,
      });
    }

    // Group compatible bridge providers under their remote machine (place) & engine (section).
    const compatibleBridges = providersFor(allProviders, runner).filter(
      (p) => p.kind === ProviderKind.BRIDGE,
    );
    // Keep runner's own engine first within each machine, matching Web's bridgeGroups.
    const sortedBridges = compatibleBridges.toSorted((a, b) => {
      const aOwn = Number((a.engine || runner.id) === runner.id);
      const bOwn = Number((b.engine || runner.id) === runner.id);
      if (aOwn !== bOwn) return bOwn - aOwn;
      return a.name.localeCompare(b.name) || a.id.localeCompare(b.id);
    });

    for (const bp of sortedBridges) {
      const pid = bridgePlaceId(bp);
      const pName = machineNames.get(pid) ?? bridgePlaceName(bp, machineNames);
      const engineId = bp.engine || runner.id;
      const engineAgent = knownAgents.get(engineId);
      const engineName = engineAgent?.name || engineId;
      sectionAgent.set(engineName, engineId);

      const models = buildOptionsForSource(
        engineAgent ?? runner,
        bp,
        mine ? value : undefined,
        defaultLabel,
        otherFamily,
      );
      const gid = multiScope ? scopedId(runner.id, bp.id) : bp.id;
      bridgeGroupIds.add(gid);
      if (bp.exitId) {
        const row = limits.get(bp.id);
        groupLimits.set(gid, { row, window: tightestWindow(row) ?? null });
      }
      if (engineId !== runner.id) groupAgent.set(gid, engineId);

      groups.push({
        id: gid,
        label: shortBridgeLabel(bp, pName, engineName, ownLabel),
        section: engineName,
        ...(multiScope ? { scope: runner.id } : {}),
        ...(hasPlaces ? { place: pid } : {}),
        models: multiScope ? models.map((m) => ({ ...m, id: scopedId(runner.id, m.id) })) : models,
      });
    }
  }

  const places: ModelPlace[] = hasPlaces
    ? placeOrder.map((id) => ({
        id,
        label: machineNames.get(id) ?? id,
        dot: id === here,
      }))
    : [];

  const scopes: ModelScope[] = multiScope
    ? choosing.map((a) => ({ id: a.id, label: a.name || a.id }))
    : [];

  const currentBridge = bridgeOf(allProviders, value.provider);
  const bridged = currentBridge && allProviders.find((p) => p.id === value.provider);
  const activePlace = bridged ? bridgePlaceId(bridged) : here;
  const rawPicked = pickedModelKey(agent, allProviders, value);
  const pickerValue = input.unsetChosen
    ? null
    : multiScope
      ? scopedId(agent.id, rawPicked)
      : rawPicked;

  const chosenGroup = groups.find((g) => g.models.some((m) => m.id === pickerValue));
  const chosenModel = chosenGroup?.models.find((m) => m.id === pickerValue);
  const models = modelsForChoice(agent, allProviders, value.provider);
  const model = resolvedModel(models, value.model);
  const effort = model?.efforts.find((e) => e.id === value.effort);
  const row = pickerLimits(limits, { provider: value.provider, agent: agent.id }, allProviders);
  const triggerWindow = tightestWindow(row);

  const via = currentBridge
    ? {
        node: currentBridge.node,
        agent: currentBridge.engine,
        provider: currentBridge.engineProvider,
      }
    : { node: here, agent: agent.id, provider: value.provider };
  const account =
    !currentBridge && !via.provider && !chosenModel?.badge ? accountName(agent) : undefined;
  const viaInfo = viaLabel({
    runsOn: { node: here, agent: agent.id },
    via,
    account,
    machine: currentBridge ? (machineNames.get(currentBridge.node) ?? "") : "",
    source:
      chosenGroup?.label || allProviders.find((p) => p.id === value.provider)?.name || ownLabel,
    agentName: chosenGroup?.label || agent.name || agent.id,
    model:
      chosenModel?.label ||
      model?.name ||
      (value.model ? catalogModelName(agent, value.model) : defaultLabel),
    effort: effort && { id: effort.id, name: effort.name || effort.id },
    defaultEffort: model?.defaultEffort,
  });

  const valueLabel = input.unsetChosen
    ? input.unsetLabel || defaultLabel
    : chosenModel?.label ||
      model?.name ||
      (value.model ? catalogModelName(agent, value.model) : defaultLabel);

  const showGroup = !!(value.provider || viaInfo.agent || account);
  const showGroupIcon = viaInfo.agent !== undefined;
  const showEffort = !!effort && effort.id !== (model?.defaultEffort ?? "");
  const canProvide = choosing.some((a) => !a.terminal && usesProviders(a));

  const closedSectionsFor = (
    shownPlace: string,
    shownScope: string,
    folded: Record<string, boolean>,
  ): string[] => {
    const shown = groups.filter(
      (g) => (!multiScope || g.scope === shownScope) && (!hasPlaces || g.place === shownPlace),
    );
    const sections = [...new Set(shown.flatMap((g) => (g.section ? [g.section] : [])))];
    if (sections.length === 0) return [];
    const folds = agentFolds(
      sections.map((name) => ({
        id: sectionAgent.get(name) ?? name,
        name,
        sources: shown.filter((g) => g.section === name).map((g) => ({ id: g.id, name: g.label })),
      })),
      shownScope,
      shownPlace === activePlace ? (currentBridge?.engine ?? agent.id) : undefined,
      new Set(),
    );
    const openMap: Record<string, boolean> = {
      ...Object.fromEntries(folds.map((f) => [f.agent.name, f.open])),
      ...folded,
    };
    return sections.filter((name) => openMap[name] === false);
  };

  const select = (
    pickedId: string,
    currentEffort: string,
  ): { agent: string; choice: ModelSelection } | undefined => {
    const found = groups.find((g) => g.models.some((m) => m.id === pickedId && !m.disabled));
    if (!found) return undefined;
    const { scope = agent.id, id } = fromScopedId(pickedId);
    let parsed: [string, string];
    try {
      parsed = JSON.parse(id) as [string, string];
    } catch {
      return undefined;
    }
    const targetAgent = choosing.find((a) => a.id === scope) ?? agent;
    const sameSource = targetAgent.id === agent.id && parsed[0] === value.provider;
    const nextModel = sameSource
      ? resolvedModel(modelsForChoice(targetAgent, allProviders, parsed[0]), parsed[1])
      : undefined;
    return {
      agent: targetAgent.id,
      choice: {
        provider: parsed[0],
        model: parsed[1],
        effort: effortFor(nextModel, currentEffort),
      },
    };
  };

  const keepEffort = (runner: string, choice: ModelSelection, asked: string) =>
    effortFor(
      resolvedModel(
        modelsForChoice(
          choosing.find((a) => a.id === runner) ?? agent,
          allProviders,
          choice.provider,
        ),
        choice.model,
      ),
      asked,
    );

  const resolveCustom = (
    rawId: string,
    at: { group?: string | null; scope?: string | null; place?: string | null },
  ): { agent: string; choice: ModelSelection } | undefined => {
    const id = rawId.trim();
    if (!modelIdPattern.test(id)) return undefined;
    const runnerId = at.scope ?? agent.id;
    const runner = choosing.find((a) => a.id === runnerId) ?? agent;
    if (runner.terminal) return undefined;
    if (at.place && hasPlaces && at.place !== here) return undefined;
    let provider = "";
    if (at.group) {
      if (bridgeGroupIds.has(at.group)) return undefined;
      const rawGroup = fromScopedId(at.group).id;
      provider = rawGroup === "own" ? "" : rawGroup;
    } else {
      if (currentBridge) return undefined;
      provider = runnerId === agent.id ? value.provider : "";
    }
    if (!provider && runner.ownOff) return undefined;
    return { agent: runner.id, choice: { provider, model: id, effort: "" } };
  };

  return {
    groups,
    places,
    scopes,
    here,
    activePlace,
    value: pickerValue,
    valueLabel,
    showGroup,
    showGroupIcon,
    showEffort,
    canProvide,
    triggerWindow,
    groupAgent,
    sectionAgent,
    groupLimits,
    bridgeGroupIds,
    closedSectionsFor,
    select,
    keepEffort,
    resolveCustom,
  };
}

/** How hard the chosen model can be asked to think. */
export function effortOptions(
  agent: Agent | undefined,
  providers: readonly Provider[],
  choice: { provider: string; model: string },
  defaultLabel: string,
) {
  const model =
    agent && resolvedModel(modelsForChoice(agent, [...providers], choice.provider), choice.model);
  return (model && effortSteps(model, defaultLabel).efforts) ?? [];
}

export function selectModel(
  groups: readonly ModelGroup[],
  id: string,
  effort: string,
): ModelSelection | undefined {
  for (const group of groups) {
    const model = group.models.find((option) => option.id === id);
    if (!model) continue;
    const raw = fromScopedId(model.id).id;
    const parsed: [string, string] = JSON.parse(raw);
    return {
      provider: parsed[0],
      model: parsed[1],
      effort: model.efforts?.some((option) => option.value === effort) ? effort : "",
    };
  }
  return undefined;
}

export function catalogModelName(agent: Agent | undefined, id: string): string {
  return agent?.models.find((model) => model.id === id)?.name || modelLabel(id);
}
