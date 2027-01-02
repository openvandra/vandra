import { LinkSquare02Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import type { Agent, AppCommands } from "@vandra/app";
import { useEffect, useState } from "react";
import { AgentAppHeader, useAgentAppLayout } from "@/components/agent-app/agent-app";
import { AgentAppPage } from "@/components/agent-app/agent-app-project";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";
import { t } from "../shared/messages.ts";
import { OwnConfigurations } from "./OwnConfiguration.tsx";
import { ProviderForm, type ProviderMachine } from "./ProviderForm.tsx";
import { ProviderNav } from "./ProviderNav.tsx";
import { accountLimits, type PlanLimits } from "./planLimits.ts";
import { catalogPresets, presetOf } from "./providerCatalog.ts";
import { homeOf, type NetworkProviders, ownerName } from "./providerHome.ts";
import { type OwnNode, ownAgents, providerPlaces } from "./providerPlaces.ts";
import { agentNames, spokenDialects, usesProviders } from "./providers.ts";
import { navigate, type Route, routeHref } from "./route.ts";
import { useProviderAdminUI } from "./useProviderAdminUI.ts";
import { useProviderCatalog } from "./useProviderCatalog.ts";

export function ProvidersPage({
  client,
  agents,
  node,
  ownNodes,
  machines,
  network,
  commands,
  route,
  limits,
}: {
  client: Remote;
  agents: Agent[];
  // node is the Node shown, and ownNodes every Node, as their agents' own
  // configurations are listed.
  node: OwnNode;
  ownNodes: OwnNode[];
  // machines are those a provider can be kept on, and network the
  // providers of all of them.
  machines: ProviderMachine[];
  network: NetworkProviders;
  commands: AppCommands;
  route: Extract<Route, { kind: "providers" }>;
  limits: PlanLimits;
}) {
  // The providers are the area's sidebar; on a phone, where it is a sheet,
  // they are a page too, before a provider's.
  const phone = useAgentAppLayout().phone;
  const catalog = useProviderCatalog(client, spokenDialects(agents));
  const adminUI = useProviderAdminUI(!node.route ? client : undefined);
  const { providers, owners } = network;
  const presets = catalogPresets(catalog, agents, providers);
  const places = providerPlaces(providers, presets, ownNodes);
  const listed = [...places.services, ...places.compatible, ...places.accounts];
  const asked = route.selection;
  const consoleOpen = !!(asked && "console" in asked && adminUI?.available);
  const [iframeSrc, setIframeSrc] = useState("");
  const [consoleFailed, setConsoleFailed] = useState(false);
  useEffect(() => {
    if (!consoleOpen || !adminUI?.available) {
      setIframeSrc("");
      setConsoleFailed(false);
      return;
    }
    let live = true;
    setConsoleFailed(false);
    void adminUI
      .claimEntryPath()
      .then((src) => {
        if (!live) return;
        if (src) setIframeSrc(src);
        else setConsoleFailed(true);
      })
      .catch(() => {
        if (live) setConsoleFailed(true);
      });
    return () => {
      live = false;
    };
  }, [consoleOpen, adminUI]);
  const retryConsole = () => {
    if (!adminUI?.available) return;
    setConsoleFailed(false);
    void adminUI
      .claimEntryPath()
      .then((src) => {
        if (src) setIframeSrc(src);
        else setConsoleFailed(true);
      })
      .catch(() => setConsoleFailed(true));
  };
  const openConsoleTab = () => {
    if (!adminUI?.available) return;
    const tab = window.open("about:blank", "_blank");
    if (tab) tab.opener = null;
    void adminUI
      .claimEntryPath()
      .then((src) => {
        const target = src || adminUI.basePath;
        if (tab && !tab.closed) tab.location.assign(target);
        else window.open(target, "_blank", "noopener,noreferrer");
      })
      .catch(() => {
        if (tab && !tab.closed) tab.close();
      });
  };
  const provider =
    asked && "id" in asked ? listed.find((p) => p.provider?.id === asked.id)?.provider : undefined;
  const preset = provider
    ? presetOf(provider, presets)
    : asked && "preset" in asked
      ? presets.find((p) => p.id === asked.preset)
      : undefined;
  // A selection that names nothing shown yet, such as a provider still being
  // saved or one deleted, shows no detail, without choosing another for it.
  const own = asked && "own" in asked && ownAgents(node.agents).length > 0;
  const selection =
    consoleOpen ||
    provider ||
    preset ||
    own ||
    (asked && "preset" in asked && asked.preset === "endpoint")
      ? asked
      : undefined;
  const firstSelection = adminUI?.available
    ? ({ console: true } as const)
    : (listed[0] ?? places.add[0])?.selection;
  useEffect(() => {
    if (!phone && !asked && firstSelection && (node.route || adminUI !== undefined)) {
      navigate({ ...route, selection: firstSelection }, true);
    }
  }, [phone, asked, route, firstSelection, node.route, adminUI]);
  const able = agents.filter(usesProviders);
  const back = { kind: "providers" as const, ...(route.node ? { node: route.node } : {}) };
  if (consoleOpen && adminUI)
    return (
      <>
        <AgentAppHeader
          title={t("providers.console")}
          actions={
            <Button variant="ghost" size="sm" onClick={openConsoleTab}>
              <HugeiconsIcon icon={LinkSquare02Icon} strokeWidth={2} aria-hidden />
              {t("providers.consoleOpen")}
            </Button>
          }
        />
        <div className="flex min-h-0 flex-1 flex-col">
          {iframeSrc ? (
            <iframe
              src={iframeSrc}
              title={t("providers.console")}
              className="min-h-0 w-full flex-1 border-0"
            />
          ) : consoleFailed ? (
            <div className="flex flex-1 flex-col items-center justify-center gap-3">
              <p className="text-muted-foreground text-sm">{t("providers.consoleDescription")}</p>
              <Button variant="outline" size="sm" onClick={retryConsole}>
                {t("providers.consoleOpenBrowser")}
              </Button>
            </div>
          ) : (
            <div className="flex flex-1 items-center justify-center">
              <Spinner />
            </div>
          )}
        </div>
      </>
    );
  if (selection)
    return (
      <>
        <AgentAppHeader />
        <AgentAppPage
          {...(phone ? { back: { href: routeHref(back), label: t("providers.title") } } : {})}
        >
          {own ? (
            <OwnConfigurations client={client} node={node} commands={commands} />
          ) : (
            <ProviderForm
              client={client}
              // Started again on every save of the provider: a form begun on
              // an older copy, such as the cache's, would save its old
              // fields back, sharing again a provider made local.
              key={`${routeHref(route)}@${provider?.updatedMs ?? ""}`}
              agents={agents}
              provider={provider}
              preset={preset}
              catalogs={catalog?.providers ?? []}
              machines={machines}
              selected={node.key}
              home={homeOf(owners, provider?.id)}
              route={route}
              usage={provider && accountLimits(limits, provider)}
              page
            />
          )}
        </AgentAppPage>
      </>
    );
  return (
    <>
      <AgentAppHeader />
      <AgentAppPage
        title={t("providers.title")}
        description={
          <span className="tabular-nums">
            {able.length > 0
              ? `${listed.length === 1 ? t("providers.countOne") : t("providers.count", { n: listed.length })} · ${t("providers.usedBy", { agents: agentNames(able) })}`
              : t("providers.noAgents")}
          </span>
        }
      >
        {phone && (
          <ProviderNav
            agents={agents}
            places={places}
            route={route}
            limits={limits}
            ownerName={(id) => ownerName(machines, owners, id)}
            {...(adminUI?.available ? { consolePluginId: adminUI.pluginId } : {})}
          />
        )}
      </AgentAppPage>
    </>
  );
}
