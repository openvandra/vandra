import { Button, Field, FieldLabel, Input } from "agentui/native";
import { cleanup, effect, signal, View } from "nsh";
import type { NativeClient } from "./client/client.ts";
import { PasswordRequired } from "./client/pair-address.ts";
import { sharedText } from "./views/messages.ts";
import { RelayCodePair } from "./views/RelayCodePair.tsx";

// RelayPairing is the relay-code form; the page shows it when asked for.
export function RelayPairing(props: {
  client: NativeClient;
  disabled: boolean;
  expanded: boolean;
}) {
  const relay = signal("");
  const code = signal("");
  const pending = signal(false);
  const passwordRequired = signal(false);
  const error = signal("");
  let lookup: AbortController | undefined;
  const cancel = () => {
    lookup?.abort();
    lookup = undefined;
    pending.set(false);
  };
  cleanup(cancel);
  effect(() => {
    if (!props.expanded && pending()) cancel();
  });
  const pair = async (password?: string) => {
    if (pending() || props.disabled) return;
    const controller = new AbortController();
    lookup = controller;
    pending.set(true);
    error.set("");
    try {
      await props.client.pairRelayCode(relay(), code(), password, controller.signal);
    } catch (cause) {
      if (controller.signal.aborted) return;
      if (cause instanceof PasswordRequired) passwordRequired.set(true);
      else error.set(String(cause));
    } finally {
      if (lookup === controller) {
        lookup = undefined;
        pending.set(false);
      }
    }
  };
  return (
    <View class="gap-4">
      <If when={props.expanded}>
        <Field>
          <FieldLabel text="Relay address" />
          <Input
            testID="pair-relay"
            value={relay()}
            placeholder="wss://relay.example"
            disabled={props.disabled}
            onValueChange={(event) => {
              relay.set(event.value.slice(0, 2048));
              passwordRequired.set(false);
              error.set("");
            }}
          />
        </Field>
        <RelayCodePair
          relay={relay()}
          pending={pending() || props.disabled}
          passwordRequired={passwordRequired()}
          error={error()}
          onResolve={(value) => {
            code.set(value);
            void pair();
          }}
          onPair={(password) => void pair(password)}
          onBack={() => {
            cancel();
            passwordRequired.set(false);
          }}
        />
        <If when={pending()}>
          <Button testID="relay-cancel" variant="ghost" onPress={cancel}>
            {sharedText("dialog.cancel")}
          </Button>
        </If>
      </If>
    </View>
  );
}
