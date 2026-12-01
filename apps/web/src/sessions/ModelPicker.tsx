import { ArrowDataTransferHorizontalIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import {
  type Agent,
  AgentState,
  type Model,
  openBridge,
  type Provider,
  ProviderKind,
} from "@vandra/app";
import { useEffect, useState } from "react";
import {
  type ModelCustomPlace,
  type ModelGroup,
  type ModelOption,
  type ModelPickerLabels,
  ModelPicker as Picker,
} from "@/components/model-picker";
import { toast } from "@/components/ui/toast";
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";
import { agentIcon } from "./agentIcon.tsx";
import {
  type Bridge,
  bridgeName,
  bridgeOf,
  bridgePick,
  engineSources,
  fromBridgePick,
} from "./bridge.ts";
import { familyHeading } from "./modelFamily.ts";
import { NodeName } from "./NodeLabel.tsx";
import { modelId, OtherModelDialog } from "./OtherModelDialog.tsx";
import { LimitBar, LimitPercentage, PlanLimitsHeader } from "./PlanLimits.tsx";
import {
  limitPercent,
  limitsFor,
  noPlanLimits,
  type PlanLimits,
  tightestWindow,
} from "./planLimits.ts";
import { modelsWith, providersFor, usesProviders } from "./providers.ts";
import { navigate } from "./route.ts";
import { type BridgeMachine, useBridging } from "./useBridging.ts";

// A model's id in the picker says its provider too, and in the picker its
// agent.
const AGENT = "\u0002";
const pickId = (provider: string, model: string) => `${provider}\u0000${model}`;
const fromPickId = (id: string) => {
  const [provider = "", model = ""] = id.split("\u0000");
  return { provider, model };
};

export interface ModelChoice {
  provider: string;
  model: string;
  effort: string;
}

// noChoice is the value of an agent the picker is not on.
export const noChoice: ModelChoice = { provider: AGENT, model: "", effort: "" };

// effortFor keeps effort for model if it has it, else its default.
export function effortFor(model: Model | undefined, effort: string): string {
  return model?.efforts.some((e) => e.id === effort) ? effort : "";
}

// choiceLabel names a choice as the button shows it: "Opus · High", or
// "Relay · Opus" with a provider.
export function choiceLabel(agent: Agent, providers: Provider[], choice: ModelChoice): string {
  const provider = providers.find((p) => p.id === choice.provider);
  const model = modelsWith(agent, provider).find((m) => m.id === choice.model);
  const name =
    model?.id === "" && model.standsFor
      ? `${t("model.default")} · ${model.standsFor}`
      : model?.name || choice.model || t("model.default");
  const effort = model?.efforts.find((e) => e.id === choice.effort);
  const label = effort ? `${name} · ${effort.name || effort.id}` : name;
  return choice.provider ? `${provider?.name || choice.provider} · ${label}` : label;
}

// effortName names how hard a choice has its model think, its default
// where none is picked; "" for a model that takes no effort.
export function effortName(agent: Agent, providers: Provider[], choice: ModelChoice): string {
  const provider = providers.find((p) => p.id === choice.provider);
  const model = modelsWith(agent, provider).find((m) => m.id === choice.model);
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

// pickedId is the picker's row for a choice: a model the default stands
// for is the default's row.
export function pickedId(agent: Agent, providers: Provider[], value: ModelChoice): string {
  const target = defaultOf(
    modelsWith(
      agent,
      providers.find((p) => p.id === value.provider),
    ),
  );
  return pickId(value.provider, target && value.model === target.id ? "" : value.model);
}

// pickerGroups lists the models an agent's session can run, its own and
// each provider's, and a model named by the user among them while chosen.
// A signed-out agent's own are left out where it has providers, and one
// turned off, unless chosen.
// Where a group's models have families, they are listed under them, those
// of none under "Other" last; the default's row stays first.
export function pickerGroups(
  agent: Agent,
  providers: Provider[],
  value: ModelChoice,
  own = t("model.own", { agent: agent.name || agent.id }),
): ModelGroup[] {
  const otherFamily = t("model.otherFamily");
  const ownless =
    value.provider !== "" &&
    (agent.ownOff || (agent.state === AgentState.SIGNED_OUT && providers.length > 0));
  const sources = [
    ...(ownless ? [] : [{ id: "", name: own }]),
    ...providers.map((p) => ({ id: p.id, name: p.name })),
  ];
  return sources.map((src) => {
    const listed = modelsWith(
      agent,
      providers.find((p) => p.id === src.id),
    );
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
        return {
          id: pickId(src.id, picks.id),
          label:
            m.id === "" && m.standsFor
              ? `${t("model.default")} · ${m.standsFor}`
              : m.name || m.id || t("model.default"),
          ...(detail ? { detail } : {}),
          ...sectionOf(m),
          ...(picks.efforts.length > 0
            ? {
                efforts: picks.efforts.map((e) => ({ value: e.id, label: e.name || e.id })),
                ...(picks.defaultEffort ? { defaultEffort: picks.defaultEffort } : {}),
              }
            : {}),
        };
      });
    // Families as they first come, those of none after them.
    const rank = (m: ModelOption) =>
      m.section === undefined ? 0 : m.section === otherFamily ? 2 : 1;
    models.sort((a, b) => rank(a) - rank(b));
    if (src.id === value.provider && value.model && !listed.some((m) => m.id === value.model)) {
      models.unshift({ id: pickId(src.id, value.model), label: value.model });
    }
    return { id: src.id || "own", label: src.name, models };
  });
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
  sources = providersFor(providers, agent).filter((p) => p.kind !== ProviderKind.BRIDGE),
): ModelGroup[] {
  const own = agent.account?.label || (marked ? agent.name || agent.id : undefined);
  // A provider listing no models is still a tab, where one can be named.
  return pickerGroups(agent, sources, value, own)
    .filter((g) => g.models.length > 0 || g.id !== "own")
    .map((g) => {
      const row = limitsFor(
        limits,
        { agent: agent.id, provider: g.id === "own" ? "" : g.id },
        providers,
      );
      const window = tightestWindow(row);
      return {
        ...g,
        id: `${agent.id}${AGENT}${g.id}`,
        ...(window ? { labelEnd: <LimitPercentage window={window} /> } : {}),
        ...(row ? { header: <PlanLimitsHeader row={row} /> } : {}),
        ...(marked ? { icon: agentIcon(agent.id), section: agent.name || agent.id } : {}),
        models: g.models.map((m) => ({ ...m, id: `${agent.id}${AGENT}${m.id}` })),
      };
    });
}

// bridgeGroups are the picker's groups of the agents a session can bridge
// to, under their machines: as the first page lists an agent, each agent's
// own sign-in, then each provider it can use. Current is the bridge the
// session is on, with its model. Effort is the session's agent's to set,
// not the bridged one's: their models offer none.
export function bridgeGroups(
  machines: BridgeMachine[],
  current?: { bridge: Bridge; model: string },
): ModelGroup[] {
  return machines.flatMap((m) =>
    m.engines.flatMap((engine) => {
      const { agent, providers } = engineSources(engine);
      const on = current && current.bridge.node === m.node && current.bridge.engine === agent.id;
      const value = on
        ? { provider: current.bridge.engineProvider, model: current.model, effort: "" }
        : noChoice;
      return agentGroups(agent, providers, value, true, m.limits, providers).map((g) => ({
        ...g,
        id: bridgePick(m.node, g.id),
        section: m.name,
        sectionIcon: <NodeIcon os={m.os} />,
        models: g.models.map(({ efforts: _, defaultEffort: __, ...model }) => ({
          ...model,
          id: bridgePick(m.node, model.id),
        })),
      }));
    }),
  );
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

// The picker's page of the Network's agents to bridge to.
export const BRIDGE_PAGE = "bridge";

// A source a typed model id goes to: an agent's provider or own sign-in,
// or a machine's agent to bridge to.
export type CustomTarget = { agent: string; provider: string } | { bridge: Bridge };

// customTarget is where a model id typed into the picker goes: the source
// of the group it was typed under; under none, the current choice's source
// if that is on the page it was typed on.
export function customTarget(
  place: ModelCustomPlace,
  current: CustomTarget,
): CustomTarget | undefined {
  const bridging = place.page === BRIDGE_PAGE;
  if (place.group === undefined) return "bridge" in current === bridging ? current : undefined;
  const at = bridging ? fromBridgePick(place.group) : { node: "", rest: place.group };
  if (!at) return undefined;
  const [agent = "", pick = ""] = at.rest.split(AGENT);
  // A group's id ends with its source; the bridge chosen's, before its
  // machine has said, is its model's.
  const source = fromPickId(pick).provider;
  const provider = source === "own" ? "" : source;
  if (!agent) return undefined;
  return bridging
    ? { bridge: { node: at.node, engine: agent, engineProvider: provider } }
    : { agent, provider };
}

// A typed model id the picker could not place: the dialog asks to confirm
// it for a source, the page's first.
type Other = { target: CustomTarget; name: string; id: string };

// ModelPicker picks where an agent's session runs its model, among its
// providers, which model, and how hard it thinks. Given several agents, it
// picks the agent too, as whose models are picked. On node, a Node of the
// Network by its key, it also picks another agent of the Network to answer
// for it, on a page of its own.
export function ModelPicker({
  agent,
  agents,
  providers,
  limits = noPlanLimits,
  value,
  onValueChange,
  open,
  onOpenChange,
  node,
  unset,
  field = false,
}: {
  agent: Agent | undefined;
  agents?: Agent[];
  providers: Provider[];
  limits?: PlanLimits;
  value: ModelChoice;
  onValueChange: (choice: ModelChoice, agent: string) => void;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  node?: string | undefined;
  // unset, given, is a row first that leaves the model unset, chosen
  // where it is; effort is then not picked here.
  unset?: { label: string; chosen: boolean; choose: () => void };
  // field, a settings form's field, not the composer's pill.
  field?: boolean;
}) {
  const bridging = useBridging(node);
  const [other, setOther] = useState<Other>();
  const [opened, setOpened] = useState(false);
  const isOpen = open ?? opened;
  // Which of the Network's agents answer bridges is asked as the bridge
  // page opens, and kept while the picker stays open.
  const forget = bridging?.forget;
  useEffect(() => {
    if (!isOpen) forget?.();
  }, [isOpen, forget]);
  // A bridge just made, chosen once the Node's providers show it.
  const [pending, setPending] = useState<{ choice: ModelChoice; agent: string }>();
  useEffect(() => {
    if (pending && bridging?.providers.some((p) => p.id === pending.choice.provider)) {
      setPending(undefined);
      onValueChange(pending.choice, pending.agent);
    }
  }, [pending, bridging?.providers, onValueChange]);
  if (!agent) return null;
  const setOpen = (next: boolean) => {
    if (open === undefined) setOpened(next);
    onOpenChange?.(next);
  };
  const choosing = agents && agents.length > 1 ? agents : [agent];
  const marked = choosing.length > 1;
  const current = bridging && bridgeOf(bridging.providers, value.provider);
  const bridged = bridging
    ? bridgeGroups(bridging.machines, current && { bridge: current, model: value.model })
    : [];
  const currentValue = current && bridgeValue(current, value.model);
  const machine = current && bridging?.machines.find((m) => m.node === current.node);
  const local = choosing.flatMap((a) =>
    agentGroups(a, providers, a.id === agent.id && !current ? value : noChoice, marked, limits),
  );
  // The bridge chosen, on its page while its machine has not said yet.
  const onBridge: ModelGroup[] =
    current && currentValue && !bridged.some((g) => g.models.some((m) => m.id === currentValue))
      ? [
          {
            id: currentValue,
            label: providers.find((p) => p.id === value.provider)?.name ?? value.provider,
            models: [{ id: currentValue, label: value.model || t("model.default") }],
          },
        ]
      : [];
  const bridgePage = [...bridged, ...onBridge];
  const canProvide = choosing.some(usesProviders);
  if (local.length === 0 && !canProvide && !bridging) return null;
  const models = modelsWith(
    agent,
    providers.find((p) => p.id === value.provider),
  );
  const row = limitsFor(limits, { provider: value.provider, agent: agent.id }, providers);
  const window = current ? undefined : tightestWindow(row);

  const bridgeLabel = (bridge: Bridge) => {
    const m = bridging?.machines.find((m) => m.node === bridge.node);
    const engine = m?.engines.find((e) => e.agent === bridge.engine);
    const provider = engine?.providers.find((p) => p.id === bridge.engineProvider);
    return bridgeName(m?.name ?? "", engine?.name || bridge.engine, provider?.name);
  };
  const bridgeTo = async (bridge: Bridge, model: string) => {
    if (!bridging) return;
    try {
      const id = await openBridge(bridging.client, { ...bridge, name: bridgeLabel(bridge) });
      setPending({ choice: { provider: id, model, effort: "" }, agent: agent.id });
    } catch (error) {
      // The Node keeps the session's choice as it was: say so.
      toast.add({
        title: t("model.bridgeFailed"),
        description: error instanceof Error ? error.message : String(error),
      });
    }
  };
  const chooseModel = (target: CustomTarget, id: string) => {
    if ("bridge" in target) return void bridgeTo(target.bridge, id);
    onValueChange({ provider: target.provider, model: id, effort: "" }, target.agent);
  };
  const targetName = (target: CustomTarget) => {
    if ("bridge" in target) return bridgeLabel(target.bridge);
    const to = choosing.find((a) => a.id === target.agent);
    const provider = providers.find((p) => p.id === target.provider);
    return [to?.name || target.agent, provider?.name].filter(Boolean).join(" · ");
  };
  const here: CustomTarget = current
    ? { bridge: current }
    : { agent: agent.id, provider: value.provider };
  const onCustomModel = (id: string, place: ModelCustomPlace) => {
    if (!modelId.test(id)) return;
    const target = customTarget(place, here);
    if (target) return chooseModel(target, id);
    const first = (place.page === BRIDGE_PAGE ? bridgePage : local)[0];
    const guess = first && customTarget({ ...place, group: first.id }, here);
    if (guess) setOther({ target: guess, name: targetName(guess), id });
  };

  return (
    <>
      <Picker
        groups={local}
        {...(unset ? { unset: { label: unset.label, onSelect: unset.choose } } : {})}
        field={field}
        {...(bridging
          ? {
              pages: [
                {
                  id: BRIDGE_PAGE,
                  label: t("model.bridge"),
                  icon: <HugeiconsIcon icon={ArrowDataTransferHorizontalIcon} strokeWidth={2} />,
                  ...(machine ? { detail: machine.name } : {}),
                  ...(bridging.loading ? { groups: [], loading: true } : { groups: bridgePage }),
                },
              ],
              onPageChange: (page: string | null) => {
                if (page === BRIDGE_PAGE) bridging.ask();
              },
            }
          : {})}
        triggerEnd={
          // A bridge says the machine that answers, this one too: its
          // choices are named as this machine's are.
          machine ? (
            <NodeName node={{ key: machine.node, name: machine.name, os: machine.os }} />
          ) : (
            window && <LimitBar window={window} />
          )
        }
        // Providers are tabs, each with its own plan usage, however few models.
        {...(local.length > 1 || bridging ? { searchFrom: 0 } : {})}
        // A field takes its row. Otherwise the first to give way on a
        // narrow toolbar, its name before its plan's bar: the send
        // button's group gave way with it, and ran past the composer.
        className={field ? "min-w-0 flex-1" : machine ? "shrink-0" : "shrink-999"}
        showGroupIcon={marked || !!current}
        // Among several providers, which one the model is from.
        showGroup={local.length > 1}
        value={
          unset?.chosen
            ? null
            : (currentValue ?? `${agent.id}${AGENT}${pickedId(agent, providers, value)}`)
        }
        onValueChange={(id) => {
          const bridge = fromBridgeValue(id);
          if (bridge) return void bridgeTo(bridge.bridge, bridge.model);
          const [agentId, pick = ""] = id.split(AGENT);
          const to = choosing.find((a) => a.id === agentId) ?? agent;
          const { provider, model } = fromPickId(pick);
          // Another agent's or provider's models start from their own effort.
          const same = to === agent && provider === value.provider;
          const next = (same ? models : []).find((m) => m.id === model);
          onValueChange({ provider, model, effort: effortFor(next, value.effort) }, to.id);
        }}
        customInput
        onCustomModel={onCustomModel}
        {...(unset
          ? {}
          : {
              effort: value.effort || null,
              onEffortChange: (effort: string) => onValueChange({ ...value, effort }, agent.id),
            })}
        {...(canProvide ? { onManage: () => navigate({ kind: "providers" }) } : {})}
        open={isOpen}
        onOpenChange={setOpen}
        labels={
          {
            title: t("model.label"),
            trigger: () =>
              t("model.button", {
                choice: [
                  ...(marked ? [agent.name || agent.id] : []),
                  current
                    ? // A bridge's model is its agent's, not this one's.
                      `${providers.find((p) => p.id === value.provider)?.name || value.provider} · ${
                        bridgePage.flatMap((g) => g.models).find((m) => m.id === currentValue)
                          ?.label ||
                        value.model ||
                        t("model.default")
                      }`
                    : unset?.chosen
                      ? unset.label
                      : choiceLabel(agent, providers, value),
                ].join(" · "),
              }) +
              (window
                ? `, ${t("limits.used", { percent: limitPercent(window.usedFraction!) })}`
                : ""),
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
      />
      <OtherModelDialog
        open={other !== undefined}
        onOpenChange={(open) => !open && setOther(undefined)}
        agent={other?.name ?? ""}
        value={other?.id ?? ""}
        onChoose={(id) => other && chooseModel(other.target, id)}
      />
    </>
  );
}
