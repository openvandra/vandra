import { MessageError, Text } from "agentui/native";
import { cleanup, effect, openUrl, signal, View } from "nsh";
import type { NativeClient, Snapshot } from "./client/client.ts";
import type { NetworkPage } from "./client/network-settings.ts";
import { AddMachinePage } from "./views/AddMachinePage.tsx";
import { HttpsPage } from "./views/HttpsPage.tsx";
import { LanPage } from "./views/LanPage.tsx";
import { NetworkNamePage } from "./views/NetworkNamePage.tsx";
import { PairDevicePage } from "./views/PairDevicePage.tsx";
import { PasswordPage } from "./views/PasswordPage.tsx";
import { RelayPage } from "./views/RelayPage.tsx";
import { StopWaiting } from "./views/StopWaiting.tsx";
import { UpdatesPage } from "./views/UpdatesPage.tsx";
import { WriteRecoveryPanel } from "./views/WriteRecovery.tsx";

export function NetworkSettings(props: {
  client: NativeClient;
  state: Snapshot;
  page: NetworkPage;
  offeredRelay?: string;
  onOfferRead?: () => void;
  onBack?: () => void;
}) {
  const manager = props.client.networkSettings;
  const page = () => props.page;
  const held = signal(manager.snapshot);
  const linkError = signal("");
  const openLink = (url: string) => {
    linkError.set("");
    void openUrl(url)
      .then((result) => {
        if (!result.opened) linkError.set("No application could open this link.");
      })
      .catch((cause) => linkError.set(String(cause)));
  };
  const arrived = new Set(props.state.devices.map((device) => device.key));
  const now = signal(Date.now());
  const clock = setInterval(() => now.set(Date.now()), 1000);
  cleanup(() => clearInterval(clock));
  cleanup(manager.watch(held.set));
  let watched = "";
  effect(() => {
    const next = props.state.connected ? page() : "";
    if (next === watched) return;
    watched = next;
    manager.select(next || undefined);
  });
  cleanup(() => manager.select(undefined));
  const run = (promise: Promise<unknown>) => {
    void promise.catch(() => {});
  };
  const connected = () => props.state.connected && !held().syncing;
  const choices = () =>
    held().recoveries?.filter(({ action }) => {
      if (action.startsWith("refresh:")) return page() === "pair" || page() === "add";
      if (action.startsWith("pairing:")) return page() === "pair";
      if (action.startsWith("update:")) return page() === "updates";
      if (action === "rename") return page() === "name";
      return action.split(":")[0] === page();
    });
  const actionBusy = (key: string) =>
    held().pendingActions.has(key) ||
    choices()?.some(
      ({ action }) =>
        action === key || (key.startsWith("refresh:") && action.startsWith("refresh:")),
    );
  return (
    <View class="flex-1 min-h-0">
      <WriteRecoveryPanel actions={choices()} connected={props.state.connected} />
      <StopWaiting actions={held().pendingActions} onStop={(key) => manager.stopWaiting(key)} />
      <If when={props.state.connected && held().syncing && props.state.writes !== "checking"}>
        <Text size="xs" tone="muted">
          Syncing…
        </Text>
      </If>
      <If when={linkError()}>
        <MessageError title={linkError()} />
      </If>
      <If when={page() === "add"}>
        <AddMachinePage
          invite={held().invite}
          relays={held().relays?.states}
          now={now()}
          error={held().error}
          onNewInvite={
            connected() && !actionBusy("refresh:add") ? () => run(manager.refresh()) : undefined
          }
          onOpenUrl={openLink}
        />
      </If>
      <If when={page() === "name"}>
        <NetworkNamePage
          name={props.state.networkName}
          pending={actionBusy("rename")}
          error={held().error}
          onChange={connected() ? (value) => run(manager.rename(value)) : undefined}
        />
      </If>
      <If when={page() === "lan"}>
        <LanPage
          lan={held().lan}
          pending={actionBusy("lan")}
          error={held().error}
          onChange={connected() ? (value) => run(manager.lan(value)) : undefined}
        />
      </If>
      <If when={page() === "https"}>
        <HttpsPage
          https={held().https}
          pending={actionBusy("https")}
          error={held().error}
          onChange={connected() ? (value) => run(manager.https(value)) : undefined}
        />
      </If>
      <If when={page() === "password"}>
        <PasswordPage
          password={held().password}
          saving={actionBusy("password:save")}
          clearing={actionBusy("password:clear")}
          error={held().error}
          onChange={connected() ? (value) => manager.password(value) : undefined}
        />
      </If>
      <If when={page() === "relays"}>
        <RelayPage
          offeredRelay={props.offeredRelay}
          onOfferRead={props.onOfferRead}
          relays={held().relays}
          pending={actionBusy("relays")}
          error={held().error}
          onChange={connected() ? (value) => manager.relays(value) : undefined}
        />
      </If>
      <If when={page() === "pair"}>
        <PairDevicePage
          onBack={props.onBack}
          invite={held().invite}
          now={now()}
          error={held().error}
          arrivals={props.state.devices.filter((device) => !arrived.has(device.key))}
          pairings={held().pairings}
          pairingStates={
            new Map(
              [...held().commands].map(([id, command]) => [
                id,
                {
                  operation: command.operation,
                  pending: command.phase === "pending",
                  uncertain: command.phase === "uncertain",
                  accepted: command.phase === "accepted",
                  error: command.phase === "uncertain" ? undefined : command.error,
                },
              ]),
            )
          }
          onNewCode={
            connected() && !actionBusy("refresh:pair") ? () => run(manager.refresh()) : undefined
          }
          onAnswerPairing={
            connected() ? (id, allow) => run(manager.answerPairing(id, allow)) : undefined
          }
          onStopPairing={(id) => manager.stopPairing(id)}
        />
      </If>
      <If when={page() === "updates"}>
        <UpdatesPage
          nodes={[
            {
              key: props.state.nodeId,
              name: props.state.nodeName,
              update: held().update,
              running: held().running,
              checking: actionBusy("update:check"),
              installing: actionBusy("update:install"),
              togglingAuto: actionBusy("update:auto"),
              error: held().error,
            },
          ]}
          onOpenNotes={openLink}
          onDismissRunning={() => manager.dismissRunning()}
          onCheck={connected() ? () => run(manager.checkUpdate()) : undefined}
          onInstall={connected() ? (_, force) => run(manager.installUpdate(force)) : undefined}
          onAutoCheck={connected() ? (_, enabled) => run(manager.autoUpdate(enabled)) : undefined}
        />
      </If>
    </View>
  );
}
