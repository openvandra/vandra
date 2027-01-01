import {
  type AdmissionSettings,
  type Agent,
  type AgentInstallations,
  AgentState,
  type Password,
  type PluginInstance,
  type RouterSettings,
  type Session,
} from "@vandra/app";
import {
  AgentAppPage,
  AgentAppProjectSection,
  Alert,
  AlertDescription,
  Badge,
  Button,
  Icon,
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMeta,
  ItemTitle,
  StatusMark,
  Switch,
  Text,
} from "agentui/native";
import { cleanup, effect, signal, View } from "nsh";
import { PluginDrafts } from "../client/plugin-drafts.ts";
import {
  operationLocked,
  type PluginActionKind,
  type PluginDetailEntry,
  type PluginOpRecord,
  type PluginScopeTarget,
  scopeKeyOf,
} from "../client/plugins.ts";
import { PluginConfigForm, type PluginConfigSaveInput } from "./PluginConfigForm.tsx";
import { PluginDisableDialog } from "./PluginConfirmDialogs.tsx";
import { PluginOperation } from "./PluginOperation.tsx";
import {
  canStop,
  confirmationMatches,
  isAdmissionInstance,
  isAgentInstance,
  isDangerousPlugin,
  type PluginConfirmation,
  permissionState,
  pluginDisableGuard,
  runtimeAllowed,
} from "./pluginGuards.ts";
import { pluginLabel, pt } from "./pluginMessages.ts";
import { type ReferenceCatalog, supportsSessionConfig } from "./pluginSchema.ts";
import { pluginDescriptionKey, sanitizePluginText } from "./pluginText.ts";

export function PluginDetailPage(props: {
  instanceId: string;
  summary?: PluginInstance;
  nodeDetail: PluginDetailEntry;
  sessionDetail?: PluginDetailEntry;
  selectedSessionId?: string;
  machineName: string;
  networkName: string;
  offline?: boolean;
  configureNeedsUpdate?: boolean;
  inactiveMachine?: boolean;
  agents: readonly Agent[];
  installations?: ReadonlyMap<string, AgentInstallations>;
  sessions?: readonly Session[];
  targetKey?: string;
  drafts?: PluginDrafts;
  password?: Password;
  admissionMethods?: readonly AdmissionSettings[];
  admissionVerified?: boolean;
  routerSettings?: RouterSettings;
  catalog?: ReferenceCatalog;
  configOp?: PluginOpRecord;
  runtimeOp?: PluginOpRecord;
  runtimeAccess?: (action: PluginActionKind) => boolean;
  onReviewed?: (key: string) => void;
  onBack: () => void;
  onRefresh?: () => void;
  onSelectSession?: (sessionId: string | undefined) => void;
  onSaveConfig?: (target: PluginScopeTarget, input: PluginConfigSaveInput) => Promise<void>;
  onToggleEnabled?: (enable: boolean, confirm: string) => Promise<void>;
  onRevoke?: (permission: string, confirm: string) => Promise<void>;
  onRestart?: () => Promise<void>;
  onRetry?: () => Promise<void>;
  onStopWaiting?: (action: PluginActionKind, target?: PluginScopeTarget) => void;
  onCheckOutcome?: (action: PluginActionKind, target?: PluginScopeTarget) => void;
  onDismissOp?: (action: PluginActionKind, target?: PluginScopeTarget) => void;
  onOpenUpdates?: () => void;
  onOpenProviders?: () => void;
  onOpenOwnConfig?: () => void;
  onOpenChildDefaults?: () => void;
  onOpenJoining?: () => void;
  onOpenMachine?: () => void;
}) {
  const drafts = props.drafts ?? new PluginDrafts();
  const disableDialog = signal<PluginConfirmation | undefined>(undefined);
  const runtimeError = signal<{ target: string; message: string } | undefined>(undefined);
  let disposed = false;
  cleanup(() => {
    disposed = true;
  });
  const plugin = () => props.nodeDetail.detail?.plugin ?? props.summary;
  const displayName = () => sanitizePluginText(plugin()?.name || props.instanceId, 80);
  const activeScope = (): PluginScopeTarget =>
    props.selectedSessionId
      ? { scope: "session", sessionId: props.selectedSessionId }
      : { scope: "node" };
  const targetKey = () => props.targetKey ?? `${props.instanceId}\0${scopeKeyOf(activeScope())}`;
  const generation = () => plugin()?.generation ?? "";
  const activeEntry = (): PluginDetailEntry =>
    props.selectedSessionId
      ? (props.sessionDetail ?? { status: "loading", refreshing: true })
      : props.nodeDetail;
  effect(() => {
    const dialog = disableDialog();
    if (dialog && !confirmationMatches(dialog, targetKey(), generation())) {
      disableDialog.set(undefined);
    }
  });
  const activeSession = () =>
    props.selectedSessionId
      ? props.sessions?.find((s) => s.id === props.selectedSessionId)
      : undefined;
  const agentRow = () => props.agents.find((a) => a.id === props.instanceId);
  const installRow = () => {
    const a = agentRow();
    if (!a) return undefined;
    return props.installations?.get(a.id)?.candidates.find((c) => c.id === a.installation);
  };
  const listedSessions = () => (props.sessions ?? []).filter((s) => !s.unlisted);
  const disableGuard = () =>
    pluginDisableGuard(plugin() ?? { id: props.instanceId, kind: "" }, {
      sessions: props.sessions,
      password: props.password,
      admissionMethods: props.admissionMethods,
      admissionVerified: props.admissionVerified,
    });

  const reviewConfig = () => props.configOp && props.onReviewed?.(props.configOp.key);
  const needsMachineSwitch = () => {
    if (!props.inactiveMachine) return false;
    const instance = plugin() ?? { id: props.instanceId, kind: "" };
    return (
      isAgentInstance(instance) ||
      isAdmissionInstance(instance) ||
      instance.kind === "router" ||
      plugin()?.settingsPage === "providers" ||
      activeEntry().status === "needs-update" ||
      (activeEntry().detail?.config && props.configureNeedsUpdate)
    );
  };
  const visibleOp = () => {
    const op = props.runtimeOp;
    if (op?.originKey && op.originKey !== targetKey() && !operationLocked(op)) return undefined;
    return op;
  };
  const enabled = () => !!plugin()?.enabled && !plugin()?.disabledHere;
  type RuntimeAction = Exclude<PluginActionKind, "configure">;
  const locked = (action: RuntimeAction) => {
    const op = props.runtimeOp;
    if (op?.hidden && op.action === action) return false;
    return Boolean(
      props.offline ||
        props.nodeDetail.status !== "ready" ||
        operationLocked(op) ||
        !runtimeAllowed(
          action,
          plugin()?.hosted,
          props.nodeDetail.detail?.fresh,
          props.runtimeAccess?.(action),
          disableGuard(),
        ),
    );
  };
  const now = signal(Date.now());
  effect(() => {
    const time = now();
    const expiries = (props.nodeDetail.detail?.grants ?? [])
      .filter((grant) => !grant.revoked && grant.expiresMs > BigInt(time))
      .map((grant) => Number(grant.expiresMs));
    if (!expiries.length) return;
    const delay = Math.min(...expiries) - Date.now();
    const timer = setTimeout(() => now.set(Date.now()), Math.max(1, Math.min(delay, 2147483647)));
    return () => clearTimeout(timer);
  });
  const permissions = () => [
    ...new Set([
      ...(plugin()?.asks ?? []),
      ...(props.nodeDetail.detail?.grants.map((grant) => grant.permission) ?? []),
    ]),
  ];
  const status = (name: string) =>
    permissionState(props.nodeDetail.detail?.grants ?? [], name, now());
  const run = async (action: RuntimeAction, phrase = "", permission?: string) => {
    if (disposed || locked(action)) return;
    if (props.runtimeOp?.hidden) return props.onCheckOutcome?.(action);
    const target = targetKey();
    const original = generation();
    runtimeError.set(undefined);
    try {
      switch (action) {
        case "restart":
          await props.onRestart?.();
          break;
        case "retry":
          await props.onRetry?.();
          break;
        case "revoke":
          if (permission) await props.onRevoke?.(permission, phrase);
          break;
        default:
          await props.onToggleEnabled?.(action === "enable", phrase);
      }
    } catch (cause) {
      if (disposed || targetKey() !== target || generation() !== original || props.runtimeOp)
        return;
      runtimeError.set({
        target,
        message: sanitizePluginText(cause instanceof Error ? cause.message : String(cause)),
      });
    }
  };
  const confirmStop = (permission?: string) => {
    const action = permission ? "revoke" : "disable";
    if (locked(action)) return;
    if (props.runtimeOp?.hidden) return props.onCheckOutcome?.(action);
    disableDialog.set({ target: targetKey(), generation: generation(), permission });
  };
  const confirmDisableOrRevoke = (phrase: string) => {
    const dialog = disableDialog();
    disableDialog.set(undefined);
    if (
      !dialog ||
      disposed ||
      !confirmationMatches(dialog, targetKey(), generation()) ||
      !canStop(disableGuard(), phrase)
    )
      return;
    if (dialog.permission) {
      if (permissionState(props.nodeDetail.detail?.grants ?? [], dialog.permission) === "granted") {
        void run("revoke", phrase, dialog.permission);
      }
    } else if (enabled()) void run("disable", phrase);
  };

  return (
    <AgentAppPage
      back={{ label: pt("plugins.back") }}
      onBack={props.onBack}
      title={displayName()}
      description={[
        sanitizePluginText(props.networkName, 80),
        sanitizePluginText(props.machineName, 80),
        props.selectedSessionId
          ? sanitizePluginText(activeSession()?.title || props.selectedSessionId, 80)
          : pt("plugins.scope.node"),
      ]
        .filter(Boolean)
        .join(" · ")}
      actions={
        <View class="flex-row flex-wrap items-center gap-2">
          <If when={props.onRefresh}>
            <Button
              testID="plugin-detail-refresh"
              variant="outline"
              disabled={activeEntry().refreshing}
              onPress={props.onRefresh}
            >
              {activeEntry().refreshing ? pt("plugins.refreshing") : pt("plugins.refresh")}
            </Button>
          </If>
        </View>
      }
    >
      <Text size="sm" tone="muted">
        {pluginLabel(plugin()?.description) ||
          pt(pluginDescriptionKey(props.instanceId, plugin()?.kind ?? ""))}
      </Text>

      <If when={props.offline || activeEntry().status === "offline"}>
        <View testID="plugin-detail-offline">
          <Alert>
            <AlertDescription>
              {`${pt("plugins.offline.title")}. ${pt("plugins.offline.body")}`}
            </AlertDescription>
          </Alert>
        </View>
      </If>

      <If
        when={
          activeEntry().refreshing ||
          activeEntry().status === "loading" ||
          props.nodeDetail.refreshing
        }
      >
        <Text size="sm" tone="muted">
          {pt("plugins.loading")}
        </Text>
      </If>
      <If when={activeEntry().status === "error" || activeEntry().status === "not-found"}>
        <Alert variant="warning">
          <AlertDescription>
            {activeEntry().status === "not-found"
              ? pt("plugins.notFound")
              : sanitizePluginText(activeEntry().error) || pt("plugins.readFailed")}
          </AlertDescription>
        </Alert>
        <Button class="self-start" variant="outline" onPress={props.onRefresh}>
          {pt("plugins.retry")}
        </Button>
      </If>
      <If when={needsMachineSwitch()}>
        <Text size="sm" tone="muted">
          {pt("plugins.switchMachine")}
        </Text>
      </If>
      <If when={activeEntry().status === "needs-update"}>
        <View class="gap-2" testID="plugin-detail-needs-update">
          <Alert variant="warning">
            <AlertDescription>
              {`${pt("plugins.needsUpdate.title")}. ${pt("plugins.needsUpdate.body")}`}
            </AlertDescription>
          </Alert>
          <If when={props.onOpenUpdates}>
            <Button variant="outline" class="self-start" onPress={props.onOpenUpdates}>
              {pt("plugins.needsUpdate.action")}
            </Button>
          </If>
        </View>
      </If>

      <If when={activeEntry().status === "forbidden"}>
        <View testID="plugin-detail-forbidden">
          <Alert variant="warning">
            <AlertDescription>
              {`${pt("plugins.forbidden.title")}. ${pt("plugins.forbidden.body")}`}
            </AlertDescription>
          </Alert>
        </View>
      </If>

      <If when={isDangerousPlugin(plugin() ?? { id: props.instanceId, kind: "" })}>
        <View testID="plugin-dangerous-warning">
          <Alert variant="warning">
            <AlertDescription>
              {`${pt("plugins.dangerous.title")}: ${pt("plugins.dangerous.body")}`}
            </AlertDescription>
          </Alert>
        </View>
      </If>

      <If when={!activeEntry().detail?.config}>
        <If when={props.selectedSessionId && props.onSelectSession}>
          <Button
            testID="plugin-scope-node"
            class="self-start"
            variant="outline"
            size="sm"
            onPress={() => props.onSelectSession?.(undefined)}
          >
            {pt("plugins.settings.machineTab")}
          </Button>
        </If>
        <PluginOperation
          op={props.configOp}
          onRead={props.onRefresh}
          onStop={() => props.onStopWaiting?.("configure", activeScope())}
          onCheck={() => props.onCheckOutcome?.("configure", activeScope())}
          onReviewed={reviewConfig}
          onDismiss={() => props.onDismissOp?.("configure", activeScope())}
        />
      </If>
      <If when={activeEntry().detail?.config}>
        <AgentAppProjectSection
          title={
            props.selectedSessionId
              ? `${pt("plugins.scope.session")} · ${sanitizePluginText(activeSession()?.title || props.selectedSessionId, 64)}`
              : pt("plugins.section.settings")
          }
        >
          <If when={props.onSelectSession && props.selectedSessionId}>
            <View class="flex-row flex-wrap gap-2 pb-2">
              <Button
                testID="plugin-scope-node"
                variant="outline"
                size="sm"
                onPress={() => props.onSelectSession?.(undefined)}
              >
                {pt("plugins.settings.machineTab")}
              </Button>
              <Badge variant="outline">{pt("plugins.scope.session")}</Badge>
            </View>
          </If>
          <Each of={[targetKey()]} key={(key) => key}>
            {() => (
              <PluginConfigForm
                drafts={drafts}
                targetKey={targetKey()}
                generation={activeEntry().detail?.plugin?.generation ?? generation()}
                disabled={activeEntry().status !== "ready"}
                config={activeEntry().detail!.config!}
                scope={activeScope().scope}
                offline={props.offline || activeEntry().status === "offline"}
                needsUpdate={props.configureNeedsUpdate}
                catalog={props.catalog}
                op={props.configOp}
                onSave={
                  props.onSaveConfig
                    ? (input) => props.onSaveConfig!(activeScope(), input)
                    : undefined
                }
                onStopWaiting={() => props.onStopWaiting?.("configure", activeScope())}
                onCheckOutcome={() => props.onCheckOutcome?.("configure", activeScope())}
                onDismissOp={() => props.onDismissOp?.("configure", activeScope())}
                onReload={props.onRefresh}
                onReviewed={reviewConfig}
                onOpenUpdates={props.onOpenUpdates}
              />
            )}
          </Each>
          <If when={pluginLabel(plugin()?.note)}>
            <Text size="xs" tone="muted">
              {pluginLabel(plugin()?.note)}
            </Text>
          </If>
        </AgentAppProjectSection>
      </If>

      <If when={supportsSessionConfig(props.nodeDetail.detail?.config) && props.onSelectSession}>
        <AgentAppProjectSection title={pt("plugins.section.sessionOverrides")}>
          <If
            when={listedSessions().length > 0}
            else={
              <Text size="sm" tone="muted">
                {props.sessions ? pt("plugins.settings.noSessions") : pt("plugins.sessionsUnknown")}
              </Text>
            }
          >
            <ItemGroup>
              <Each of={listedSessions()} key={(s) => s.id}>
                {(session) => (
                  <Item
                    testID={`plugin-session-override:${session().id}`}
                    pressable
                    size="compact"
                    onPress={() => props.onSelectSession?.(session().id)}
                  >
                    <ItemContent>
                      <ItemTitle text={sanitizePluginText(session().title || session().id, 80)} />
                      <ItemDescription>{sanitizePluginText(session().agent, 40)}</ItemDescription>
                    </ItemContent>
                    <ItemActions>
                      <Text size="xs" tone="muted">
                        {props.selectedSessionId === session().id
                          ? pt("plugins.scope.session")
                          : pt("plugins.settings.editSession")}
                      </Text>
                      <Icon name="ArrowRight01" size="sm" tone="muted" />
                    </ItemActions>
                  </Item>
                )}
              </Each>
            </ItemGroup>
          </If>
        </AgentAppProjectSection>
      </If>

      <If when={isAgentInstance(plugin() ?? { id: props.instanceId, kind: "" })}>
        <AgentAppProjectSection title={pt("plugins.section.assistant")}>
          <If
            when={agentRow()}
            else={
              <Text size="sm" tone="muted">
                {props.inactiveMachine
                  ? pt("plugins.status.unknown")
                  : pt("plugins.status.notInstalled")}
              </Text>
            }
          >
            <ItemGroup>
              <Item size="compact">
                <ItemContent>
                  <ItemTitle text={sanitizePluginText(agentRow()!.name || agentRow()!.id, 80)} />
                  <If when={agentRow()!.account?.label || agentRow()!.account?.email}>
                    <ItemDescription>
                      {[agentRow()!.account?.label, agentRow()!.account?.email]
                        .filter(Boolean)
                        .map((v) => sanitizePluginText(v, 64))
                        .join(" · ")}
                    </ItemDescription>
                  </If>
                  <If when={installRow()?.path}>
                    <ItemDescription>{sanitizePluginText(installRow()!.path, 160)}</ItemDescription>
                  </If>
                  <If when={agentRow()!.problem}>
                    <ItemDescription>
                      {sanitizePluginText(agentRow()!.problem, 200)}
                    </ItemDescription>
                  </If>
                </ItemContent>
                <ItemMeta>
                  <Text size="xs" tone="muted">
                    {sanitizePluginText(agentRow()!.version, 32)}
                  </Text>
                </ItemMeta>
                <StatusMark
                  tone={
                    agentRow()!.state === AgentState.READY
                      ? "success"
                      : agentRow()!.state === AgentState.FAILED
                        ? "destructive"
                        : agentRow()!.state === AgentState.SIGNED_OUT
                          ? "warning"
                          : "neutral"
                  }
                  label={
                    agentRow()!.state === AgentState.READY
                      ? pt("plugins.status.ready")
                      : agentRow()!.state === AgentState.FAILED
                        ? pt("plugins.status.error")
                        : agentRow()!.state === AgentState.SIGNED_OUT
                          ? pt("plugins.status.signedOut")
                          : pt("plugins.status.inactive")
                  }
                />
              </Item>
            </ItemGroup>
          </If>
          <View class="flex-row flex-wrap gap-2 pt-2">
            <If when={props.onOpenProviders}>
              <Button variant="outline" size="sm" onPress={props.onOpenProviders}>
                {pt("plugins.action.openProviders")}
              </Button>
            </If>
            <If when={props.onOpenOwnConfig}>
              <Button variant="outline" size="sm" onPress={props.onOpenOwnConfig}>
                {pt("plugins.action.openOwnConfig")}
              </Button>
            </If>
            <If when={props.onOpenChildDefaults}>
              <Button variant="outline" size="sm" onPress={props.onOpenChildDefaults}>
                {pt("plugins.action.openChildDefaults")}
              </Button>
            </If>
            <If when={props.onOpenMachine}>
              <Button variant="ghost" size="sm" onPress={props.onOpenMachine}>
                {pt("plugins.action.openMachine")}
              </Button>
            </If>
          </View>
        </AgentAppProjectSection>
      </If>

      <If when={isAdmissionInstance(plugin() ?? { id: props.instanceId, kind: "" })}>
        <AgentAppProjectSection title={pt("plugins.section.signIn")}>
          <View class="gap-2">
            <Text size="sm" tone="muted">
              {props.inactiveMachine
                ? pt("plugins.status.unknown")
                : props.instanceId === "password"
                  ? props.password?.enabled
                    ? pt("plugins.status.enabled")
                    : pt("plugins.status.inactive")
                  : props.admissionMethods?.find((m) => m.id === props.instanceId)?.active
                    ? pt("plugins.status.active")
                    : pt("plugins.status.inactive")}
            </Text>
            <If when={disableGuard().lockoutRisk !== "none"}>
              <Alert variant="warning">
                <AlertDescription>
                  {disableGuard().lockoutRisk === "sole-method"
                    ? pt("plugins.confirm.admissionSole")
                    : pt("plugins.confirm.admissionUnverified")}
                </AlertDescription>
              </Alert>
            </If>
            <If when={props.onOpenJoining}>
              <Button variant="outline" size="sm" class="self-start" onPress={props.onOpenJoining}>
                {pt("plugins.action.openJoining")}
              </Button>
            </If>
          </View>
        </AgentAppProjectSection>
      </If>

      <If
        when={
          plugin()?.settingsPage === "providers" && !props.inactiveMachine && props.onOpenProviders
        }
      >
        <AgentAppProjectSection title={pt("plugins.section.routing")}>
          <Button variant="outline" size="sm" class="self-start" onPress={props.onOpenProviders}>
            {pt("plugins.action.openProviders")}
          </Button>
        </AgentAppProjectSection>
      </If>

      <PluginOperation
        op={visibleOp()}
        onRead={props.onRefresh}
        onStop={() => props.runtimeOp && props.onStopWaiting?.(props.runtimeOp.action)}
        onCheck={() => props.runtimeOp && props.onCheckOutcome?.(props.runtimeOp.action)}
        onDismiss={() => props.runtimeOp && props.onDismissOp?.(props.runtimeOp.action)}
        onReviewed={() => props.runtimeOp && props.onReviewed?.(props.runtimeOp.key)}
      />
      <If when={plugin()}>
        <AgentAppProjectSection title={pt("plugins.section.runtime")}>
          <View class="gap-3">
            <View class="flex-row flex-wrap items-center justify-between gap-2">
              <View class="min-w-0 flex-1">
                <Text size="sm" weight="medium">
                  {plugin()!.disabledHere
                    ? pt("plugins.status.disabledHere")
                    : enabled()
                      ? pt("plugins.status.enabled")
                      : pt("plugins.status.disabled")}
                </Text>
                <If
                  when={!enabled() && plugin()?.hosted && props.nodeDetail.detail?.fresh === false}
                >
                  <Text size="xs" tone="muted">
                    {pt("plugins.runtime.notFresh")}
                  </Text>
                </If>
                <If when={plugin()!.hosted === false}>
                  <Text size="xs" tone="muted">
                    {pt("plugins.runtime.notHosted")}
                  </Text>
                </If>
              </View>
              <View class="flex-row items-center gap-2">
                <Switch
                  testID={`plugin-enable-switch:${props.instanceId}`}
                  accessibilityLabel={displayName()}
                  checked={enabled()}
                  disabled={!props.onToggleEnabled || locked(enabled() ? "disable" : "enable")}
                  onCheckedChange={(event) => (event.checked ? void run("enable") : confirmStop())}
                />
              </View>
            </View>

            <If when={visibleOp()?.notWritten}>
              <Alert variant="warning">
                <AlertDescription>
                  {pt("plugins.runtime.notWritten", {
                    reason: sanitizePluginText(visibleOp()?.notWritten, 200),
                  })}
                </AlertDescription>
              </Alert>
            </If>

            <If when={plugin()!.hosted !== false}>
              <View class="flex-row flex-wrap gap-2">
                <If when={props.onRestart}>
                  <Button
                    testID="plugin-restart"
                    variant="outline"
                    size="sm"
                    disabled={locked("restart")}
                    onPress={() => void run("restart")}
                  >
                    {pt("plugins.action.restart")}
                  </Button>
                </If>
                <If when={props.onRetry}>
                  <Button
                    testID="plugin-retry"
                    variant="outline"
                    size="sm"
                    disabled={locked("retry")}
                    onPress={() => void run("retry")}
                  >
                    {pt("plugins.action.retry")}
                  </Button>
                </If>
              </View>
            </If>

            <If when={props.nodeDetail.statsLoading}>
              <Text size="xs" tone="muted">
                {pt("plugins.refreshing")}
              </Text>
            </If>
            <If when={props.nodeDetail.statsError}>
              <Alert variant="warning">
                <AlertDescription>
                  {sanitizePluginText(props.nodeDetail.statsError)}
                </AlertDescription>
              </Alert>
              <Button class="self-start" variant="outline" size="sm" onPress={props.onRefresh}>
                {pt("plugins.retry")}
              </Button>
            </If>
            <If when={props.nodeDetail.stats}>
              <View class="gap-1">
                <Text size="xs" tone="muted">
                  {pt("plugins.runtime.calls", {
                    calls: String(props.nodeDetail.stats!.calls),
                    failures: String(props.nodeDetail.stats!.failures),
                    timeouts: String(props.nodeDetail.stats!.timeouts),
                  })}
                </Text>
                <If when={props.nodeDetail.stats!.lastError}>
                  <Text size="xs" tone="muted">
                    {pt("plugins.runtime.lastError", {
                      error: sanitizePluginText(props.nodeDetail.stats!.lastError, 200),
                    })}
                  </Text>
                </If>
              </View>
            </If>

            <View class="gap-2">
              <Text size="sm" weight="medium">
                {pt("plugins.runtime.grants")}
              </Text>
              <Text size="xs" tone="muted">
                {pt("plugins.runtime.cli")}
              </Text>
              <If when={props.nodeDetail.detail}>
                <If
                  when={permissions().length > 0}
                  else={
                    <Text size="xs" tone="muted">
                      {pt("plugins.runtime.noPermissions")}
                    </Text>
                  }
                >
                  <ItemGroup>
                    <Each of={permissions()} key={(permission) => permission}>
                      {(permission) => (
                        <Item size="compact">
                          <ItemContent>
                            <ItemTitle text={sanitizePluginText(permission(), 96)} />
                            <ItemDescription>
                              {pt(`plugins.runtime.${status(permission())}`)}
                            </ItemDescription>
                          </ItemContent>
                          <If
                            when={
                              status(permission()) === "granted" &&
                              plugin()?.hosted !== false &&
                              props.onRevoke
                            }
                          >
                            <Button
                              testID={`plugin-revoke:${permission()}`}
                              variant="ghost"
                              size="sm"
                              disabled={locked("revoke")}
                              onPress={() => confirmStop(permission())}
                            >
                              {pt("plugins.action.revoke")}
                            </Button>
                          </If>
                        </Item>
                      )}
                    </Each>
                  </ItemGroup>
                </If>
              </If>
            </View>

            <If when={runtimeError()?.target === targetKey()}>
              <Alert variant="destructive">
                <AlertDescription>{runtimeError()?.message}</AlertDescription>
              </Alert>
            </If>
          </View>
        </AgentAppProjectSection>
      </If>

      <PluginDisableDialog
        open={disableDialog() !== undefined}
        pluginName={displayName()}
        machineName={props.machineName}
        permission={disableDialog()?.permission}
        guard={disableGuard()}
        busy={locked(disableDialog()?.permission ? "revoke" : "disable")}
        onCancel={() => disableDialog.set(undefined)}
        onConfirm={(phrase) => void confirmDisableOrRevoke(phrase)}
      />
    </AgentAppPage>
  );
}
