import { AgentAppPage, Button, Field, FieldError, FieldLabel, Input } from "agentui/native";
import { signal } from "nsh";
import { sharedText } from "./messages.ts";
import { validateNetworkName } from "./networkName.ts";

export function NetworkNamePage(props: {
  name: string;
  pending?: boolean;
  error?: string;
  onChange?: (name: string) => void;
}) {
  const value = signal(props.name);
  const attempted = signal(false);
  const invalid = () => (attempted() ? validateNetworkName(value()) : undefined);
  const save = () => {
    attempted.set(true);
    if (!validateNetworkName(value()) && props.onChange && !props.pending) props.onChange(value());
  };
  return (
    <AgentAppPage title={sharedText("network.rename")}>
      <Field>
        <FieldLabel text={sharedText("network.name")} />
        <Input
          testID="network-name"
          value={value()}
          onValueChange={(event) => value.set(event.value.slice(0, 65))}
          onSubmit={save}
        />
        <If when={invalid() || props.error}>
          <FieldError>{invalid() ? sharedText(invalid()!) : props.error}</FieldError>
        </If>
      </Field>
      <Button disabled={!props.onChange || props.pending} onPress={save}>
        {sharedText("dialog.save")}
      </Button>
    </AgentAppPage>
  );
}
