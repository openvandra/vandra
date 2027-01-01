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
import { accountName, bridgeOf } from "../shared/bridge.ts";
import { effortFor, effortSteps } from "../shared/modelChoice.ts";
import { familyHeading } from "../shared/modelFamily.ts";
import { modelId as modelIdPattern } from "../shared/modelId.ts";
import { modelLabel } from "../shared/modelLabel.ts";
import { agentFolds, viaLabel } from "../shared/modelVia.ts";
import {
  accountWindow,
  limitsFor,
  noPlanLimits,
  type PlanLimits,
  tightestWindow,
} from "../shared/planLimits.ts";
import {
  hiddenOwnModelIds,
  modelsForChoice,
  modelsWith,
  ownModelProviders,
  providersFor,
  usesProviders,
} from "../shared/providers.ts";
import { agentDisplayName, vendorForProvider } from "../shared/vendor.ts";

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
export type ModelMachine = { node: string; name: string; offline?: boolean };
export type GroupLimitInfo = {
  row?: ProviderLimits;
  window?: LimitWindow | null;
};
export type SourceNotice = {
  kind: "signedOut" | "modelUnavailable" | "unconfirmed";
  accountName: string;
  message: string;
};

const SCOPE_SEP = "\u0004";
export const SIGNED_OUT_TRIGGER_GROUP = "__signed_out_trigger__";
export const modelKey = (provider: string, model: string) => JSON.stringify([provider, model]);

export function scopedId(scope: string, id: string): string {
  return `${scope}${SCOPE_SEP}${id}`;
}

export function fromScopedId(id: string): { scope?: string; id: string } {
  const at = id.indexOf(SCOPE_SEP);
  return at < 0 ? { id } : { scope: id.slice(0, at), id: id.slice(at + 1) };
}

/** Agents eligible to appear in new-conversation and model pickers. */
export function draftSelectableAgents(agents: readonly Agent[]): Agent[] {
  return agents.filter((agent) => !agent.newWorkDisabled && !agent.terminal);
}

/** Whether a free-form typed model id is accepted for this agent/source. */
export function canCustomModelFor(agent: Agent | undefined, provider?: Provider): boolean {
  if (!agent || agent.terminal || agent.newWorkDisabled) return false;
  if (isSourceSignedOut(agent, provider)) return false;
  if (
    provider &&
    (provider.kind === ProviderKind.AGENT_ACCOUNT || provider.kind === ProviderKind.BRIDGE)
  ) {
    return false;
  }
  return agent.providerDialects.length > 0 || agent.ownProvidersSupported || agent.claudeAccount;
}

function dialect(agent: Agent, provider: Provider): string | undefined {
  const served =
    provider.kind === ProviderKind.BRIDGE
      ? ["anthropic.messages", "openai.responses"]
      : provider.dialects;
  return agent.providerDialects.find((name) => served.includes(name));
}

export function isSignedOutAgentAccount(provider: Provider | undefined): boolean {
  return provider?.kind === ProviderKind.AGENT_ACCOUNT && provider.state === AgentState.SIGNED_OUT;
}

/**
 * Unified signed-out check for local-account agents: covers both default
 * sign-in (provider undefined) and named AGENT_ACCOUNT providers.
 */
export function isSourceSignedOut(agent: Agent | undefined, provider?: Provider): boolean {
  if (provider) return isSignedOutAgentAccount(provider);
  return Boolean(agent?.agentAccounts && agent.state === AgentState.SIGNED_OUT);
}

export function compatibleProviders(agent: Agent, providers: readonly Provider[]): Provider[] {
  return providers
    .filter((provider) =>
      provider.kind === ProviderKind.ACCOUNT
        ? agent.claudeAccount
        : provider.kind === ProviderKind.AGENT_ACCOUNT
          ? Boolean(agent.agentAccounts && provider.agent === agent.id)
          : dialect(agent, provider) !== undefined,
    )
    .sort((a, b) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id));
}

/**
 * Classifies whether a choice's account/model needs an explicit warning.
 * Only reports "unavailable" when the account itself is signed out or genuinely
 * omits the chosen model, and reports "unconfirmed" when the source cannot be
 * recognized (never borrowing default sign-in data).
 */
export function sourceModelNotice(input: {
  agent: Agent | undefined;
  providers: readonly Provider[];
  providerId: string;
  modelId: string;
  defaultSignInLabel: string;
  signedOutNamed: (account: string) => string;
  modelUnavailable: (model: string, account: string) => string;
  unconfirmed: (source: string) => string;
}): SourceNotice | undefined {
  const {
    agent,
    providers,
    providerId,
    modelId,
    defaultSignInLabel,
    signedOutNamed,
    modelUnavailable,
    unconfirmed,
  } = input;
  if (providerId) {
    const raw = providers.find((p) => p.id === providerId);
    const usable = agent
      ? providersFor([...providers], agent).find((p) => p.id === providerId)
      : undefined;
    if (!raw || !usable) {
      const source = raw?.name || providerId;
      return { kind: "unconfirmed", accountName: source, message: unconfirmed(source) };
    }
    if (usable.kind === ProviderKind.AGENT_ACCOUNT) {
      const name = usable.name || usable.id;
      if (usable.state === AgentState.SIGNED_OUT) {
        return { kind: "signedOut", accountName: name, message: signedOutNamed(name) };
      }
      if (
        usable.accountModels.length > 0 &&
        modelId !== "" &&
        !usable.accountModels.some((m) => m.id === modelId)
      ) {
        return {
          kind: "modelUnavailable",
          accountName: name,
          message: modelUnavailable(modelLabel(modelId), name),
        };
      }
    }
    return undefined;
  }
  if (agent?.agentAccounts) {
    const name = defaultSignInLabel;
    if (agent.state === AgentState.SIGNED_OUT) {
      return { kind: "signedOut", accountName: name, message: signedOutNamed(name) };
    }
    if (agent.models.length > 0 && modelId !== "" && !agent.models.some((m) => m.id === modelId)) {
      return {
        kind: "modelUnavailable",
        accountName: name,
        message: modelUnavailable(modelLabel(modelId), name),
      };
    }
  }
  return undefined;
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

/**
 * Estimates whether a left-rail group row has room for both the full account
 * name and a right-hand quota/status label without truncating the account name.
 */
export function fitsRailEnd(label: string, endText: string, railInnerPx = 116): boolean {
  const measure = (text: string, widePx: number, narrowPx: number) => {
    let px = 0;
    for (const ch of text) {
      px += ch.codePointAt(0)! > 0x2e7f ? widePx : narrowPx;
    }
    return px;
  };
  return measure(label, 13, 6.5) + 8 + measure(endText, 11, 6.5) <= railInnerPx;
}

function buildOptionsForSource(
  agent: Agent,
  provider: Provider | undefined,
  current: ModelSelection | undefined,
  defaultLabel: string,
  otherFamily: string,
  compactDefault = false,
): ModelOption[] {
  const srcId = provider?.id ?? "";
  if (isSourceSignedOut(agent, provider)) {
    // A signed-out account (default or named) has no runnable models; show only its notice.
    return [];
  }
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
      const defaultRow = m.id === "" && Boolean(m.standsFor);
      const detail =
        stripPriceParens(m.price) ||
        m.description ||
        (defaultRow && compactDefault ? defaultLabel : "");
      const route = srcId === "" ? native.get(m.id) : undefined;
      return {
        id: modelKey(srcId, picks.id),
        label: defaultRow
          ? compactDefault
            ? m.standsFor
            : `${defaultLabel} · ${m.standsFor}`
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

  // Keep an empty local-account catalog genuinely empty instead of fabricating
  // a selectable row or injecting a stale current model into an empty list.
  const emptyLocalAccount =
    listed.length === 0 && (provider?.kind === ProviderKind.AGENT_ACCOUNT || agent.agentAccounts);
  if (
    !emptyLocalAccount &&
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

// Two Exits from the same host share provider.node and merge into one machine
// tab; entries without a node stay distinct by exitId or provider id.
function bridgePlaceId(provider: Provider): string {
  if (provider.node) return provider.node;
  return provider.exitId ? `exit:${provider.exitId}` : provider.id;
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
  _signedOutLabel = "Signed out · Sign in again",
): ModelGroup[] {
  const list = [...providers];
  const ownName = accountName(agent) ?? ownLabel;
  const compatible = compatibleProviders(agent, list);
  // Local agent accounts are explicit choices and never hide the default sign-in.
  const standIns = compatible.filter((p) => p.kind !== ProviderKind.AGENT_ACCOUNT);
  const ownless = agent.ownOff || (agent.state === AgentState.SIGNED_OUT && standIns.length > 0);
  const groups: ModelGroup[] = [];
  if (!ownless) {
    groups.push({
      id: "",
      label: ownName,
      models: buildOptionsForSource(agent, undefined, undefined, defaultLabel, otherFamily),
    });
  }
  for (const provider of compatible) {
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
  currentSignedOut: boolean;
  hasLockedHeader: boolean;
  triggerAccount?: string;
  signedOutTriggerGroup?: ModelGroup;
  signedOutTriggerLabel?: string;
  suppressSignedOutHeaderGroup?: string;
  triggerWindow?: LimitWindow;
  notice?: SourceNotice;
  groupAgent: Map<string, string>;
  groupProvider: Map<string, string>;
  sectionAgent: Map<string, string>;
  groupLimits: Map<string, GroupLimitInfo>;
  groupSignedOut: Map<string, string>;
  groupTitles: Map<string, string>;
  groupSubtitles: Map<string, string>;
  groupNotices: Map<string, SourceNotice>;
  bridgeGroupIds: Set<string>;
  placesForScope: (scope: string) => ModelPlace[];
  canCustomFor: (scope: string, place: string) => boolean;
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
  accountLocked?: boolean;
  unsetChosen?: boolean;
  unsetLabel?: string;
  ownLabel: string;
  defaultLabel: string;
  defaultSignInLabel?: string;
  defaultSignInShortLabel?: string;
  otherFamily?: string;
  localMachineLabel?: string;
  offlineLabel?: string;
  terminalLabel?: string;
  signedOutLabel?: string;
  signedOutNamedLabel?: (account: string) => string;
  modelUnavailableLabel?: (model: string, account: string) => string;
  unconfirmedLabel?: (source: string) => string;
}): ModelPickerModel {
  const {
    agent,
    providers,
    value,
    ownLabel,
    defaultLabel,
    defaultSignInLabel = "Default sign-in",
    defaultSignInShortLabel = "Default",
    otherFamily = "Other",
    localMachineLabel = "This machine",
    offlineLabel = "Offline",
    terminalLabel = defaultLabel,
    signedOutNamedLabel = (account: string) =>
      `${account} is signed out. Sign in again or choose another model.`,
    modelUnavailableLabel = (model: string, account: string) =>
      `${model} is not listed by ${account}.`,
    unconfirmedLabel = (source: string) => `Unable to confirm source (${source}).`,
  } = input;
  const allProviders = [...providers];
  const limits = input.limits ?? noPlanLimits;
  // Use selectable agents when a caller passes an agent list, falling back to
  // the current agent for single-agent sessions or when none are selectable.
  const filteredAgents = input.agents ? draftSelectableAgents(input.agents) : undefined;
  const choosing = filteredAgents && filteredAgents.length > 0 ? filteredAgents : [agent];
  const multiScope = choosing.length > 1;
  const fallbackRunner = !multiScope ? choosing[0]! : agent;
  const knownAgents = new Map<string, Agent>(
    [...(input.agents ?? []), agent].map((a) => [a.id, a]),
  );
  const here = input.nodeResourceId || "local";
  const hereName = input.nodeName || localMachineLabel;
  const machineNames = new Map<string, string>([[here, hereName]]);
  const offlinePlaces = new Set<string>();
  for (const m of input.machines ?? []) {
    if (m.node && m.name) machineNames.set(m.node, m.name);
    if (m.node && m.offline) offlinePlaces.add(m.node);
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

  const currentNotice = sourceModelNotice({
    agent,
    providers: allProviders,
    providerId: value.provider,
    modelId: value.model,
    defaultSignInLabel,
    signedOutNamed: signedOutNamedLabel,
    modelUnavailable: modelUnavailableLabel,
    unconfirmed: unconfirmedLabel,
  });

  const groupAgent = new Map<string, string>();
  const groupProvider = new Map<string, string>();
  const sectionAgent = new Map<string, string>();
  const groupLimits = new Map<string, GroupLimitInfo>();
  const groupSignedOut = new Map<string, string>();
  const groupTitles = new Map<string, string>();
  const groupSubtitles = new Map<string, string>();
  const groupNotices = new Map<string, SourceNotice>();
  const bridgeGroupIds = new Set<string>();
  const scopePlaces = new Map<string, Set<string>>();
  const scopeLocalSources = new Map<string, (Provider | undefined)[]>();
  const rawGroups: (ModelGroup & { _scope: string; _place: string })[] = [];

  const recordPlace = (scope: string, place: string) => {
    let set = scopePlaces.get(scope);
    if (!set) {
      set = new Set();
      scopePlaces.set(scope, set);
    }
    set.add(place);
  };

  for (const runner of choosing) {
    const mine = runner.id === agent.id;
    const runnerName = agentDisplayName(runner);
    sectionAgent.set(runnerName, runner.id);
    if (runner.terminal) {
      const gid = multiScope ? scopedId(runner.id, "own") : "own";
      const id = modelKey("", "");
      groupAgent.set(gid, runner.id);
      recordPlace(runner.id, here);
      rawGroups.push({
        id: gid,
        label: runnerName,
        ...(multiScope ? { scope: runner.id } : {}),
        models: [{ id: multiScope ? scopedId(runner.id, id) : id, label: terminalLabel }],
        _scope: runner.id,
        _place: here,
      });
      continue;
    }

    const locked = Boolean(input.accountLocked && runner.agentAccounts);
    const localProviders = providersFor(allProviders, runner).filter(
      (p) => p.kind !== ProviderKind.BRIDGE,
    );
    const compatibleBridges = locked
      ? []
      : providersFor(allProviders, runner).filter((p) => p.kind === ProviderKind.BRIDGE);
    const runnerRemotePlaces = new Set(compatibleBridges.map(bridgePlaceId));
    const runnerHasPlaces = runnerRemotePlaces.size > 0;
    const marked = multiScope || runnerHasPlaces;
    const localAccountCount =
      (runner.ownOff ? 0 : 1) +
      localProviders.filter((p) => p.kind === ProviderKind.AGENT_ACCOUNT).length;
    const hasMultiAccounts = Boolean(runner.agentAccounts && localAccountCount >= 2);
    // Local agent accounts are explicit choices and never hide the default sign-in.
    const standIns = localProviders.filter((p) => p.kind !== ProviderKind.AGENT_ACCOUNT);
    const ownName = hasMultiAccounts
      ? defaultSignInShortLabel
      : (accountName(runner) ?? (marked ? runnerName : ownLabel));
    const ownHeaderTitle = hasMultiAccounts ? defaultSignInLabel : ownName;
    const ownless =
      runner.ownOff ||
      ((mine ? value.provider !== "" : false) &&
        runner.state === AgentState.SIGNED_OUT &&
        standIns.length > 0);

    let localSources: (Provider | undefined)[];
    if (locked && mine) {
      if (value.provider === "") {
        localSources = runner.ownOff ? [] : [undefined];
      } else {
        const matched = localProviders.find((p) => p.id === value.provider);
        localSources = matched ? [matched] : [];
      }
    } else {
      localSources = [...(ownless ? [] : [undefined]), ...localProviders];
      // When the active choice is a signed-out account (default or named,
      // which has 0 models), place it first in its rail so opening the picker
      // lands directly on its notice.
      if (mine) {
        const outIdx = localSources.findIndex(
          (src) => (src?.id ?? "") === value.provider && isSourceSignedOut(runner, src),
        );
        if (outIdx > 0) {
          const [chosenOut] = localSources.splice(outIdx, 1);
          localSources.unshift(chosenOut);
        }
      }
    }

    for (const src of localSources) {
      const rawGroupId = src?.id ?? "";
      const signedOut = isSourceSignedOut(runner, src);
      const acctLabel = src ? src.name || src.id : ownName;
      const acctHeaderTitle = src ? src.name || src.id : ownHeaderTitle;
      const models = buildOptionsForSource(
        runner,
        src,
        mine ? value : undefined,
        defaultLabel,
        otherFamily,
        hasMultiAccounts && !src,
      );
      // Keep the agent's own group for local-account agents (even with 0 models
      // or when signed out) so the default sign-in stays visible in the rail.
      if (
        rawGroupId === "" &&
        models.length === 0 &&
        localProviders.length > 0 &&
        !hasMultiAccounts &&
        !(locked && mine) &&
        !signedOut
      )
        continue;
      const gid = multiScope ? scopedId(runner.id, rawGroupId || "own") : rawGroupId || "own";
      if (signedOut) {
        groupSignedOut.set(gid, signedOutNamedLabel(acctHeaderTitle));
      } else {
        const choiceKey = {
          agent: runner.id,
          provider: rawGroupId,
          account: src ? undefined : runner.account,
        };
        const row = limitsFor(limits, choiceKey, allProviders);
        const win = accountWindow(limits, choiceKey, allProviders);
        if (row || win !== undefined) groupLimits.set(gid, { row, window: win });
      }
      if (hasMultiAccounts || (locked && mine)) {
        const tier = src ? src.account?.label : runner.account?.label;
        if (tier && tier !== acctHeaderTitle) groupSubtitles.set(gid, tier);
        groupTitles.set(gid, acctHeaderTitle);
      }
      if (mine && rawGroupId === value.provider && currentNotice) {
        groupNotices.set(gid, currentNotice);
      }
      groupAgent.set(gid, runner.id);
      const catalogProviderId =
        src?.kind === ProviderKind.ACCOUNT
          ? "claude"
          : src?.target?.target.case === "catalog"
            ? src.target.target.value.provider
            : undefined;
      if (catalogProviderId && vendorForProvider(catalogProviderId)) {
        groupProvider.set(gid, catalogProviderId);
      }
      recordPlace(runner.id, here);
      const localList = scopeLocalSources.get(runner.id);
      if (localList) localList.push(src);
      else scopeLocalSources.set(runner.id, [src]);

      // A locked single-account session renders its title and quota in
      // groupHeader; omit the duplicate small single-group heading row.
      const hideSingleHeading = locked && mine;
      rawGroups.push({
        id: gid,
        label: hideSingleHeading ? "" : acctLabel,
        ...(marked && !hideSingleHeading ? { section: runnerName } : {}),
        ...(multiScope ? { scope: runner.id } : {}),
        models: multiScope ? models.map((m) => ({ ...m, id: scopedId(runner.id, m.id) })) : models,
        _scope: runner.id,
        _place: here,
      });
    }

    // If an active choice points to an unrecognized source (old Node, unknown
    // kind, or removed account), show an unconfirmed placeholder rather than
    // borrowing default sign-in models or limits.
    if (mine && value.provider !== "" && currentNotice?.kind === "unconfirmed") {
      const gid = multiScope ? scopedId(runner.id, value.provider) : value.provider;
      const rawId = modelKey(value.provider, value.model);
      groupTitles.set(gid, currentNotice.accountName);
      groupNotices.set(gid, currentNotice);
      groupAgent.set(gid, runner.id);
      recordPlace(runner.id, here);
      rawGroups.push({
        id: gid,
        label: currentNotice.accountName,
        ...(marked ? { section: runnerName } : {}),
        ...(multiScope ? { scope: runner.id } : {}),
        models: [
          {
            id: multiScope ? scopedId(runner.id, rawId) : rawId,
            label: value.model || defaultLabel,
            disabled: true,
          },
        ],
        _scope: runner.id,
        _place: here,
      });
    }

    // Group compatible bridge providers under their merged real machine (place)
    // and engine (section), keeping runner's own engine first.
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
      if (bp.exitId && !offlinePlaces.has(pid)) {
        const row = limits.get(bp.id);
        groupLimits.set(gid, { row, window: tightestWindow(row) ?? null });
      }
      if (engineId !== runner.id) groupAgent.set(gid, engineId);
      recordPlace(runner.id, pid);

      rawGroups.push({
        id: gid,
        label: shortBridgeLabel(bp, pName, engineName, ownLabel),
        section: engineName,
        ...(multiScope ? { scope: runner.id } : {}),
        models: multiScope ? models.map((m) => ({ ...m, id: scopedId(runner.id, m.id) })) : models,
        _scope: runner.id,
        _place: pid,
      });
    }
  }

  const currentBridge = bridgeOf(allProviders, value.provider);
  const bridged = currentBridge && allProviders.find((p) => p.id === value.provider);
  const activePlace = bridged ? bridgePlaceId(bridged) : here;
  if (activePlace) recordPlace(agent.id, activePlace);

  const placesCache = new Map<string, ModelPlace[]>();
  const placesForScope = (scope: string): ModelPlace[] => {
    const effectiveScope = !multiScope ? fallbackRunner.id : scope;
    const cached = placesCache.get(effectiveScope);
    if (cached) return cached;
    const present = scopePlaces.get(effectiveScope);
    const hasRemote = present ? [...present].some((id) => id !== here) : false;
    if (!present || (present.size <= 1 && !hasRemote)) {
      placesCache.set(effectiveScope, []);
      return [];
    }
    const ordered = placeOrder.filter((id) => present.has(id));
    for (const id of present) {
      if (!ordered.includes(id)) ordered.push(id);
    }
    const baseNames = new Map(ordered.map((id) => [id, machineNames.get(id) ?? id]));
    const byName = new Map<string, string[]>();
    for (const [id, name] of baseNames) {
      const list = byName.get(name) ?? [];
      list.push(id);
      byName.set(name, list);
    }
    const shortTag = (id: string, siblings: readonly string[]): string => {
      const clean = id.replace(/^exit:/, "");
      const prefix = clean.slice(0, 6);
      const prefixCollides = siblings.some(
        (other) => other !== id && other.replace(/^exit:/, "").slice(0, 6) === prefix,
      );
      return prefixCollides ? clean.slice(-6) : prefix;
    };
    const result = ordered.map((id) => {
      const base = baseNames.get(id) ?? id;
      const siblings = byName.get(base) ?? [id];
      const duplicate = siblings.length > 1;
      const distinct = duplicate
        ? id === here
          ? `${base} (${localMachineLabel})`
          : `${base} (${shortTag(id, siblings)})`
        : base;
      const offline = offlinePlaces.has(id);
      return {
        id,
        label: offline ? `${distinct} · ${offlineLabel}` : distinct,
        dot: id === here && !offline,
      };
    });
    placesCache.set(effectiveScope, result);
    return result;
  };

  // Tag groups with `place` whenever their scope renders a machine bar.
  const groups: ModelGroup[] = rawGroups.map(({ _scope, _place, ...group }) => ({
    ...group,
    ...(placesForScope(_scope).length > 0 ? { place: _place } : {}),
  }));
  const places = placesForScope(fallbackRunner.id);

  const scopeNameCounts = new Map<string, number>();
  for (const runner of choosing) {
    const base = agentDisplayName(runner);
    scopeNameCounts.set(base, (scopeNameCounts.get(base) ?? 0) + 1);
  }
  const scopeLabelFor = (runner: Agent) => {
    const base = agentDisplayName(runner);
    if ((scopeNameCounts.get(base) ?? 0) > 1 && base.toLowerCase() !== runner.id.toLowerCase()) {
      return `${base} (${runner.id})`;
    }
    return base;
  };
  const scopes: ModelScope[] = multiScope
    ? choosing.map((a) => ({ id: a.id, label: scopeLabelFor(a) }))
    : [];

  const rawPicked =
    currentNotice?.kind === "unconfirmed"
      ? modelKey(value.provider, value.model)
      : pickedModelKey(agent, allProviders, value);
  const pickerValue = input.unsetChosen
    ? null
    : multiScope
      ? scopedId(agent.id, rawPicked)
      : rawPicked;

  const chosenGroup = groups.find((g) => g.models.some((m) => m.id === pickerValue));
  const chosenModel = chosenGroup?.models.find((m) => m.id === pickerValue);
  const models =
    currentNotice?.kind === "unconfirmed"
      ? []
      : modelsForChoice(agent, allProviders, value.provider);
  const model = resolvedModel(models, value.model);
  const effort = model?.efforts.find((e) => e.id === value.effort);
  const activePlaceOffline = offlinePlaces.has(activePlace);
  const row =
    currentNotice?.kind === "unconfirmed" || activePlaceOffline
      ? undefined
      : pickerLimits(limits, { provider: value.provider, agent: agent.id }, allProviders);
  const triggerWindow = tightestWindow(row);

  const via = currentBridge
    ? {
        node: currentBridge.node,
        agent: currentBridge.engine,
        provider: currentBridge.engineProvider,
      }
    : { node: here, agent: agent.id, provider: value.provider };
  const activeLocalProviders = providersFor(allProviders, agent).filter(
    (p) => p.kind !== ProviderKind.BRIDGE,
  );
  const activeAccountCount =
    (agent.ownOff ? 0 : 1) +
    activeLocalProviders.filter((p) => p.kind === ProviderKind.AGENT_ACCOUNT).length;
  const multiAccountAgent = Boolean(agent.agentAccounts && activeAccountCount >= 2);
  const currentProvider = value.provider
    ? allProviders.find((p) => p.id === value.provider)
    : undefined;
  const account =
    !currentBridge && !via.provider && !chosenModel?.badge && !multiAccountAgent
      ? accountName(agent)
      : undefined;
  const baseModelLabel =
    chosenModel?.label ||
    model?.name ||
    (value.model
      ? currentNotice?.kind === "unconfirmed"
        ? value.model
        : catalogModelName(agent, value.model, currentProvider, value.provider)
      : defaultLabel);
  const viaInfo = viaLabel({
    runsOn: { node: here, agent: agent.id },
    via,
    account,
    machine: currentBridge ? (machineNames.get(currentBridge.node) ?? "") : "",
    source: chosenGroup?.label || currentProvider?.name || ownLabel,
    agentName: chosenGroup?.label || agentDisplayName(agent),
    model: baseModelLabel,
    effort: effort && { id: effort.id, name: effort.name || effort.id },
    defaultEffort: model?.defaultEffort,
  });

  // With two or more accounts on this agent, keep the account name in trigger
  // `lead` (for both new conversations and existing locked sessions) so it is
  // never dropped by GroupBefore width checks. For a signed-out account (named
  // or default), keep the trigger concise ("Antigravity · ⚠ <Account> Signed out").
  const currentSignedOut = value.provider
    ? currentNotice?.kind !== "unconfirmed" && isSignedOutAgentAccount(currentProvider)
    : isSourceSignedOut(agent, undefined);
  const multiAccountTrigger =
    !input.unsetChosen &&
    !currentBridge &&
    multiAccountAgent &&
    (!value.provider || currentProvider?.kind === ProviderKind.AGENT_ACCOUNT);
  const accountSuffix = value.provider
    ? currentProvider?.name || value.provider
    : defaultSignInShortLabel;
  const valueLabel = input.unsetChosen
    ? input.unsetLabel || defaultLabel
    : currentSignedOut
      ? accountSuffix
      : multiAccountTrigger
        ? `${baseModelLabel} · ${accountSuffix}`
        : baseModelLabel;

  const hasLockedHeader = Boolean(input.accountLocked && groupTitles.size > 0);
  const triggerAccount = multiAccountTrigger && !currentSignedOut ? accountSuffix : undefined;
  const showGroup =
    currentSignedOut || triggerAccount || hasLockedHeader
      ? false
      : !!(value.provider || viaInfo.agent || account);
  // For a signed-out chosen account, supply a hidden out-of-scope/place trigger
  // entry with an empty label so it can never match search queries while
  // suppressing ModelPicker's duplicate top "not available now" banner.
  const canHideSignedOutTrigger = multiScope || places.length > 0;
  const signedOutTriggerGroup: ModelGroup | undefined =
    currentSignedOut && canHideSignedOutTrigger && pickerValue !== null
      ? {
          id: SIGNED_OUT_TRIGGER_GROUP,
          label: "",
          ...(multiScope ? { scope: "__signed_out__" } : { place: "__signed_out__" }),
          models: [{ id: pickerValue, label: "" }],
        }
      : undefined;
  const signedOutTriggerLabel = signedOutTriggerGroup ? accountSuffix : undefined;
  // In a single-scope, single-place picker where ModelPicker's top notice
  // cannot be suppressed, hide the active group's duplicate right-pane notice
  // while keeping its rail badge and hiding stale limits / "No models yet".
  const suppressSignedOutHeaderGroup =
    currentSignedOut && !signedOutTriggerGroup
      ? multiScope
        ? scopedId(agent.id, value.provider || "own")
        : value.provider || "own"
      : undefined;
  const showGroupIcon = signedOutTriggerGroup ? true : viaInfo.agent !== undefined;
  const showEffort = !!effort && effort.id !== (model?.defaultEffort ?? "");
  const canProvide = choosing.some((a) => !a.terminal && usesProviders(a));

  const canCustomFor = (scope: string, place: string): boolean => {
    const scopePlacesList = placesForScope(scope);
    if (scopePlacesList.length > 0 && place !== here) return false;
    const runner = choosing.find((a) => a.id === scope) ?? fallbackRunner;
    if (input.accountLocked && runner.agentAccounts) return false;
    const sources = scopeLocalSources.get(runner.id) ?? [];
    return sources.some((src) => canCustomModelFor(runner, src));
  };

  const closedSectionsFor = (
    shownPlace: string,
    shownScope: string,
    folded: Record<string, boolean>,
  ): string[] => {
    const effectiveScope = !multiScope ? fallbackRunner.id : shownScope;
    const scopePlacesList = placesForScope(effectiveScope);
    const hasScopePlaces = scopePlacesList.length > 1;
    const shown = groups.filter(
      (g) =>
        (!multiScope || g.scope === effectiveScope) && (!hasScopePlaces || g.place === shownPlace),
    );
    const sections = [...new Set(shown.flatMap((g) => (g.section ? [g.section] : [])))];
    if (sections.length === 0) return [];
    const folds = agentFolds(
      sections.map((name) => ({
        id: sectionAgent.get(name) ?? name,
        name,
        sources: shown.filter((g) => g.section === name).map((g) => ({ id: g.id, name: g.label })),
      })),
      effectiveScope,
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
    const found = groups.find(
      (g) =>
        g.id !== SIGNED_OUT_TRIGGER_GROUP && g.models.some((m) => m.id === pickedId && !m.disabled),
    );
    if (!found) return undefined;
    const { scope = fallbackRunner.id, id } = fromScopedId(pickedId);
    let parsed: [string, string];
    try {
      parsed = JSON.parse(id) as [string, string];
    } catch {
      return undefined;
    }
    const targetAgent = choosing.find((a) => a.id === scope) ?? fallbackRunner;
    if (input.accountLocked && targetAgent.agentAccounts) {
      if (targetAgent.id !== agent.id || parsed[0] !== value.provider) return undefined;
    }
    const pickedProvider = parsed[0] ? allProviders.find((p) => p.id === parsed[0]) : undefined;
    if (isSourceSignedOut(targetAgent, pickedProvider)) return undefined;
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
    const runnerId = at.scope ?? fallbackRunner.id;
    const runner = choosing.find((a) => a.id === runnerId) ?? fallbackRunner;
    if (runner.terminal || runner.newWorkDisabled) return undefined;
    const scopePlacesList = placesForScope(runner.id);
    if (at.place && scopePlacesList.length > 1 && at.place !== here) return undefined;
    let provider = "";
    if (at.group) {
      if (bridgeGroupIds.has(at.group)) return undefined;
      const rawGroup = fromScopedId(at.group).id;
      provider = rawGroup === "own" ? "" : rawGroup;
    } else {
      if (currentBridge) return undefined;
      provider = runnerId === agent.id ? value.provider : "";
    }
    if (input.accountLocked && runner.agentAccounts) {
      if (runner.id !== agent.id || provider !== value.provider) return undefined;
    }
    if (!provider && runner.ownOff) return undefined;
    const targetProvider = provider ? allProviders.find((p) => p.id === provider) : undefined;
    if (provider && !targetProvider) return undefined;
    if (!canCustomModelFor(runner, targetProvider)) return undefined;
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
    currentSignedOut,
    hasLockedHeader,
    triggerAccount,
    signedOutTriggerGroup,
    signedOutTriggerLabel,
    suppressSignedOutHeaderGroup,
    triggerWindow: currentSignedOut ? undefined : triggerWindow,
    notice: currentNotice,
    groupAgent,
    groupProvider,
    sectionAgent,
    groupLimits,
    groupSignedOut,
    groupTitles,
    groupSubtitles,
    groupNotices,
    bridgeGroupIds,
    placesForScope,
    canCustomFor,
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
    const model = group.models.find((option) => option.id === id && !option.disabled);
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

export function catalogModelName(
  agent: Agent | undefined,
  id: string,
  provider?: Provider,
  providerId?: string,
): string {
  if (provider?.kind === ProviderKind.AGENT_ACCOUNT) {
    return provider.accountModels.find((model) => model.id === id)?.name || modelLabel(id);
  }
  // A non-empty provider id whose source cannot be confirmed must never borrow agent.models.
  if (providerId && !provider) return modelLabel(id);
  return agent?.models.find((model) => model.id === id)?.name || modelLabel(id);
}

export function choiceDisplayLabel(
  agent: Agent | undefined,
  providers: readonly Provider[],
  choice: Pick<ModelSelection, "provider" | "model">,
  defaultLabel: string,
  defaultSignInLabel = "Default",
): string {
  const provider = choice.provider ? providers.find((p) => p.id === choice.provider) : undefined;
  const model = choice.model
    ? catalogModelName(agent, choice.model, provider, choice.provider)
    : defaultLabel;
  const multiAccounts = Boolean(
    agent?.agentAccounts &&
      providersFor([...providers], agent).some((p) => p.kind === ProviderKind.AGENT_ACCOUNT),
  );
  if (!choice.provider) return multiAccounts ? `${model} · ${defaultSignInLabel}` : model;
  if (multiAccounts && provider?.kind === ProviderKind.AGENT_ACCOUNT) {
    return `${model} · ${provider.name || provider.id}`;
  }
  return `${provider?.name || choice.provider} · ${model}`;
}
