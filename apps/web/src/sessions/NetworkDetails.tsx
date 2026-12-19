import type { Relays } from "@vandra/app";
import type { ReactNode } from "react";
import { Button, buttonVariants } from "@/components/ui/button";
import { PopoverDescription, PopoverHeader, PopoverTitle } from "@/components/ui/popover";
import { Masked } from "../shared/Masked.tsx";
import { getMessageLocale, t } from "../shared/messages.ts";
import { RouteName } from "./NetworkRoute.tsx";
import { removable } from "./NetworkRows.tsx";
import {
  deviceRoute,
  exitRoute,
  isPhone,
  machineRoute,
  type NetworkGraph,
  relayRoute,
} from "./network.ts";
import { relayId } from "./networkLayout.ts";
import { relative } from "./PastSessions.tsx";
import { urlHost } from "./relays.ts";

const date = (ms: bigint) =>
  new Date(Number(ms)).toLocaleDateString(getMessageLocale(), { month: "short", day: "numeric" });

function Facts({ facts }: { facts: [string, ReactNode][] }) {
  return (
    <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1">
      {facts.map(([term, value]) => (
        <div key={term} className="contents">
          <dt className="text-muted-foreground">{term}</dt>
          <dd className="min-w-0 break-words">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

// NetworkDetails is what the diagram says of one of its nodes, and what
// may be done with it.
export function NetworkDetails({
  id,
  graph,
  relays,
  machine,
  appName,
  open,
  manages,
  onRename,
  onRevoke,
  onRemoveRelay,
}: {
  id: string;
  graph: NetworkGraph;
  relays: Relays | undefined;
  machine: (key: string) => string;
  appName: (key: string) => string | undefined;
  open: (key: string) => string;
  manages: (key: string) => boolean;
  onRename?: ((key: string) => void) | undefined;
  onRevoke: (key: string) => void;
  onRemoveRelay: (url: string) => void;
}) {
  const m = graph.machines.find((n) => n.key === id);
  if (m)
    return (
      <>
        <PopoverHeader>
          <PopoverTitle>
            <Masked value={m.name} />
          </PopoverTitle>
          <PopoverDescription>
            {m.here ? `${t("network.here")} · ${t("network.machine")}` : t("network.machine")}
          </PopoverDescription>
        </PopoverHeader>
        <Facts
          facts={[
            [t("network.status"), t(m.online ? "devices.online" : "devices.offline")],
            [
              t("network.connects"),
              <RouteName key="route" label={machineRoute(graph, m.key)} machine={machine} />,
            ],
            [t("network.app"), appName(m.key) ?? t("network.noApp")],
            ...(m.app && m.app.pairedMs > 0n
              ? [[t("network.pairedLabel"), date(m.app.pairedMs)] as [string, ReactNode]]
              : []),
          ]}
        />
        <div className="flex gap-2">
          <a href={open(m.key)} className={buttonVariants({ size: "sm" })}>
            {t("network.open")}
          </a>
        </div>
      </>
    );
  const e = graph.exits.find((n) => n.id === id);
  if (e)
    return (
      <>
        <PopoverHeader>
          <PopoverTitle>
            <Masked value={e.name} />
          </PopoverTitle>
          <PopoverDescription>{t("network.borrowed")}</PopoverDescription>
        </PopoverHeader>
        <Facts
          facts={[
            [t("network.status"), t(e.online ? "exits.reachable" : "exits.unknown")],
            [
              t("network.connects"),
              <RouteName key="route" label={exitRoute(graph, e.id)} machine={machine} />,
            ],
          ]}
        />
      </>
    );
  const l = graph.lent.find((n) => n.id === id);
  if (l)
    return (
      <>
        <PopoverHeader>
          <PopoverTitle>
            <Masked value={l.name} />
          </PopoverTitle>
          <PopoverDescription>{t("network.lent")}</PopoverDescription>
        </PopoverHeader>
        <Facts
          facts={[
            [t("network.status"), t(l.redeemed ? "lending.active" : "lending.pending")],
            [t("network.machine"), <Masked key="machine" value={machine(l.machine)} />],
          ]}
        />
      </>
    );
  const relay = graph.relays.find((r) => relayId(r.url) === id);
  if (relay)
    return (
      <>
        <PopoverHeader>
          <PopoverTitle className="break-all">
            <Masked value={host(relay.url)} />
          </PopoverTitle>
          <PopoverDescription>{t("network.relay")}</PopoverDescription>
        </PopoverHeader>
        <Facts
          facts={[
            [
              t("network.status"),
              t(relay.registered.length ? "relay.connected" : "devices.offline"),
            ],
            [
              t("network.connects"),
              <RouteName key="route" label={relayRoute(relay)} machine={machine} />,
            ],
          ]}
        />
        {removable(relays, relay.url) && (
          <div className="flex gap-2">
            <Button size="sm" variant="destructive" onClick={() => onRemoveRelay(relay.url)}>
              {t("network.removeRelay")}
            </Button>
          </div>
        )}
      </>
    );
  const d = [...graph.devices, ...graph.temporary].find((n) => n.device.key === id);
  if (!d) return null;
  const kind = t(isPhone(d.device) ? "network.phone" : "network.browser");
  return (
    <>
      <PopoverHeader>
        <PopoverTitle>
          <Masked value={d.device.name || d.device.key.slice(0, 12)} />
        </PopoverTitle>
        <PopoverDescription>{d.here ? `${t("network.here")} · ${kind}` : kind}</PopoverDescription>
      </PopoverHeader>
      <Facts
        facts={[
          [
            t("network.status"),
            d.online
              ? t("devices.online")
              : d.device.lastSeenMs > 0n
                ? relative(Number(d.device.lastSeenMs))
                : t("devices.offline"),
          ],
          [
            t("network.connects"),
            <RouteName key="route" label={deviceRoute(graph, d.device.key)} machine={machine} />,
          ],
          ...(d.device.pairedMs > 0n
            ? [[t("network.pairedLabel"), date(d.device.pairedMs)] as [string, ReactNode]]
            : []),
        ]}
      />
      {manages(d.device.key) && (
        <div className="flex gap-2">
          {onRename && (
            <Button size="sm" variant="outline" onClick={() => onRename(d.device.key)}>
              {t("devices.rename")}
            </Button>
          )}
          <Button size="sm" variant="destructive" onClick={() => onRevoke(d.device.key)}>
            {t("devices.revoke")}
          </Button>
        </div>
      )}
    </>
  );
}

function host(url: string) {
  try {
    return urlHost(url, true);
  } catch {
    return url;
  }
}
