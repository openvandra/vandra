import { Uncertain } from "@openvandra/keywire/state";
import { AgentRequest, Button, MessageError } from "agentui/native";
import { cleanup, effect, signal, View } from "nsh";
import type { NativeClient, Snapshot } from "./client/client.ts";
import type { RecoveryAction } from "./client/session-actions.ts";
import { t } from "./views/messages.ts";

export function SessionRecovery(props: { client: NativeClient; snapshot: Snapshot }) {
  const error = signal<{ message: string; uncertain: boolean } | undefined>(undefined);
  const session = () => props.snapshot.sessions.find((s) => s.id === props.snapshot.selected);
  const accepted = signal<undefined | { id: string; action: RecoveryAction; at?: bigint }>(
    undefined,
  );
  effect(() => {
    const held = accepted();
    if (
      held &&
      (session()?.id !== held.id ||
        (held.action === "take-over" ? !session()?.elsewhere : session()?.retry?.atMs !== held.at))
    )
      accepted.set(undefined);
  });
  const scope = ({ networkId, nodeId, selected }: Snapshot) =>
    JSON.stringify([networkId, nodeId, selected]);
  let lastSession = scope(props.snapshot);
  let revision = 0;
  effect(() => {
    const next = scope(props.snapshot);
    if (next !== lastSession) {
      lastSession = next;
      revision++;
      accepted.set(undefined);
      error.set(undefined);
    }
  });
  cleanup(() => {
    revision++;
  });
  const command = () => props.snapshot.sessionCommands.get(props.snapshot.selected);
  const recoveryPhase = () => {
    const byOp = props.snapshot.sessionCommandActions?.get(props.snapshot.selected);
    if (byOp) {
      for (const op of ["take-over", "retry", "cancel-retry"] as const) {
        const phase = byOp.get(op)?.phase;
        if (phase === "pending" || phase === "uncertain") return phase;
      }
      return undefined;
    }
    const collapsed = command();
    return collapsed && ["take-over", "retry", "cancel-retry"].includes(collapsed.operation)
      ? collapsed.phase
      : undefined;
  };
  const blocked = () =>
    !props.snapshot.connected ||
    ["pending", "uncertain"].includes(recoveryPhase() ?? "") ||
    !!accepted();
  const run = (action?: RecoveryAction) => {
    const started = revision;
    const current = () => started === revision && scope(props.client.snapshot) === lastSession;
    if (!current()) return;
    error.set(undefined);
    const id = props.snapshot.selected;
    const at = session()?.retry?.atMs;
    const work = action
      ? props.client.recoverSession(action)
      : props.client.checkSessionCommand(id);
    void work
      .then(() => {
        if (action && current()) accepted.set({ id, action, at });
      })
      .catch((cause) => {
        if (!current()) return;
        const uncertain = cause instanceof Uncertain;
        if (uncertain && props.client.snapshot.sessionCommands.get(id)?.phase === "uncertain")
          return;
        error.set({ uncertain, message: String(cause) });
      });
  };
  return (
    <View class="gap-2">
      <If when={session()?.elsewhere}>
        <AgentRequest
          title={
            session()?.elsewhere?.terminal ? "Running in a terminal" : "Running in another app"
          }
          description="Take over this conversation to continue it in Vandra."
          actions={[{ label: "Take over", disabled: blocked() }]}
          onAction={() => run("take-over")}
        />
      </If>
      <If when={session()?.retry}>
        <MessageError
          title="The turn failed"
          description={session()?.retry?.why}
          retry={{
            at: Number(session()?.retry?.atMs),
            attempt: session()?.retry?.attempt,
            attempts: session()?.retry?.of,
          }}
          action={
            <View class="flex-row gap-2">
              <Button variant="outline" disabled={blocked()} onPress={() => run("retry")}>
                Retry now
              </Button>
              <Button variant="outline" disabled={blocked()} onPress={() => run("cancel-retry")}>
                Cancel retry
              </Button>
            </View>
          }
        />
      </If>
      <If when={command()?.phase === "uncertain"}>
        <MessageError
          title="Outcome unknown"
          status="unknown"
          action={
            <View class="flex-row gap-2">
              <Button disabled={!props.snapshot.connected} onPress={() => run()}>
                Check again
              </Button>
              <Button
                variant="ghost"
                onPress={() => {
                  props.client.abandonSessionCommand(props.snapshot.selected);
                  error.set(undefined);
                }}
              >
                Dismiss
              </Button>
            </View>
          }
        />
      </If>
      <If when={error()}>
        <MessageError
          title={error()?.uncertain ? t("devices.uncertain") : "Could not complete action"}
          status={error()?.uncertain ? "unknown" : undefined}
          description={error()?.message}
        />
      </If>
    </View>
  );
}
