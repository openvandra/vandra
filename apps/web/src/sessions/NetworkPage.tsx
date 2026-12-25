import { fromBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import type { Device } from "@vandra/app";
import {
  type AppCommands,
  CONNECTIONS,
  DEVICES,
  decodeConnection,
  decodeDevice,
  EXIT_GRANTS,
  EXITS,
  ExitGrantSchema,
  ExitSchema,
  RESOURCES,
} from "@vandra/app";
import { useCallback, useEffect, useMemo, useState } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import { AgentAppPage, AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { buttonVariants } from "@/components/ui/button";
import { useCollection, useCollections } from "../node/hooks.ts";
import type { NodeClient } from "../node/nodes.ts";
import { getMessageLocale, t } from "../shared/messages.ts";
import { ItemsSkeleton } from "../shared/Skeletons.tsx";
import { DeviceRows } from "./DeviceRows.tsx";
import { byDevice } from "./devices.ts";
import { NetworkDetails } from "./NetworkDetails.tsx";
import { NetworkMap } from "./NetworkMap.tsx";
import { RouteText } from "./NetworkRoute.tsx";
import { MachineRows, RelayRows } from "./NetworkRows.tsx";
import {
  appKind,
  deviceRoute,
  type Route as NetworkRoute,
  networkGraph,
  type Tell,
} from "./network.ts";
import { RenameDeviceDialog } from "./RenameDeviceDialog.tsx";
import { RenameMachineDialog } from "./RenameMachineDialog.tsx";
import { memoryIndicator } from "./ResourceSummary.tsx";
import { RevokeDeviceDialog } from "./RevokeDeviceDialog.tsx";
import { type Route, routeHref } from "./route.ts";
import { ownTemporary } from "./temporary.ts";
import { useDeviceArrivals } from "./useDeviceArrivals.ts";
import { useExitStatuses } from "./useExitStatuses.ts";
import { useRelays } from "./useRelays.ts";

// tellText says what tells a device apart from those of its name.
function tellText(d: Device, tell: Tell): string {
  if (tell === "key") return d.key.slice(0, 8);
  const when = new Date(Number(d.pairedMs)).toLocaleString(getMessageLocale(), {
    month: "short",
    day: "numeric",
    ...(tell === "time" ? { hour: "numeric", minute: "2-digit" } : {}),
  });
  return t("network.paired", { when });
}

// ownRoute is the path this device's connection to n takes now.
function ownRoute(n: NodeClient, nodes: NodeClient[]): NetworkRoute | undefined {
  const { path, via } = n.entry;
  if (path === "direct" || path === "peer-to-peer") return { kind: "direct" };
  if (path === "relayed" && via) return { kind: "relayed", relay: via };
  if (path === "forwarded" && via)
    return {
      kind: "forwarded",
      through: nodes.find((o) => o.entry.name === via)?.entry.key ?? via,
    };
  return undefined;
}

export const networkSection = { temporary: "network-temporary" } as const;

const appKeys = {
  mac: "network.appMac",
  windows: "network.appWindows",
  linux: "network.appLinux",
  other: "network.appOther",
  none: "network.noApp",
} as const;

// NetworkPage is the Network: how its machines, phones and browsers and
// relays are connected, then each in a list with the way to add one.
export function NetworkPage({
  nodes,
  client,
  entryKey,
  commands,
  ownKey,
  section,
}: {
  nodes: NodeClient[];
  // client is the entry Node's, which lists the devices and relays.
  client: Remote;
  entryKey: string;
  commands: AppCommands;
  ownKey: string;
  // section, if given, is scrolled to.
  section?: keyof typeof networkSection | undefined;
}) {
  const arrivals = useDeviceArrivals(client);
  const deviceRows = useCollection(client, DEVICES);
  const connectionRows = useCollections(
    nodes.map((n) => n.client),
    CONNECTIONS,
  );
  const clients = useMemo(() => nodes.map((n) => n.client), [nodes]);
  const resourceRows = useCollections(clients, RESOURCES);
  const exitRows = useCollections(clients, EXITS);
  const grantRows = useCollections(clients, EXIT_GRANTS);
  const statuses = useExitStatuses(clients);
  const { relays, save } = useRelays(client);
  const [revoking, setRevoking] = useState<string>();
  const [renamingMachine, setRenamingMachine] = useState<string>();
  const [renaming, setRenaming] = useState<string>();
  const devices = useMemo(
    () => byDevice((deviceRows ?? []).map((r) => decodeDevice(r.data))),
    [deviceRows],
  );
  const graph = useMemo(
    () =>
      networkGraph({
        machines: nodes.map((n) => ({
          key: n.entry.key,
          name: n.entry.name,
          os: n.entry.os,
          reached: n.entry.state === "connected",
          route: ownRoute(n, nodes),
        })),
        devices,
        relays: relays?.urls ?? [],
        connections: new Map(
          nodes.flatMap((n, i) => {
            const rows = connectionRows[i];
            return rows ? [[n.entry.key, rows.map((r) => decodeConnection(r.data))] as const] : [];
          }),
        ),
        own: ownKey,
        exits: new Map(
          nodes.map((n, i) => [
            n.entry.key,
            {
              exits: (exitRows[i] ?? []).map((r) => fromBinary(ExitSchema, r.data)),
              statuses: statuses[i] ?? [],
            },
          ]),
        ),
        grants: new Map(
          nodes.map((n, i) => [
            n.entry.key,
            (grantRows[i] ?? []).map((r) => fromBinary(ExitGrantSchema, r.data)),
          ]),
        ),
      }),
    [nodes, devices, relays, connectionRows, ownKey, exitRows, grantRows, statuses],
  );
  useEffect(() => {
    if (section && deviceRows)
      document.getElementById(networkSection[section])?.scrollIntoView({ block: "start" });
  }, [section, deviceRows]);
  const machineName = useCallback(
    (key: string) => graph.machines.find((m) => m.key === key)?.name ?? key.slice(0, 12),
    [graph],
  );
  const appName = useCallback(
    (key: string) => {
      const machine = graph.machines.find((m) => m.key === key);
      return machine?.app ? t(appKeys[appKind(machine.app, machine.os)]) : undefined;
    },
    [graph],
  );
  // A temporary device manages only itself, as the Node allows.
  const temporary = !!ownTemporary(devices, ownKey, Date.now());
  const manages = (key: string) => !temporary || key === ownKey;
  const machineRoute = (key: string): Route => ({
    kind: "nodes",
    ...(key === entryKey ? {} : { node: key }),
  });
  const removeRelay = (url: string) => {
    if (relays) void save(relays.urls.filter((saved) => saved !== url));
  };
  const revoked = devices.find((d) => d.key === revoking);
  const target = nodes.find((n) => n.entry.key === renamingMachine);
  const renamed = devices.find((d) => d.key === renaming);
  const route = (d: { key: string }) => (
    <RouteText label={deviceRoute(graph, d.key)} machine={machineName} />
  );
  const told = (d: { key: string }) => {
    const node = [...graph.devices, ...graph.temporary].find((n) => n.device.key === d.key);
    return node?.tell && tellText(node.device, node.tell);
  };
  const add = (label: string, to: Route) => (
    <a href={routeHref(to)} className={buttonVariants({ variant: "ghost", size: "sm" })}>
      {label}
    </a>
  );
  return (
    <>
      <AgentAppHeader />
      <AgentAppPage
        title={t("network.title")}
        description={
          deviceRows && (
            <span className="tabular-nums">
              {t("network.summary", {
                machines: graph.machines.length,
                devices: graph.devices.length + graph.temporary.length,
                relays: graph.relays.length,
              })}
            </span>
          )
        }
      >
        {!deviceRows ? (
          <ItemsSkeleton />
        ) : (
          <>
            <NetworkMap
              graph={graph}
              appName={appName}
              details={(id) => (
                <NetworkDetails
                  id={id}
                  graph={graph}
                  relays={relays}
                  machine={machineName}
                  appName={appName}
                  open={(key) => routeHref(machineRoute(key))}
                  manages={manages}
                  onRename={temporary ? undefined : setRenaming}
                  onRevoke={setRevoking}
                  onRemoveRelay={removeRelay}
                />
              )}
            />
            <AgentAppProjectSection
              title={t("network.machines")}
              action={add(t("nodes.add"), { kind: "nodes", add: true })}
            >
              <MachineRows
                onRename={temporary ? undefined : setRenamingMachine}
                connected={(key) =>
                  nodes.some((n) => n.entry.key === key && n.entry.state === "connected")
                }
                graph={graph}
                latency={nodes[0]?.latency}
                machine={machineName}
                appName={(key) => {
                  const index = nodes.findIndex((n) => n.entry.key === key);
                  const indicator =
                    nodes[index]?.entry.state === "connected"
                      ? memoryIndicator(resourceRows[index]?.[0])
                      : undefined;
                  return [indicator, appName(key) ?? t("network.noApp")]
                    .filter(Boolean)
                    .join(" · ");
                }}
                open={(key) => routeHref(machineRoute(key))}
              />
            </AgentAppProjectSection>
            <AgentAppProjectSection
              title={t("network.devices")}
              action={add(t("devices.pair"), { kind: "devices", page: "pair" })}
            >
              <DeviceRows
                devices={graph.devices.map((d) => d.device)}
                arrivals={arrivals}
                ownKey={ownKey}
                onRevoke={setRevoking}
                onRename={temporary ? undefined : setRenaming}
                manages={manages}
                route={route}
                told={told}
                empty={t("network.noDevices")}
              />
            </AgentAppProjectSection>
            <AgentAppProjectSection
              title={t("network.relays")}
              action={add(t("network.addRelay"), { kind: "relays" })}
            >
              <RelayRows
                graph={graph}
                relays={relays}
                manage={routeHref({ kind: "relays" })}
                onRemove={removeRelay}
              />
            </AgentAppProjectSection>
            <AgentAppProjectSection id={networkSection.temporary} title={t("network.temporary")}>
              <DeviceRows
                devices={graph.temporary.map((d) => d.device)}
                arrivals={arrivals}
                ownKey={ownKey}
                onRevoke={setRevoking}
                onKeep={temporary ? undefined : (key) => void commands.keepDevice(key)}
                manages={manages}
                route={route}
                told={told}
                empty={t("network.noTemporary")}
              />
            </AgentAppProjectSection>
          </>
        )}
      </AgentAppPage>
      {target && (
        <RenameMachineDialog
          node={target}
          key={target.entry.key}
          onClose={() => setRenamingMachine(undefined)}
        />
      )}
      {renamed && (
        <RenameDeviceDialog
          key={renamed.key}
          device={renamed}
          commands={commands}
          onClose={() => setRenaming(undefined)}
        />
      )}
      {revoked && (
        <RevokeDeviceDialog
          key={revoked.key}
          device={revoked}
          ownKey={ownKey}
          commands={commands}
          onClose={() => setRevoking(undefined)}
        />
      )}
    </>
  );
}
