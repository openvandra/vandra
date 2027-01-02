import { SlidersHorizontalIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { type Agent, type Provider, ProviderKind } from "@vandra/app";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import {
  Item,
  ItemContent,
  ItemGroup,
  ItemLink,
  ItemMedia,
  ItemMeta,
  ItemTitle,
} from "@/components/ui/item";
import { useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";
import { agentIcon } from "./agentIcon.tsx";
import { LimitPercentage } from "./PlanLimits.tsx";
import { accountLimits, type PlanLimits, tightestWindow } from "./planLimits.ts";
import { presetAccess } from "./providerCatalog.ts";
import {
  ownOffCount,
  ownOffLabel,
  type ProviderPlace,
  type ProviderPlaces,
  placeKey,
  placeRoute,
  placeSections,
} from "./providerPlaces.ts";
import { agentNames, providerAddress, providerLabel, providerReach, usersOf } from "./providers.ts";
import { type Route, routeHref } from "./route.ts";
import { ProviderIcon } from "./VendorIcon.tsx";

type Props = {
  agents: Agent[];
  limits: PlanLimits;
  places: ProviderPlaces;
  route: Extract<Route, { kind: "providers" }>;
  // ownerName names the machine a provider is kept on alone.
  ownerName: (id: string) => string | undefined;
  consolePluginId?: string;
};

// phoneColumns are a row's on a page of its own, after its name: the
// agents that use it, its key, and its models.
const phoneColumns = 4;

export function ProviderNav({ agents, limits, places, route, ownerName, consolePluginId }: Props) {
  const consoleHref = routeHref({ kind: "providers", selection: { console: true } });
  const consoleSelected = route.selection !== undefined && "console" in route.selection;
  return (
    <nav aria-label={t("providers.title")} className="flex flex-1 shrink-0 flex-col gap-8">
      {consolePluginId !== undefined && (
        <AgentAppProjectSection title={t("providers.console")}>
          <ItemGroup columns={phoneColumns}>
            <Item role="listitem" size="compact" data-active={consoleSelected || undefined}>
              <ItemMedia variant="icon">
                <HugeiconsIcon icon={SlidersHorizontalIcon} strokeWidth={2} aria-hidden />
              </ItemMedia>
              <ItemContent className="min-w-0">
                <ItemTitle>
                  <ItemLink
                    href={consoleHref}
                    aria-label={t("providers.console")}
                    aria-current={consoleSelected ? "page" : undefined}
                  >
                    {t("providers.console")}
                  </ItemLink>
                </ItemTitle>
              </ItemContent>
              <ItemMeta align="start" className="font-mono">
                {consolePluginId}
              </ItemMeta>
            </Item>
          </ItemGroup>
        </AgentAppProjectSection>
      )}
      {placeSections(places).map((section) => (
        <AgentAppProjectSection key={section.id} title={section.title}>
          <ItemGroup columns={phoneColumns}>
            {section.places.map((place) => (
              <ProviderLink
                key={placeKey(place)}
                {...{ agents, limits, route, place, ownerName }}
              />
            ))}
          </ItemGroup>
        </AgentAppProjectSection>
      ))}
    </nav>
  );
}

const modelCount = (p: Provider) =>
  p.kind === ProviderKind.AGENT_ACCOUNT
    ? p.accountModels.filter((m) => m.id !== "").length
    : new Set(Object.values(p.models).flatMap((m) => m.ids)).size;

function ProviderLink({
  agents,
  limits,
  route,
  place,
  ownerName,
}: Pick<Props, "agents" | "limits" | "route" | "ownerName"> & { place: ProviderPlace }) {
  const href = routeHref(placeRoute(place, route.node));
  const selected = href === routeHref(route);
  const { provider, preset } = place;
  const about = provider ?? (preset && presetAccess(preset));
  const users = about ? usersOf(about, agents) : [];
  const strong = provider || place.node || selected;
  const window = provider && tightestWindow(accountLimits(limits, provider));
  const masked = useMasking();
  const label = providerLabel(place.name, !!place.node, masked);
  const owner = provider && ownerName(provider.id);
  return (
    <Item
      role="listitem"
      size="compact"
      data-active={selected || undefined}
      className={strong ? undefined : "text-muted-foreground"}
    >
      <ItemMedia variant="icon">
        {place.node ? (
          <NodeIcon os={place.node.os} />
        ) : place.preset?.agent ? (
          agentIcon(place.preset.agent)
        ) : (
          <ProviderIcon id={place.preset?.id} />
        )}
      </ItemMedia>
      <ItemContent className="min-w-0">
        <ItemTitle className={strong ? undefined : "font-normal"}>
          <ItemLink href={href} aria-label={label} aria-current={selected ? "page" : undefined}>
            {label}
          </ItemLink>
          {owner !== undefined && (
            <span className="shrink-0 font-normal text-muted-foreground text-xs">
              {providerReach(owner, masked)}
            </span>
          )}
          {about && (
            <span className="truncate font-normal text-muted-foreground text-xs max-sm:hidden">
              {providerLabel(providerAddress(about), false, masked)}
            </span>
          )}
        </ItemTitle>
      </ItemContent>
      <ItemMeta
        align="start"
        className="flex items-center gap-1 max-sm:hidden"
        title={agentNames(users)}
      >
        {users.map((agent) => (
          <span key={agent.id}>{agentIcon(agent.id)}</span>
        ))}
      </ItemMeta>
      <ItemMeta align="start" className="font-mono">
        {!masked && provider?.keyHint}
      </ItemMeta>
      <ItemMeta align="start">{window && <LimitPercentage window={window} />}</ItemMeta>
      <ItemMeta className="max-sm:hidden">
        {place.node
          ? ownOffCount(place.node) > 0 && ownOffLabel(place.node)
          : provider && modelCount(provider) > 0
            ? t("providers.models.count", { n: modelCount(provider) })
            : ""}
      </ItemMeta>
    </Item>
  );
}
