import { type Agent, AgentState } from "@vandra/app";
import {
  AgentAppPage,
  Button,
  Field,
  FieldContent,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  Switch,
} from "agentui/native";
import type { JSX } from "nsh";
import { sharedText, t } from "./messages.ts";

export type OwnConfigurationState = { pending?: boolean; uncertain?: boolean; error?: string };
export function OwnConfigurations(props: {
  nodeName: string;
  bridges?: JSX.Element;
  agents: readonly Agent[];
  states?: ReadonlyMap<string, OwnConfigurationState>;
  onChange?: (agent: string, off: boolean) => void;
  onCheck?: (agent: string) => void;
}) {
  return (
    <AgentAppPage title={sharedText("providers.own")} description={props.nodeName}>
      <FieldGroup>
        <Each
          of={props.agents.filter(
            (agent) => agent.providerDialects.length > 0 || agent.claudeAccount,
          )}
          key={(agent) => agent.id}
        >
          {(agent) => (
            <Field orientation="horizontal">
              <FieldContent>
                <FieldLabel text={agent().name || agent().id} />
                <If
                  when={
                    agent().state === AgentState.SIGNED_OUT ||
                    agent().account?.label ||
                    agent().account?.email
                  }
                >
                  <FieldDescription>
                    {agent().state === AgentState.SIGNED_OUT
                      ? sharedText("providers.ownSignedOut")
                      : [agent().account?.label, agent().account?.email]
                          .filter(Boolean)
                          .join(" · ")}
                  </FieldDescription>
                </If>
                <If when={props.states?.get(agent().id)?.error}>
                  <FieldError>{props.states?.get(agent().id)?.error}</FieldError>
                </If>
                <If when={props.states?.get(agent().id)?.uncertain && props.onCheck}>
                  <Button variant="outline" size="sm" onPress={() => props.onCheck?.(agent().id)}>
                    {t("devices.checkAgain")}
                  </Button>
                </If>
              </FieldContent>
              <Switch
                accessibilityLabel={agent().name || agent().id}
                checked={!agent().ownOff}
                disabled={
                  !props.onChange ||
                  props.states?.get(agent().id)?.pending ||
                  props.states?.get(agent().id)?.uncertain
                }
                onCheckedChange={(event) => props.onChange?.(agent().id, !event.checked)}
              />
            </Field>
          )}
        </Each>
        {props.bridges}
      </FieldGroup>
    </AgentAppPage>
  );
}
