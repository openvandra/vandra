import type { Agent, CatalogProvider, Provider } from "@vandra/app";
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
import { sharedText } from "./messages.ts";
import { providerPresets, providerSections } from "./providerSections.ts";

export function ProvidersPage(props: {
  providers: readonly Provider[];
  agents?: readonly Agent[];
  catalog?: readonly CatalogProvider[];
  onSelect: (id: string) => void;
  onAdd?: () => void;
  onAddPreset?: (id: string) => void;
  onOwnConfiguration?: () => void;
}) {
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
                      <If when={provider().dialects.length}>
                        <ItemDescription>{provider().dialects.join(", ")}</ItemDescription>
                      </If>
                    </ItemContent>
                    <ItemMeta>
                      <Text size="xs" tone="muted">
                        {provider().keyHint}
                      </Text>
                    </ItemMeta>
                    <ItemMeta>
                      <Text size="xs" tone="muted">
                        {sharedText("providers.models.count").replace(
                          "{n}",
                          String(
                            new Set(Object.values(provider().models).flatMap((model) => model.ids))
                              .size,
                          ),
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
                    props.onAddPreset ? props.onAddPreset(preset().id) : props.onAdd?.()
                  }
                >
                  <ItemContent>
                    <ItemTitle
                      text={
                        preset().id === "endpoint"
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
