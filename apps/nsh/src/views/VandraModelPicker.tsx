import type { Agent, Provider } from "@vandra/app";
import { ModelPicker, type ModelUnset } from "agentui/native";
import { cleanup, computed, effect, signal } from "nsh";
import type { PlanLimits } from "../../../web/src/sessions/planLimits.ts";
import { settle, type Told } from "../shared/pickerDone.ts";
import { AgentMark, LeadMark } from "./AgentMark.tsx";
import { buildModelPicker, type ModelMachine, type ModelSelection } from "./agentModels.ts";
import { sharedText, t } from "./messages.ts";
import { LimitBar, LimitPercentage, LimitUnknown, PlanLimitsHeader } from "./PlanLimits.tsx";

export function VandraModelPicker(props: {
  testID?: string;
  class?: string;
  agent: Agent | undefined;
  agents?: readonly Agent[];
  providers: readonly Provider[];
  limits?: PlanLimits;
  machines?: readonly ModelMachine[];
  nodeResourceId?: string;
  nodeName?: string;
  value: ModelSelection;
  /** The model chosen, the effort alone too, and the agent it is for. */
  onValueChange: (choice: ModelSelection, agent: string) => void;
  onAgentChange?: (agent: string) => void;
  onManage?: () => void;
  unset?: ModelUnset;
  unsetChosen?: boolean;
  onUnsetSelect?: () => void;
  field?: boolean;
  disabled?: boolean;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  /** Shows "Agent · Model" lead on the trigger (new-conversation chip). */
  combined?: boolean;
}) {
  const placeShown = signal<string | undefined>(undefined);
  const scopeShown = signal<string | undefined>(undefined);
  const folded = signal<Record<string, boolean>>({});
  const openLocal = signal(false);
  const isOpen = () => props.open ?? openLocal();

  effect(() => {
    if (!isOpen()) {
      placeShown.set(undefined);
      scopeShown.set(undefined);
      folded.set({});
    }
  });

  // Only recompute when model-picker inputs actually change — never on turn streaming ticks.
  const model = computed(() => {
    const currentAgent = props.agent;
    if (!currentAgent) return undefined;
    return buildModelPicker({
      agent: currentAgent,
      agents: props.agents,
      providers: props.providers,
      limits: props.limits,
      machines: props.machines,
      nodeResourceId: props.nodeResourceId,
      nodeName: props.nodeName,
      value: props.value,
      unsetChosen: props.unsetChosen,
      unsetLabel: props.unset?.label,
      ownLabel: t("providers.own"),
      defaultLabel: t("model.default"),
      otherFamily: sharedText("model.otherFamily"),
      terminalLabel: sharedText("terminal.launch"),
    });
  });

  const activePlace = () => {
    const m = model();
    if (!m) return "";
    return placeShown() ?? m.activePlace;
  };
  const activeScope = () => {
    const m = model();
    if (!m) return "";
    const cur = scopeShown();
    if (cur && m.scopes.some((s) => s.id === cur)) return cur;
    return props.agent?.id ?? "";
  };
  const closedSections = computed(() => {
    const m = model();
    if (!m) return [];
    return m.closedSectionsFor(activePlace(), activeScope(), folded());
  });
  const showLead = () => {
    const m = model();
    return Boolean(props.combined || (m && m.scopes.length > 1));
  };
  const leadAgent = () => props.agent;
  // A phone's Done says the agent, the model and the effort one after
  // another: they are one choice.
  let told: Told = {};
  let saying: ReturnType<typeof setTimeout> | undefined;
  const say = () => {
    saying = undefined;
    const now = told;
    told = {};
    const m = model();
    if (!m || !props.agent) return;
    const out = settle(
      { agent: props.agent.id, choice: props.value },
      now,
      { provider: "", model: "", effort: "" },
      (said, effort) => m.keepEffort(said.agent, said.choice, effort),
    );
    if (!out) return;
    if ("said" in out) props.onValueChange(out.said.choice, out.said.agent);
    else props.onAgentChange?.(out.agent);
  };
  const tell = (part: Told) => {
    told = { ...told, ...part };
    saying ??= setTimeout(say, 0);
  };
  cleanup(() => clearTimeout(saying));
  const runner = (id: string) => (props.agents ?? []).find((a) => a.id === id) ?? props.agent;

  return (
    <ModelPicker
      testID={props.testID}
      class={props.class}
      field={props.field}
      disabled={props.disabled || !props.agent}
      open={props.open}
      onOpenChange={({ open }) => {
        if (props.open === undefined) openLocal.set(open);
        props.onOpenChange?.(open);
      }}
      groups={model()?.groups ?? []}
      places={model()?.places ?? []}
      place={model()?.places.length ? activePlace() : undefined}
      onPlaceChange={({ id }) => placeShown.set(id)}
      scopes={model()?.scopes ?? []}
      scope={model()?.scopes.length ? activeScope() : undefined}
      onScopeChange={({ id }) => {
        scopeShown.set(id);
        placeShown.set(undefined);
        tell({ agent: id });
      }}
      scopeIcon={(id) => <AgentMark id={id} />}
      groupIcon={(id) => {
        const agentId = model()?.groupAgent.get(id);
        return agentId ? <AgentMark id={agentId} /> : <></>;
      }}
      sectionIcon={(section) => {
        const agentId = model()?.sectionAgent.get(section);
        return agentId ? <AgentMark id={agentId} /> : <></>;
      }}
      groupLabelEnd={(id) => (
        <>
          <If when={model()?.groupLimits.get(id)?.window === null}>
            <LimitUnknown />
          </If>
          <If when={model()?.groupLimits.get(id)?.window}>
            <LimitPercentage window={model()!.groupLimits.get(id)!.window!} />
          </If>
        </>
      )}
      groupHeader={(id) => (
        <If when={model()?.groupLimits.get(id)?.row}>
          <PlanLimitsHeader row={model()!.groupLimits.get(id)!.row!} />
        </If>
      )}
      // The native picker retains the slot. Read the current plan inside it.
      triggerEnd={() => (
        <If when={model()?.triggerWindow}>
          <LimitBar window={model()!.triggerWindow!} />
        </If>
      )}
      folds
      closedSections={closedSections()}
      onSectionOpenChange={({ section, open }) => folded.set({ ...folded(), [section]: open })}
      lead={showLead() && leadAgent() ? leadAgent()!.name || leadAgent()!.id : undefined}
      leadIcon={() => <LeadMark id={showLead() ? leadAgent()?.id : undefined} />}
      value={model()?.value ?? null}
      valueLabel={model()?.valueLabel ?? (props.value.model || t("model.default"))}
      unset={props.unset}
      onUnsetSelect={props.onUnsetSelect}
      effort={props.unset ? undefined : props.value.effort || undefined}
      choosesEffort={!props.unset && !props.agent?.terminal}
      onEffortChange={({ effort }) => tell({ effort })}
      showGroup={!!model()?.showGroup}
      showGroupIcon={!!model()?.showGroupIcon}
      showEffort={!props.unset && !!model()?.showEffort}
      searchFrom={(model()?.groups.length ?? 0) > 1 || model()?.places.length ? 0 : 10}
      customModel={!runner(activeScope())?.terminal}
      customInput={!runner(activeScope())?.terminal}
      onCustomModel={({ id, group, scope, place }) => {
        const picked = model()?.resolveCustom(id, { group, scope, place });
        if (picked) tell({ pick: picked });
      }}
      manages={!!props.onManage && !!model()?.canProvide}
      onManage={props.onManage}
      onValueChange={({ id }) => {
        const picked = model()?.select(id, props.value.effort);
        if (!picked) return;
        tell(runner(picked.agent)?.terminal ? { agent: picked.agent } : { pick: picked });
      }}
    />
  );
}
