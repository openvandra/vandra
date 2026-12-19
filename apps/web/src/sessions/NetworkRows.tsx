import {
  ArrowRight01Icon,
  Cancel01Icon,
  GlobeIcon,
  MoreHorizontalIcon,
  PencilEdit02Icon,
  Settings02Icon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Relays } from "@vandra/app";
import { StatusMark } from "@/components/status-mark";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemMeta,
  ItemTitle,
} from "@/components/ui/item";
import { Latency, rttText, useRtt } from "../node/latency.ts";
import { Masked, useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";
import { relayOrigin } from "./cloudflare.ts";
import { RouteText } from "./NetworkRoute.tsx";
import { MachineLink } from "./NodeLabel.tsx";
import { machineRoute, type NetworkGraph, relayRoute } from "./network.ts";
import { urlHost } from "./relays.ts";

// removable says this device may take url off the Network's relays here:
// a relay added by hand, on a Node whose relays were not fixed at start.
export function removable(relays: Relays | undefined, url: string): boolean {
  if (!relays || relays.fixed) return false;
  const index = relays.urls.indexOf(url);
  return index >= 0 && relayOrigin(relays, index).kind === "manual";
}

function host(url: string) {
  try {
    return urlHost(url, true);
  } catch {
    return url;
  }
}

// unmeasured stands in while no Node is listed, when no machine is either.
const unmeasured = new Latency();

// MachineState is a machine's status: this device's round trip to it once
// measured, else whether it is online.
function MachineState({
  latency,
  nodeKey,
  online,
  here,
}: {
  latency: Latency;
  nodeKey: string;
  online: boolean;
  here: boolean;
}) {
  const rtt = useRtt(latency, nodeKey);
  const word = t(online ? "devices.online" : "devices.offline");
  return (
    <>
      <StatusMark tone={online ? "success" : "neutral"} label={word} />
      {online && !here && rtt > 0 ? rttText(rtt) : word}
    </>
  );
}

// MachineRows lists each machine once, its desktop app a part of it.
export function MachineRows({
  graph,
  latency,
  machine,
  appName,
  open,
  onRename,
  connected,
}: {
  graph: NetworkGraph;
  // latency holds this device's round trip to each machine it reaches.
  latency: Latency | undefined;
  machine: (key: string) => string;
  appName: (key: string) => string;
  open: (key: string) => string;
  onRename: ((key: string) => void) | undefined;
  connected: (key: string) => boolean;
}) {
  const masked = useMasking();
  return (
    <ItemGroup columns={3}>
      {graph.machines.map((m, index) => (
        <Item key={m.key} role="listitem" aria-label={masked ? undefined : m.name} size="compact">
          <ItemMedia variant="icon" className="text-muted-foreground">
            <NodeIcon os={m.os} />
          </ItemMedia>
          <ItemContent className="min-w-0">
            <ItemTitle>
              <MachineLink name={m.name} href={open(m.key)} index={index} />
              {m.here && (
                <Badge variant="outline" className="shrink-0">
                  {t("devices.this")}
                </Badge>
              )}
            </ItemTitle>
            <ItemDescription>{appName(m.key)}</ItemDescription>
          </ItemContent>
          <ItemMeta className="min-w-0">
            <RouteText label={machineRoute(graph, m.key)} machine={machine} />
          </ItemMeta>
          <ItemMeta className="flex items-center justify-end gap-2">
            <MachineState
              latency={latency ?? unmeasured}
              nodeKey={m.key}
              online={m.online}
              here={m.here}
            />
          </ItemMeta>
          <ItemActions className="text-muted-foreground">
            {onRename && connected(m.key) && (
              <DropdownMenu>
                <DropdownMenuTrigger
                  render={
                    <Button
                      variant="ghost"
                      size="icon-sm"
                      className="touch-target relative"
                      aria-label={t("devices.more")}
                    />
                  }
                >
                  <HugeiconsIcon icon={MoreHorizontalIcon} strokeWidth={2} />
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" sheetTitle={masked ? "***" : m.name}>
                  <DropdownMenuItem onClick={() => onRename(m.key)}>
                    <HugeiconsIcon icon={PencilEdit02Icon} strokeWidth={2} />
                    {t("devices.renameMenu")}
                  </DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            )}
            <HugeiconsIcon
              icon={ArrowRight01Icon}
              strokeWidth={2}
              className="size-4"
              aria-hidden="true"
            />
          </ItemActions>
        </Item>
      ))}
    </ItemGroup>
  );
}

// RelayRows lists the Network's relays, with how many machines are
// registered at each.
export function RelayRows({
  graph,
  relays,
  manage,
  onRemove,
}: {
  graph: NetworkGraph;
  relays: Relays | undefined;
  manage: string;
  onRemove: (url: string) => void;
}) {
  const masked = useMasking();
  if (graph.relays.length === 0)
    return <p className="text-muted-foreground text-sm">{t("network.noRelays")}</p>;
  return (
    <ItemGroup columns={3}>
      {graph.relays.map((r) => {
        const up = r.registered.length > 0;
        // The round trip is the entry Node's, as it reports it.
        const rtt = relays?.states.find((s) => s.url === r.url && s.connected)?.rttMs ?? 0;
        const word = t(up ? "relay.connected" : "devices.offline");
        return (
          <Item
            key={r.url}
            role="listitem"
            aria-label={masked ? undefined : host(r.url)}
            size="compact"
          >
            <ItemMedia variant="icon" className="text-muted-foreground">
              <HugeiconsIcon icon={GlobeIcon} strokeWidth={2} />
            </ItemMedia>
            <ItemContent className="min-w-0">
              <ItemTitle>
                <span className="min-w-0 truncate" title={masked ? undefined : r.url}>
                  <Masked value={host(r.url)} />
                </span>
              </ItemTitle>
            </ItemContent>
            <ItemMeta className="min-w-0">
              <RouteText label={relayRoute(r)} machine={(key) => key} />
            </ItemMeta>
            <ItemMeta className="flex items-center justify-end gap-2">
              <StatusMark tone={up ? "success" : "neutral"} label={word} />
              {up && rtt > 0 ? rttText(rtt) : word}
            </ItemMeta>
            <ItemActions>
              <DropdownMenu>
                <DropdownMenuTrigger
                  render={
                    <Button
                      variant="ghost"
                      size="icon-sm"
                      className="touch-target relative"
                      aria-label={t("devices.more")}
                    />
                  }
                >
                  <HugeiconsIcon icon={MoreHorizontalIcon} strokeWidth={2} />
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" sheetTitle={masked ? "***" : host(r.url)}>
                  <DropdownMenuItem render={<a href={manage} />}>
                    <HugeiconsIcon icon={Settings02Icon} strokeWidth={2} />
                    {t("network.manage")}
                  </DropdownMenuItem>
                  {removable(relays, r.url) && (
                    <DropdownMenuItem variant="destructive" onClick={() => onRemove(r.url)}>
                      <HugeiconsIcon icon={Cancel01Icon} strokeWidth={2} />
                      {t("network.removeRelay")}
                    </DropdownMenuItem>
                  )}
                </DropdownMenuContent>
              </DropdownMenu>
            </ItemActions>
          </Item>
        );
      })}
    </ItemGroup>
  );
}
