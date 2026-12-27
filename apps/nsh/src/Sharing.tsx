import { Uncertain } from "@openvandra/keywire/state";
import { Button, Dialog, DialogHeader, DialogTitle, MessageError, Text } from "agentui/native";
import { cleanup, effect, signal, View } from "nsh";
import type { NativeClient, Snapshot } from "./client/client.ts";
import type { NativeGuest } from "./client/guest.ts";
import { OpenSharedInvite } from "./client/open-shared.ts";
import { hex } from "./client/outbox.ts";
import { Guest } from "./Guest.tsx";
import { GuestInvite } from "./views/GuestInvite.tsx";
import { PasteShare } from "./views/PasteShare.tsx";
import { ShareForm } from "./views/ShareForm.tsx";
import { ShareSelection } from "./views/ShareSelection.tsx";
import { SharingPage, type SharingView } from "./views/SharingPage.tsx";
import { StopWaiting } from "./views/StopWaiting.tsx";
import type { ShareScope } from "./views/shareValidation.ts";
import { WriteRecoveryPanel } from "./views/WriteRecovery.tsx";

export function Sharing(props: {
  client: NativeClient;
  state: Snapshot;
  onSession: (id: string) => void;
  view: SharingView;
  onViewChange: (view: SharingView) => void;
}) {
  const client = props.client;
  const manager = client.sharing;
  const pasting = signal(false);
  const opening = signal<OpenSharedInvite | undefined>(undefined);
  const guest = signal<NativeGuest | undefined>(undefined);
  const joining = signal(false);
  let disposed = false;
  let abort: AbortController | undefined;
  cleanup(() => {
    disposed = true;
    abort?.abort();
  });
  const openShared = (id: string) => {
    const shared = held().shared.find((entry) => hex(entry.id) === id);
    if (!shared) return;
    run(
      props.client.guest(shared).then((next) => {
        if (!disposed) guest.set(next);
      }),
    );
  };
  const redeem = async () => {
    const invite = opening();
    if (!invite || joining()) return;
    joining.set(true);
    abort = new AbortController();
    try {
      await manager.redeem(
        invite.view.id,
        (signal) => client.acceptShare(invite, signal),
        abort.signal,
      );
      if (!disposed) {
        opening.set(undefined);
        pasting.set(false);
        props.onViewChange("with-me");
      }
    } catch (cause) {
      if (!disposed && !(cause instanceof Uncertain)) error.set(String(cause));
    } finally {
      joining.set(false);
    }
  };
  const held = signal(manager.snapshot);
  const page = () => props.view;
  const error = signal("");
  const now = signal(Date.now());
  const clock = setInterval(() => now.set(Date.now()), 1000);
  cleanup(() => clearInterval(clock));
  cleanup(manager.watch(held.set));
  let active = false;
  effect(() => {
    if (active === props.state.connected) return;
    active = props.state.connected;
    manager.select(active);
  });
  cleanup(() => manager.select(false));
  const run = (action: Promise<unknown>) => {
    error.set("");
    void action.catch((cause) => {
      if (!(cause instanceof Uncertain)) error.set(String(cause));
    });
  };
  const available = () => props.state.connected && !held().syncing;
  return (
    <If
      when={guest()}
      else={
        <View class="flex-1 min-h-0">
          <StopWaiting actions={held().pendingActions} onStop={(key) => manager.stopWaiting(key)} />
          <If when={props.state.connected && held().syncing && props.state.writes !== "checking"}>
            <Text size="xs" tone="muted">
              Syncing…
            </Text>
          </If>
          <If when={error() || held().error}>
            <MessageError title="Sharing" description={error() || held().error} />
          </If>
          <WriteRecoveryPanel
            connected={props.state.connected}
            actions={held().recoveries?.filter(({ action }) => !action.startsWith("create:"))}
            onSuccess={(action) => {
              if (!disposed && action === `join:${opening()?.view.id}`) {
                opening.set(undefined);
                pasting.set(false);
                props.onViewChange("with-me");
              }
            }}
          />
          <If when={pasting()}>
            <PasteShare
              pending={joining()}
              onOpen={(value) => {
                error.set("");
                try {
                  opening.set(new OpenSharedInvite(value));
                } catch (cause) {
                  error.set(String(cause));
                }
              }}
            />
            <If when={opening()}>
              <GuestInvite
                grant={opening()?.view.grant}
                pending={
                  joining() ||
                  held().pendingActions?.has(`join:${opening()?.view.id}`) ||
                  held().recoveries?.some(({ action }) => action === `join:${opening()?.view.id}`)
                }
                error={error()}
                onOpen={() => {
                  void redeem();
                }}
              />
            </If>
            <Button
              onPress={() => {
                abort?.abort();
                opening.set(undefined);
                pasting.set(false);
              }}
            >
              Cancel
            </Button>
          </If>
          <SharingPage
            view={page()}
            now={now()}
            busy={!available()}
            pendingActions={
              new Set([
                ...(held().pendingActions ?? []),
                ...(held().recoveries ?? []).map(({ action }) => action),
              ])
            }
            outgoing={held().shares.map((row) => ({ node: props.state.nodeId, row }))}
            incoming={held().shared.map((shared) => ({
              id: hex(shared.id),
              shared,
              nodes: [props.state.nodeId],
              state: "unknown" as const,
            }))}
            reviews={held().reviews.map((row) => ({ node: props.state.nodeId, row }))}
            audit={held().audit.map((row) => ({ node: props.state.nodeId, row }))}
            reviewStates={
              new Map(
                [...held().commands].map(([id, command]) => [
                  `${props.state.nodeId}:${id}`,
                  {
                    pending: command.phase === "pending",
                    uncertain: command.phase === "uncertain",
                    accepted: command.phase === "accepted",
                    error: command.phase === "uncertain" ? undefined : command.error,
                  },
                ]),
              )
            }
            sessionTitle={(node, id) =>
              node === props.state.nodeId
                ? props.state.sessions.find((session) => session.id === id)?.title || ""
                : ""
            }
            onOpenSession={(_, id) => props.onSession(id)}
            onOpenShared={openShared}
            onPasteInvite={available() ? () => pasting.set(true) : undefined}
            onRevoke={available() ? (_, id) => run(manager.revoke(id)) : undefined}
            onRemoveShared={
              available()
                ? (id) => {
                    const row = held().shared.find((row) => hex(row.id) === id);
                    if (row) run(manager.remove(row.id));
                  }
                : undefined
            }
            onReview={available() ? (_, id, allow) => run(manager.answer(id, allow)) : undefined}
          />
        </View>
      }
    >
      <Each of={guest() ? [guest()!] : []} key={(entry) => entry.id}>
        {(entry) => <Guest guest={entry()} onBack={() => guest.set(undefined)} />}
      </Each>
    </If>
  );
}

export function ShareConversation(props: {
  client: NativeClient;
  state: Snapshot;
  onClose: () => void;
}) {
  const session = props.state.selected;
  const title = props.state.sessions.find((entry) => entry.id === session)?.title || "Conversation";
  const manager = props.client.sharing;
  const action = `create:${session}`;
  const current = () => ({
    unconfirmed: manager.unconfirmed(session),
    creating: manager.snapshot.pendingActions?.has(action),
    recoveries: manager.snapshot.recoveries?.filter((item) => item.action === action),
  });
  const held = signal(current());
  cleanup(manager.watch(() => held.set(current())));
  const scope = signal<ShareScope>({ kind: "whole" });
  const selecting = signal(false);
  return (
    <Dialog
      open
      // The messages scroll inside it: only the larger size has a height of its own.
      size={selecting() ? "wide" : "default"}
      onOpenChange={(event) => {
        if (!event.open) {
          manager.stopWaiting(action);
          props.onClose();
        }
      }}
    >
      <DialogHeader>
        <DialogTitle text={`Share ${title}`} />
      </DialogHeader>
      <If
        when={selecting()}
        else={
          <ShareForm
            scope={scope()}
            now={Date.now}
            pending={!props.state.connected}
            unconfirmed={held().unconfirmed}
            creating={held().creating}
            recoveries={held().recoveries}
            onCheck={() => manager.checkCreated(session)}
            onSelectScope={() => selecting.set(true)}
            onCreate={(choice) => manager.create(session, title, props.state.items, choice)}
          />
        }
      >
        <ShareSelection
          items={props.state.items}
          onCancel={() => selecting.set(false)}
          onSelect={(value) => {
            scope.set(value);
            selecting.set(false);
          }}
        />
      </If>
    </Dialog>
  );
}
