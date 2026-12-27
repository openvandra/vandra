import type { Connection, Device } from "@vandra/app";
import {
  AgentAppPage,
  AgentAppProjectSection,
  Button,
  Item,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemTitle,
  Text,
} from "agentui/native";
import { computed } from "nsh";
import {
  machineRoute,
  networkGraph,
  type Route,
  type RouteLabel,
} from "../../../web/src/sessions/network.ts";
import { ConnectionMark, type ConnectionState } from "./ConnectionMark.tsx";
import { DeviceRows } from "./DeviceRows.tsx";
import { sharedText, t } from "./messages.ts";
import { NetworkMap } from "./NetworkMap.tsx";
import { NodeIcon } from "./NodeIcon.tsx";

export type NetworkMachine = {
  id: string;
  name: string;
  connection: ConnectionState;
  os?: string;
  route?: Route;
};
export function NetworkPage(props: {
  name: string;
  machines: NetworkMachine[];
  devices: Device[];
  ownKey?: string;
  relays?: string[];
  connections?: ReadonlyMap<string, readonly Connection[]>;
  now?: number;
  onMachine: (id: string) => void;
  onDevices?: () => void;
  onPairDevice?: () => void;
  onRelays?: () => void;
}) {
  const graph = computed(() =>
    networkGraph({
      machines: props.machines.map((m) => ({
        key: m.id,
        name: m.name,
        os: m.os,
        reached: m.connection === "connected",
        route: m.route,
      })),
      devices: props.devices,
      relays: props.relays ?? [],
      connections: props.connections ?? new Map(),
      own: props.ownKey ?? "",
    }),
  );
  return (
    <AgentAppPage title={props.name}>
      <If when={props.connections || props.relays}>
        <AgentAppProjectSection title={t("network.topology")}>
          <NetworkMap graph={graph()} />
        </AgentAppProjectSection>
      </If>
      <AgentAppProjectSection title={t("network.machines")}>
        <ItemGroup>
          <Each of={props.machines} key={(machine) => machine.id}>
            {(machine) => (
              <Item
                pressable
                size="compact"
                testID="network-machine"
                onPress={() => props.onMachine(machine().id)}
              >
                <ItemMedia variant="icon">
                  <NodeIcon os={machine().os} />
                </ItemMedia>
                <ItemContent>
                  <ItemTitle text={machine().name} />
                  <If when={props.connections || props.relays}>
                    <ItemDescription>
                      {routeLabel(machineRoute(graph(), machine().id), props.machines)}
                    </ItemDescription>
                  </If>
                </ItemContent>
                <ConnectionMark state={machine().connection} />
              </Item>
            )}
          </Each>
        </ItemGroup>
      </AgentAppProjectSection>
      <If when={graph().relays.length > 0 || props.onRelays}>
        <AgentAppProjectSection
          title={t("network.relays")}
          action={
            props.onRelays ? (
              <Button variant="ghost" size="sm" onPress={props.onRelays}>
                {sharedText("network.addRelay")}
              </Button>
            ) : undefined
          }
        >
          <ItemGroup>
            <Each of={graph().relays} key={(relay) => relay.url}>
              {(relay) => (
                <Item size="compact">
                  <ItemContent>
                    <ItemTitle text={relay().url} />
                  </ItemContent>
                  <Text size="xs" tone="muted">
                    {relay().registered.length}{" "}
                    {t(
                      relay().registered.length === 1
                        ? "network.registeredOne"
                        : "network.registered",
                    )}
                  </Text>
                </Item>
              )}
            </Each>
          </ItemGroup>
        </AgentAppProjectSection>
      </If>
      <AgentAppProjectSection
        title={t("devices.title")}
        action={
          <>
            <If when={props.onDevices}>
              <Button variant="ghost" size="sm" onPress={props.onDevices}>
                {t("devices.title")}
              </Button>
            </If>
            <If when={props.onPairDevice}>
              <Button variant="ghost" size="sm" onPress={props.onPairDevice}>
                {sharedText("devices.pair")}
              </Button>
            </If>
          </>
        }
      >
        <DeviceRows devices={props.devices} ownKey={props.ownKey} now={props.now} />
      </AgentAppProjectSection>
    </AgentAppPage>
  );
}

function routeLabel(label: RouteLabel, machines: NetworkMachine[]): string {
  const route = (r: Route) =>
    r.kind === "direct"
      ? t("network.direct")
      : `${t("network.via")} ${r.kind === "forwarded" ? (machines.find((m) => m.id === r.through)?.name ?? r.through) : relayHost(r.relay)}`;
  if (label.kind === "here") return t("network.here");
  if (label.kind === "none") return t("network.noRoute");
  if (label.kind === "route") return route(label.route);
  if (label.kind === "mixed") return label.routes.map(route).join(", ");
  return `${label.machines} ${t("network.registered")}`;
}
function relayHost(url: string): string {
  try {
    return new URL(url).host;
  } catch {
    return url;
  }
}
