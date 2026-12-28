import { ArrowDataTransferHorizontalIcon, RefreshIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import {
  type Agent,
  type AgentAccount,
  AgentState,
  type Model,
  openBridge,
  type Provider,
  ProviderKind,
  refreshProviderModels,
} from "@vandra/app";
import { useContext, useEffect, useRef, useState } from "react";
import { composerSelectRow } from "@/components/composer-select";
import {
  type ModelCustomPlace,
  type ModelGroup,
  type ModelOption,
  type ModelPickerLabels,
  type ModelPlace,
  ModelPicker as Picker,
} from "@/components/model-picker";
import { InputGroupSheetContext } from "@/components/ui/input-group";
import { Spinner } from "@/components/ui/spinner";
import { toast } from "@/components/ui/toast";
import { Masked, useMasking } from "../shared/Masked.tsx";
import { maskText, placeholder, privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { agentIcon } from "./agentIcon.tsx";
import { useNow } from "./BackgroundWorkButton.tsx";
import {
  accountName,
  type Bridge,
  bridgeLimits,
  bridgeModel,
  bridgeName,
  bridgeOf,
  bridgePick,
  bridgeSource,
  engineSources,
  fromBridgePick,
} from "./bridge.ts";
import { effortFor, effortSteps, type ModelChoice } from "./modelChoice.ts";
import { familyHeading } from "./modelFamily.ts";
import { modelId } from "./modelId.ts";
import { maskedGroup, pickerPlace } from "./modelPickerMask.tsx";
import { agentFolds, viaLabel } from "./modelVia.ts";
import { OtherModelDialog } from "./OtherModelDialog.tsx";
import { LimitBar, LimitPercentage, LimitUnknown, PlanLimitsHeader } from "./PlanLimits.tsx";
import { bridgePicks, type OpenedBridge } from "./pickerBridge.ts";
import { effortOnly, settle, type Told } from "./pickerDone.ts";
import {
  accountWindow,
  limitSummary,
  limitsFor,
  noPlanLimits,
  type PlanLimits,
  tightestWindow,
} from "./planLimits.ts";
import { canDiscoverModels, modelRefreshRoute } from "./providerPlaces.ts";
import {
  hiddenOwnModelIds,
  modelsForChoice,
  modelsWith,
  ownModelProviders,
  providersFor,
  usesProviders,
} from "./providers.ts";
import { navigate } from "./route.ts";
import { type BridgeMachine, exitProtection, useBridging } from "./useBridging.ts";
import { useModelDiscovery } from "./useModelDiscovery.ts";
import { useScopePreview } from "./useScopePreview.tsx";

// A model's id in the picker says its provider too, and in the picker its
// agent.
const AGENT = "\u0002";
const pickId = (provider: string, model: string) => `${provider}\u0000${model}`;
const terminalPick = (agent: string) => agent + AGENT + pickId("", "");
const fromPickId = (id: string) => {
  const [provider = "", model = ""] = id.split("\u0000");
  return { provider, model };
};

export type { ModelChoice } from "./modelChoice.ts";

// The trigger's badge, after the model's name, where the chosen model has
// one (its route's provider): agentui keeps it whole, and a long one ran
// past the trigger, over the toolbar's other buttons. Cut short before
// the name; gone, as the effort is, where the toolbar folds or is narrow.
const badgeGivesWay =
  "[&>[data-slot=composer-select-value]+span:not([data-slot])]:min-w-0 [&>[data-slot=composer-select-value]+span:not([data-slot])]:shrink-1000 [&>[data-slot=composer-select-value]+span:not([data-slot])]:truncate group-data-folded/composer-toolbar:[&>[data-slot=composer-select-value]+span:not([data-slot])]:hidden @max-sm/composer-toolbar:[&>[data-slot=composer-select-value]+span:not([data-slot])]:hidden";

// noChoice is the value of an agent the picker is not on.
export const noChoice: ModelChoice = { provider: AGENT, model: "", effort: "" };

// effortName names how hard a choice has its model think, its default
// where none is picked; "" for a model that takes no effort.
export function effortName(agent: Agent, providers: Provider[], choice: ModelChoice): string {
  const model = resolvedModel(modelsForChoice(agent, providers, choice.provider), choice.model);
  if (!model || model.efforts.length === 0) return "";
  const effort = model.efforts.find((e) => e.id === (choice.effort || model.defaultEffort));
  return effort ? effort.name || effort.id : t("model.default");
}

// defaultOf is the model an agent's own default stands for, if listed: the
// picker shows the default as that model's row, marked as the default.
function defaultOf(listed: Model[]): Model | undefined {
  const own = listed.find((m) => m.id === "" && m.standsFor);
  return own && listed.find((m) => m.id !== "" && m.name === own.standsFor);
}

// resolvedModel returns the model row backing modelId, using the collapsed
// default row when modelId is the model the agent's own default stands for.
function resolvedModel(listed: Model[], modelId: string): Model | undefined {
  const target = defaultOf(listed);
  if (target && modelId === target.id) {
    return listed.find((m) => m.id === "") ?? target;
  }
  return listed.find((m) => m.id === modelId);
}

// pickedId is the picker's row for a choice: a model the default stands
// for is the default's row.
export function pickedId(agent: Agent, providers: Provider[], value: ModelChoice): string {
  const target = defaultOf(modelsForChoice(agent, providers, value.provider));
  return pickId(value.provider, target && value.model === target.id ? "" : value.model);
}

// pickerGroups lists the models an agent's session can run, its own and
// each provider's, and a model named by the user among them while chosen.
// A signed-out agent's own are left out where it has providers, unless
// chosen. An own configuration turned off has no selectable rows.
// Where a group's models have families, they are listed under them, those
// of none under "Other" last; the default's row stays first.
export function pickerGroups(
  agent: Agent,
  providers: Provider[],
  value: ModelChoice,
  own = t("model.own", { agent: agent.name || agent.id }),
  accountLocked = false,
): ModelGroup[] {
  const otherFamily = t("model.otherFamily");
  const locked = accountLocked && agent.agentAccounts;
  const visibleProviders = providers.filter(
    (p) =>
      !(
        p.kind === ProviderKind.AGENT_ACCOUNT &&
        p.state === AgentState.SIGNED_OUT &&
        p.id !== value.provider
      ),
  );
  const ownless =
    agent.ownOff ||
    (value.provider !== "" && agent.state === AgentState.SIGNED_OUT && visibleProviders.length > 0);
  const native = ownModelProviders(agent);
  const hidden = hiddenOwnModelIds(agent);
  const sources = locked
    ? value.provider === ""
      ? agent.ownOff
        ? []
        : [{ id: "", name: own }]
      : visibleProviders
          .filter((p) => p.id === value.provider)
          .map((p) => ({ id: p.id, name: p.name }))
    : [
        ...(ownless ? [] : [{ id: "", name: own }]),
        ...visibleProviders.map((p) => ({ id: p.id, name: p.name })),
      ];
  return sources.map((src) => {
    const provider = providers.find((p) => p.id === src.id);
    const listed = modelsWith(agent, provider);
    const target = defaultOf(listed);
    const own = listed.find((m) => m.id === "");
    const families = listed.some((m) => m.family);
    const sectionOf = (m: Model) =>
      !families || m === target || m.id === ""
        ? {}
        : { section: m.family ? familyHeading(m.family) : otherFamily };
    const models: ModelOption[] = listed
      .filter((m) => !(target && m === own))
      .map((m) => {
        // The default's row thinks as the default does.
        const picks = m === target && own ? own : m;
        // A row has room for the price alone, not what it adds in brackets,
        // e.g. another for long prompts.
        const detail = m.price.replace(/\s*\(.*\)$/, "") || m.description;
        const route = src.id === "" ? native.get(m.id) : undefined;
        return {
          id: pickId(src.id, picks.id),
          label:
            m.id === "" && m.standsFor
              ? `${t("model.default")} · ${m.standsFor}`
              : m.name || m.id || t("model.default"),
          ...(route ? { badge: route.name || route.id } : {}),
          ...(detail && detail !== route?.id && detail !== route?.name ? { detail } : {}),
          ...sectionOf(m),
          ...effortSteps(picks, t("model.default")),
        };
      });
    // Families as they first come, those of none after them.
    const rank = (m: ModelOption) =>
      m.section === undefined ? 0 : m.section === otherFamily ? 2 : 1;
    models.sort((a, b) => rank(a) - rank(b));
    if (src.id === value.provider && value.model && !listed.some((m) => m.id === value.model)) {
      const route = src.id === "" ? native.get(value.model) : undefined;
      if (src.id !== "" || !hidden.has(value.model)) {
        models.unshift({
          id: pickId(src.id, value.model),
          label: value.model,
          ...(route ? { badge: route.name || route.id } : {}),
        });
      }
    }
    if (
      provider?.kind === ProviderKind.AGENT_ACCOUNT &&
      listed.length === 0 &&
      models.length === 0 &&
      provider.state !== AgentState.SIGNED_OUT
    ) {
      models.push({ id: pickId(src.id, ""), label: t("model.default") });
    }
    return { id: src.id || "own", label: src.name, models };
  });
}

function planLabels(
  limits: PlanLimits,
  providers: Provider[],
  agent: string,
  provider: string,
  account?: AgentAccount,
) {
  const choice = { agent, provider, account };
  const window = accountWindow(limits, choice, providers);
  if (window === undefined) return {};
  return {
    labelEnd: window ? <LimitPercentage window={window} compact /> : <LimitUnknown short />,
    header: <PlanLimitsHeader row={limitsFor(limits, choice, providers)} />,
  };
}

// agentGroups are an agent's groups in the picker, its ids in their
// models'. Among other agents' (marked), its groups are under its name,
// its own models are too, and each group shows its mark. Its sources are the providers it can use
// but bridges, unless given.
export function agentGroups(
  agent: Agent,
  providers: Provider[],
  value: ModelChoice,
  marked: boolean,
  limits: PlanLimits = noPlanLimits,
  bridgeSources?: Provider[],
  accountLocked = false,
): ModelGroup[] {
  const sources =
    bridgeSources ?? providersFor(providers, agent).filter((p) => p.kind !== ProviderKind.BRIDGE);
  const own = accountName(agent) ?? (marked ? agent.name || agent.id : undefined);
  // Keep a local catalogue's only source available for typed ids, even
  // before it lists any. Bridges accept only ids their machine offers.
  const keepOwn = !bridgeSources && agent.ownProvidersSupported && sources.length === 0;
  return pickerGroups(agent, sources, value, own, accountLocked)
    .filter((g) => g.models.length > 0 || g.id !== "own" || keepOwn)
    .map((g) => {
      return {
        ...g,
        id: `${agent.id}${AGENT}${g.id}`,
        ...planLabels(limits, providers, agent.id, g.id === "own" ? "" : g.id, agent.account),
        ...(marked
          ? {
              icon: agentIcon(agent.id),
              section: agent.name || agent.id,
              sectionIcon: agentIcon(agent.id),
            }
          : {}),
        models: g.models.map((m) => ({ ...m, id: `${agent.id}${AGENT}${m.id}` })),
      };
    });
}

// bridgeGroups are the picker's groups of the agents a session can bridge
// to, each under its machine (`place`) and its agent (`section`): as an
// agent's own, its own sign-in, then each provider it can use; first is
// the agent first given. Current is the bridge the session is on, with
// its model and the answering model's efforts. First on this machine
// (here) is no bridge but where the session is on it: then only its
// route is, beside the direct ones.
export function bridgeGroups(
  machines: BridgeMachine[],
  current?: { bridge: Bridge; model: string },
  known: Agent[] = [],
  first = "",
  here = "",
  now = Date.now(),
): ModelGroup[] {
  return machines.flatMap((m) =>
    m.engines
      .toSorted((a, b) => Number(b.agent === first) - Number(a.agent === first))
      .flatMap((engine) => {
        const on =
          current && current.bridge.node === m.node && current.bridge.engine === engine.agent;
        const local = m.node === here && engine.agent === first;
        if (local && !on) return [];
        const { agent, providers } = engineSources(
          engine,
          known.find((a) => a.id === engine.agent),
        );
        // Use the answering Node's own provider labels and visibility.
        const remote = m.agents?.find((a) => a.id === engine.agent);
        if (remote) {
          if (remote.account) agent.account = remote.account;
          agent.ownProvidersSupported = remote.ownProvidersSupported;
          agent.ownProviders = remote.ownProviders;
          agent.ownHiddenProviders = remote.ownHiddenProviders;
          agent.ownOff ||= remote.ownOff;
          const hidden = hiddenOwnModelIds(remote);
          agent.models = agent.models.filter((model) => !hidden.has(model.id));
        }
        // Keep every offered id: an Exit resolves its default to a named
        // model, whose effort default can differ from the agent's default.
        agent.models = agent.models.map((model) =>
          model.id === "" ? { ...model, standsFor: "" } : model,
        );
        const value = on
          ? { provider: current.bridge.engineProvider, model: current.model, effort: "" }
          : noChoice;
        // A bridge runs only what its machine offers: a model it no longer
        // does stays to be seen, not to be picked again.
        const stale =
          on &&
          current.model !== "" &&
          !modelsWith(
            agent,
            providers.find((p) => p.id === value.provider),
          ).some((model) => model.id === current.model) &&
          `${agent.id}${AGENT}${pickId(value.provider, current.model)}`;
        const route = `${agent.id}${AGENT}${value.provider || "own"}`;
        const groups = agentGroups(agent, providers, value, true, m.limits, providers);
        return (local ? groups.filter((g) => g.id === route) : groups).map((g) => ({
          ...g,
          id: bridgePick(m.node, g.id),
          place: m.node,
          subtitle: m.node.startsWith("exit:")
            ? t("exits.via", {
                machine: m.name,
                protection: t(
                  `exits.${exitProtection(engine.protection, m.fetchedMs, now, engine.plaintextFallback)}`,
                ),
              })
            : t("model.on", { machine: m.name }),
          models: g.models.map((model) => {
            const { efforts: _, defaultEffort: __, ...rest } = model;
            return {
              ...(g.id.endsWith(`${AGENT}own`) ? model : rest),
              id: bridgePick(m.node, model.id),
              ...(model.id === stale ? { disabled: true } : {}),
            };
          }),
        }));
      }),
  );
}

// chosenBridgeGroup is the bridge a session is on, as the picker shows it
// when its machine does not list it: named as that machine's own mirror
// names its agent, provider and model, else by this machine's same agent
// and the name the bridge was kept under. Until the machine has said what
// it offers the choice stands; once it has, it is not offered, and the
// picker warns.
export function chosenBridgeGroup(
  bridge: Bridge,
  model: string,
  name: string | undefined,
  known: Agent[],
  machine?: Pick<BridgeMachine, "agents" | "providers" | "known">,
): ModelGroup {
  const id = bridgeValue(bridge, model);
  const source = bridgeSource(bridge, model, machine);
  const agent = known.find((a) => a.id === bridge.engine);
  const named = model ? agent?.models.find((m) => m.id === model) : undefined;
  return {
    id,
    label: source.provider || name || t("model.unknownProvider"),
    icon: agentIcon(bridge.engine),
    section: source.agent || agent?.name || bridge.engine,
    sectionIcon: agentIcon(bridge.engine),
    place: bridge.node,
    ...(bridge.node.startsWith("exit:")
      ? planLabels(
          noPlanLimits,
          machine?.providers ?? [],
          bridge.engine,
          bridge.engineProvider,
          machine?.agents?.find((a) => a.id === bridge.engine)?.account,
        )
      : {}),
    models: [
      {
        id,
        label: source.model || named?.name || model || t("model.default"),
        disabled: machine?.known ?? false,
      },
    ],
  };
}

// bridgeValue is a bridged choice's id among bridgeGroups.
export const bridgeValue = (bridge: Bridge, model: string) =>
  bridgePick(bridge.node, `${bridge.engine}${AGENT}${pickId(bridge.engineProvider, model)}`);

// fromBridgeValue reads a model picked among bridgeGroups.
export function fromBridgeValue(id: string): { bridge: Bridge; model: string } | undefined {
  const at = fromBridgePick(id);
  if (!at) return undefined;
  const [engine = "", pick = ""] = at.rest.split(AGENT);
  const { provider, model } = fromPickId(pick);
  return { bridge: { node: at.node, engine, engineProvider: provider }, model };
}

// With several agents to start one on, each is a scope of the picker,
// whose groups' and models' ids start with it.
const SCOPE = "\u0004";
const scoped = (scope: string, id: string) => `${scope}${SCOPE}${id}`;
function fromScoped(id: string): { scope?: string; id: string } {
  const at = id.indexOf(SCOPE);
  return at < 0 ? { id } : { scope: id.slice(0, at), id: id.slice(at + 1) };
}

// A source a typed model id goes to: an agent's provider or own sign-in
// on this machine.
export type LocalTarget = { agent: string; provider: string };

// The current choice's source: one on this machine, or a machine's agent
// it bridges to.
export type CustomTarget = LocalTarget | { bridge: Bridge };

// customTarget is where a model id typed into the picker goes: the source
// of the group it was typed under; under none, the current choice's
// source if it is on the machine shown: a bridge's machine, else this
// one (`here`). Never a bridge: one runs only the ids its machine offers,
// each listed.
export function customTarget(
  place: ModelCustomPlace,
  current: CustomTarget,
  here?: string,
): LocalTarget | undefined {
  if (place.group === undefined)
    return "bridge" in current || (place.place !== undefined && place.place !== here)
      ? undefined
      : current;
  const group = fromScoped(place.group).id;
  if (fromBridgePick(group)) return undefined;
  const [agent = "", pick = ""] = group.split(AGENT);
  const source = fromPickId(pick).provider;
  const provider = source === "own" ? "" : source;
  return agent ? { agent, provider } : undefined;
}

// typedTarget is where a model id typed in scope `at.scope` goes: as
// customTarget has it, the current choice standing for the conversation's
// own agent, another agent's own sign-in on this machine (`here`) for
// that agent.
export function typedTarget(
  at: ModelCustomPlace,
  agent: string,
  current: CustomTarget,
  here: string,
): LocalTarget | undefined {
  const runner = at.scope ?? agent;
  return customTarget(at, runner === agent ? current : { agent: runner, provider: "" }, here);
}

// A typed model id the picker could not place: the dialog asks to confirm
// it for a source, the machine's first.
type Other = { target: LocalTarget; name: string; id: string };

// sectionsOpen says which agents' sections of the groups shown are open:
// as agentFolds has them, then as the reader folded or opened them.
function sectionsOpen(
  shown: ModelGroup[],
  agentOf: ReadonlyMap<string, string>,
  own: string,
  chosen: string | undefined,
  folded: Record<string, boolean>,
): Record<string, boolean> {
  const sections = [...new Set(shown.flatMap((g) => (g.section ? [g.section] : [])))];
  const folds = agentFolds(
    sections.map((name) => ({
      id: agentOf.get(name) ?? name,
      name,
      sources: shown.filter((g) => g.section === name).map((g) => ({ id: g.id, name: g.label })),
    })),
    own,
    chosen,
    new Set(),
  );
  return {
    ...Object.fromEntries(folds.map((f) => [f.agent.name, f.open])),
    ...folded,
  };
}

// ModelPicker picks a conversation's model in two layers. It runs on its
// machine's agent: given several agents (a conversation not yet started),
// it picks the agent too, a rail of them. Its model requests leave through
// a machine's agent's provider: the conversation's own by default, any
// other a bridge. On node, a Node of the Network by its key, the
// Network's machines are a row over the lists, their agents' providers
// grouped by agent.
export function ModelPicker({
  agent,
  agents,
  providers,
  limits = noPlanLimits,
  value,
  onValueChange,
  onEffortOnly,
  onAgentChange,
  open,
  onOpenChange,
  node,
  unset,
  field = false,
  accountLocked = false,
  switching = false,
}: {
  agent: Agent | undefined;
  agents?: Agent[];
  providers: Provider[];
  limits?: PlanLimits;
  value: ModelChoice;
  onValueChange: (choice: ModelChoice, agent: string) => void;
  onEffortOnly?: (change: Pick<ModelChoice, "effort">) => void;
  // onAgentChange, given, starts the conversation on another of agents,
  // with its own model.
  onAgentChange?: (agent: string) => void;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  node?: string | undefined;
  // unset, given, is a row first that leaves the model unset, chosen
  // where it is; effort is then not picked here.
  unset?: { label: string; chosen: boolean; choose: () => void };
  // field, a settings form's field, not the composer's pill.
  field?: boolean;
  // accountLocked pins a started local-account session to its current account.
  accountLocked?: boolean;
  // switching indicates an account transfer is currently in flight.
  switching?: boolean;
}) {
  const bridging = useBridging(node);
  const masked = useMasking();
  // On one line: the trigger is a row of the add button's sheet.
  const line = useContext(InputGroupSheetContext) !== null;
  const [other, setOther] = useState<Other>();
  const [opened, setOpened] = useState(false);
  const [refreshingProviders, setRefreshingProviders] = useState(false);
  const isOpen = open ?? opened;
  const protectionNow = useNow(isOpen);

  // The machine shown and the sections folded or opened by hand, while
  // the picker stays open.
  const [placeShown, setPlaceShown] = useState<string>();
  const [folded, setFolded] = useState<Record<string, boolean>>({});
  // The agent shown where the app keeps its own (agent stays), while
  // agent is the one it was chosen over.
  const [scopeShown, setScopeShown] = useState<{ over: string; id: string }>();
  // Which of the Network's agents answer bridges is asked as the picker
  // opens, and kept while it stays open.
  const ask = bridging?.ask;
  const forget = bridging?.forget;
  useEffect(() => {
    if (isOpen) ask?.();
    else {
      forget?.();
      setPlaceShown(undefined);
      setFolded({});
    }
  }, [isOpen, ask, forget]);
  // A bridge just made, chosen once the Node's providers show it.
  const [picks] = useState(bridgePicks);
  const [pending, setPending] = useState<OpenedBridge>();
  useEffect(() => {
    if (node !== undefined) return picks.clear;
  }, [node, picks]);
  useEffect(() => {
    if (pending && bridging?.providers.some((p) => p.id === pending.provider)) {
      setPending(undefined);
      const said = pending.take();
      if (said) onValueChange(said.choice, said.agent);
    }
  }, [pending, bridging?.providers, onValueChange]);
  // What a gesture told, said as one choice once it is done: a touch
  // page's Done tells the agent, the model and the thinking at once, in
  // its own order.
  const told = useRef<Told>({});
  const bridgeTold = useRef<{ bridge: Bridge; model: string; runner: string } | undefined>(
    undefined,
  );
  const selectedAgent = scopeShown && scopeShown.over === agent?.id ? scopeShown.id : agent?.id;
  const candidates = agents?.length ? agents : agent ? [agent] : [];
  const selected = candidates.find((a) => a.id === selectedAgent);
  const preview = useScopePreview(
    isOpen &&
      !!bridging &&
      !selected?.terminal &&
      !selected?.ownOff &&
      candidates.some(canDiscoverModels),
  );
  const discoveryAgent = preview.agent ?? selectedAgent;
  // A session locked to an added account must not probe the default login.
  const probing = candidates.find(
    (a) =>
      a.id === discoveryAgent &&
      canDiscoverModels(a) &&
      !(accountLocked && a.agentAccounts && value.provider),
  );
  const discovery = useModelDiscovery(isOpen ? bridging?.client : undefined, probing?.id);
  if (!agent) return null;
  const tell = (part: Told) => {
    if (switching) return;
    const first = Object.keys(told.current).length === 0;
    told.current = { ...told.current, ...part };
    if (first) queueMicrotask(sayTold);
  };
  const sayTold = () => {
    const now = told.current;
    told.current = {};
    const remote = bridgeTold.current;
    bridgeTold.current = undefined;
    if (remote) {
      void bridgeTo(remote.bridge, remote.model, remote.runner, now.effort);
      return;
    }
    const effort = effortOnly(now);
    if (effort && picks.adjust(effort.effort)) return;
    if (onEffortOnly && effort) {
      onEffortOnly(effort);
      return;
    }
    // Another agent starts from its own model; where no model is chosen
    // yet, none still is.
    const fresh =
      value.provider === noChoice.provider ? noChoice : { provider: "", model: "", effort: "" };
    const out = settle({ agent: agent.id, choice: value }, now, fresh, (said, effort) => {
      const runner = choosing.find((a) => a.id === said.agent) ?? agent;
      const bridge = bridgeOf(bridging?.providers ?? providers, said.choice.provider);
      const m = bridge
        ? bridgeModel(bridging?.machines ?? [], bridge, said.choice.model)
        : resolvedModel(
            modelsForChoice(runner, providers, said.choice.provider),
            said.choice.model,
          );
      return effortFor(m, effort);
    });
    if (!out) return;
    picks.clear();
    if ("said" in out) {
      const bridge = bridgeOf(bridging?.providers ?? providers, out.said.choice.provider);
      if (bridge) {
        void bridgeTo(bridge, out.said.choice.model, out.said.agent, out.said.choice.effort);
      } else onValueChange(out.said.choice, out.said.agent);
    } else onAgentChange?.(out.agent);
  };
  const say = (choice: ModelChoice, to: string) => tell({ pick: { choice, agent: to } });
  const setOpen = (next: boolean) => {
    if (open === undefined) setOpened(next);
    onOpenChange?.(next);
  };
  const choosing = agents && agents.length > 1 ? agents : [agent];
  const scopes = choosing.length > 1;
  const scope =
    (scopeShown?.over === agent.id && choosing.find((a) => a.id === scopeShown.id)) || agent;
  const marked = scopes || !!bridging;
  const here = bridging?.node ?? "";
  const current = bridging && bridgeOf(bridging.providers, value.provider);
  const machineOf = (node: string) => bridging?.machines.find((m) => m.node === node);
  const known = agents ?? [agent];
  // Each agent's sections by name, to fold them by agent.
  const agentOf = new Map<string, string>();
  const groupsOf = (runner: Agent): ModelGroup[] => {
    if (runner.terminal) {
      const id = terminalPick(runner.id);
      return [
        {
          id: scopes ? scoped(runner.id, id) : id,
          label: runner.name || runner.id,
          ...(scopes ? { scope: runner.id } : {}),
          ...(bridging ? { place: here } : {}),
          models: [{ id: scopes ? scoped(runner.id, id) : id, label: t("terminal.launch") }],
        },
      ];
    }
    const mine = runner.id === agent.id;
    const locked = accountLocked && runner.agentAccounts;
    const local = agentGroups(
      runner,
      providers,
      mine && !current ? value : noChoice,
      marked,
      limits,
      undefined,
      locked,
    ).map((g) => ({
      ...g,
      ...(bridging ? { place: here } : {}),
      ...(machineOf(here) ? { subtitle: t("model.on", { machine: machineOf(here)!.name }) } : {}),
    }));
    const on = mine && current ? { bridge: current, model: value.model } : undefined;
    const machines = bridging?.machines ?? [];
    const bridged = locked ? [] : bridgeGroups(machines, on, known, runner.id, here, protectionNow);
    const shown =
      on && bridged.some((g) => g.models.some((m) => m.id === bridgeValue(on.bridge, on.model)));
    // The bridge chosen, while its machine has not said yet or no longer
    // offers it.
    const waiting =
      on && !shown
        ? [
            chosenBridgeGroup(
              on.bridge,
              on.model,
              masked ? undefined : providers.find((p) => p.id === value.provider)?.name,
              known,
              machineOf(on.bridge.node),
            ),
          ]
        : [];
    for (const a of [runner, ...known]) agentOf.set(a.name || a.id, a.id);
    for (const m of machines) for (const e of m.engines) agentOf.set(e.name || e.agent, e.agent);
    // The runner's own groups go unmarked: its section's heading says
    // whose they are, and a mark on the composer's button only another's.
    const all = [...local, ...bridged, ...waiting].map((g) => {
      const id = fromScoped(g.id).id;
      const source = fromBridgePick(id)?.rest ?? id;
      if (!source.startsWith(`${runner.id}${AGENT}`)) return g;
      const { icon: _, ...rest } = g;
      return rest;
    });
    return scopes
      ? all.map((g) => ({
          ...g,
          id: scoped(runner.id, g.id),
          scope: runner.id,
          models: g.models.map((m) => ({ ...m, id: scoped(runner.id, m.id) })),
        }))
      : all;
  };
  const groups = choosing.flatMap(groupsOf);
  const canProvide = choosing.some((a) => !a.terminal && usesProviders(a));
  if (groups.length === 0 && !canProvide && !bridging && !agent.ownOff) return null;

  const refresh = modelRefreshRoute(bridging ? node : undefined, choosing);
  const canRefreshProviders =
    bridging !== undefined && providers.some((p) => p.kind === ProviderKind.ENDPOINT);
  const refreshEndpoints = async () => {
    if (!bridging || refreshingProviders) return;
    setRefreshingProviders(true);
    try {
      const res = await refreshProviderModels(bridging.client);
      const added = res.results.flatMap((r) => r.added);
      const total = res.results.reduce((acc, r) => acc + r.count, 0);
      toast.add({
        title:
          added.length > 0
            ? t("model.refreshProvidersAdded", { n: added.length })
            : t("model.refreshProvidersDone", { n: total }),
      });
    } catch (error) {
      toast.add({
        title: t("model.refreshProvidersFailed"),
        description: privateText(error instanceof Error ? error.message : String(error)),
      });
    } finally {
      setRefreshingProviders(false);
    }
  };

  const viaNode = current?.node ?? here;
  const place = placeShown ?? viaNode;
  const inScope = (g: ModelGroup) => !scopes || g.scope === scope.id;
  const places: ModelPlace[] | undefined = bridging?.machines.map((m, index) => ({
    id: m.node,
    ...pickerPlace(m, index, masked),
    ...(m.node === here ? { dot: true } : {}),
    ...((bridging.loading || !m.known) && !groups.some((g) => g.place === m.node && inScope(g))
      ? { loading: true }
      : {}),
  }));
  const multi = (places?.length ?? 0) > 1;
  const onHost = multi ? (preview.host ?? place === here) : true;
  const host = places?.find((m) => m.id === here);
  if (host && probing) {
    if (multi) host.icon = preview.hostIcon(host.icon);
    if (discovery.loading) host.loading = true;
  }
  const sectionOpen = sectionsOpen(
    groups.filter((g) => inScope(g) && (!places || g.place === place)),
    agentOf,
    scope.id,
    place === viaNode ? (current?.engine ?? agent.id) : undefined,
    folded,
  );

  const models = modelsForChoice(agent, providers, value.provider);
  const row = limitsFor(limits, { provider: value.provider, agent: agent.id }, providers);
  const localValue = agent.terminal
    ? terminalPick(agent.id)
    : `${agent.id}${AGENT}${pickedId(agent, providers, value)}`;
  const pickerValue = unset?.chosen
    ? null
    : ((s: string) => (scopes ? scoped(agent.id, s) : s))(
        current ? bridgeValue(current, value.model) : localValue,
      );
  const chosenGroup = groups.find((g) => g.models.some((m) => m.id === pickerValue));
  const chosenModel = chosenGroup?.models.find((m) => m.id === pickerValue);
  // A sheet's row shows the trigger's words but not its class: there, the
  // chosen model's badge pushed the row's name and the model's out of it.
  const shownGroups =
    line && chosenModel?.badge
      ? groups.map((g) =>
          g === chosenGroup
            ? {
                ...g,
                models: g.models.map((m) => {
                  if (m !== chosenModel) return m;
                  const { badge: _, ...rest } = m;
                  return rest;
                }),
              }
            : g,
        )
      : groups;
  const model = current
    ? bridgeModel(bridging?.machines ?? [], current, value.model)
    : resolvedModel(models, value.model);
  const effort = model?.efforts.find((e) => e.id === value.effort);
  const machine = current && machineOf(current.node);
  // A bridge's plan is its account's, wherever on the Network it was seen.
  const window = tightestWindow(current ? machine && bridgeLimits(machine.limits, current) : row);
  const via = current
    ? { node: current.node, agent: current.engine, provider: current.engineProvider }
    : { node: here, agent: agent.id, provider: value.provider };
  // A route badge already names the provider. Never borrow the local
  // account for a bridge or an explicitly selected provider.
  const account = !current && !via.provider && !chosenModel?.badge ? accountName(agent) : undefined;
  const label = viaLabel({
    runsOn: { node: here, agent: agent.id },
    via,
    account,
    machine: machine?.name ?? "",
    source:
      chosenGroup?.label ||
      providers.find((p) => p.id === value.provider)?.name ||
      t("model.unknownProvider"),
    agentName: chosenGroup?.label || agent.name || agent.id,
    model: chosenModel?.label || model?.name || value.model || t("model.default"),
    effort: effort && { id: effort.id, name: effort.name || effort.id },
    defaultEffort: model?.defaultEffort,
  });
  // A saved bridge label can itself contain the remote machine name.
  const maskRoute = masked && label.machine !== undefined;
  const visible = (text: string) => (masked ? maskText(text) : text);
  const localName = machineOf(here)?.name;
  const chosenLabel = agent.terminal
    ? t("terminal.launch")
    : unset?.chosen
      ? unset.label
      : maskRoute
        ? [placeholder, chosenModel?.label || model?.name || value.model]
            .filter(Boolean)
            .join(" · ")
        : label.full;

  const bridgeLabel = (bridge: Bridge) => {
    const m = machineOf(bridge.node);
    const engine = m?.engines.find((e) => e.agent === bridge.engine);
    const provider = engine?.providers.find((p) => p.id === bridge.engineProvider);
    return bridgeName(m?.name ?? "", engine?.name || bridge.engine, provider?.name);
  };
  const bridgeTo = async (bridge: Bridge, model: string, runner: string, effort = "") => {
    if (!bridging) return;
    try {
      const opened = await picks.open(
        openBridge(bridging.client, { ...bridge, name: bridgeLabel(bridge) }),
        { agent: runner, model, effort, offer: bridgeModel(bridging.machines, bridge, model) },
      );
      if (opened) setPending(opened);
    } catch (error) {
      // The Node keeps the session's choice as it was: say so.
      toast.add({
        title: t("model.bridgeFailed"),
        description: privateText(error instanceof Error ? error.message : String(error)),
      });
    }
  };
  const canChooseTarget = (target: LocalTarget) => {
    if (accountLocked && agent.agentAccounts) {
      if (target.agent !== agent.id || target.provider !== value.provider) return false;
    }
    return Boolean(target.provider) || !choosing.some((a) => a.id === target.agent && a.ownOff);
  };
  const chooseModel = (target: LocalTarget, id: string) => {
    if (!canChooseTarget(target)) return;
    say({ provider: target.provider, model: id, effort: "" }, target.agent);
  };
  const targetName = (target: LocalTarget) => {
    const to = choosing.find((a) => a.id === target.agent);
    const provider = providers.find((p) => p.id === target.provider);
    return [to?.name || target.agent, provider?.name].filter(Boolean).join(" · ");
  };
  const currentTarget: CustomTarget = current
    ? { bridge: current }
    : { agent: agent.id, provider: value.provider };
  const onCustomModel = (id: string, at: ModelCustomPlace) => {
    if (switching) return;
    if (!modelId.test(id)) return;
    const runner = at.scope ?? agent.id;
    if (choosing.find((a) => a.id === runner)?.terminal) return;
    const target = typedTarget(at, agent.id, currentTarget, here);
    if (target && canChooseTarget(target)) return chooseModel(target, id);
    for (const group of groups) {
      if (scopes && group.scope !== runner) continue;
      if (at.place !== undefined && group.place !== at.place) continue;
      const guess = customTarget({ group: group.id }, currentTarget);
      if (!guess || !canChooseTarget(guess)) continue;
      setOther({ target: guess, name: targetName(guess), id });
      break;
    }
  };

  // The trigger's start, never cut short: the agent a conversation not
  // yet started runs on, and the machine its requests leave from when not
  // its own.
  const leadLabel = [scopes ? agent.name || agent.id : "", label.machine ?? ""]
    .filter(Boolean)
    .join(" · ");
  const icon = scopes ? (
    agentIcon(agent.id)
  ) : (
    <HugeiconsIcon icon={ArrowDataTransferHorizontalIcon} strokeWidth={2} />
  );
  const lead = maskRoute
    ? {
        icon: (
          <>
            {icon}
            {scopes && `${agent.name || agent.id} · `}
            {label.machine ? <Masked value={label.machine} /> : t("turn.unknownMachine")}
            {" · "}
          </>
        ),
      }
    : leadLabel
      ? { icon, label: leadLabel }
      : undefined;

  return (
    <>
      <Picker
        groups={
          masked
            ? shownGroups.map((group) => maskedGroup(group, machineOf(group.place ?? here)?.name))
            : shownGroups
        }
        valueLabel={visible(
          chosenModel?.label ?? (model?.name || value.model || t("model.default")),
        )}
        {...(unset ? { unset: { label: unset.label, onSelect: unset.choose } } : {})}
        field={field}
        {...(scopes
          ? {
              scopes: choosing.map((a) => ({
                id: a.id,
                label: a.name || a.id,
                icon: preview.icon(a.id),
              })),
              scope: scope.id,
              ...(localName
                ? {
                    scopesSubtitle: (
                      <Masked
                        value={t("model.installedOn", { machine: localName })}
                        replacement={t("model.installedOn", { machine: placeholder })}
                      />
                    ),
                  }
                : {}),
              onScopeChange: (id: string) => {
                setScopeShown({ over: agent.id, id });
                setPlaceShown(undefined);
                tell({ agent: id });
              },
            }
          : {})}
        {...(places ? { places, place, onPlaceChange: (id: string) => setPlaceShown(id) } : {})}
        sectionOpen={sectionOpen}
        onSectionOpenChange={(section, next) => setFolded((now) => ({ ...now, [section]: next }))}
        {...(lead ? { triggerLead: lead } : {})}
        // A new plan must not animate from the previous plan's percentage.
        triggerEnd={
          switching ? (
            <Spinner />
          ) : (
            window && (
              <LimitBar key={`${node ?? ""}:${value.provider || agent.id}`} window={window} />
            )
          )
        }
        // Providers are tabs, each with its own plan usage, however few models.
        {...(groups.length > 1 || bridging ? { searchFrom: 0 } : {})}
        // A field takes its row. Otherwise the first to give way on a
        // narrow toolbar, its name before its plan's bar: the send
        // button's group gave way with it, and ran past the composer.
        className={`${field ? "min-w-0 flex-1" : "shrink-999"} ${chosenModel?.badge ? badgeGivesWay : ""}`}
        // Another agent's provider is said by the agent's mark.
        showGroupIcon={label.agent !== undefined}
        showGroup={
          !maskRoute &&
          !agent.terminal &&
          // A change of effort alone must not change which source is shown.
          !!(via.provider || label.agent || account)
        }
        // Thinking, where it is not the model's default.
        showEffort={!!effort && effort.id !== (model?.defaultEffort ?? "")}
        value={pickerValue}
        onValueChange={(picked) => {
          if (switching) return;
          if (!groups.some((g) => g.models.some((m) => m.id === picked && !m.disabled))) return;
          const { scope: runner = agent.id, id } = fromScoped(picked);
          const bridge = fromBridgeValue(id);
          if (bridge) {
            bridgeTold.current = { ...bridge, runner };
            tell({});
            return;
          }
          const [agentId, pick = ""] = id.split(AGENT);
          const to = choosing.find((a) => a.id === agentId) ?? agent;
          if (to.terminal) {
            tell({ agent: to.id });
            return;
          }
          const { provider, model } = fromPickId(pick);
          // Another agent's or provider's models start from their own effort.
          const same = to === agent && provider === value.provider;
          const next = (same ? models : []).find((m) => m.id === model);
          say({ provider, model, effort: effortFor(next, value.effort) }, to.id);
        }}
        customInput={!scope.terminal}
        onCustomModel={onCustomModel}
        {...(unset || agent.terminal
          ? {}
          : {
              effort: value.effort || null,
              onEffortChange: (next: string) => {
                if (switching) return;
                tell({ effort: next });
              },
            })}
        {...(canProvide ? { onManage: () => navigate({ kind: "providers" }) } : {})}
        open={isOpen}
        onOpenChange={setOpen}
        {...(probing && discovery.failed && onHost
          ? {
              error: t("model.discoveryFailed"),
              onRetry: discovery.retry,
            }
          : {})}
        labels={
          {
            title: t("model.label"),
            trigger: () =>
              t("model.button", {
                choice: visible(
                  scopes ? `${agent.name || agent.id} · ${chosenLabel}` : chosenLabel,
                ),
              }) + (window ? `, ${limitSummary(window, Date.now())}` : ""),
            scope: t("agent.label"),
            places: t("model.machines"),
            sectionGroups: (count) =>
              count === 1 ? t("model.providersOne") : t("model.providers", { count }),
            cancel: t("dialog.cancel"),
            manage: t("model.manage"),
            effort: t("model.effort"),
            back: t("app.back"),
            custom: (id) => t("model.useCustom", { id }),
            customInput: t("model.customInput"),
            unavailable: t("model.unavailable"),
            search: t("model.search"),
            count: (shown, total) => t("model.count", { shown, total }),
            more: (count) => t("model.more", { count }),
            empty: t("model.empty"),
            groups: t("model.groups"),
            effortDefault: (label) => t("model.effortDefault", { label }),
            effortMissing: (label) => t("model.effortMissing", { label }),
            effortReset: (label) => t("model.effortReset", { label }),
            purposes: t("model.purposes"),
            purposesSet: (count) => t("model.purposesSet", { count }),
            purposeNotSet: t("model.purposeNotSet"),
            purposeEmpty: t("model.purposeEmpty"),
            purposesNote: t("model.purposesNote"),
            conversation: t("model.conversation"),
            loading: t("model.loading"),
            unavailableValue: (name) => t("model.unavailableValue", { name }),
            valueGone: (name) => t("model.valueGone", { name }),
            none: t("model.none"),
            pin: t("model.pin"),
            unpin: t("model.unpin"),
            saving: t("model.saving"),
            saveFailed: t("model.saveFailed"),
            recent: t("preview.recent"),
            done: t("devices.done"),
            retry: t("voice.retry"),
          } satisfies Partial<ModelPickerLabels>
        }
      >
        {canRefreshProviders && (
          <button
            type="button"
            className={composerSelectRow}
            disabled={refreshingProviders}
            onClick={() => void refreshEndpoints()}
          >
            <HugeiconsIcon icon={RefreshIcon} strokeWidth={2} />
            <span className="min-w-0 truncate">
              {refreshingProviders ? t("model.refreshingProviders") : t("model.refreshProviders")}
            </span>
          </button>
        )}
        {refresh && (
          <button
            type="button"
            className={composerSelectRow}
            onClick={() => {
              setOpen(false);
              navigate(refresh);
            }}
          >
            <HugeiconsIcon icon={RefreshIcon} strokeWidth={2} />
            <span className="min-w-0 truncate">{t("model.refresh")}</span>
          </button>
        )}
      </Picker>
      <OtherModelDialog
        open={other !== undefined}
        onOpenChange={(open) => !open && setOther(undefined)}
        agent={visible(other?.name ?? "")}
        value={other?.id ?? ""}
        onChoose={(id) => other && chooseModel(other.target, id)}
      />
    </>
  );
}
