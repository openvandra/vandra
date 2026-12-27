import { create, toBinary } from "@bufbuild/protobuf";
import {
  InviteSchema,
  PASSWORD,
  PasswordSchema,
  SHARES,
  ShareLevel,
  ShareSchema,
  ShareState,
} from "@vandra/app";
import { Button } from "agentui/native";
import { cleanup, mount, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { createBlackholeRemote } from "./src/client/blackhole-remote.ts";
import type { NativeClient, Snapshot } from "./src/client/client.ts";
import { NetworkSettingsClient } from "./src/client/network-settings.ts";
import { SharingClient } from "./src/client/sharing.ts";
import { COMMAND_TIMEOUT_MS } from "./src/client/timeout.ts";
import { NetworkSettings } from "./src/NetworkSettings.tsx";
import { NetworkTitle } from "./src/NetworkTitle.tsx";
import { Sharing } from "./src/Sharing.tsx";

mount(() => {
  const scene = signal("");
  void Storage.getItem("scene").then((value) => scene.set(value ?? ""));
  const sharing = new SharingClient();
  const networkSettings = new NetworkSettingsClient();
  const client = { sharing, networkSettings } as NativeClient;
  const state = signal({
    nodeId: "node",
    connected: true,
    devices: [],
    sessions: [],
  } as unknown as Snapshot);
  const share = create(ShareSchema, {
    id: Uint8Array.of(1),
    session: "sample",
    title: "Release notes",
    grantee: Uint8Array.of(2),
    granteeName: "Sam",
    level: ShareLevel.MESSAGE,
    state: ShareState.ACTIVE,
  });
  const bh = createBlackholeRemote({
    collections: {
      [SHARES]: [{ id: "01", data: toBinary(ShareSchema, share) }],
      [PASSWORD]: [
        {
          id: "password",
          data: toBinary(PasswordSchema, create(PasswordSchema, { enabled: true })),
        },
      ],
    },
  });
  const connect = (connected: boolean) => {
    const remote = connected ? bh.remote : undefined;
    sharing.attach(remote, "node");
    networkSettings.attach(remote, "node");
    state.set({ ...state(), connected });
    if (!connected) void Storage.setItem("disconnected", "yes");
    void Storage.setItem("connected", String(connected));
  };
  const adding = () => scene() === "invite-refused" || scene() === "invite-return";
  const returnToNode = () => {
    networkSettings.attach(createBlackholeRemote().remote, "other");
    networkSettings.attach(bh.remote, "node");
    void Storage.setItem("returned", "true");
  };
  cleanup(
    networkSettings.watch((snapshot) => {
      if (adding() && !snapshot.pending && (snapshot.invite || snapshot.error)) {
        void Storage.setItem("initial", snapshot.invite ? "accepted" : "empty");
      }
    }),
  );
  const command = bh.remote.command.bind(bh.remote);
  bh.remote.command = (...args) => {
    const result = command(...args);
    const writes = bh.calls.filter((call) => call.kind === "command");
    void Storage.setItem("writes", String(writes.length));
    if (adding()) {
      if (writes.length === 1)
        writes[0].resolve(
          scene() === "invite-refused"
            ? { accepted: false, code: "denied", message: "Invitation refused" }
            : {
                accepted: true,
                result: toBinary(
                  InviteSchema,
                  create(InviteSchema, { reach: "sample", expiresMs: BigInt(Date.now() + 60000) }),
                ),
              },
        );
    } else if (writes.length === 1) {
      setTimeout(() => connect(false), 10);
      setTimeout(() => connect(true), COMMAND_TIMEOUT_MS + 500);
    } else {
      const same =
        writes[0].name === writes[1].name && String(writes[0].data) === String(writes[1].data);
      void Storage.setItem("sameAction", String(same));
    }
    return result;
  };
  const outcome = bh.remote.outcome.bind(bh.remote);
  bh.remote.outcome = async (id) => {
    const answer = await outcome(id);
    void Storage.setItem("checks", String(bh.outcomeQueries.length));
    void Storage.setItem("checkedFirst", String(String(id) === String(bh.calls[0].id)));
    return answer;
  };
  connect(true);
  cleanup(() => {
    sharing.attach();
    networkSettings.attach(undefined);
  });
  return (
    <Window id="recovery" title="Vandra">
      <View class="flex-1 bg-background p-4">
        <If when={scene() === "revoke"}>
          <Sharing
            client={client}
            state={state()}
            view="by-me"
            onViewChange={() => {}}
            onSession={() => {}}
          />
        </If>
        <If when={adding()}>
          <Button testID="switch-back" onPress={returnToNode}>
            Switch away and back
          </Button>
          <NetworkSettings client={client} state={state()} page="add" />
        </If>
        <If when={scene() === "rename"}>
          <NetworkTitle
            name="Sample Net"
            available={state().connected}
            onRename={(name) => networkSettings.rename(name)}
          />
        </If>
        <If when={scene() === "add" || scene() === "pair"}>
          <NetworkSettings
            client={client}
            state={state()}
            page={scene() === "add" ? "add" : "pair"}
          />
        </If>
        <If when={scene() === "password"}>
          <NetworkSettings client={client} state={state()} page="password" />
        </If>
      </View>
    </Window>
  );
});
