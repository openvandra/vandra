import type { Agent } from "@vandra/app";
import {
  AgentAppProjectSection,
  Button,
  FieldError,
  Icon,
  Input,
  Item,
  ItemContent,
  ItemGroup,
  ItemMeta,
  ItemTitle,
  Switch,
  Text,
} from "agentui/native";
import { signal, View } from "nsh";
import {
  type Chosen,
  type Listed,
  listedModels,
  matching,
  maxChosen,
  toggled,
} from "../../../web/src/sessions/providerModels.ts";
import { agentNames, agentsOf } from "../shared/providers.ts";
import { sharedText } from "./messages.ts";

export function ProviderModels(props: {
  dialects: string[];
  agents?: Agent[];
  listed?: Listed;
  chosen: Chosen;
  errors?: Readonly<Record<string, string>>;
  loading?: boolean;
  onFetch?: () => void;
  onChange: (chosen: Chosen) => void;
}) {
  const filter = signal("");
  const typed = signal("");
  const all = () => listedModels(props.listed, props.chosen, props.dialects);
  const models = () => matching(all(), filter());
  const named = (d: string) => agentNames(agentsOf(d, props.agents ?? [])) || d;
  const summary = () =>
    props.dialects.every((d) => !props.chosen[d]?.length)
      ? sharedText("providers.allModels").replace("{n}", String(all().length))
      : props.dialects
          .map(
            (d) =>
              `${props.dialects.length > 1 ? `${named(d)} ` : ""}${props.chosen[d]?.length ?? 0}/${maxChosen}`,
          )
          .join(" · ");
  const add = () => {
    const id = typed().trim();
    if (!id) return;
    let next = props.chosen;
    for (const dialect of props.dialects)
      if (!(next[dialect] ?? []).includes(id)) next = toggled(next, dialect, id);
    props.onChange(next);
    typed.set("");
  };
  return (
    <AgentAppProjectSection
      title={sharedText("providers.models")}
      description={summary()}
      action={
        <Button
          variant="ghost"
          size="sm"
          disabled={!props.onFetch || props.loading}
          onPress={props.onFetch}
        >
          <Icon name="Refresh" />
          {sharedText("providers.fetchModels")}
        </Button>
      }
    >
      <View class="gap-2">
        <Each of={Object.entries(props.errors ?? {})}>
          {(error) => <FieldError>{`${error()[0]}: ${error()[1]}`}</FieldError>}
        </Each>
        <If when={all().length > 10}>
          <Input
            value={filter()}
            onValueChange={(event) => filter.set(event.value)}
            placeholder={sharedText("providers.filterModels")}
          />
        </If>
        <ItemGroup>
          <Each of={models().slice(0, 60)} key={(model) => model.id}>
            {(model) => (
              <Item size="compact">
                <ItemContent>
                  <ItemTitle>
                    <Text mono>{model().id}</Text>
                  </ItemTitle>
                </ItemContent>
                <Each of={model().dialects}>
                  {(dialect) => (
                    <ItemMeta>
                      <View class="flex-row items-center gap-2">
                        <Text size="xs" tone="muted">
                          {named(dialect())}
                        </Text>
                        <Switch
                          accessibilityLabel={`${model().id} · ${dialect()}`}
                          checked={(props.chosen[dialect()] ?? []).includes(model().id)}
                          onCheckedChange={() =>
                            props.onChange(toggled(props.chosen, dialect(), model().id))
                          }
                        />
                      </View>
                    </ItemMeta>
                  )}
                </Each>
              </Item>
            )}
          </Each>
        </ItemGroup>
        <Input
          testID="provider-add-model"
          class="w-full"
          value={typed()}
          onValueChange={(event) => typed.set(event.value)}
          onSubmit={add}
          onBlur={add}
          disabled={
            !props.dialects.length ||
            props.dialects.every((d) => (props.chosen[d]?.length ?? 0) >= maxChosen)
          }
          placeholder={sharedText("providers.addModel")}
        />
      </View>
    </AgentAppProjectSection>
  );
}
