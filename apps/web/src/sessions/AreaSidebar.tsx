import {
  DashboardSpeed01Icon,
  GlobeIcon,
  Key01Icon,
  Layers01Icon,
  Mic01Icon,
  PlusSignIcon,
  RefreshIcon,
  Robot01Icon,
  Route01Icon,
  SlidersHorizontalIcon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { ReactNode } from "react";
import {
  AgentAppAreaSidebar,
  type AgentAppAreaSidebarLabels,
  type AppAreaSection,
} from "@/components/agent-app/agent-app-sidebar";
import type { NodeClient } from "../node/nodes.ts";
import { useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";
import { agentIcon } from "./agentIcon.tsx";
import type { Area } from "./area.ts";
import { NodeConnectionMark } from "./ConnectionMark.tsx";
import { NetworkMark } from "./NetworkMark.tsx";
import type { NodeModel } from "./nodeModels.ts";
import { entryNode } from "./nodePreference.ts";
import { LimitPercentage } from "./PlanLimits.tsx";
import { accountLimits, networkLimits, noPlanLimits, tightestWindow } from "./planLimits.ts";
import { catalogPresets } from "./providerCatalog.ts";
import { networkProviders, ownerName } from "./providerHome.ts";
import {
  ownOffCount,
  ownOffLabel,
  type ProviderPlace,
  placeKey,
  placeRoute,
  placeSections,
  providerPlaces,
} from "./providerPlaces.ts";
import { everyAgent, providerLabel, providerReach, spokenDialects } from "./providers.ts";
import { type Route, routeHref, sharingViews } from "./route.ts";
import { sharingLabels } from "./SharingPage.tsx";
import { type SettingsPageId, settingsLabels } from "./settingsPages.ts";
import { useProviderAdminUI } from "./useProviderAdminUI.ts";
import { useProviderCatalog } from "./useProviderCatalog.ts";
import { ProviderIcon } from "./VendorIcon.tsx";

const settingsIcons = {
  general: SlidersHorizontalIcon,
  exits: SlidersHorizontalIcon,
  voice: Mic01Icon,
  "speech-recognition": Mic01Icon,
  "agent-sessions": Robot01Icon,
  routing: Route01Icon,
  "access-tokens": Key01Icon,
  updates: RefreshIcon,
};

// AreaSidebar is the sidebar of an area other than the projects: the
// places in it, the one shown lit.
export function AreaSidebar({
  area,
  route,
  nodes,
  models,
  selected,
  entryKey,
  header,
  onSearch,
  onNewConversation,
  labels,
}: {
  area: Exclude<Area, "projects">;
  route: Route;
  nodes: NodeClient[];
  models: Map<string, NodeModel>;
  selected: string;
  entryKey: string;
  header: ReactNode;
  onSearch: () => void;
  onNewConversation: () => void;
  labels: Partial<AgentAppAreaSidebarLabels>;
}) {
  const masked = useMasking();
  const href = (r: Route) => routeHref(r, entryKey);
  // The Node this one came in through, which lists the Network's relays.
  const entry = entryNode(nodes, entryKey)!;
  const everyone = everyAgent([...models.values()].map((m) => m.agents));
  const catalog = useProviderCatalog(entry.client, spokenDialects(everyone));
  const adminUI = useProviderAdminUI(selected === entryKey ? entry.client : undefined);
  const there = (key: string) => (key === entryKey ? {} : { node: key });
  // Each Node, for an area that is one Node's at a time.
  const byNode = (to: (key: string) => Route): AppAreaSection => ({
    id: "nodes",
    items: nodes.map((node) => ({
      id: node.entry.key,
      label: providerLabel(node.entry.name, true, masked),
      icon: <NodeIcon os={node.entry.os} />,
      count: <NodeConnectionMark node={node} />,
      current:
        node.entry.key === selected &&
        !(route.kind === "usage" && (route.all || route.quota)) &&
        route.kind !== "relays" &&
        !(route.kind === "nodes" && (route.add || route.all)) &&
        // A device page is no machine's; how one is reached is its own.
        !(
          route.kind === "devices" &&
          (!route.page || route.page === "pair" || route.page === "temporary")
        ),
      href: href(to(node.entry.key)),
    })),
  });
  let sections: AppAreaSection[];
  if (area === "settings") {
    const current = (route.kind === "settings" && route.page) || "general";
    const to = (page: SettingsPageId) => ({
      id: page,
      label: t(settingsLabels[page]),
      icon: <HugeiconsIcon icon={settingsIcons[page]} strokeWidth={2} aria-hidden />,
      current: page === current,
      href: href(page === "general" ? { kind: "settings" } : { kind: "settings", page }),
    });
    return (
      <AgentAppAreaSidebar
        header={t("settings.title")}
        labels={{
          ...labels,
          navigation: t("settings.title"),
          search: t("settings.searchWorkspace"),
        }}
        onSearch={onSearch}
        onNewConversation={onNewConversation}
        sections={[
          {
            id: "app",
            label: t("settings.app"),
            items: [to("general"), to("voice"), to("updates")],
          },
          {
            id: "network",
            label: t("network.title"),
            items: [
              to("exits"),
              to("speech-recognition"),
              to("agent-sessions"),
              to("routing"),
              to("access-tokens"),
            ],
          },
        ]}
      />
    );
  } else if (area === "usage") {
    sections = [
      {
        id: "all",
        items: [
          {
            id: "quota",
            label: t("quota.title"),
            icon: <HugeiconsIcon icon={DashboardSpeed01Icon} strokeWidth={2} />,
            current: route.kind === "usage" && route.quota === true,
            href: href({ kind: "usage", quota: true }),
          },
          ...(nodes.length > 1
            ? [
                {
                  id: "all",
                  label: t("usage.allTitle"),
                  icon: <HugeiconsIcon icon={Layers01Icon} strokeWidth={2} />,
                  current: route.kind === "usage" && route.all === true,
                  href: href({ kind: "usage", all: true }),
                },
              ]
            : []),
        ],
      },
      byNode((key) => ({ kind: "usage", ...there(key) })),
    ];
  } else if (area === "sharing") {
    const reviews = [...models.values()].reduce((n, m) => n + m.reviews.length, 0);
    const view = route.kind === "sharing" && !route.person ? (route.view ?? "overview") : null;
    sections = [
      {
        id: "sharing",
        items: (["overview", ...sharingViews] as const).map((v) => ({
          id: v,
          label: t(sharingLabels[v]),
          ...(v === "reviews" && reviews > 0 ? { count: reviews } : {}),
          current: v === view,
          href: href(v === "overview" ? { kind: "sharing" } : { kind: "sharing", view: v }),
        })),
      },
    ];
  } else if (area === "devices") {
    // The machines, each with how it is reached, then the Network: its
    // devices and relays, on one page.
    const page = route.kind === "devices" ? route.page : undefined;
    const machines = byNode((key) => ({ kind: "nodes", ...there(key) }));
    sections = [
      {
        id: "all",
        items: [
          {
            id: "all",
            label: t("machine.allTitle"),
            icon: <HugeiconsIcon icon={Layers01Icon} strokeWidth={2} />,
            current: route.kind === "nodes" && route.all === true,
            href: href({ kind: "nodes", all: true }),
          },
        ],
      },
      {
        ...machines,
        label: t("settings.machines"),
        items: [
          ...machines.items,
          {
            id: "add",
            label: t("nodes.add"),
            icon: <HugeiconsIcon icon={PlusSignIcon} strokeWidth={2} />,
            current: route.kind === "nodes" && route.add === true,
            href: href({ kind: "nodes", add: true }),
          },
        ],
      },
      {
        id: "network",
        items: [
          {
            id: "network",
            label: t("machine.network"),
            icon: <HugeiconsIcon icon={GlobeIcon} strokeWidth={2} />,
            count: (
              <NetworkMark
                client={entry.client}
                machines={nodes.map((n) => ({ reached: n.entry.state === "connected" }))}
              />
            ),
            // The pages under it: pairing a device and the relays.
            current:
              route.kind === "relays" ||
              (route.kind === "devices" && (!page || page === "pair" || page === "temporary")),
            href: href({ kind: "devices" }),
          },
        ],
      },
    ];
  } else {
    const model = models.get(selected);
    const { providers, owners } = networkProviders(
      [...models].map(([key, m]) => [key, m.providers]),
      selected,
    );
    const limits = networkLimits(
      model?.limits ?? noPlanLimits,
      [...models].flatMap(([key, m]) => (key === selected ? [] : [m.limits])),
    );
    const places = providerPlaces(
      providers,
      catalogPresets(catalog, everyone, providers),
      nodes.map((n) => ({
        key: n.entry.key,
        ...(n.entry.key === entryKey ? {} : { route: n.entry.key }),
        name: n.entry.name,
        ...(n.entry.os ? { os: n.entry.os } : {}),
        agents: models.get(n.entry.key)?.agents ?? [],
      })),
    );
    const shown = route.kind === "providers" ? route.selection : undefined;
    const machines = nodes.map((n) => n.entry);
    const row = (p: ProviderPlace) => {
      const to = placeRoute(p, selected === entryKey ? undefined : selected);
      const off = p.node && ownOffCount(p.node);
      return {
        id: placeKey(p),
        label: providerLabel(p.name, !!p.node, masked),
        icon: p.node ? (
          <NodeIcon os={p.node.os} />
        ) : p.preset?.agent ? (
          agentIcon(p.preset.agent)
        ) : (
          <ProviderIcon id={p.preset?.id} />
        ),
        ...(p.node && off
          ? { count: ownOffLabel(p.node) }
          : p.provider && tightestWindow(accountLimits(limits, p.provider))
            ? {
                count: (
                  <LimitPercentage window={tightestWindow(accountLimits(limits, p.provider))!} />
                ),
              }
            : p.provider && owners.has(p.provider.id)
              ? { count: providerReach(ownerName(machines, owners, p.provider.id), masked) }
              : !masked && p.provider?.keyHint
                ? { count: <span className="font-mono">{p.provider.keyHint}</span> }
                : {}),
        current:
          shown !== undefined &&
          href({ kind: "providers", selection: shown, ...there(selected) }) === href(to),
        href: href(to),
      };
    };
    const consoleSections: AppAreaSection[] = adminUI?.available
      ? [
          {
            id: "console",
            items: [
              {
                id: "console",
                label: t("providers.console"),
                icon: <HugeiconsIcon icon={SlidersHorizontalIcon} strokeWidth={2} aria-hidden />,
                ...(adminUI.pluginId ? { count: adminUI.pluginId } : {}),
                current: shown !== undefined && "console" in shown,
                href: href({ kind: "providers", selection: { console: true } }),
              },
            ],
          },
        ]
      : [];
    sections = [
      ...consoleSections,
      ...placeSections(places).map((s) => ({
        id: s.id,
        label: s.title,
        items: s.places.map(row),
      })),
    ];
  }
  return (
    <AgentAppAreaSidebar
      header={header}
      sections={sections}
      onSearch={onSearch}
      onNewConversation={onNewConversation}
      labels={labels}
    />
  );
}
