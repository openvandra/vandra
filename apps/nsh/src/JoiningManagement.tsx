import { Text } from "agentui/native";
import { cleanup, effect, signal } from "nsh";
import type { NativeClient } from "./client/client.ts";
import { JoiningSettings } from "./views/JoiningSettings.tsx";
import { StopWaiting } from "./views/StopWaiting.tsx";
import { WriteRecoveryPanel } from "./views/WriteRecovery.tsx";

export function JoiningManagement(props: { client: NativeClient; connected: boolean }) {
  const manager = props.client.networkSettings;
  const held = signal(manager.snapshot);
  cleanup(manager.watch(held.set));
  effect(() => manager.select(props.connected ? "joining" : undefined));
  cleanup(() => manager.select(undefined));
  const available = () => props.connected && !held().syncing;
  return (
    <>
      <If when={props.connected && held().syncing}>
        <Text size="xs" tone="muted">
          Syncing…
        </Text>
      </If>
      <WriteRecoveryPanel
        connected={props.connected}
        actions={held().recoveries?.filter(
          ({ action }) => action.startsWith("joining:") || action.startsWith("password:"),
        )}
      />
      <StopWaiting actions={held().pendingActions} onStop={(key) => manager.stopWaiting(key)} />
      <JoiningSettings
        methods={held().methods}
        password={held().password}
        actions={
          new Set([
            ...held().pendingActions,
            ...(held().recoveries ?? []).map(({ action }) => action),
          ])
        }
        onPasswordChange={available() ? (value) => manager.joiningPassword(value) : undefined}
        onConfigure={
          available()
            ? (id, enabled, values, secrets) =>
                manager.configureJoining(id, enabled, values, secrets)
            : undefined
        }
      />
    </>
  );
}
