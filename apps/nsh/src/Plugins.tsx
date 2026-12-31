import { cleanup, computed, effect, signal } from "nsh";
import { addAgent, InstallMethod, installAgent, newOperationId, updateAgent } from "@vandra/app";
import type { NativeClient, Snapshot } from "./client/client.ts";
import { pluginMachines, pluginSessions } from "./client/plugin-target.ts";
import {
  detailCacheKey,
  type PluginActionKind,
  type PluginScopeTarget,
  pluginConfigureWritesStatus,
  pluginOpKey,
} from "./client/plugins.ts";
import { guardFor } from "./client/write-guard.ts";
import { PluginDetailPage } from "./views/PluginDetailPage.tsx";
import { PluginsList } from "./views/PluginsList.tsx";
import type { ReferenceCatalog } from "./views/pluginSchema.ts";

export function Plugins(props: {
  client: NativeClient;
  state: Snapshot;
  selectedPlugin?: string;
  selectedMachine?: string;
  selectedSession?: string;
  onSelect: (nodeId: string, plugin?: string, session?: string) => void;
  onOpenUpdates: () => void;
  onOpenProviders: () => void;
  onOpenOwnConfig: () => void;
  onOpenChildDefaults: () => void;
  onOpenJoining: () => void;
  onOpenMachine: () => void;
}) {
  const revision = signal(0);
  let version = 0;
  cleanup(props.client.plugins.watch(() => revision.set(++version)));
  const networkId = computed(() => props.state.networkId);
  const machines = computed(() => pluginMachines(props.state));
  const nodeId = computed(() => props.selectedMachine || props.state.nodeId);
  const machineEntry = () => machines().find((machine) => machine.id === nodeId());
  const machineName = () => machineEntry()?.name || nodeId();
  const selectedSession = () => props.selectedSession;
  const scope = (): PluginScopeTarget =>
    props.selectedSession
      ? { scope: "session", sessionId: props.selectedSession }
      : { scope: "node" };
  const targetKey = () =>
    detailCacheKey(networkId(), nodeId(), props.selectedPlugin ?? "", scope());
  effect(() => {
    if (props.selectedMachine && !machineEntry() && props.state.nodeId)
      props.onSelect(props.state.nodeId);
  });
  const currentRemote = computed(() => {
    if (!machineEntry() || machineEntry()?.offline) return undefined;
    const remote = props.client.remoteForNode(networkId(), nodeId());
    return remote?.state === "connected" ? remote : undefined;
  });
  const offline = () => !currentRemote();
  const guardVersion = signal(0);
  let changes = 0;
  effect(() => {
    const remote = currentRemote();
    const guard = remote && guardFor(remote);
    if (!guard) return;
    guard.want("plugins", true);
    const unwatch = guard.watch(() => guardVersion.set(++changes));
    return () => {
      unwatch();
      guard.want("plugins", false);
    };
  });
  const writes = (action: PluginActionKind) => {
    guardVersion();
    const remote = currentRemote();
    return remote && guardFor(remote)?.status([`plugin.${action}`]);
  };
  const runtimeAccess = (action: PluginActionKind) => {
    const caller = props.state.devices.find((device) => device.key === props.state.ownKey);
    return !caller?.temporary && writes(action) !== "refused";
  };

  const pendingInstalls = new Map<string, string>();
  const installPlugin = async (recipeId: string) => {
    const remote = currentRemote();
    const recipe = (props.state.agentCatalog ?? []).find((item) => item.id === recipeId);
    if (!remote || !recipe || !recipe.methods.length) return;
    const existing = (props.state.agentConfigs ?? []).find((item) => item.id === recipeId);
    if (existing) {
      const method = recipe.methods.find((item) => item.method !== InstallMethod.UNSPECIFIED);
      if (method) {
        await installAgent(remote, {
          operationId: newOperationId(),
          agent: recipeId,
          expectedRevision: existing.revision,
          method: method.method,
          userPrefix: method.userPrefix,
        });
      }
      return;
    }
    const out = await addAgent(remote, {
      id: recipe.id,
      name: recipe.name,
      source: { case: "recipe", value: recipe.id },
      enabled: true,
    });
    if (out.accepted) pendingInstalls.set(recipeId, recipeId);
  };
  effect(() => {
    const remote = currentRemote();
    if (!remote || pendingInstalls.size === 0) return;
    for (const recipeId of pendingInstalls.keys()) {
      const config = (props.state.agentConfigs ?? []).find((item) => item.id === recipeId);
      const recipe = (props.state.agentCatalog ?? []).find((item) => item.id === recipeId);
      const method = recipe?.methods.find((item) => item.method !== InstallMethod.UNSPECIFIED);
      if (!config || !method) continue;
      pendingInstalls.delete(recipeId);
      void installAgent(remote, {
        operationId: newOperationId(),
        agent: recipeId,
        expectedRevision: config.revision,
        method: method.method,
        userPrefix: method.userPrefix,
      });
    }
  });
  const updatePlugin = (agentId: string, installation: string) => {
    const remote = currentRemote();
    const config = (props.state.agentConfigs ?? []).find((item) => item.id === agentId);
    if (!remote || !config) return;
    void updateAgent(remote, {
      operationId: newOperationId(),
      agent: agentId,
      expectedRevision: config.revision,
      installation,
    });
  };

  const refreshList = () => {
    const net = networkId();
    const node = nodeId();
    if (!net || !node) return;
    void props.client.plugins.refreshList(net, node, currentRemote());
  };

  const refreshDetail = (instance: string, target: PluginScopeTarget = { scope: "node" }) => {
    const net = networkId();
    const node = nodeId();
    if (!net || !node || !instance) return;
    void props.client.plugins.refreshDetail(net, node, instance, currentRemote(), target, {
      includeStats: target.scope === "node",
    });
  };

  effect(refreshList);
  effect(() => {
    if (props.selectedPlugin) refreshDetail(props.selectedPlugin);
  });
  effect(() => {
    if (props.selectedPlugin && props.selectedSession) refreshDetail(props.selectedPlugin, scope());
  });

  const listEntry = () => {
    revision();
    return props.client.plugins.getList(networkId(), nodeId());
  };
  const nodeDetail = () => {
    revision();
    return props.selectedPlugin
      ? props.client.plugins.getDetail(networkId(), nodeId(), props.selectedPlugin, {
          scope: "node",
        })
      : { status: "idle" as const, refreshing: false };
  };
  const sessionDetail = () => {
    revision();
    const sid = selectedSession();
    return props.selectedPlugin && sid
      ? props.client.plugins.getDetail(networkId(), nodeId(), props.selectedPlugin, {
          scope: "session",
          sessionId: sid,
        })
      : undefined;
  };

  const isSelectedActiveNode = () => nodeId() === props.state.nodeId;
  const manager = props.client.networkSettings;
  const networkSettings = signal(manager.snapshot);
  cleanup(manager.watch(networkSettings.set));
  manager.select("joining");
  cleanup(() => manager.select(undefined));
  const admissionVerified = () =>
    isSelectedActiveNode() && !networkSettings().syncing && !networkSettings().error;
  const catalog = (): ReferenceCatalog => ({
    providers: props.state.providers.map((p) => ({
      id: p.id,
      models: [
        ...new Set([
          ...Object.values(p.models).flatMap((m) => m.ids),
          ...p.accountModels.map((m) => m.id),
        ]),
      ],
    })),
  });
  const configureNeedsUpdate = () =>
    pluginConfigureWritesStatus(writes("configure")) === "needs-update";

  return (
    <If
      when={props.selectedPlugin}
      else={
        <PluginsList
          networkName={props.state.networkName}
          machineName={machineName()}
          machineId={nodeId()}
          machines={machines()}
          list={listEntry()}
          inactiveMachine={!isSelectedActiveNode()}
          agents={isSelectedActiveNode() ? props.state.agents : []}
          password={isSelectedActiveNode() ? networkSettings().password : undefined}
          admissionMethods={isSelectedActiveNode() ? networkSettings().methods : undefined}
          routerSettings={isSelectedActiveNode() ? props.state.routerSettings : undefined}
          onSelectPlugin={(id) => props.onSelect(nodeId(), id)}
          onSelectMachine={(id) => props.onSelect(id)}
          onRefresh={refreshList}
          onOpenUpdates={isSelectedActiveNode() ? props.onOpenUpdates : undefined}
          agentCatalog={isSelectedActiveNode() ? props.state.agentCatalog ?? [] : []}
          agentConfigs={isSelectedActiveNode() ? props.state.agentConfigs ?? [] : []}
          installations={isSelectedActiveNode() ? props.state.installations : new Map()}
          onInstallAgent={installPlugin}
          onUpdateAgent={updatePlugin}
        />
      }
    >
      <PluginDetailPage
        instanceId={props.selectedPlugin!}
        summary={listEntry().plugins.find((p) => p.id === props.selectedPlugin)}
        nodeDetail={nodeDetail()}
        sessionDetail={sessionDetail()}
        selectedSessionId={selectedSession()}
        machineName={machineName()}
        networkName={props.state.networkName}
        offline={offline()}
        configureNeedsUpdate={configureNeedsUpdate()}
        inactiveMachine={!isSelectedActiveNode()}
        agents={isSelectedActiveNode() ? props.state.agents : []}
        installations={isSelectedActiveNode() ? props.state.installations : undefined}
        targetKey={targetKey()}
        drafts={props.client.plugins.drafts}
        runtimeAccess={runtimeAccess}
        admissionVerified={admissionVerified()}
        sessions={pluginSessions(props.state, nodeId())}
        password={isSelectedActiveNode() ? networkSettings().password : undefined}
        admissionMethods={isSelectedActiveNode() ? networkSettings().methods : undefined}
        routerSettings={isSelectedActiveNode() ? props.state.routerSettings : undefined}
        catalog={isSelectedActiveNode() ? catalog() : undefined}
        configOp={(() => {
          revision();
          return props.client.plugins.getOp(
            networkId(),
            nodeId(),
            props.selectedPlugin!,
            "configure",
            scope(),
          );
        })()}
        runtimeOp={(() => {
          revision();
          return props.client.plugins.getOp(networkId(), nodeId(), props.selectedPlugin!, "enable");
        })()}
        onReviewed={(key) => props.client.plugins.acknowledgeReview(key)}
        onBack={() => props.onSelect(nodeId())}
        onRefresh={() => {
          refreshDetail(props.selectedPlugin!, { scope: "node" });
          if (selectedSession()) {
            refreshDetail(props.selectedPlugin!, {
              scope: "session",
              sessionId: selectedSession()!,
            });
          }
        }}
        onSelectSession={(sid) => props.onSelect(nodeId(), props.selectedPlugin, sid)}
        onSaveConfig={async (target, input) => {
          // Bind network, node, and remote synchronously at click time so switching
          // machines or networks mid-flight never redirects the write.
          const originNet = networkId();
          const originNode = nodeId();
          const originRemote = currentRemote();
          const entry = target.scope === "session" ? sessionDetail() : nodeDetail();
          const detail = entry?.detail;
          if (
            !originRemote ||
            !detail?.config ||
            !detail.plugin ||
            detail.plugin.id !== props.selectedPlugin ||
            detail.config.sessionId !== (target.sessionId ?? "")
          ) {
            throw new Error("Machine is offline.");
          }
          await props.client.plugins.configure(originNet, originNode, originRemote, {
            instance: detail.plugin.id,
            generation: detail.plugin.generation,
            target,
            schemaRevision: detail.config.schemaRevision,
            expectedRevision: detail.config.revision,
            parentRevision: detail.config.parentRevision,
            set: input.set,
            unset: input.unset,
          });
        }}
        onToggleEnabled={async (enable, confirm) => {
          const originNet = networkId();
          const originNode = nodeId();
          const originRemote = currentRemote();
          const instance = props.selectedPlugin!;
          if (!originRemote) throw new Error("Machine is offline.");
          if (enable) {
            await props.client.plugins.enable(originNet, originNode, originRemote, instance, {
              originKey: targetKey(),
            });
          } else {
            await props.client.plugins.disable(
              originNet,
              originNode,
              originRemote,
              instance,
              confirm,
              { originKey: targetKey() },
            );
          }
        }}
        onRevoke={async (permission, confirm) => {
          const originNet = networkId();
          const originNode = nodeId();
          const originRemote = currentRemote();
          const plugin = nodeDetail().detail?.plugin;
          if (!originRemote || !plugin || plugin.id !== props.selectedPlugin)
            throw new Error("Machine is offline.");
          await props.client.plugins.revoke(
            originNet,
            originNode,
            originRemote,
            {
              instance: plugin.id,
              generation: plugin.generation,
              permission,
              confirm,
            },
            { originKey: targetKey() },
          );
        }}
        onRestart={async () => {
          const originNet = networkId();
          const originNode = nodeId();
          const originRemote = currentRemote();
          if (!originRemote) throw new Error("Machine is offline.");
          await props.client.plugins.restart(
            originNet,
            originNode,
            originRemote,
            props.selectedPlugin!,
            { originKey: targetKey() },
          );
        }}
        onRetry={async () => {
          const originNet = networkId();
          const originNode = nodeId();
          const originRemote = currentRemote();
          if (!originRemote) throw new Error("Machine is offline.");
          await props.client.plugins.retry(
            originNet,
            originNode,
            originRemote,
            props.selectedPlugin!,
            { originKey: targetKey() },
          );
        }}
        onStopWaiting={(action: PluginActionKind, target: PluginScopeTarget = { scope: "node" }) =>
          props.client.plugins.stopWaiting(
            networkId(),
            nodeId(),
            props.selectedPlugin!,
            action,
            target,
          )
        }
        onCheckOutcome={(
          action: PluginActionKind,
          target: PluginScopeTarget = { scope: "node" },
        ) => {
          const net = networkId();
          const node = nodeId();
          const key = pluginOpKey(net, node, props.selectedPlugin!, action, target);
          void props.client.plugins.checkOutcome(key, currentRemote());
        }}
        onDismissOp={(action: PluginActionKind, target: PluginScopeTarget = { scope: "node" }) =>
          props.client.plugins.dismissOp(
            networkId(),
            nodeId(),
            props.selectedPlugin!,
            action,
            target,
          )
        }
        onOpenUpdates={isSelectedActiveNode() ? props.onOpenUpdates : undefined}
        onOpenProviders={isSelectedActiveNode() ? props.onOpenProviders : undefined}
        onOpenOwnConfig={isSelectedActiveNode() ? props.onOpenOwnConfig : undefined}
        onOpenChildDefaults={isSelectedActiveNode() ? props.onOpenChildDefaults : undefined}
        onOpenJoining={isSelectedActiveNode() ? props.onOpenJoining : undefined}
        onOpenMachine={isSelectedActiveNode() ? props.onOpenMachine : undefined}
      />
    </If>
  );
}
