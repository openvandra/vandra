import {
  type AdmissionSettings,
  type Agent,
  type AgentInstallations,
  type AgentRecipe,
  AgentState,
  type Password,
  type PluginInstance,
  type RouterSettings,
} from "@vandra/app";
import {
  AgentAppPage,
  AgentAppProjectSection,
  Alert,
  AlertDescription,
  Button,
  Icon,
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemTitle,
  StatusMark,
  Text,
} from "agentui/native";
import { View } from "nsh";
import type { PluginListEntry } from "../client/plugins.ts";
import { AgentMark } from "./AgentMark.tsx";
import { buildCustomAgentRows, isAdmissionInstance, isAgentInstance } from "./pluginGuards.ts";
import { pt } from "./pluginMessages.ts";
import {
  isAgentPlugin,
  PLUGIN_GROUP_ORDER,
  type PluginGroupKey,
  pluginDescriptionKey,
  pluginGroupOf,
  pluginIconOf,
  sanitizePluginText,
} from "./pluginText.ts";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

export type PluginMachineOption = {
  readonly id: string;
  readonly name: string;
  readonly offline?: boolean;
};

function groupLabel(group: PluginGroupKey): string {
  return pt(`plugins.group.${group}`);
}

type PluginStatusTone = "neutral" | "info" | "success" | "warning" | "destructive";

function summarizePlugin(
  plugin: PluginInstance,
  agents: readonly Agent[],
  inactiveMachine?: boolean,
  password?: Password,
  admissionMethods?: readonly AdmissionSettings[],
  routerSettings?: RouterSettings,
): { description: string; status: string; tone: PluginStatusTone } {
  const baseDesc = pt(pluginDescriptionKey(plugin.id, plugin.kind));
  if (plugin.disabledHere) {
    return {
      description: baseDesc,
      status: pt("plugins.status.disabledHere"),
      tone: "destructive",
    };
  }
  if (inactiveMachine && (isAgentPlugin(plugin.id, plugin.kind) || isAdmissionInstance(plugin))) {
    return { description: baseDesc, status: pt("plugins.status.unknown"), tone: "neutral" };
  }
  if (isAgentPlugin(plugin.id, plugin.kind)) {
    const agent = agents.find((a) => a.id === plugin.id);
    if (!agent) {
      return {
        description: baseDesc,
        status: pt("plugins.status.notInstalled"),
        tone: "neutral",
      };
    }
    const parts = [
      sanitizePluginText(agent.version, 32),
      agent.account?.label || agent.account?.email
        ? sanitizePluginText(agent.account.label || agent.account.email, 64)
        : "",
    ].filter(Boolean);
    const description = parts.length ? parts.join(" · ") : baseDesc;
    if (agent.state === AgentState.FAILED || agent.problem) {
      return {
        description: sanitizePluginText(agent.problem, 120) || description,
        status: pt("plugins.status.error"),
        tone: "destructive",
      };
    }
    if (agent.state === AgentState.SIGNED_OUT) {
      return {
        description,
        status: pt("plugins.status.signedOut"),
        tone: "warning",
      };
    }
    if (agent.state === AgentState.READY) {
      return {
        description,
        status: pt("plugins.status.ready"),
        tone: "success",
      };
    }
    return { description, status: pt("plugins.status.inactive"), tone: "neutral" };
  }
  if (plugin.id === "password") {
    const on = Boolean(password?.enabled);
    return {
      description: baseDesc,
      status: on ? pt("plugins.status.enabled") : pt("plugins.status.inactive"),
      tone: on ? "success" : "neutral",
    };
  }
  if (plugin.id === "oidc") {
    const oidc = admissionMethods?.find((m) => m.id === "oidc");
    if (oidc?.enabled && !oidc.active) {
      return {
        description: baseDesc,
        status: pt("plugins.status.error"),
        tone: "destructive",
      };
    }
    if (oidc?.enabled && oidc.active) {
      return {
        description: baseDesc,
        status: pt("plugins.status.active"),
        tone: "success",
      };
    }
    return {
      description: baseDesc,
      status: pt("plugins.status.inactive"),
      tone: "neutral",
    };
  }
  if (plugin.id === "sticky") {
    const hasNodes = Object.keys(routerSettings?.nodes ?? {}).length > 0;
    const mode = hasNodes ? "Per-machine" : routerSettings?.router || "manual";
    return {
      description: `${baseDesc}`,
      status: !plugin.enabled
        ? pt("plugins.status.disabled")
        : mode === "sticky"
          ? pt("plugins.status.enabled")
          : pt("plugins.status.active"),
      tone: plugin.enabled ? "success" : "neutral",
    };
  }
  if (plugin.config) {
    if (!plugin.config.editable) {
      return {
        description: baseDesc,
        status: pt("plugins.status.readOnly"),
        tone: "neutral",
      };
    }
    return {
      description: baseDesc,
      status: pt("plugins.status.configurable", { count: plugin.config.fields }),
      tone: plugin.enabled ? "success" : "neutral",
    };
  }
  return {
    description: baseDesc,
    status: plugin.enabled ? pt("plugins.status.enabled") : pt("plugins.status.disabled"),
    tone: plugin.enabled ? "success" : "neutral",
  };
}

export function PluginsList(props: {
  networkName: string;
  machineName: string;
  machineId: string;
  machines?: readonly PluginMachineOption[];
  list: PluginListEntry;
  inactiveMachine?: boolean;
  agents: readonly Agent[];
  password?: Password;
  admissionMethods?: readonly AdmissionSettings[];
  routerSettings?: RouterSettings;
  onSelectPlugin: (id: string) => void;
  onSelectMachine?: (nodeId: string) => void;
  onRefresh?: () => void;
  onOpenUpdates?: () => void;
  agentCatalog?: readonly AgentRecipe[];
  agentConfigs?: readonly { id: string }[];
  installations?: ReadonlyMap<string, AgentInstallations>;
  onInstallAgent?: (id: string) => void;
  onUpdateAgent?: (id: string, installation: string) => void;
}) {
  const customAgents = () => buildCustomAgentRows(props.list.plugins, props.agents);
  const grouped = () => {
    const map = new Map<PluginGroupKey, PluginInstance[]>();
    for (const plugin of props.list.plugins) {
      const group = pluginGroupOf(plugin.id, plugin.kind);
      const bucket = map.get(group) ?? [];
      bucket.push(plugin);
      map.set(group, bucket);
    }
    return PLUGIN_GROUP_ORDER.filter(
      (key) =>
        (map.get(key)?.length ?? 0) > 0 || (key === "assistants" && customAgents().length > 0),
    ).map((key) => ({ key, items: map.get(key) ?? [] }));
  };

  const subtitle = () =>
    [sanitizePluginText(props.networkName, 80), sanitizePluginText(props.machineName, 80)]
      .filter(Boolean)
      .join(" · ");

  return (
    <AgentAppPage
      title={pt("plugins.title")}
      description={subtitle()}
      actions={
        <View class="flex-row flex-wrap items-center gap-2">
          <If when={(props.machines?.length ?? 0) > 1 && props.onSelectMachine}>
            <WorkspaceChoice
              testID="plugins-machine-picker"
              title={pt("plugins.machine")}
              value={props.machineId}
              items={(props.machines ?? []).map((m) => ({
                value: m.id,
                label: m.offline ? `${m.name} (offline)` : m.name,
              }))}
              onValueChange={(id) => props.onSelectMachine?.(id)}
            />
          </If>
          <If when={props.onRefresh}>
            <Button
              testID="plugins-refresh"
              variant="outline"
              disabled={props.list.refreshing}
              onPress={props.onRefresh}
            >
              {props.list.refreshing ? pt("plugins.refreshing") : pt("plugins.refresh")}
            </Button>
          </If>
        </View>
      }
    >
      <If when={(props.agentCatalog?.length ?? 0) > 0 && props.onInstallAgent && !props.inactiveMachine}>
        <AgentAppProjectSection title={pt("plugins.install.title")}>
          <ItemGroup>
            <Each
              of={(props.agentCatalog ?? []).filter(
                (recipe) => !props.agentConfigs?.some((config) => config.id === recipe.id),
              )}
              key={(recipe) => recipe.id}
            >
              {(recipe) => (
                <Item size="compact">
                  <ItemMedia variant="icon">
                    <AgentMark id={recipe().id} class="size-4 tint-foreground shrink-0" />
                  </ItemMedia>
                  <ItemContent>
                    <ItemTitle text={sanitizePluginText(recipe().name || recipe().id, 80)} />
                    <ItemDescription>{pt("plugins.install.body")}</ItemDescription>
                  </ItemContent>
                  <ItemActions>
                    <Button
                      testID={`plugin-install:${recipe().id}`}
                      variant="outline"
                      onPress={() => props.onInstallAgent?.(recipe().id)}
                    >
                      {pt("plugins.install.action")}
                    </Button>
                  </ItemActions>
                </Item>
              )}
            </Each>
          </ItemGroup>
        </AgentAppProjectSection>
      </If>

      <If when={props.list.status === "needs-update"}>
        <View class="gap-3" testID="plugins-needs-update">
          <Alert variant="warning">
            <AlertDescription>
              {`${pt("plugins.needsUpdate.title")}. ${pt("plugins.needsUpdate.body")}`}
            </AlertDescription>
          </Alert>
          <If
            when={props.onOpenUpdates}
            else={
              <Text size="sm" tone="muted">
                {pt("plugins.needsUpdate.contact")}
              </Text>
            }
          >
            <Button
              testID="plugins-open-updates"
              variant="outline"
              class="self-start"
              onPress={props.onOpenUpdates}
            >
              {pt("plugins.needsUpdate.action")}
            </Button>
          </If>
        </View>
      </If>

      <If when={props.list.status === "forbidden"}>
        <View testID="plugins-forbidden">
          <Alert variant="warning">
            <AlertDescription>
              {`${pt("plugins.forbidden.title")}. ${pt("plugins.forbidden.body")}`}
            </AlertDescription>
          </Alert>
        </View>
      </If>

      <If when={props.list.status === "offline"}>
        <View testID="plugins-offline">
          <Alert>
            <AlertDescription>
              {`${pt("plugins.offline.title")}. ${pt("plugins.offline.body")}${
                props.list.updatedAt
                  ? ` (${pt("plugins.offline.lastSeen", {
                      time: new Date(props.list.updatedAt).toLocaleTimeString(),
                    })})`
                  : ""
              }`}
            </AlertDescription>
          </Alert>
        </View>
      </If>

      <If when={props.list.status === "error" || props.list.status === "not-found"}>
        <View class="gap-2" testID="plugins-error">
          <Alert variant="destructive">
            <AlertDescription>
              {props.list.status === "not-found"
                ? pt("plugins.notFound")
                : sanitizePluginText(props.list.error, 200)}
            </AlertDescription>
          </Alert>
          <If when={props.onRefresh}>
            <Button variant="outline" class="self-start" onPress={props.onRefresh}>
              {pt("plugins.retry")}
            </Button>
          </If>
        </View>
      </If>

      <If when={props.list.status === "loading" && props.list.plugins.length === 0}>
        <Text size="sm" tone="muted">
          {pt("plugins.loading")}
        </Text>
      </If>

      <If
        when={
          props.list.status === "ready" &&
          props.list.plugins.length === 0 &&
          customAgents().length === 0
        }
      >
        <Text size="sm" tone="muted">
          {pt("plugins.empty")}
        </Text>
      </If>

      <Each of={grouped()} key={(section) => section.key}>
        {(section) => (
          <AgentAppProjectSection title={groupLabel(section().key)}>
            <ItemGroup>
              <Each of={section().items} key={(item) => item.id}>
                {(item) => {
                  const summary = () =>
                    summarizePlugin(
                      item(),
                      props.agents,
                      props.inactiveMachine,
                      props.password,
                      props.admissionMethods,
                      props.routerSettings,
                    );
                  const displayName = () => sanitizePluginText(item().name || item().id, 80);
                  return (
                    <Item
                      testID={`plugin-row:${item().id}`}
                      pressable
                      size="compact"
                      onPress={() => props.onSelectPlugin(item().id)}
                    >
                      <ItemMedia variant="icon">
                        <If
                          when={isAgentInstance(item())}
                          else={
                            <Icon
                              name={pluginIconOf(item().id, item().kind)}
                              size="sm"
                              tone="muted"
                            />
                          }
                        >
                          <AgentMark id={item().id} class="size-4 tint-foreground shrink-0" />
                        </If>
                      </ItemMedia>
                      <ItemContent>
                        <ItemTitle text={displayName()} />
                        <ItemDescription>{summary().description}</ItemDescription>
                      </ItemContent>
                      <ItemActions>
                        <If
                          when={
                            isAgentInstance(item()) &&
                            props.onUpdateAgent &&
                            props.installations?.get(item().id)?.candidates.find(
                              (candidate) => candidate.updatable && candidate.id === props.agents.find((agent) => agent.id === item().id)?.installation,
                            )
                          }
                        >
                          <Button
                            testID={`plugin-update:${item().id}`}
                            variant="outline"
                            onPress={() => {
                              const installation = props.agents.find((agent) => agent.id === item().id)?.installation;
                              if (installation) props.onUpdateAgent?.(item().id, installation);
                            }}
                          >
                            {pt("plugins.install.update")}
                          </Button>
                        </If>
                        <StatusMark
                          testID={`plugin-status:${item().id}`}
                          tone={summary().tone}
                          label={summary().status}
                        />
                        <Icon name="ArrowRight01" size="sm" tone="muted" />
                      </ItemActions>
                    </Item>
                  );
                }}
              </Each>
              <If when={section().key === "assistants" && customAgents().length > 0}>
                <Each of={customAgents()} key={(row) => row.id}>
                  {(row) => (
                    <Item testID={`plugin-custom-agent:${row().id}`} size="compact">
                      <ItemMedia variant="icon">
                        <Icon name="Robot01" size="sm" tone="muted" />
                      </ItemMedia>
                      <ItemContent>
                        <ItemTitle text={row().name} />
                        <ItemDescription>
                          {row().problem ||
                            [row().version, pt("plugins.custom.hint")].filter(Boolean).join(" · ")}
                        </ItemDescription>
                      </ItemContent>
                      <ItemActions>
                        <StatusMark
                          tone={row().failed ? "destructive" : row().ready ? "success" : "neutral"}
                          label={pt("plugins.status.customAgent")}
                        />
                        <View class="size-3.5" />
                      </ItemActions>
                    </Item>
                  )}
                </Each>
              </If>
            </ItemGroup>
          </AgentAppProjectSection>
        )}
      </Each>
    </AgentAppPage>
  );
}
