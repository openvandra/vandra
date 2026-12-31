import {
  type Agent,
  AgentState,
  type CatalogProvider,
  type Provider,
  ProviderKind,
} from "@vandra/app";
import {
  AgentAppPage,
  AgentAppProjectSection,
  Item,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMeta,
  ItemTitle,
  Text,
} from "agentui/native";
import { accountLimits, type PlanLimits, tightestWindow } from "../shared/planLimits.ts";
import { agentNames, providerAddress, usersOf } from "../shared/providers.ts";
import { sharedText, t } from "./messages.ts";
import { LimitPercentage } from "./PlanLimits.tsx";
import { providerPresets, providerSections } from "./providerSections.ts";

function modelCount(provider: Provider): number {
  return provider.kind === ProviderKind.AGENT_ACCOUNT
    ? provider.accountModels.filter((model) => model.id !== "").length
    : new Set(Object.values(provider.models).flatMap((model) => model.ids)).size;
}

export function ProvidersPage(props: {
  providers: readonly Provider[];
  agents?: readonly Agent[];
  catalog?: readonly CatalogProvider[];
  limits?: PlanLimits;
  nodeName?: string;
  onSelect: (id: string) => void;
  onAdd?: () => void;
  onAddPreset?: (id: string, agent?: string) => void;
  onOwnConfiguration?: () => void;
}) {
  const localReach = () =>
    props.nodeName
      ? sharedText("providers.onlyOn").replace("{node}", props.nodeName)
      : t("account.localOnly");
  const description = (provider: Provider) => {
    if (provider.kind === ProviderKind.AGENT_ACCOUNT) {
      const owners = agentNames(usersOf(provider, [...(props.agents ?? [])]));
      const status =
        provider.state === AgentState.SIGNED_OUT
          ? t("account.signedOutHint")
          : providerAddress(provider);
      return [localReach(), owners, status].filter(Boolean).join(" · ");
    }
    return provider.dialects.join(", ");
  };
  const limitWindow = (provider: Provider) =>
    props.limits ? tightestWindow(accountLimits(props.limits, provider)) : undefined;
  return (
    <AgentAppPage title={sharedText("providers.title")}>
      <Each
        of={providerSections(props.providers, props.catalog ?? [])}
        key={(section) => section.id}
      >
        {(section) => (
          <AgentAppProjectSection title={sharedText(`providers.${section().id}`)}>
            <ItemGroup>
              <Each of={section().providers} key={(provider) => provider.id}>
                {(provider) => (
                  <Item pressable size="compact" onPress={() => props.onSelect(provider().id)}>
                    <ItemContent>
                      <ItemTitle text={provider().name || provider().id} />
                      <If when={description(provider())}>
                        <ItemDescription>{description(provider())}</ItemDescription>
                      </If>
                    </ItemContent>
                    <ItemMeta>
                      <If
                        when={
                          provider().kind === ProviderKind.AGENT_ACCOUNT &&
                          provider().state === AgentState.SIGNED_OUT
                        }
                        else={
                          <If
                            when={limitWindow(provider())}
                            else={
                              <Text size="xs" tone="muted">
                                {provider().keyHint}
                              </Text>
                            }
                          >
                            <LimitPercentage window={limitWindow(provider())!} />
                          </If>
                        }
                      >
                        <Text size="xs" tone="warning">
                          {t("account.signedOutBadge")}
                        </Text>
                      </If>
                    </ItemMeta>
                    <ItemMeta>
                      <Text size="xs" tone="muted">
                        {sharedText("providers.models.count").replace(
                          "{n}",
                          String(modelCount(provider())),
                        )}
                      </Text>
                    </ItemMeta>
                  </Item>
                )}
              </Each>
            </ItemGroup>
          </AgentAppProjectSection>
        )}
      </Each>
      <If when={props.onOwnConfiguration}>
        <AgentAppProjectSection title={sharedText("providers.own")}>
          <ItemGroup>
            <Item
              pressable={!!props.onOwnConfiguration}
              size="compact"
              onPress={props.onOwnConfiguration}
            >
              <ItemContent>
                <ItemTitle text={sharedText("providers.own")} />
              </ItemContent>
            </Item>
          </ItemGroup>
        </AgentAppProjectSection>
      </If>
      <If when={props.onAddPreset || props.onAdd}>
        <AgentAppProjectSection title={sharedText("providers.add")}>
          <ItemGroup>
            <Each
              of={providerPresets(props.providers, props.catalog ?? [], props.agents ?? [])}
              key={(preset) => preset.id}
            >
              {(preset) => (
                <Item
                  pressable
                  size="compact"
                  onPress={() =>
                    props.onAddPreset
                      ? props.onAddPreset(preset().id, preset().agent)
                      : props.onAdd?.()
                  }
                >
                  <ItemContent>
                    <ItemTitle
                      text={
                        preset().agent
                          ? sharedText("providers.agentAccountName").replace(
                              "{agent}",
                              preset().name,
                            )
                          : preset().id === "endpoint"
                            ? sharedText("providers.endpointName")
                            : preset().name
                      }
                    />
                  </ItemContent>
                </Item>
              )}
            </Each>
          </ItemGroup>
        </AgentAppProjectSection>
      </If>
    </AgentAppPage>
  );
}
