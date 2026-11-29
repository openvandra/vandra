import {
  ArrowRight01Icon,
  Cancel01Icon,
  GlobeIcon,
  MoreHorizontalIcon,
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
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";
import { relayOrigin } from "./cloudflare.ts";
import { RouteText } from "./NetworkRoute.tsx";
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

// MachineRows lists each machine once, its desktop app a part of it.
export function MachineRows({
  graph,
  machine,
  appName,
  open,
}: {
  graph: NetworkGraph;
  machine: (key: string) => string;
  appName: (key: string) => string;
  open: (key: string) => string;
}) {
  return (
    <ItemGroup columns={3}>
      {graph.machines.map((m) => (
        <Item
          key={m.key}
          role="listitem"
          aria-label={m.name}
          size="compact"
          render={<a href={open(m.key)} />}
        >
          <ItemMedia variant="icon" className="text-muted-foreground">
            <NodeIcon os={m.os} />
          </ItemMedia>
          <ItemContent className="min-w-0">
            <ItemTitle>
              <span className="min-w-0 truncate">{m.name}</span>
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
            <StatusMark
              tone={m.online ? "success" : "neutral"}
              label={t(m.online ? "devices.online" : "devices.offline")}
            />
            {t(m.online ? "devices.online" : "devices.offline")}
          </ItemMeta>
          {/* The way to the machine's page, its agents first: a row that
              did not look like one went untapped. */}
          <ItemActions className="text-muted-foreground">
            <HugeiconsIcon icon={ArrowRight01Icon} strokeWidth={2} className="size-4" />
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
  if (graph.relays.length === 0)
    return <p className="text-muted-foreground text-sm">{t("network.noRelays")}</p>;
  return (
    <ItemGroup columns={3}>
      {graph.relays.map((r) => {
        const up = r.registered.length > 0;
        return (
          <Item key={r.url} role="listitem" aria-label={host(r.url)} size="compact">
            <ItemMedia variant="icon" className="text-muted-foreground">
              <HugeiconsIcon icon={GlobeIcon} strokeWidth={2} />
            </ItemMedia>
            <ItemContent className="min-w-0">
              <ItemTitle>
                <span className="min-w-0 truncate" title={r.url}>
                  {host(r.url)}
                </span>
              </ItemTitle>
            </ItemContent>
            <ItemMeta className="min-w-0">
              <RouteText label={relayRoute(r)} machine={(key) => key} />
            </ItemMeta>
            <ItemMeta className="flex items-center justify-end gap-2">
              <StatusMark
                tone={up ? "success" : "neutral"}
                label={t(up ? "relay.connected" : "devices.offline")}
              />
              {t(up ? "relay.connected" : "devices.offline")}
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
                <DropdownMenuContent align="end" sheetTitle={host(r.url)}>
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
