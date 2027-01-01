import type { Agent, Provider } from "@vandra/app";
import { Icon, ModelPicker, type ModelUnset, Text } from "agentui/native";
import { cleanup, computed, effect, platform, signal, View } from "nsh";
import { settle, type Told } from "../shared/pickerDone.ts";
import type { PlanLimits } from "../shared/planLimits.ts";
import { agentDisplayName } from "../shared/vendor.ts";
import { AgentMark, LeadMark } from "./AgentMark.tsx";
import {
  buildModelPicker,
  fitsRailEnd,
  type ModelMachine,
  type ModelSelection,
  SIGNED_OUT_TRIGGER_GROUP,
} from "./agentModels.ts";
import { sharedText, t } from "./messages.ts";
import {
  compactLimitText,
  LimitBar,
  LimitPercentage,
  LimitUnknown,
  PlanLimitsHeader,
} from "./PlanLimits.tsx";
import { ProviderMark } from "./VendorMark.tsx";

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
  /** Pins a started local-account session to its current account. */
  accountLocked?: boolean;
  switching?: boolean;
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
      accountLocked: props.accountLocked,
      unsetChosen: props.unsetChosen,
      unsetLabel: props.unset?.label,
      ownLabel: t("providers.own"),
      defaultLabel: t("model.default"),
      defaultSignInLabel: t("account.defaultSignIn"),
      defaultSignInShortLabel: t("account.defaultShort"),
      otherFamily: sharedText("model.otherFamily"),
      offlineLabel: t("devices.offline"),
      terminalLabel: sharedText("terminal.launch"),
      signedOutLabel: t("account.signedOutHint"),
      signedOutNamedLabel: (account) => t("account.signedOutNamed").replace("{account}", account),
      modelUnavailableLabel: (modelName, account) =>
        t("account.modelUnavailable").replace("{model}", modelName).replace("{account}", account),
      unconfirmedLabel: (source) => t("account.unconfirmed").replace("{source}", source),
    });
  });

  const activeScope = () => {
    const m = model();
    if (!m) return "";
    const cur = scopeShown();
    if (cur && m.scopes.some((s) => s.id === cur)) return cur;
    return props.agent?.id ?? "";
  };
  const visiblePlaces = () => {
    const m = model();
    return m ? m.placesForScope(activeScope()) : [];
  };
  const activePlace = () => {
    const m = model();
    if (!m) return "";
    const places = visiblePlaces();
    const shown = placeShown();
    if (shown && places.some((p) => p.id === shown)) return shown;
    if (places.some((p) => p.id === m.activePlace)) return m.activePlace;
    return places[0]?.id ?? m.here;
  };
  const closedSections = computed(() => {
    const m = model();
    if (!m) return [];
    return m.closedSectionsFor(activePlace(), activeScope(), folded());
  });
  const canCustom = () => {
    const m = model();
    return m ? m.canCustomFor(activeScope(), activePlace()) : false;
  };
  const showLead = () => {
    const m = model();
    return Boolean(props.combined || (m && m.scopes.length > 1));
  };
  const leadAgent = () => props.agent;
  const leadText = () => {
    const m = model();
    const lead = leadAgent();
    const scopedLabel = lead ? m?.scopes.find((s) => s.id === lead.id)?.label : undefined;
    const base = showLead() && lead ? scopedLabel || agentDisplayName(lead) : "";
    const acct = m?.triggerAccount;
    return [base, acct].filter(Boolean).join(" · ") || undefined;
  };
  const pickerGroups = () => {
    const m = model();
    if (!m) return [];
    return m.signedOutTriggerGroup ? [...m.groups, m.signedOutTriggerGroup] : m.groups;
  };
  // A phone's Done says the agent, the model and the effort one after
  // another: they are one choice.
  let told: Told = {};
  let saying: ReturnType<typeof setTimeout> | undefined;
  const say = () => {
    saying = undefined;
    const now = told;
    told = {};
    const m = model();
    if (!m || !props.agent || props.switching) return;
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
    if (props.switching) return;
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
      disabled={props.disabled || Boolean(props.switching) || !props.agent}
      open={props.open}
      onOpenChange={({ open }) => {
        if (props.open === undefined) openLocal.set(open);
        props.onOpenChange?.(open);
      }}
      groups={pickerGroups()}
      places={visiblePlaces()}
      place={visiblePlaces().length ? activePlace() : undefined}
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
        if (id === SIGNED_OUT_TRIGGER_GROUP) return <Icon name="Alert02" size="sm" />;
        const providerId = model()?.groupProvider.get(id);
        if (providerId) return <ProviderMark id={providerId} />;
        const agentId = model()?.groupAgent.get(id);
        return agentId ? <AgentMark id={agentId} /> : <></>;
      }}
      sectionIcon={(section) => {
        const agentId = model()?.sectionAgent.get(section);
        return agentId ? <AgentMark id={agentId} /> : <></>;
      }}
      groupLabelEnd={
        model()?.hasLockedHeader
          ? undefined
          : (id) => {
              const label = () => model()?.groups.find((g) => g.id === id)?.label ?? "";
              const fits = (endText: string) =>
                platform.idiom === "phone" || fitsRailEnd(label(), endText);
              const signedOutBadge = () => t("account.signedOutBadge");
              const win = () => model()?.groupLimits.get(id)?.window;
              return (
                <>
                  <If when={model()?.groupSignedOut.has(id) && fits(signedOutBadge())}>
                    <Text size="xs" tone="warning" class="shrink-0">
                      {signedOutBadge()}
                    </Text>
                  </If>
                  <If
                    when={
                      !model()?.groupSignedOut.has(id) &&
                      win() === null &&
                      fits(sharedText("limits.unknown"))
                    }
                  >
                    <LimitUnknown />
                  </If>
                  <If
                    when={
                      !model()?.groupSignedOut.has(id) && win() && fits(compactLimitText(win()!))
                    }
                  >
                    <LimitPercentage window={win()!} compact />
                  </If>
                </>
              );
            }
      }
      groupHeader={(id) => {
        const scopeLabel = () => {
          const m = model();
          if (!m || m.scopes.length <= 1) return undefined;
          const agentId = m.groupAgent.get(id);
          return agentId ? m.scopes.find((s) => s.id === agentId)?.label : undefined;
        };
        const title = () => model()?.groupTitles.get(id);
        const subtitle = () => model()?.groupSubtitles.get(id);
        const isSignedOutGroup = () => Boolean(model()?.groupSignedOut.has(id));
        const suppressed = () => id === model()?.suppressSignedOutHeaderGroup;
        const signedOut = () => (suppressed() ? undefined : model()?.groupSignedOut.get(id));
        const notice = () => (suppressed() ? undefined : model()?.groupNotices.get(id));
        const limitRow = () =>
          !isSignedOutGroup() ? model()?.groupLimits.get(id)?.row : undefined;
        const emptyModels = () =>
          (model()?.groups.find((g) => g.id === id)?.models.length ?? 0) === 0;
        const lockedSingle = () => Boolean(model()?.hasLockedHeader);
        const headerScope = () => {
          const label = scopeLabel();
          return label && label !== title() ? label : undefined;
        };
        const hasHeader = () =>
          Boolean(
            headerScope() ||
              title() ||
              subtitle() ||
              signedOut() ||
              notice() ||
              limitRow() ||
              (emptyModels() && !isSignedOutGroup()),
          );
        return (
          <If when={hasHeader()}>
            <View
              class={
                lockedSingle()
                  ? "gap-1 px-2 pb-1"
                  : emptyModels() && !isSignedOutGroup()
                    ? "gap-1.5 px-2 py-3 min-h-16"
                    : "gap-1 pb-1"
              }
            >
              <If when={headerScope() || title() || subtitle()}>
                <View class="gap-0.5 pt-1 pb-1">
                  <If when={headerScope()}>
                    <Text size={title() ? "xs" : "sm"} tone={title() ? "muted" : "default"}>
                      {headerScope()!}
                    </Text>
                  </If>
                  <If when={title()}>
                    <Text size="sm">{title()!}</Text>
                  </If>
                  <If when={subtitle()}>
                    <Text size="xs" tone="muted">
                      {subtitle()!}
                    </Text>
                  </If>
                </View>
              </If>
              <If
                when={
                  lockedSingle() && props.agent?.agentAccounts && !props.agent.agentAccountSwitch
                }
              >
                <Text size="xs" tone="muted">
                  {t("account.switchUnavailable")}
                </Text>
              </If>
              <If when={signedOut()}>
                <View class={emptyModels() ? "pt-1 pb-1" : "border-b border-border pt-1 pb-2"}>
                  <Text size="xs" tone="warning">
                    {signedOut()!}
                  </Text>
                </View>
              </If>
              <If when={!signedOut() && notice()}>
                <View class="border-b border-border pt-1 pb-2">
                  <Text size="xs" tone={notice()!.kind === "unconfirmed" ? "muted" : "warning"}>
                    {notice()!.message}
                  </Text>
                </View>
              </If>
              <If when={limitRow()}>
                <PlanLimitsHeader row={limitRow()!} />
              </If>
              <If when={emptyModels() && !isSignedOutGroup() && !notice()}>
                <Text size="xs" tone="muted">
                  {t("account.noModels")}
                </Text>
              </If>
            </View>
          </If>
        );
      }}
      // The native picker retains the slot. Read the current plan inside it.
      triggerEnd={() => (
        <>
          <If when={props.switching}>
            <Text size="xs" tone="muted" class="shrink-0">
              {t("account.switchingBadge")}
            </Text>
          </If>
          <If when={!props.switching && model()?.currentSignedOut}>
            <View class="flex-row items-center gap-1.5 shrink-0">
              <If when={model()?.signedOutTriggerLabel}>
                <Text size="sm" class="shrink-0">
                  {model()!.signedOutTriggerLabel!}
                </Text>
              </If>
              <Text size="xs" tone="warning" class="shrink-0">
                {t("account.signedOutBadge")}
              </Text>
            </View>
          </If>
          <If when={!props.switching && !model()?.currentSignedOut && model()?.triggerWindow}>
            <LimitBar window={model()!.triggerWindow!} />
          </If>
        </>
      )}
      folds
      closedSections={closedSections()}
      onSectionOpenChange={({ section, open }) => folded.set({ ...folded(), [section]: open })}
      lead={leadText()}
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
      searchFrom={
        (model()?.groups.length ?? 0) > 1 ||
        visiblePlaces().length > 0 ||
        model()?.hasLockedHeader ||
        (model()?.groupNotices.size ?? 0) > 0
          ? 0
          : 10
      }
      customModel={canCustom()}
      customInput={canCustom()}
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
