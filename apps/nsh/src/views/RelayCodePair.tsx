import { normalizeReach } from "@openvandra/keywire/discovery";
import { Button, Field, FieldError, FieldLabel, Input, Text } from "agentui/native";
import { cleanup, signal, View } from "nsh";
import { sharedText } from "./messages.ts";

/** The shell resolves the code at its selected relay and owns the pairing state. */
export function RelayCodePair(props: {
  relay?: string;
  pending?: boolean;
  passwordRequired?: boolean;
  error?: string;
  onResolve: (code: string) => void;
  onPair: (password: string) => void;
  onBack?: () => void;
}) {
  const code = signal("");
  const password = signal("");
  const invalid = signal(false);
  cleanup(() => password.set(""));
  const resolve = () => {
    if (props.pending) return;
    const normalized = normalizeReach(code());
    if (!normalized || !props.relay) {
      invalid.set(true);
      return;
    }
    password.set("");
    props.onResolve(normalized);
  };
  const pair = () => {
    if (props.pending || !password() || new TextEncoder().encode(password()).length > 128) return;
    const value = password();
    password.set("");
    props.onPair(value);
  };
  return (
    <View class="gap-4">
      <If when={!props.passwordRequired}>
        <Field>
          <FieldLabel text={sharedText("pair.code")} />
          <Input
            testID="relay-code"
            accessibilityLabel={sharedText("pair.code")}
            value={code()}
            disabled={props.pending}
            onValueChange={(event) => {
              code.set(event.value.slice(0, 64));
              invalid.set(false);
              password.set("");
            }}
            onSubmit={resolve}
          />
          <If when={invalid()}>
            <FieldError>{sharedText(props.relay ? "pair.bad" : "pair.noRelay")}</FieldError>
          </If>
        </Field>
      </If>
      <If when={props.relay}>
        <Text class="self-stretch text-center" size="sm" tone="muted">
          {sharedText("pair.relay").replace("{host}", props.relay ?? "")}
        </Text>
      </If>
      <If when={props.passwordRequired}>
        <Field>
          <FieldLabel text={sharedText("password.label")} />
          <Input
            type="password"
            testID="relay-password"
            accessibilityLabel={sharedText("password.label")}
            value={password()}
            disabled={props.pending}
            onValueChange={(event) => password.set(event.value.slice(0, 129))}
            onSubmit={pair}
          />
          <If when={new TextEncoder().encode(password()).length > 128}>
            <FieldError>{sharedText("password.long")}</FieldError>
          </If>
        </Field>
      </If>
      <If when={props.error}>
        <Text class="self-stretch text-center" size="sm" tone="destructive">
          {props.error}
        </Text>
      </If>
      <Button
        testID="relay-connect"
        disabled={
          props.pending ||
          (props.passwordRequired
            ? !password() || new TextEncoder().encode(password()).length > 128
            : !code().trim())
        }
        onPress={props.passwordRequired ? pair : resolve}
      >
        {sharedText("pair.connect")}
      </Button>
      <If when={props.passwordRequired && props.onBack}>
        <Button
          variant="outline"
          onPress={() => {
            password.set("");
            props.onBack?.();
          }}
        >
          {sharedText("password.back")}
        </Button>
      </If>
    </View>
  );
}
