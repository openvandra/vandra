import { Uncertain } from "@openvandra/keywire/state";
import type { Password } from "@vandra/app";
import { AgentAppPage, Button, Field, FieldError, Input, Text } from "agentui/native";
import { cleanup, signal, View } from "nsh";
import { sharedText } from "./messages.ts";

export function PasswordPage(props: {
  password?: Password;
  pending?: boolean;
  saving?: boolean;
  clearing?: boolean;
  error?: string;
  onChange?: (password: string) => Promise<void>;
}) {
  return (
    <AgentAppPage
      title={sharedText("password.title")}
      description={
        props.password
          ? sharedText(props.password.enabled ? "password.on" : "password.off")
          : undefined
      }
    >
      <PasswordForm {...props} />
    </AgentAppPage>
  );
}

export function PasswordForm(props: {
  password?: Password;
  pending?: boolean;
  saving?: boolean;
  clearing?: boolean;
  error?: string;
  onChange?: (password: string) => Promise<void>;
}) {
  const typed = signal("");
  const busy = signal(false);
  const blocked = () => busy() || !!props.saving || !!props.clearing || !!props.pending;
  const error = signal("");
  let editVersion = 0;
  let disposed = false;
  cleanup(() => {
    disposed = true;
    typed.set("");
  });
  const save = async (value: string, kind: "save" | "clear") => {
    if (!props.onChange || blocked() || (kind === "save" && !value)) return;
    if (value) {
      const length = new TextEncoder().encode(value).length;
      if (length < 8 || length > 128) {
        error.set(sharedText(length < 8 ? "password.short" : "password.long"));
        return;
      }
    }
    const submittedVersion = editVersion;
    error.set("");
    busy.set(true);
    try {
      await props.onChange(value);
      if (!disposed && editVersion === submittedVersion) typed.set("");
    } catch (cause) {
      if (!disposed && !(cause instanceof Uncertain))
        error.set(cause instanceof Error ? cause.message : String(cause));
    } finally {
      if (!disposed) busy.set(false);
    }
  };
  return (
    <If when={props.password} else={<Text tone="muted">{sharedText("session.loading")}</Text>}>
      <View class="w-full max-w-sm gap-3">
        <Field>
          <Input
            type="password"
            testID="network-password"
            accessibilityLabel={sharedText(
              props.password?.enabled ? "password.new" : "password.label",
            )}
            placeholder={sharedText(props.password?.enabled ? "password.new" : "password.label")}
            value={typed()}
            onValueChange={(event) => {
              editVersion++;
              typed.set(event.value.slice(0, 129));
              error.set("");
            }}
            onSubmit={() => void save(typed(), "save")}
          />
          <If when={error() || props.error}>
            <FieldError>{error() || props.error}</FieldError>
          </If>
        </Field>
        <View class="flex-row gap-2">
          <Button
            testID="password-save"
            disabled={!props.onChange || !typed() || blocked()}
            onPress={() => void save(typed(), "save")}
          >
            {sharedText(props.password?.enabled ? "password.change" : "password.turnOn")}
          </Button>
          <If when={props.password?.enabled}>
            <Button
              testID="password-turn-off"
              variant="outline"
              disabled={!props.onChange || blocked()}
              onPress={() => void save("", "clear")}
            >
              {sharedText("password.turnOff")}
            </Button>
          </If>
        </View>
      </View>
    </If>
  );
}
