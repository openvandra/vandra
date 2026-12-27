import { Button, Field, FieldDescription, FieldError, FieldLabel, Text } from "agentui/native";
import { cleanup, signal, View } from "nsh";
import type { NativeBridges } from "./client/bridges.ts";
import { type BridgeSource, BridgeSourcePicker } from "./views/BridgeSourcePicker.tsx";

export function BridgeAccounts(props: { client: NativeBridges; connected: boolean }) {
  const state = signal(props.client.snapshot);
  const selected = signal<BridgeSource | undefined>(undefined);
  const localError = signal("");
  cleanup(props.client.watch(state.set));
  const blocked = () =>
    !props.connected || state().phase === "pending" || state().phase === "uncertain";
  const run = (action: () => Promise<void>) => {
    localError.set("");
    void action().catch((cause) => localError.set(String(cause)));
  };
  return (
    <Field>
      <FieldLabel text="Accounts on your Nodes" />
      <FieldDescription>
        Use an agent’s own sign-in or configured provider through its Node. Credentials stay on that
        Node.
      </FieldDescription>
      <Button
        variant="outline"
        disabled={blocked() || state().loading}
        onPress={() => run(() => props.client.load())}
      >
        {state().loading ? "Loading accounts…" : "Find accounts"}
      </Button>
      <If when={state().machines.length}>
        <BridgeSourcePicker
          machines={state().machines}
          value={selected()}
          disabled={blocked()}
          onChange={selected.set}
        />
        <Button
          disabled={blocked() || !selected()}
          onPress={() => run(() => props.client.open(selected()!))}
        >
          Use account
        </Button>
      </If>
      <If when={state().phase === "uncertain"}>
        <View class="gap-2">
          <Text>Outcome unknown. Check before choosing another account.</Text>
          <Button
            variant="outline"
            disabled={!props.connected}
            onPress={() => run(() => props.client.check())}
          >
            Check bridge outcome
          </Button>
        </View>
      </If>
      <If when={state().phase === "ready"}>
        <Text tone="muted">Account available in the conversation model picker.</Text>
      </If>
      <If when={localError() || state().error}>
        <FieldError>{localError() || state().error}</FieldError>
      </If>
    </Field>
  );
}
