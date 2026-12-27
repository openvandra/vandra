import type { Lan } from "@vandra/app";
import {
  AgentAppPage,
  CopyButton,
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  Item,
  ItemActions,
  ItemContent,
  ItemGroup,
  ItemTitle,
  Switch,
  Text,
} from "agentui/native";
import { sharedText } from "./messages.ts";

export function LanPage(props: {
  lan?: Lan;
  pending?: boolean;
  error?: string;
  onChange?: (enabled: boolean) => void;
}) {
  return (
    <AgentAppPage title={sharedText("lan.title")}>
      <If when={props.lan} else={<Text tone="muted">{sharedText("session.loading")}</Text>}>
        <FieldGroup>
          <Field orientation="responsive">
            <FieldLabel text={sharedText("lan.title")} />
            <Switch
              testID="lan-enabled"
              accessibilityLabel={sharedText("lan.title")}
              checked={props.lan?.enabled ?? false}
              disabled={!props.onChange || props.pending || props.lan?.fixed}
              onCheckedChange={(event) => props.onChange?.(event.checked)}
            />
            <If when={props.lan?.fixed}>
              <FieldDescription>{sharedText("lan.fixed")}</FieldDescription>
            </If>
          </Field>
        </FieldGroup>
        <ItemGroup label={sharedText("lan.addresses")}>
          <Each of={props.lan?.urls ?? []}>
            {(url) => (
              <Item size="compact">
                <ItemContent>
                  <ItemTitle text={url()} />
                </ItemContent>
                <ItemActions>
                  <CopyButton
                    value={url()}
                    size="sm"
                    labels={{
                      copy: sharedText("lan.copy"),
                      copied: sharedText("devices.copied"),
                      failed: sharedText("devices.copyFailed"),
                    }}
                  />
                </ItemActions>
              </Item>
            )}
          </Each>
        </ItemGroup>
        <If when={props.lan?.error || props.error}>
          <FieldError>{props.lan?.error || props.error}</FieldError>
        </If>
      </If>
    </AgentAppPage>
  );
}
