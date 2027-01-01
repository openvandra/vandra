import { type Agent, type CatalogProvider, type Provider, ProviderKind } from "@vandra/app";
import { agentDisplayName } from "../shared/vendor.ts";

export type ProviderSection = { id: "services" | "compatible" | "accounts"; providers: Provider[] };
export function providerSections(
  providers: readonly Provider[],
  catalog: readonly CatalogProvider[],
): ProviderSection[] {
  const ordered = providers
    .filter((p) => p.kind !== ProviderKind.BRIDGE)
    .toSorted((a, b) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id));
  const ids = new Set(catalog.map((entry) => entry.id));
  const service = (provider: Provider) =>
    provider.kind === ProviderKind.ENDPOINT &&
    provider.target?.target.case === "catalog" &&
    ids.has(provider.target.target.value.provider);
  return [
    { id: "services", providers: ordered.filter(service) },
    {
      id: "compatible",
      providers: ordered.filter(
        (provider) => provider.kind === ProviderKind.ENDPOINT && !service(provider),
      ),
    },
    {
      id: "accounts",
      providers: ordered.filter(
        (provider) =>
          provider.kind === ProviderKind.ACCOUNT || provider.kind === ProviderKind.AGENT_ACCOUNT,
      ),
    },
  ].filter((section) => section.providers.length) as ProviderSection[];
}
export type ProviderPreset = { id: string; name: string; agent?: string };

export function providerPresets(
  providers: readonly Provider[],
  catalog: readonly CatalogProvider[],
  agents: readonly Agent[],
): ProviderPreset[] {
  const used = new Set(
    providers.flatMap((provider) =>
      provider.kind === ProviderKind.ENDPOINT && provider.target?.target.case === "catalog"
        ? [provider.target.target.value.provider]
        : [],
    ),
  );
  return [
    ...catalog
      .filter((entry) => !used.has(entry.id))
      .map((entry) => ({ id: entry.id, name: entry.name || entry.id })),
    { id: "endpoint", name: "" },
    ...agents
      .filter((agent) => agent.agentAccounts)
      .map((agent) => {
        const display = agentDisplayName(agent);
        return {
          id: `account:${agent.id}`,
          name:
            display !== agent.id && !display.includes("·") ? `${display} (${agent.id})` : display,
          agent: agent.id,
        };
      }),
    ...(agents.some((agent) => agent.claudeAccount) ||
    providers.some((provider) => provider.kind === ProviderKind.ACCOUNT)
      ? [{ id: "claude", name: "Claude account" }]
      : []),
  ];
}
