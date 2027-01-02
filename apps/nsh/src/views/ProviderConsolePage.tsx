import {
  AgentAppPage,
  AgentAppProjectSection,
  Button,
  FieldError,
  Item,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMeta,
  ItemTitle,
  Text,
} from "agentui/native";
import { openUrl, signal, View } from "nsh";
import { sharedText } from "./messages.ts";

export function ProviderConsolePage(props: {
  pluginId: string;
  canOpen: boolean;
  onOpen: () => Promise<string>;
}) {
  const busy = signal(false);
  const error = signal("");

  async function open() {
    if (busy()) return;
    busy.set(true);
    error.set("");
    try {
      const url = await props.onOpen();
      if (!url) {
        error.set(sharedText("providers.consoleRemoteHint"));
        return;
      }
      const res = await openUrl(url);
      if (!res.opened) {
        error.set(sharedText("providers.signInFailedGeneric"));
      }
    } catch (cause) {
      error.set(cause instanceof Error ? cause.message : String(cause));
    } finally {
      busy.set(false);
    }
  }

  return (
    <AgentAppPage
      title={sharedText("providers.console")}
      description={sharedText("providers.consoleDescription")}
    >
      <AgentAppProjectSection title={sharedText("providers.console")}>
        <ItemGroup>
          <Item size="compact">
            <ItemContent>
              <ItemTitle text={props.pluginId || sharedText("providers.console")} />
              <ItemDescription>{sharedText("providers.consoleDescription")}</ItemDescription>
            </ItemContent>
            <If when={props.pluginId}>
              <ItemMeta>
                <Text size="xs" tone="muted">
                  {props.pluginId}
                </Text>
              </ItemMeta>
            </If>
          </Item>
        </ItemGroup>
        <View class="gap-2">
          <If when={error()}>
            <FieldError>{error()}</FieldError>
          </If>
          <If
            when={props.canOpen}
            else={<Text tone="muted">{sharedText("providers.consoleRemoteHint")}</Text>}
          >
            <Button disabled={busy()} onPress={() => void open()}>
              {sharedText("providers.consoleOpenBrowser")}
            </Button>
          </If>
        </View>
      </AgentAppProjectSection>
    </AgentAppPage>
  );
}
