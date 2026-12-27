import { AgentAppPage, Text } from "agentui/native";
import { cleanup, effect, signal } from "nsh";
import type { NativeClient } from "./client/client.ts";
import { ExitSettings } from "./views/ExitSettings.tsx";
import { LendingSettings } from "./views/LendingSettings.tsx";
import { StopWaiting } from "./views/StopWaiting.tsx";

export function ExitManagement(props: {
  client: NativeClient;
  connected: boolean;
  mode: "exits" | "lending";
}) {
  const manager = props.client.exits;
  const held = signal(manager.snapshot);
  const now = signal(Date.now());
  const timer = setInterval(() => now.set(Date.now()), 1000);
  cleanup(() => clearInterval(timer));
  cleanup(manager.watch(held.set));
  effect(() => manager.select(props.connected ? props.mode : undefined));
  cleanup(() => manager.select(undefined));
  const available = () => props.connected && !held().syncing;
  return (
    <>
      <StopWaiting actions={held().pendingActions} onStop={(key) => manager.stopWaiting(key)} />
      <If when={props.connected && held().syncing}>
        <Text size="xs" tone="muted">
          Syncing…
        </Text>
      </If>
      <If
        when={props.mode === "exits"}
        else={
          <LendingSettings
            participation={held().participation}
            grants={held().grants}
            engines={held().engines}
            now={now()}
            pending={held().pending}
            pendingActions={held().pendingActions}
            connected={available()}
            recoveries={held().recoveries?.filter(({ action }) => action.startsWith("lending:"))}
            error={held().recoveries?.length ? undefined : held().error}
            onParticipation={available() ? (off) => manager.participation(off) : undefined}
            onCreateOffer={
              available()
                ? (entries, expiresMs, label) => manager.offer(entries, expiresMs, label)
                : undefined
            }
            onRevoke={available() ? (id) => manager.revoke(id) : undefined}
          />
        }
      >
        <AgentAppPage title="Exits">
          <ExitSettings
            exits={held().exits}
            statuses={held().statuses}
            pending={held().pending}
            pendingActions={held().pendingActions}
            connected={available()}
            recoveries={held().recoveries?.filter(({ action }) => action.startsWith("exit:"))}
            error={held().recoveries?.length ? undefined : held().error}
            onAdd={available() ? (code, addresses) => manager.add(code, addresses) : undefined}
            onRemove={available() ? (id) => manager.remove(id) : undefined}
          />
        </AgentAppPage>
      </If>
    </>
  );
}
